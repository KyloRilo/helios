package leader

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/service/core"
)

type leaderHydrationStore struct {
	desired        *model.DesiredState
	desiredErr     error
	resources      *model.ClusterResourceState
	resourceErr    error
	config         *model.LeaderConfigSnapshot
	configErr      error
	savedConfig    *model.LeaderConfigSnapshot
	saveDesiredErr error
	saveConfigErr  error
	persistOnErr   bool
	onSaveConfig   func()
	configSaves    int
}

func (s *leaderHydrationStore) SaveDesiredState(state *model.DesiredState) error {
	s.desired = state
	if s.saveDesiredErr != nil {
		if s.persistOnErr {
			return s.saveDesiredErr
		}
		s.desired = nil
		return s.saveDesiredErr
	}
	return nil
}
func (s *leaderHydrationStore) LoadDesiredState(string) (*model.DesiredState, error) {
	return s.desired, s.desiredErr
}
func (s *leaderHydrationStore) LoadDesiredStateByRevision(string, string) (*model.DesiredState, error) {
	return s.desired, s.desiredErr
}
func (s *leaderHydrationStore) ListDesiredStateRevisions(string) ([]string, error) {
	return nil, nil
}
func (s *leaderHydrationStore) PruneDesiredStateRevisions(string, int) (int, error) {
	return 0, nil
}
func (s *leaderHydrationStore) DeleteDesiredState(string) error { return nil }
func (s *leaderHydrationStore) SaveResourceState(state *model.ClusterResourceState) error {
	s.resources = state
	return nil
}
func (s *leaderHydrationStore) LoadResourceState(string) (*model.ClusterResourceState, error) {
	return s.resources, s.resourceErr
}
func (s *leaderHydrationStore) SaveSingleResourceState(string, *model.ResourceState) error {
	return nil
}
func (s *leaderHydrationStore) DeleteResourceState(string) error { return nil }
func (s *leaderHydrationStore) SaveLeaderConfigSnapshot(config *model.LeaderConfigSnapshot) error {
	s.configSaves++
	if s.onSaveConfig != nil {
		s.onSaveConfig()
	}
	if s.saveConfigErr != nil {
		if s.persistOnErr {
			s.savedConfig = config
			s.config = config
		}
		return s.saveConfigErr
	}
	s.savedConfig = config
	s.config = config
	return nil
}
func (s *leaderHydrationStore) LoadLeaderConfigSnapshot(string) (*model.LeaderConfigSnapshot, error) {
	return s.config, s.configErr
}

func leaderHydrationCluster() model.HCluster {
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

type leaderHydrationStoreBundle interface {
	model.DesiredStateStore
	model.ResourceStateStore
	model.LeaderConfigStore
}

func newHydrationTestLeader(t *testing.T, store leaderHydrationStoreBundle) *LeaderService {
	t.Helper()
	reg := infra.NewRegistry()
	if err := reg.Register(newRecordingProvider("docker")); err != nil {
		t.Fatal(err)
	}
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub: true,
		Conf: &model.LeaderConfig{Name: "leader-1", ClusterName: "prod"},
		CoreArgs: core.CoreArgs{
			Registry:           reg,
			StateStore:         store,
			ResourceStateStore: store,
			LeaderConfigStore:  store,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	return l
}

func validLeaderHydrationStore(t *testing.T) (*leaderHydrationStore, *model.DesiredState, *model.ClusterResourceState, *model.LeaderConfigSnapshot) {
	t.Helper()
	cluster := leaderHydrationCluster()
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
	return &leaderHydrationStore{desired: desired, resources: resources, config: config}, desired, resources, config
}

func TestLeaderHydratesBeforeReady(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	l := newHydrationTestLeader(t, store)

	if l.Ready() {
		t.Fatal("new leader must not be ready before hydration")
	}
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if !l.Ready() {
		t.Fatal("leader must be ready after hydration")
	}
	if l.core.GetConfig() == nil || l.core.DesiredState() == nil || l.core.ResourceState() == nil {
		t.Fatal("hydrated leader is missing config or state")
	}
}

func TestLeaderMissingStateReportsNotReadyAndRejectsMutations(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	store.desired = nil
	store.desiredErr = &consul.KeyNotFoundError{Key: "desired"}
	l := newHydrationTestLeader(t, store)
	electTestLeader(t, l)

	err := l.Hydrate(t.Context())
	if err == nil || !strings.Contains(err.Error(), "desired") {
		t.Fatalf("expected explicit hydration error, got %v", err)
	}
	ready, reason, message := l.Readiness()
	if ready || reason == "" || message == "" {
		t.Fatalf("readiness = %v %q %q", ready, reason, message)
	}

	checks := map[string]func() error{
		"create":   func() error { return l.CreateCluster(context.Background()) },
		"start":    func() error { return l.StartCluster(context.Background()) },
		"stop":     func() error { return l.StopCluster(context.Background()) },
		"teardown": func() error { return l.TeardownCluster(context.Background()) },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); err == nil || !strings.Contains(err.Error(), "not ready") {
				t.Fatalf("expected not-ready error, got %v", err)
			}
		})
	}

	desired := model.NewDesiredState(leaderHydrationCluster())
	if _, err := l.PlanUpdate(desired); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("PlanUpdate: expected not-ready error, got %v", err)
	}
	if err := l.ApplyPlan(context.Background(), nil, desired); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("ApplyPlan: expected not-ready error, got %v", err)
	}

	status := l.handleClusterStatus()
	if status.Ready || status.ReadinessReason == "" {
		t.Fatalf("status = %#v", status)
	}
}

