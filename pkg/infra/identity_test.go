package infra

import (
	"context"
	"sort"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestPlanner_ScopedResourcesWithSameNameRemainDistinct(t *testing.T) {
	planner := NewInfraPlanner()
	desired := &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev2",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Scope: "a", Name: "db"}, Provider: "docker", Service: model.ServiceSpec{Image: "postgres:16"}},
			{ID: model.ResourceID{Cluster: "prod", Scope: "b", Name: "db"}, Provider: "docker", Service: model.ServiceSpec{Image: "postgres:16"}},
		},
	}

	a := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "a", Name: "db"}, "docker", compute.ResContainer, "rev1")
	a.Status = model.ResStatusActive
	a.ProviderID = "a-id"
	b := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "b", Name: "db"}, "docker", compute.ResContainer, "rev1")
	b.Status = model.ResStatusActive
	b.ProviderID = "b-id"
	current := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*a, *b}}

	plan := planner.Plan(desired, current, nil)
	if len(plan.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
	}
	if plan.ActionByName("a/db") == nil || plan.ActionByName("b/db") == nil {
		t.Fatalf("scoped actions missing: %#v", plan.Actions)
	}
	if plan.ActionByName("db") != nil {
		t.Fatal("ambiguous bare action name should not resolve")
	}
}

func TestExecutor_ScopedResourcesWithSameNameRemainDistinct(t *testing.T) {
	var mu sync.Mutex
	var created []string
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			mu.Lock()
			created = append(created, n.Scope+"/"+n.Name)
			mu.Unlock()
			return "id-" + n.Scope + "-" + n.Name, nil
		},
	}
	executor := NewPlanExecutor(newExecRC(prov))

	a := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "a", Name: "db"}, "docker", compute.ResContainer, "rev1")
	b := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "b", Name: "db"}, "docker", compute.ResContainer, "rev1")
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*a, *b}}
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "a/db", ResourceID: a.ID, ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "b/db", ResourceID: b.ID, ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	sort.Strings(created)
	if len(created) != 2 || created[0] != "a/db" || created[1] != "b/db" {
		t.Fatalf("expected scoped creates [a/db b/db], got %v", created)
	}
	if state.ResourceByName("a/db").Status != model.ResStatusActive ||
		state.ResourceByName("b/db").Status != model.ResStatusActive {
		t.Fatal("both scoped resources should be active")
	}
	if state.ResourceByName("db") != nil {
		t.Fatal("ambiguous bare state lookup should fail")
	}
}

func TestObserver_ScopedResourcesWithSameNameRemainDistinct(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}
	observer := NewClusterObserver(newObserverRC(prov))

	a := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "a", Name: "db"}, "docker", compute.ResContainer, "rev1")
	a.Status = model.ResStatusActive
	a.ProviderID = "a-id"
	b := model.NewResourceState(model.ResourceID{Cluster: "prod", Scope: "b", Name: "db"}, "docker", compute.ResContainer, "rev1")
	b.Status = model.ResStatusActive
	b.ProviderID = "b-id"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*a, *b}}

	result := observer.Observe(context.Background(), state)
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(result.Observed.Resources) != 2 {
		t.Fatalf("expected two observations, got %d", len(result.Observed.Resources))
	}
	if result.Observed.ResourceByName("a/db") == nil || result.Observed.ResourceByName("b/db") == nil {
		t.Fatalf("scoped observations missing: %#v", result.Observed.Resources)
	}
	if result.Observed.ResourceByName("db") != nil {
		t.Fatal("ambiguous bare observation lookup should fail")
	}
}

func TestExpandServices_PreservesTopLevelServiceIdentity(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	state := expandDesiredState("prod",
		model.DesiredResource{
			ID:       model.ResourceID{Cluster: "prod", Name: "web"},
			Provider: "docker",
			Service:  model.ServiceSpec{Image: "nginx:latest"},
		},
	)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded.Resources) != 1 {
		t.Fatalf("expected one resource, got %d", len(expanded.Resources))
	}
	r := expanded.Resources[0]
	if r.ID.Key() != "web" || r.ID.Cluster != "prod" {
		t.Fatalf("expected prod/web identity, got %s", r.ID.String())
	}
}
