package leader

import (
	"errors"
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
)

func TestNoChangeApplyPersistsConfigSnapshotForRestart(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:    "api",
			Image:   "nginx:1.27",
			Restart: "always",
			Healthchecks: []model.Healthcheck{
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Interval: "10s"},
			},
		}},
	}
	desired := model.NewDesiredState(cluster)
	store := &leaderHydrationStore{}

	leader := newHydrationTestLeader(t, store)
	leader.desiredStore = store
	leader.core.SetConfig(&cluster)
	electTestLeader(t, leader)
	if err := leader.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if store.savedConfig == nil {
		t.Fatal("CreateCluster must persist the initial config snapshot")
	}

	changed := cluster
	changed.Services[0].Healthchecks[1].Interval = "30s"
	next := model.NewDesiredState(changed)
	if next.Revision == desired.Revision {
		t.Fatal("second healthcheck change must advance the desired revision")
	}

	// Simulate the resource revision already being recorded so the plan is a
	// genuine no-op while the config snapshot still needs advancing. Use the
	// expanded plan's own resource revisions so this works with current
	// per-resource healthcheck semantics.
	changedPlan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate before aligning state: %v", err)
	}
	for _, action := range changedPlan.Actions {
		for i := range store.resources.Resources {
			if store.resources.Resources[i].ID.Key() == action.ResourceID.Key() {
				store.resources.Resources[i].DesiredRev = action.DesiredRev
			}
		}
	}
	leader.core.SetResourceState(store.resources)

	plan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if plan.HasChanges() {
		t.Fatalf("expected no-op plan, got %#v", plan.Actions)
	}
	store.config = model.NewLeaderConfigSnapshot(cluster, "sha256:stale")

	resp := leader.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", next))
	if !resp.Success {
		t.Fatalf("no-change apply failed: %s", resp.Error)
	}
	if store.savedConfig == nil || store.savedConfig.Revision != next.Revision {
		t.Fatalf("config snapshot revision = %#v, want %q", store.savedConfig, next.Revision)
	}

	fresh := newHydrationTestLeader(t, store)
	electTestLeader(t, fresh)
	if err := fresh.Hydrate(t.Context()); err != nil {
		t.Fatalf("fresh leader Hydrate after no-change apply: %v", err)
	}
	if !fresh.Ready() {
		t.Fatal("fresh leader must be ready after no-change apply and restart")
	}
}

type ambiguousRestoreStore struct {
	*leaderHydrationStore
	configSaveCalls int
	failDesired     bool
}

func (s *ambiguousRestoreStore) SaveLeaderConfigSnapshot(config *model.LeaderConfigSnapshot) error {
	s.configSaveCalls++
	if err := s.leaderHydrationStore.SaveLeaderConfigSnapshot(config); err != nil {
		return err
	}
	if s.configSaveCalls == 2 {
		return errors.New("ambiguous config restore failure")
	}
	return nil
}

func (s *ambiguousRestoreStore) SaveDesiredState(state *model.DesiredState) error {
	if s.failDesired {
		s.failDesired = false
		return errors.New("desired write failed")
	}
	return s.leaderHydrationStore.SaveDesiredState(state)
}

func TestNoChangeApplyAmbiguousRestoreKeepsDurableStateMatched(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:    "api",
			Image:   "nginx:1.27",
			Restart: "always",
			Healthchecks: []model.Healthcheck{
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Interval: "10s"},
			},
		}},
	}
	desired := model.NewDesiredState(cluster)
	store := &ambiguousRestoreStore{leaderHydrationStore: &leaderHydrationStore{}}

	leader := newHydrationTestLeader(t, store)
	leader.desiredStore = store
	leader.core.SetConfig(&cluster)
	electTestLeader(t, leader)
	if err := leader.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	oldDesiredRevision := store.desired.Revision
	oldConfigRevision := store.config.Revision
	if oldDesiredRevision == "" || oldConfigRevision != oldDesiredRevision {
		t.Fatalf("initial revisions = desired %q config %q", oldDesiredRevision, oldConfigRevision)
	}

	changed := cluster
	changed.Services[0].Healthchecks[1].Interval = "30s"
	next := model.NewDesiredState(changed)
	if next.Revision == desired.Revision {
		t.Fatal("second healthcheck change must advance the desired revision")
	}

	changedPlan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate before aligning state: %v", err)
	}
	for _, action := range changedPlan.Actions {
		for i := range store.resources.Resources {
			if store.resources.Resources[i].ID.Key() == action.ResourceID.Key() {
				store.resources.Resources[i].DesiredRev = action.DesiredRev
			}
		}
	}
	leader.core.SetResourceState(store.resources)

	plan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if plan.HasChanges() {
		t.Fatalf("expected no-op plan, got %#v", plan.Actions)
	}

	store.configSaveCalls = 0
	store.failDesired = true
	resp := leader.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", next))
	if resp.Success {
		t.Fatal("expected no-change apply to report the ambiguous restore failure")
	}
	if store.desired.Revision != oldDesiredRevision {
		t.Fatalf("durable desired revision advanced to %q after ambiguous restore; want %q", store.desired.Revision, oldDesiredRevision)
	}
	if store.config.Revision != oldConfigRevision {
		t.Fatalf("durable config revision = %q after ambiguous restore; want %q", store.config.Revision, oldConfigRevision)
	}

	fresh := newHydrationTestLeader(t, store)
	electTestLeader(t, fresh)
	if err := fresh.Hydrate(t.Context()); err != nil {
		t.Fatalf("fresh leader Hydrate after ambiguous restore: %v", err)
	}
	if !fresh.Ready() {
		t.Fatal("fresh leader must be ready after ambiguous restore")
	}
}