func TestLeaderFailedRehydrationRejectsStaleConfig(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	l := newHydrationTestLeader(t, store)
	electTestLeader(t, l)
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("initial Hydrate: %v", err)
	}
	if !l.Ready() {
		t.Fatal("leader must be ready after initial hydration")
	}

	store.desired = nil
	store.desiredErr = &consul.KeyNotFoundError{Key: "desired"}
	if err := l.Hydrate(t.Context()); err == nil {
		t.Fatal("expected re-hydration failure")
	}
	if l.Ready() {
		t.Fatal("leader must not fall back to stale config after failed re-hydration")
	}
	status := l.handleClusterStatus()
	if status.Ready || status.ReadinessReason == "" || status.ReadinessMessage == "" {
		t.Fatalf("degraded status = %#v", status)
	}
	if _, err := l.PlanUpdate(model.NewDesiredState(leaderHydrationCluster())); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("expected not-ready plan error, got %v", err)
	}
}

func TestLeaderCorruptStateReportsNotReady(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	store.desired = nil
	store.desiredErr = errors.New("malformed desired JSON")
	l := newHydrationTestLeader(t, store)

	if err := l.Hydrate(t.Context()); err == nil {
		t.Fatal("expected malformed-state error")
	}
	ready, reason, _ := l.Readiness()
	if ready || !strings.Contains(reason, "desired") {
		t.Fatalf("readiness = %v %q", ready, reason)
	}
	status := l.handleClusterStatus()
	if status.Ready {
		t.Fatal("corrupt state must not report ready")
	}
}

func TestLeaderRestartWithStateRehydratesAndPlans(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	l := newHydrationTestLeader(t, store)
	electTestLeader(t, l)
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}

	desired := model.NewDesiredState(leaderHydrationCluster())
	if _, err := l.PlanUpdate(desired); err != nil {
		t.Fatalf("PlanUpdate after restart hydration: %v", err)
	}
	status := l.handleClusterStatus()
	if !status.Ready || status.ClusterName != "prod" || len(status.Nodes) != 1 {
		t.Fatalf("status = %#v", status)
	}
}

func TestLeaderFirstStartupWithNoStateIsExplicitlyNotReady(t *testing.T) {
	store := &leaderHydrationStore{
		desiredErr:  &consul.KeyNotFoundError{Key: "desired"},
		resourceErr: &consul.KeyNotFoundError{Key: "resources"},
		configErr:   &consul.KeyNotFoundError{Key: "config"},
	}
	l := newHydrationTestLeader(t, store)
	if err := l.Hydrate(t.Context()); err == nil {
		t.Fatal("expected missing-state error")
	}
	ready, reason, _ := l.Readiness()
	if ready || !strings.Contains(reason, "missing") {
		t.Fatalf("readiness = %v %q", ready, reason)
	}
}

func TestBootstrapPersistsConfigAlongsideDesiredAndResourceState(t *testing.T) {
	store := &leaderHydrationStore{}
	l := newHydrationTestLeader(t, store)
	cluster := leaderHydrationCluster()
	desired := model.NewDesiredState(cluster)
	resources := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster.Name),
		ClusterName: cluster.Name,
	}

	if err := l.persistBootstrapState(store, cluster, desired, resources); err != nil {
		t.Fatalf("persistBootstrapState: %v", err)
	}
	if store.savedConfig == nil {
		t.Fatal("config snapshot was not persisted")
	}
	if store.savedConfig.Revision != desired.Revision {
		t.Fatalf("config revision = %q, want %q", store.savedConfig.Revision, desired.Revision)
	}
	if store.savedConfig.Cluster.Services[0].Environment["LOG_LEVEL"] != model.RedactedEnvValue() {
		t.Fatal("persisted config must redact literal environment values")
	}
	if store.desired == nil || store.resources == nil {
		t.Fatal("desired and resource state must be persisted")
	}
}

