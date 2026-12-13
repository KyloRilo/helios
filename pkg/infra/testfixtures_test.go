package infra

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// --- FakeProvider tests ---

func TestFakeProvider_PresentResource(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:       "api",
		ProviderID: "abc123",
		Status:     model.ObsFound,
		Health:     model.HealthHealthy,
		Attrs:      map[string]string{"image": "nginx:latest"},
	})

	obs, err := p.Inspect(context.Background(), &compute.Node{Name: "api"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.Status != model.ObsFound {
		t.Errorf("expected found, got %s", obs.Status)
	}
	if obs.Health != model.HealthHealthy {
		t.Errorf("expected healthy, got %s", obs.Health)
	}
	if obs.Attrs["image"] != "nginx:latest" {
		t.Errorf("expected image attr, got %v", obs.Attrs)
	}
}

func TestFakeProvider_MissingResource(t *testing.T) {
	p := NewFakeProvider("docker")

	obs, err := p.Inspect(context.Background(), &compute.Node{Name: "nonexistent"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.Status != model.ObsNotFound {
		t.Errorf("expected not_found, got %s", obs.Status)
	}
}

func TestFakeProvider_UnhealthyResource(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:       "db",
		ProviderID: "db-123",
		Status:     model.ObsFound,
		Health:     model.HealthUnhealthy,
	})

	obs, err := p.Inspect(context.Background(), &compute.Node{Name: "db"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.Health != model.HealthUnhealthy {
		t.Errorf("expected unhealthy, got %s", obs.Health)
	}
}

func TestFakeProvider_UnknownResource(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:   "cache",
		Status: model.ObsUnknown,
		Health: model.HealthUnknown,
		Error:  "provider timeout",
	})

	obs, err := p.Inspect(context.Background(), &compute.Node{Name: "cache"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.Status != model.ObsUnknown {
		t.Errorf("expected unknown, got %s", obs.Status)
	}
	if obs.Error != "provider timeout" {
		t.Errorf("expected error message, got %s", obs.Error)
	}
}

func TestFakeProvider_ChangedResource(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:       "api",
		ProviderID: "abc123",
		Status:     model.ObsFound,
		Health:     model.HealthHealthy,
		Attrs:      map[string]string{"image": "nginx:1.24"},
	})

	obs, err := p.Inspect(context.Background(), &compute.Node{Name: "api"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if obs.Attrs["image"] != "nginx:1.24" {
		t.Errorf("expected changed image, got %s", obs.Attrs["image"])
	}
}

func TestFakeProvider_InspectError(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:       "api",
		InspectErr: fmt.Errorf("connection refused"),
	})

	_, err := p.Inspect(context.Background(), &compute.Node{Name: "api"})
	if err == nil {
		t.Error("expected inspect error")
	}
}

func TestFakeProvider_CreateError(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:      "api",
		CreateErr: fmt.Errorf("image pull failed"),
	})

	_, err := p.Create(context.Background(), &compute.Node{Name: "api"})
	if err == nil {
		t.Error("expected create error")
	}
}

