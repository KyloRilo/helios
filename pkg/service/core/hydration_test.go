package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type hydrationStore struct {
	mu          sync.Mutex
	desired     *model.DesiredState
	desiredErr  error
	resources   *model.ClusterResourceState
	resourceErr error
	config      *model.LeaderConfigSnapshot
	configErr   error
	saveCalls   int
	deleteCalls int
	entered     bool
	blockLoad   chan struct{}
}

func (s *hydrationStore) SaveDesiredState(*model.DesiredState) error {
	s.saveCalls++
	return nil
}
func (s *hydrationStore) LoadDesiredState(string) (*model.DesiredState, error) {
	s.mu.Lock()
	s.entered = true
	block := s.blockLoad
	s.mu.Unlock()
	if block != nil {
		<-block
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desired, s.desiredErr
}
func (s *hydrationStore) LoadDesiredStateByRevision(string, string) (*model.DesiredState, error) {
	return s.desired, s.desiredErr
}
func (s *hydrationStore) ListDesiredStateRevisions(string) ([]string, error)  { return nil, nil }
func (s *hydrationStore) PruneDesiredStateRevisions(string, int) (int, error) { return 0, nil }
func (s *hydrationStore) DeleteDesiredState(string) error {
	s.deleteCalls++
	return nil
}
func (s *hydrationStore) SaveResourceState(*model.ClusterResourceState) error {
	s.saveCalls++
	return nil
}
func (s *hydrationStore) LoadResourceState(string) (*model.ClusterResourceState, error) {
	return s.resources, s.resourceErr
}
func (s *hydrationStore) SaveSingleResourceState(string, *model.ResourceState) error {
	s.saveCalls++
	return nil
}
func (s *hydrationStore) DeleteResourceState(string) error {
	s.deleteCalls++
	return nil
}
func (s *hydrationStore) SaveLeaderConfigSnapshot(config *model.LeaderConfigSnapshot) error {
	s.saveCalls++
	s.config = config
	return nil
}
func (s *hydrationStore) LoadLeaderConfigSnapshot(string) (*model.LeaderConfigSnapshot, error) {
	return s.config, s.configErr
}

func hydrationCluster() model.HCluster {
	return model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:        "api",
			Image:       "nginx:1.27",
			Restart:     "always",
			Environment: map[string]string{"LOG_LEVEL": "info"},
		}},
	}
}

func hydrationFixture(t *testing.T) (*hydrationStore, *model.DesiredState, *model.ClusterResourceState, *model.LeaderConfigSnapshot) {
	t.Helper()
	cluster := hydrationCluster()
	desired := model.NewDesiredState(cluster)
	resources := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster.Name),
		ClusterName: cluster.Name,
		Resources: []model.ResourceState{{
			ID:           model.ResourceID{Cluster: cluster.Name, Name: "api"},
			Provider:     "docker",
			ProviderID:   "container-1",
			ResourceType: compute.ResContainer,
			Status:       model.ResStatusActive,
			DesiredRev:   desired.Revision,
		}},
	}
	config := model.NewLeaderConfigSnapshot(cluster, desired.Revision)
	return &hydrationStore{desired: desired, resources: resources, config: config}, desired, resources, config
}

func TestCoreHydrateBlocksPlanningUntilComplete(t *testing.T) {
	store, _, _, _ := hydrationFixture(t)
	store.blockLoad = make(chan struct{})
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})

	done := make(chan error, 1)
	go func() {
		done <- svc.Hydrate(context.Background(), "prod")
	}()

	for {
		store.mu.Lock()
		entered := store.entered
		store.mu.Unlock()
		if entered {
			break
		}
		time.Sleep(time.Millisecond)
	}

	if ready, _, _ := svc.HydrationReadiness(); ready {
		t.Fatal("core reported ready while hydration was blocked")
	}
	if _, err := svc.PlanUpdate(model.NewDesiredState(hydrationCluster())); err == nil {
		t.Fatal("PlanUpdate succeeded while hydration was blocked")
	}

	close(store.blockLoad)
	if err := <-done; err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if !svc.Hydrated() {
		t.Fatal("core did not become hydrated")
	}
}