func TestBootstrapHandoffNormalLeaderHydratesPersistedState(t *testing.T) {
	store := &leaderHydrationStore{}
	bootstrapLeader := newHydrationTestLeader(t, store)
	cluster := leaderHydrationCluster()
	desired := model.NewDesiredState(cluster)
	resources := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster.Name),
		ClusterName: cluster.Name,
		Resources: []model.ResourceState{{
			ID:         model.ResourceID{Cluster: cluster.Name, Name: "api"},
			Provider:   "docker",
			ProviderID: "container-1",
			Status:     model.ResStatusActive,
		}},
	}
	if err := bootstrapLeader.persistBootstrapState(store, cluster, desired, resources); err != nil {
		t.Fatalf("persistBootstrapState: %v", err)
	}

	fresh := newHydrationTestLeader(t, store)
	electTestLeader(t, fresh)
	if err := fresh.Hydrate(t.Context()); err != nil {
		t.Fatalf("fresh leader Hydrate: %v", err)
	}
	if !fresh.Ready() {
		t.Fatal("fresh leader must become ready")
	}
	status := fresh.handleClusterStatus()
	if status.ClusterName != "prod" || len(status.Nodes) != 1 {
		t.Fatalf("status = %#v", status)
	}
}

func TestBootstrapConfigWriteFailurePreventsSuccess(t *testing.T) {
	store := &leaderHydrationStore{saveConfigErr: errors.New("consul config write failed")}
	l := newHydrationTestLeader(t, store)
	cluster := leaderHydrationCluster()
	desired := model.NewDesiredState(cluster)
	resources := &model.ClusterResourceState{ClusterID: model.ClusterID(cluster.Name), ClusterName: cluster.Name}

	err := l.persistBootstrapState(store, cluster, desired, resources)
	if err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatalf("expected config write error, got %v", err)
	}
}

func TestHandleClusterStatusIncludesReadiness(t *testing.T) {
	store, _, _, _ := validLeaderHydrationStore(t)
	l := newHydrationTestLeader(t, store)
	l.desiredStore = store
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	status := l.handleClusterStatus()
	if !status.Ready {
		t.Fatalf("status = %#v", status)
	}
	if status.ReadinessReason == "" || status.ReadinessMessage == "" {
		t.Fatalf("ready status must include readiness detail: %#v", status)
	}
	if status.DesiredRetention == nil {
		t.Fatal("retention status must remain populated")
	}

	badStore, _, _, _ := validLeaderHydrationStore(t)
	badStore.desired = nil
	badStore.desiredErr = errors.New("corrupt desired JSON")
	degraded := newHydrationTestLeader(t, badStore)
	degraded.desiredStore = badStore
	if err := degraded.Hydrate(t.Context()); err == nil {
		t.Fatal("expected hydration failure")
	}
	status = degraded.handleClusterStatus()
	if status.Ready || status.ReadinessReason == "" || status.ReadinessMessage == "" {
		t.Fatalf("degraded status = %#v", status)
	}
	if status.DesiredRetention == nil {
		t.Fatal("degraded status must still expose retention diagnostics")
	}
}

type blockingHydrationStore struct {
	*leaderHydrationStore
	started chan struct{}
	release chan struct{}
}

func (s *blockingHydrationStore) LoadDesiredState(string) (*model.DesiredState, error) {
	close(s.started)
	<-s.release
	return s.desired, s.desiredErr
}

func TestHydrationConcurrentWithStatusAndMutations(t *testing.T) {
	base, _, _, _ := validLeaderHydrationStore(t)
	store := &blockingHydrationStore{
		leaderHydrationStore: base,
		started:              make(chan struct{}),
		release:              make(chan struct{}),
	}
	l := newHydrationTestLeader(t, store)
	electTestLeader(t, l)

	done := make(chan error, 1)
	go func() {
		done <- l.Hydrate(t.Context())
	}()
	<-store.started

	status := l.handleClusterStatus()
	if status.Ready {
		t.Fatal("status reported ready while hydration was blocked")
	}
	if _, err := l.PlanUpdate(model.NewDesiredState(leaderHydrationCluster())); err == nil {
		t.Fatal("PlanUpdate succeeded while hydration was blocked")
	}

	close(store.release)
	if err := <-done; err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if !l.Ready() {
		t.Fatal("leader must be ready after hydration")
	}
	if _, err := l.PlanUpdate(model.NewDesiredState(leaderHydrationCluster())); err != nil {
		t.Fatalf("PlanUpdate after hydration: %v", err)
	}
}