func TestFakeProvider_CreateSuccess(t *testing.T) {
	p := NewFakeProvider("docker")
	id, err := p.Create(context.Background(), &compute.Node{Name: "api"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "fake-api" {
		t.Errorf("expected fake-api, got %s", id)
	}

	obs, _ := p.Inspect(context.Background(), &compute.Node{Name: "api"})
	if obs.Status != model.ObsFound {
		t.Error("resource should be found after create")
	}
}

func TestFakeProvider_RemoveSuccess(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{
		Name:       "api",
		ProviderID: "abc123",
		Status:     model.ObsFound,
		Health:     model.HealthHealthy,
	})

	err := p.Remove(context.Background(), &compute.Node{Name: "api"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	obs, _ := p.Inspect(context.Background(), &compute.Node{Name: "api"})
	if obs.Status != model.ObsNotFound {
		t.Errorf("expected not_found after remove, got %s", obs.Status)
	}
}

func TestFakeProvider_InspectTimeout(t *testing.T) {
	p := NewFakeProvider("docker")
	p.SetInspectDelay(5 * time.Second)
	p.AddResource(&FakeResource{
		Name:       "api",
		ProviderID: "abc123",
		Status:     model.ObsFound,
		Health:     model.HealthHealthy,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := p.Inspect(ctx, &compute.Node{Name: "api"})
	if err == nil {
		t.Error("expected context deadline error")
	}
}

func TestFakeProvider_CreateTimeout(t *testing.T) {
	p := NewFakeProvider("docker")
	p.SetCreateDelay(5 * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := p.Create(ctx, &compute.Node{Name: "api"})
	if err == nil {
		t.Error("expected context deadline error")
	}
}

func TestFakeProvider_List(t *testing.T) {
	p := NewFakeProvider("docker")
	p.AddResource(&FakeResource{Name: "api", ProviderID: "abc", Status: model.ObsFound})
	p.AddResource(&FakeResource{Name: "gone", Status: model.ObsNotFound})

	nodes, err := p.List(context.Background(), compute.ResContainer)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 1 {
		t.Errorf("expected 1 listed node, got %d", len(nodes))
	}
}

// --- Fixture builder tests ---

func TestDesiredStateFixture(t *testing.T) {
	ds := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest"},
		DesiredResourceFixture{Name: "db", Provider: "docker", Image: "postgres:16", DependsOn: []string{"api"}},
	)

	if ds.ClusterName != "test" {
		t.Errorf("expected cluster name test, got %s", ds.ClusterName)
	}
	if ds.Revision != "rev1" {
		t.Errorf("expected revision rev1, got %s", ds.Revision)
	}
	if len(ds.Resources) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(ds.Resources))
	}
	if ds.Resources[0].Service.Image != "nginx:latest" {
		t.Errorf("expected nginx:latest, got %s", ds.Resources[0].Service.Image)
	}
	if len(ds.Resources[1].DependsOn) != 1 {
		t.Errorf("expected 1 dep, got %d", len(ds.Resources[1].DependsOn))
	}
}

func TestResourceStateFixture(t *testing.T) {
	now := time.Now()
	crs := ResourceStateFixture("test",
		ResourceStateEntry{
			Name:       "api",
			Provider:   "docker",
			ProviderID: "abc123",
			Status:     model.ResStatusActive,
			ObsStatus:  model.ObsFound,
			Health:     model.HealthHealthy,
			ObservedAt: now,
		},
		ResourceStateEntry{
			Name:     "db",
			Provider: "docker",
			Status:   model.ResStatusFailed,
			Error:    "image pull failed",
		},
	)

	if crs.ClusterName != "test" {
		t.Errorf("expected cluster name test, got %s", crs.ClusterName)
	}
	if len(crs.Resources) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(crs.Resources))
	}
	api := crs.ResourceByName("api")
	if api == nil {
		t.Fatal("expected api resource")
	}
	if api.LastObservation == nil {
		t.Fatal("expected observation on api")
	}
	if api.LastObservation.Health != model.HealthHealthy {
		t.Errorf("expected healthy, got %s", api.LastObservation.Health)
	}

	db := crs.ResourceByName("db")
	if db == nil {
		t.Fatal("expected db resource")
	}
	if db.Status != model.ResStatusFailed {
		t.Errorf("expected failed, got %s", db.Status)
	}
}

// --- Integration: uncertain observations should not cause destructive actions ---

func TestFakeProvider_UncertainObservationBlocksDestruction(t *testing.T) {
	desired := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest"},
		DesiredResourceFixture{Name: "db", Provider: "docker", Image: "postgres:16"},
	)

	// Standalone drift detection test: unknown observations are detected
	observed := model.NewObservedState("test", "fake")
	apiObs := model.NewFoundResource("test", "api", "docker", "abc123", "fake")
	apiObs.Attrs = map[string]string{"image": "nginx:latest"}
	observed.AddResource(apiObs)
	dbObs := model.NewUnknownResource("test", "db", "docker", "fake", "provider timeout")
	observed.AddResource(dbObs)

	dd := NewDriftDetector()
	report := dd.Detect(desired, observed)

	if !report.HasUnknown() {
		t.Error("expected unknown resources in drift report")
	}
	if len(report.Unknown) != 1 {
		t.Errorf("expected 1 unknown, got %d", len(report.Unknown))
	}

	// Reconciler test: db inspect fails (unknown) AND cache is a new resource
	// that needs creation. The reconciler should block execution because
	// it can't safely proceed with unknown observations.
	desiredWithNew := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest"},
		DesiredResourceFixture{Name: "cache", Provider: "docker", Image: "redis:7"},
		DesiredResourceFixture{Name: "db", Provider: "docker", Image: "postgres:16"},
	)

	fp := NewFakeProvider("docker")
	fp.AddResource(&FakeResource{Name: "api", ProviderID: "abc123", Status: model.ObsFound, Health: model.HealthHealthy, Attrs: map[string]string{"image": "nginx:latest"}})
	fp.AddResource(&FakeResource{Name: "db", InspectErr: fmt.Errorf("provider timeout")})

	now := time.Now()
	crs := ResourceStateFixture("test",
		ResourceStateEntry{
			Name: "api", Provider: "docker", ProviderID: "abc123",
			Status: model.ResStatusActive, ObsStatus: model.ObsFound,
			Health: model.HealthHealthy, ObservedAt: now,
		},
		ResourceStateEntry{
			Name: "db", Provider: "docker", ProviderID: "db-123",
			Status: model.ResStatusActive, ObsStatus: model.ObsFound,
			Health: model.HealthHealthy, ObservedAt: now,
		},
	)

	reg := NewRegistry()
	reg.Register(fp)
	rc := NewResourceController(reg)
	obsv := NewClusterObserver(rc)
	planner := NewInfraPlanner()
	exec := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(exec)

	reconciler := NewReconciler(obsv, planner, opExec,
		WithReconcilePolicy(PolicyAutoCorrect))

	result := reconciler.Reconcile(context.Background(), desiredWithNew, crs)
	if result.Status != ReconcileBlocked {
		t.Errorf("expected blocked due to unknown observations, got %s (error: %s)", result.Status, result.Error)
	}
}