func TestCoreHydrateLoadsDesiredResourceAndConfig(t *testing.T) {
	store, desired, resources, config := hydrationFixture(t)
	reg := infra.NewRegistry()
	if err := reg.Register(infra.NewFakeProvider("docker")); err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store, Registry: reg})

	if err := svc.Hydrate(context.Background(), "prod"); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if svc.GetConfig() == nil || svc.GetConfig().Name != "prod" {
		t.Fatalf("config = %#v", svc.GetConfig())
	}
	if svc.DesiredState() == nil || svc.DesiredState().Revision != desired.Revision {
		t.Fatal("desired state was not loaded")
	}
	if svc.ResourceState() == nil || len(svc.ResourceState().Resources) != len(resources.Resources) {
		t.Fatal("resource state was not loaded")
	}
	if svc.GetConfig().Services[0].Environment["LOG_LEVEL"] != "info" {
		t.Fatal("effective config must restore runtime environment values from desired state")
	}
	if config.Revision == "" {
		t.Fatal("config revision is empty")
	}
	if svc.Registry() != reg {
		t.Fatal("registry was not preserved")
	}
}

func TestCoreHydrationRequiredRejectsStaleConfig(t *testing.T) {
	store, _, _, _ := hydrationFixture(t)
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:              &model.HCluster{Name: "prod", Services: []model.HService{{Name: "api", Image: "nginx"}}},
		HydrationRequired: true,
		StateStore:        store,
	})

	if err := svc.Hydrate(context.Background(), "prod"); err != nil {
		t.Fatalf("initial Hydrate: %v", err)
	}
	store.desired = nil
	store.desiredErr = &consul.KeyNotFoundError{Key: "desired"}
	if err := svc.Hydrate(context.Background(), "prod"); err == nil {
		t.Fatal("expected re-hydration failure")
	}
	if !svc.HydrationRequired() {
		t.Fatal("hydration must remain required after failure")
	}
	if svc.GetConfig() != nil {
		t.Fatal("stale config must not survive failed re-hydration")
	}
	if ready, _, _ := svc.HydrationReadiness(); ready {
		t.Fatal("required hydration must not fall back to stale config")
	}
	if _, err := svc.PlanUpdate(model.NewDesiredState(hydrationCluster())); err == nil || !strings.Contains(err.Error(), "desired") {
		t.Fatalf("expected fail-closed plan error, got %v", err)
	}
}

func TestCoreLegacyConfigDoesNotRequireHydration(t *testing.T) {
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf: &model.HCluster{Name: "prod", Services: []model.HService{{Name: "api", Image: "nginx"}}},
	})
	if svc.HydrationRequired() {
		t.Fatal("legacy/stub core must not require hydration")
	}
	if ready, _, _ := svc.HydrationReadiness(); !ready {
		t.Fatal("legacy config should remain usable without hydration")
	}
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("legacy CreateCluster: %v", err)
	}
}

func TestCoreZeroValueUsesSafeLock(t *testing.T) {
	var svc CoreService
	const goroutines = 16
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_ = svc.GetConfig()
			_ = svc.DesiredState()
			_ = svc.ResourceState()
			_ = svc.Hydrated()
			_, _, _ = svc.HydrationReadiness()
			svc.SetConfig(&model.HCluster{Name: "zero"})
		}()
	}
	wg.Wait()
	if svc.GetConfig() == nil {
		t.Fatal("zero-value CoreService did not use its fallback lock")
	}
}

func TestCoreHydrateFailureClearsPreviouslyHydratedState(t *testing.T) {
	store, _, _, _ := hydrationFixture(t)
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})
	if err := svc.Hydrate(context.Background(), "prod"); err != nil {
		t.Fatalf("initial Hydrate: %v", err)
	}

	store.desired = nil
	store.desiredErr = &consul.KeyNotFoundError{Key: "desired"}
	if err := svc.Hydrate(context.Background(), "prod"); err == nil {
		t.Fatal("expected re-hydration to fail")
	}
	if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
		t.Fatal("failed re-hydration must clear stale state")
	}
	if svc.Hydrated() {
		t.Fatal("failed re-hydration must clear hydrated flag")
	}
	if _, err := svc.PlanUpdate(nil); err == nil || !strings.Contains(err.Error(), "desired") {
		t.Fatalf("mutation must fail closed after re-hydration failure, got %v", err)
	}
}

func TestCoreHydrateMissingDesiredStateIsExplicitAndLeavesCoreUnhydrated(t *testing.T) {
	store, _, _, _ := hydrationFixture(t)
	store.desired = nil
	store.desiredErr = &consul.KeyNotFoundError{Key: "desired"}
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})

	err := svc.Hydrate(context.Background(), "prod")
	if err == nil || !strings.Contains(err.Error(), "desired") {
		t.Fatalf("expected explicit desired-state error, got %v", err)
	}
	if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
		t.Fatal("core must remain unhydrated after failure")
	}
	if store.saveCalls != 0 || store.deleteCalls != 0 {
		t.Fatal("hydration must not write or delete state")
	}
}