func TestNoChangeApplyConfigFailureKeepsDurableStateHydratable(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:    "api",
			Image:   "nginx:1.27",
			Restart: "always",
			Healthchecks: []model.Healthcheck{
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Interval: "10s"},
			},
		}},
	}
	desired := model.NewDesiredState(cluster)
	store := &leaderHydrationStore{}

	leader := newHydrationTestLeader(t, store)
	leader.desiredStore = store
	leader.core.SetConfig(&cluster)
	electTestLeader(t, leader)
	if err := leader.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	oldDesiredRevision := store.desired.Revision
	oldConfigRevision := store.config.Revision
	if oldDesiredRevision == "" || oldConfigRevision != oldDesiredRevision {
		t.Fatalf("initial revisions = desired %q config %q", oldDesiredRevision, oldConfigRevision)
	}

	changed := cluster
	changed.Services[0].Healthchecks[1].Interval = "30s"
	next := model.NewDesiredState(changed)
	if next.Revision == desired.Revision {
		t.Fatal("second healthcheck change must advance the desired revision")
	}

	changedPlan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate before aligning state: %v", err)
	}
	for _, action := range changedPlan.Actions {
		for i := range store.resources.Resources {
			if store.resources.Resources[i].ID.Key() == action.ResourceID.Key() {
				store.resources.Resources[i].DesiredRev = action.DesiredRev
			}
		}
	}
	leader.core.SetResourceState(store.resources)

	plan, err := leader.PlanUpdate(next)
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if plan.HasChanges() {
		t.Fatalf("expected no-op plan, got %#v", plan.Actions)
	}

	store.saveConfigErr = errors.New("consul config write failed")
	resp := leader.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", next))
	if resp.Success {
		t.Fatal("expected no-change apply to report the config write failure")
	}
	if store.desired.Revision != oldDesiredRevision {
		t.Fatalf("durable desired revision advanced to %q after config failure; want %q", store.desired.Revision, oldDesiredRevision)
	}
	if store.config.Revision != oldConfigRevision {
		t.Fatalf("durable config revision = %q after failed write; want %q", store.config.Revision, oldConfigRevision)
	}

	fresh := newHydrationTestLeader(t, store)
	electTestLeader(t, fresh)
	if err := fresh.Hydrate(t.Context()); err != nil {
		t.Fatalf("fresh leader Hydrate after failed no-change apply: %v", err)
	}
	if !fresh.Ready() {
		t.Fatal("fresh leader must be ready after config write failure")
	}
}

func TestNormalLeaderInitializesRegistryStoresAndReadiness(t *testing.T) {
	registry := infra.NewRegistry()
	if err := registry.Register(newRecordingProvider("docker")); err != nil {
		t.Fatal(err)
	}

	leader, err := NewLeader(t.Context(), LeaderArgs{
		Conf: &model.LeaderConfig{
			Name:        "leader-1",
			ClusterName: "prod",
			Host:        "127.0.0.1",
			Port:        16330,
		},
		Telemetry: &actor.TelemetryConfig{Mode: actor.TelemetryNoop},
		CoreArgs: core.CoreArgs{
			Registry:   registry,
			Expanders:  infra.NewDefaultExpanderRegistry(),
			StateStore: &leaderHydrationStore{},
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}

	if !leader.core.HydrationRequired() {
		t.Fatal("normal leader must require hydration")
	}
	if leader.core.Hydrated() {
		t.Fatal("normal leader must not be hydrated before durable state loads")
	}
	if leader.core.Registry() != registry {
		t.Fatal("normal leader did not preserve the provider registry")
	}
	if leader.core.GetConfig() != nil || leader.core.DesiredState() != nil || leader.core.ResourceState() != nil {
		t.Fatal("normal leader must not synthesize config or state")
	}
	if leader.Ready() {
		t.Fatal("normal leader must not report ready before hydration")
	}
	ready, reason, message := leader.Readiness()
	if ready || reason == "" || message == "" {
		t.Fatalf("readiness = %v %q %q", ready, reason, message)
	}
}

func TestBootstrapHandoffPersistsConfigBeforeLockRelease(t *testing.T) {
	store := &leaderHydrationStore{}
	leader := newHydrationTestLeader(t, store)
	cluster := leaderHydrationCluster()
	desired := model.NewDesiredState(cluster)
	resources := &model.ClusterResourceState{ClusterID: model.ClusterID(cluster.Name), ClusterName: cluster.Name}

	var events []string
	store.onSaveConfig = func() { events = append(events, "config") }
	release := func() error {
		if store.savedConfig == nil {
			t.Fatal("bootstrap lock released before config snapshot was persisted")
		}
		events = append(events, "release")
		return nil
	}

	if err := leader.persistBootstrapHandoff(store, cluster, desired, resources, release); err != nil {
		t.Fatalf("persistBootstrapHandoff: %v", err)
	}
	if len(events) != 2 || events[0] != "config" || events[1] != "release" {
		t.Fatalf("handoff order = %v, want [config release]", events)
	}
}