// --- Deterministic diff/plan tests ---

func TestDeterministicPlan_AddResource(t *testing.T) {
	desired := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest"},
		DesiredResourceFixture{Name: "db", Provider: "docker", Image: "postgres:16"},
	)

	crs := ResourceStateFixture("test",
		ResourceStateEntry{
			Name: "api", Provider: "docker", ProviderID: "abc123",
			Status: model.ResStatusActive, ObsStatus: model.ObsFound,
			Health: model.HealthHealthy, ObservedAt: time.Now(),
		},
	)

	observed := model.NewObservedState("test", "fake")
	apiObs := model.NewFoundResource("test", "api", "docker", "abc123", "fake")
	apiObs.Attrs = map[string]string{"image": "nginx:latest"}
	observed.AddResource(apiObs)

	planner := NewInfraPlanner()
	plan := planner.Plan(desired, crs, observed)

	if !plan.HasChanges() {
		t.Error("expected plan to have changes (new db)")
	}

	var createCount int
	for _, a := range plan.Actions {
		if a.Op == InfraOpCreate {
			createCount++
			if a.ResourceName != "db" {
				t.Errorf("expected create for db, got %s", a.ResourceName)
			}
		}
	}
	if createCount != 1 {
		t.Errorf("expected 1 create action, got %d", createCount)
	}
}

func TestDeterministicPlan_RemoveOrphan(t *testing.T) {
	desired := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest"},
	)

	crs := ResourceStateFixture("test",
		ResourceStateEntry{
			Name: "api", Provider: "docker", ProviderID: "abc123",
			Status: model.ResStatusActive, ObsStatus: model.ObsFound,
			Health: model.HealthHealthy, ObservedAt: time.Now(),
		},
		ResourceStateEntry{
			Name: "legacy", Provider: "docker", ProviderID: "old-456",
			Status: model.ResStatusActive, ObsStatus: model.ObsFound,
			Health: model.HealthHealthy, ObservedAt: time.Now(),
		},
	)

	observed := model.NewObservedState("test", "fake")
	apiObs := model.NewFoundResource("test", "api", "docker", "abc123", "fake")
	apiObs.Attrs = map[string]string{"image": "nginx:latest"}
	observed.AddResource(apiObs)
	legacyObs := model.NewFoundResource("test", "legacy", "docker", "old-456", "fake")
	observed.AddResource(legacyObs)

	planner := NewInfraPlanner()
	plan := planner.Plan(desired, crs, observed)

	var deleteCount int
	for _, a := range plan.Actions {
		if a.Op == InfraOpDelete {
			deleteCount++
			if a.ResourceName != "legacy" {
				t.Errorf("expected delete for legacy, got %s", a.ResourceName)
			}
		}
	}
	if deleteCount != 1 {
		t.Errorf("expected 1 delete action, got %d", deleteCount)
	}
}

// --- Construct composition without provider execution ---

func TestConstructComposition_NoProvider(t *testing.T) {
	apiConstruct := NewConstruct("api-svc")
	if err := apiConstruct.AddResource(&compute.Node{Name: "api", Image: "nginx:latest"}); err != nil {
		t.Fatalf("add api: %v", err)
	}
	dbConstruct := NewConstruct("db-svc")
	if err := dbConstruct.AddResource(&compute.Node{Name: "db", Image: "postgres:16"}); err != nil {
		t.Fatalf("add db: %v", err)
	}

	c := NewCluster("test-cluster")
	c.Add(apiConstruct)
	c.Add(dbConstruct)

	nodes, err := c.Synthesize()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 2 {
		t.Errorf("expected 2 nodes, got %d", len(nodes))
	}
}

// --- Resource graph generation with deterministic fixtures ---

func TestInfraGraph_Deterministic(t *testing.T) {
	desired := DesiredStateFixture("test", "rev1",
		DesiredResourceFixture{Name: "api", Provider: "docker", Image: "nginx:latest", DependsOn: []string{"db"}},
		DesiredResourceFixture{Name: "db", Provider: "docker", Image: "postgres:16"},
	)

	g := BuildInfraGraph(desired)
	if len(g.Resources) != 2 {
		t.Errorf("expected 2 resources in graph, got %d", len(g.Resources))
	}
	if len(g.Levels) < 2 {
		t.Errorf("expected at least 2 levels, got %d", len(g.Levels))
	}

	// First level should be db (no deps), second should be api
	if len(g.Levels[0]) != 1 || g.Levels[0][0] != "db" {
		t.Errorf("expected first level to be [db], got %v", g.Levels[0])
	}
	if len(g.Levels[1]) != 1 || g.Levels[1][0] != "api" {
		t.Errorf("expected second level to be [api], got %v", g.Levels[1])
	}
}