func TestCoreHydrateMissingResourceStateIsExplicit(t *testing.T) {
	store, _, _, _ := hydrationFixture(t)
	store.resources = nil
	store.resourceErr = &consul.KeyNotFoundError{Key: "resources"}
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})

	err := svc.Hydrate(context.Background(), "prod")
	if err == nil || !strings.Contains(err.Error(), "resource") {
		t.Fatalf("expected explicit resource-state error, got %v", err)
	}
	if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
		t.Fatal("core must remain unhydrated after failure")
	}
}

func TestCoreHydrateMalformedStateDoesNotOverwrite(t *testing.T) {
	for name, mutate := range map[string]func(*hydrationStore){
		"desired": func(s *hydrationStore) {
			s.desired = nil
			s.desiredErr = errors.New("unsupported desired state schema")
		},
		"resource": func(s *hydrationStore) { s.resources = nil; s.resourceErr = errors.New("invalid resource JSON") },
		"config":   func(s *hydrationStore) { s.config = nil; s.configErr = errors.New("invalid config JSON") },
	} {
		t.Run(name, func(t *testing.T) {
			store, _, _, _ := hydrationFixture(t)
			mutate(store)
			svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})
			if err := svc.Hydrate(context.Background(), "prod"); err == nil {
				t.Fatal("expected malformed-state error")
			}
			if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
				t.Fatal("core must remain unhydrated after malformed state")
			}
			if store.saveCalls != 0 || store.deleteCalls != 0 {
				t.Fatal("hydration must not overwrite or delete malformed state")
			}
		})
	}
}

func TestCoreHydrateRejectsIdentityMismatch(t *testing.T) {
	for name, mutate := range map[string]func(*hydrationStore, *model.LeaderConfigSnapshot){
		"resource cluster name": func(s *hydrationStore, _ *model.LeaderConfigSnapshot) {
			s.resources.ClusterName = "other"
		},
		"resource cluster id": func(s *hydrationStore, _ *model.LeaderConfigSnapshot) {
			s.resources.ClusterID = model.ClusterID("other")
		},
		"config cluster name": func(s *hydrationStore, c *model.LeaderConfigSnapshot) {
			c.Cluster.Name = "other"
		},
		"config revision": func(s *hydrationStore, c *model.LeaderConfigSnapshot) {
			c.Revision = "sha256:different"
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, _, _, config := hydrationFixture(t)
			mutate(store, config)
			svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})
			if err := svc.Hydrate(context.Background(), "prod"); err == nil {
				t.Fatal("expected identity mismatch error")
			}
			if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
				t.Fatal("core must remain unhydrated after identity mismatch")
			}
		})
	}
}

func TestCoreHydrateRejectsUnusableConfig(t *testing.T) {
	for name, mutate := range map[string]func(*model.LeaderConfigSnapshot){
		"empty cluster name": func(c *model.LeaderConfigSnapshot) { c.Cluster.Name = "" },
		"no services":        func(c *model.LeaderConfigSnapshot) { c.Cluster.Services = nil },
		"invalid service": func(c *model.LeaderConfigSnapshot) {
			c.Cluster.Services = []model.HService{{Name: "broken"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, _, _, config := hydrationFixture(t)
			mutate(config)
			svc := NewCoreService(context.Background(), CoreArgs{StateStore: store})
			if err := svc.Hydrate(context.Background(), "prod"); err == nil {
				t.Fatal("expected config validation error")
			}
			if svc.GetConfig() != nil || svc.DesiredState() != nil || svc.ResourceState() != nil {
				t.Fatal("core must remain unhydrated after invalid config")
			}
		})
	}
}

func TestCoreHydrateAllowsPlanningAndStatus(t *testing.T) {
	store, desired, _, _ := hydrationFixture(t)
	reg := infra.NewRegistry()
	if err := reg.Register(infra.NewFakeProvider("docker")); err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(context.Background(), CoreArgs{StateStore: store, Registry: reg})
	if err := svc.Hydrate(context.Background(), "prod"); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}

	if _, err := svc.PlanUpdate(desired); err != nil {
		t.Fatalf("PlanUpdate after hydration: %v", err)
	}
	nodes := svc.GetNodes()
	if len(nodes) != 1 || nodes[0].Name != "api" || nodes[0].Id != "container-1" {
		t.Fatalf("nodes = %#v", nodes)
	}
}
