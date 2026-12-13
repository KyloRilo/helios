package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func desiredState(resources ...model.DesiredResource) *model.DesiredState {
	return &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev2",
		Resources:   resources,
	}
}

func desiredResource(name, provider string, rt compute.ResourceType, deps ...string) model.DesiredResource {
	return model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: name},
		Provider:     provider,
		ResourceType: rt,
		DependsOn:    deps,
	}
}

func resourceState(name, provider string, rt compute.ResourceType, rev string, status model.ResourceStatus) model.ResourceState {
	rs := *model.NewResourceState(model.ResourceID{Cluster: "prod", Name: name}, provider, rt, rev)
	rs.Status = status
	return rs
}

func clusterState(resources ...model.ResourceState) *model.ClusterResourceState {
	return &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   resources,
	}
}

func TestPlanner_AllNew(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
		desiredResource("vpc", "aws", compute.ResVPC),
	)

	plan := planner.Plan(desired, nil, nil)

	if len(plan.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
	}
	for _, a := range plan.Actions {
		if a.Op != InfraOpCreate {
			t.Errorf("%s: expected create, got %s", a.ResourceName, a.Op)
		}
	}
	if !plan.HasChanges() {
		t.Error("plan should have changes")
	}
}

func TestPlanner_AllUnchanged(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)

	if len(plan.Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(plan.Actions))
	}
	if plan.Actions[0].Op != InfraOpNoop {
		t.Errorf("expected noop, got %s", plan.Actions[0].Op)
	}
	if plan.HasChanges() {
		t.Error("plan should have no changes")
	}
}

func TestPlanner_PendingResourceWithoutProviderIDIsCreated(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusPending),
	)

	plan := planner.Plan(desired, current, nil)
	a := plan.ActionByName("web")
	if a == nil {
		t.Fatal("expected web action")
	}
	if a.Op != InfraOpCreate {
		t.Fatalf("expected create for pending resource, got %s", a.Op)
	}
	if !plan.HasChanges() {
		t.Fatal("pending resource creation must be treated as a change")
	}
}

func TestPlanner_RevisionChanged(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev1", model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)

	a := plan.ActionByName("web")
	if a == nil || a.Op != InfraOpUpdate {
		t.Fatalf("web: expected update, got %v", a)
	}
	if a.CurrentRev != "rev1" || a.DesiredRev != "rev2" {
		t.Errorf("revisions: current=%s desired=%s", a.CurrentRev, a.DesiredRev)
	}
}

func TestPlanner_ResourceRemoved(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
		resourceState("old-db", "docker", compute.ResContainer, "rev1", model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)

	if len(plan.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
	}

	db := plan.ActionByName("old-db")
	if db == nil || db.Op != InfraOpDelete {
		t.Fatalf("old-db: expected delete, got %v", db)
	}

	destructive := plan.DestructiveActions()
	if len(destructive) != 1 {
		t.Errorf("expected 1 destructive action, got %d", len(destructive))
	}
}

func TestPlanner_TerminalResourceNotDeleted(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
		resourceState("old-db", "docker", compute.ResContainer, "rev1", model.ResStatusDestroyed),
	)

	plan := planner.Plan(desired, current, nil)

	if len(plan.Actions) != 1 {
		t.Fatalf("expected 1 action (destroyed should be skipped), got %d", len(plan.Actions))
	}
}

func TestPlanner_FailedResourceReplaced(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusFailed),
	)

	plan := planner.Plan(desired, current, nil)

	a := plan.ActionByName("web")
	if a == nil || a.Op != InfraOpReplace {
		t.Fatalf("web: expected replace for failed resource, got %v", a)
	}
}

func TestPlanner_DriftedResourceUpdated(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusDrifted),
	)

	plan := planner.Plan(desired, current, nil)

	a := plan.ActionByName("web")
	if a == nil || a.Op != InfraOpUpdate {
		t.Fatalf("web: expected update for drifted resource, got %v", a)
	}
}

func TestPlanner_UnknownObservation(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
	)
	observed := model.NewObservedState("prod", "observer")
	observed.AddResource(model.NewUnknownResource("prod", "web", "docker", "observer", "connection refused"))

	plan := planner.Plan(desired, current, observed)

	a := plan.ActionByName("web")
	if a == nil || a.Op != InfraOpUnknown {
		t.Fatalf("web: expected unknown (not create), got %v", a)
	}
	if a.Reason == "" {
		t.Error("unknown action should have reason")
	}
}

func TestPlanner_MissingFromProvider_ReCreated(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
	)
	observed := model.NewObservedState("prod", "observer")
	observed.AddResource(model.NewNotFoundResource("prod", "web", "docker", "observer"))

	plan := planner.Plan(desired, current, observed)

	a := plan.ActionByName("web")
	if a == nil || a.Op != InfraOpCreate {
		t.Fatalf("web: expected create (missing from provider), got %v", a)
	}
}

func TestPlanner_PreservesDependencies(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("vpc", "aws", compute.ResVPC),
		desiredResource("subnet", "aws", compute.ResSubnet, "vpc"),
		desiredResource("instance", "aws", compute.ResInstance, "subnet"),
	)

	plan := planner.Plan(desired, nil, nil)

	subnet := plan.ActionByName("subnet")
	if subnet == nil {
		t.Fatal("subnet action not found")
	}
	if len(subnet.DependsOn) != 1 || subnet.DependsOn[0] != "vpc" {
		t.Errorf("subnet deps: got %v", subnet.DependsOn)
	}

	instance := plan.ActionByName("instance")
	if instance == nil {
		t.Fatal("instance action not found")
	}
	if len(instance.DependsOn) != 1 || instance.DependsOn[0] != "subnet" {
		t.Errorf("instance deps: got %v", instance.DependsOn)
	}
}

func TestPlanner_PureFunction(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev1", model.ResStatusActive),
	)

	plan1 := planner.Plan(desired, current, nil)
	plan2 := planner.Plan(desired, current, nil)

	if len(plan1.Actions) != len(plan2.Actions) {
		t.Fatal("same inputs should produce same plan")
	}
	if plan1.Actions[0].Op != plan2.Actions[0].Op {
		t.Error("same inputs should produce same operations")
	}
}

func TestPlanner_Summary(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
		desiredResource("new", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
		resourceState("old", "docker", compute.ResContainer, "rev1", model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)
	summary := plan.Summary()

	if summary == "" {
		t.Error("summary should not be empty")
	}
}

func TestPlanner_MultiProvider(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
		desiredResource("vpc", "aws", compute.ResVPC),
	)
	current := clusterState(
		resourceState("vpc", "aws", compute.ResVPC, "rev1", model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)

	web := plan.ActionByName("web")
	if web == nil || web.Op != InfraOpCreate || web.Provider != "docker" {
		t.Errorf("web: expected create/docker, got %v", web)
	}

	vpc := plan.ActionByName("vpc")
	if vpc == nil || vpc.Op != InfraOpUpdate || vpc.Provider != "aws" {
		t.Errorf("vpc: expected update/aws, got %v", vpc)
	}
}

func TestPlanner_UnmanagedResourceNotDeleted(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)

	unmanaged := resourceState("orphan-db", "docker", compute.ResContainer, "rev1", model.ResStatusActive)
	unmanaged.Managed = false

	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
		unmanaged,
	)

	plan := planner.Plan(desired, current, nil)

	orphan := plan.ActionByName("orphan-db")
	if orphan != nil {
		t.Errorf("unmanaged resource should not appear in plan, got op=%s", orphan.Op)
	}
}

func TestPlanner_ManagedResourceDeleted(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)

	managed := resourceState("old-db", "docker", compute.ResContainer, "rev1", model.ResStatusActive)
	managed.Managed = true

	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev2", model.ResStatusActive),
		managed,
	)

	plan := planner.Plan(desired, current, nil)

	db := plan.ActionByName("old-db")
	if db == nil || db.Op != InfraOpDelete {
		t.Fatalf("managed resource removed from desired should be deleted, got %v", db)
	}
}

func TestPlanner_DestroyPlan(t *testing.T) {
	planner := NewInfraPlanner()

	vpc := resourceState("vpc", "aws", compute.ResVPC, "rev1", model.ResStatusActive)
	subnet := resourceState("subnet", "aws", compute.ResSubnet, "rev1", model.ResStatusActive)
	subnet.DependsOn = []string{"vpc"}
	instance := resourceState("instance", "aws", compute.ResInstance, "rev1", model.ResStatusActive)
	instance.DependsOn = []string{"subnet"}
	destroyed := resourceState("old", "docker", compute.ResContainer, "rev1", model.ResStatusDestroyed)

	current := clusterState(vpc, subnet, instance, destroyed)

	plan := planner.DestroyPlan(current)

	if len(plan.Actions) != 3 {
		t.Fatalf("expected 3 actions (skip destroyed), got %d", len(plan.Actions))
	}
	for _, a := range plan.Actions {
		if a.Op != InfraOpDelete {
			t.Errorf("%s: expected delete, got %s", a.ResourceName, a.Op)
		}
		if a.Reason != "cluster teardown" {
			t.Errorf("%s: unexpected reason: %s", a.ResourceName, a.Reason)
		}
	}
}

func TestPlanner_DestroyPlan_SkipsUnmanaged(t *testing.T) {
	planner := NewInfraPlanner()

	managed := resourceState("web", "docker", compute.ResContainer, "rev1", model.ResStatusActive)
	unmanaged := resourceState("external-db", "docker", compute.ResContainer, "rev1", model.ResStatusActive)
	unmanaged.Managed = false

	current := clusterState(managed, unmanaged)

	plan := planner.DestroyPlan(current)

	if len(plan.Actions) != 1 {
		t.Fatalf("expected 1 action (skip unmanaged), got %d", len(plan.Actions))
	}
	if plan.Actions[0].ResourceName != "web" {
		t.Errorf("expected web, got %s", plan.Actions[0].ResourceName)
	}
}

func TestPlanner_DestroyPlan_PreservesDeps(t *testing.T) {
	planner := NewInfraPlanner()

	vpc := resourceState("vpc", "aws", compute.ResVPC, "rev1", model.ResStatusActive)
	subnet := resourceState("subnet", "aws", compute.ResSubnet, "rev1", model.ResStatusActive)
	subnet.DependsOn = []string{"vpc"}

	current := clusterState(vpc, subnet)

	plan := planner.DestroyPlan(current)

	subnetAction := plan.ActionByName("subnet")
	if subnetAction == nil {
		t.Fatal("subnet action not found")
	}
	if len(subnetAction.DependsOn) != 1 || subnetAction.DependsOn[0] != "vpc" {
		t.Errorf("subnet deps should be preserved: got %v", subnetAction.DependsOn)
	}
}

func TestOrphanedResources(t *testing.T) {
	observed := model.NewObservedState("prod", "observer")
	observed.AddResource(model.NewFoundResource("prod", "web", "docker", "c1", "observer"))
	observed.AddResource(model.NewFoundResource("prod", "mystery-db", "docker", "c2", "observer"))
	observed.AddResource(model.NewFoundResource("prod", "ghost", "docker", "c3", "observer"))

	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, "rev1", model.ResStatusActive),
	)

	orphans := OrphanedResources(observed, desired, current)

	if len(orphans) != 2 {
		t.Fatalf("expected 2 orphans, got %d", len(orphans))
	}
	names := map[string]bool{}
	for _, o := range orphans {
		names[o.ID.Name] = true
	}
	if !names["mystery-db"] || !names["ghost"] {
		t.Errorf("expected mystery-db and ghost, got %v", names)
	}
}

func TestOrphanedResources_NotFoundIgnored(t *testing.T) {
	observed := model.NewObservedState("prod", "observer")
	observed.AddResource(model.NewNotFoundResource("prod", "gone", "docker", "observer"))

	orphans := OrphanedResources(observed, nil, nil)

	if len(orphans) != 0 {
		t.Errorf("not_found should not be an orphan, got %d", len(orphans))
	}
}

func TestPlanner_DeletePreservesDepsFromResourceState(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState() // empty — all resources removed

	vpc := resourceState("vpc", "aws", compute.ResVPC, "rev1", model.ResStatusActive)
	subnet := resourceState("subnet", "aws", compute.ResSubnet, "rev1", model.ResStatusActive)
	subnet.DependsOn = []string{"vpc"}

	current := clusterState(vpc, subnet)

	plan := planner.Plan(desired, current, nil)

	subnetAction := plan.ActionByName("subnet")
	if subnetAction == nil {
		t.Fatal("subnet delete action not found")
	}
	if len(subnetAction.DependsOn) != 1 || subnetAction.DependsOn[0] != "vpc" {
		t.Errorf("delete action should preserve deps from ResourceState: got %v", subnetAction.DependsOn)
	}
}

func TestPlanner_ActionCarriesIsolatedDesiredResource(t *testing.T) {
	planner := NewInfraPlanner()
	desired := desiredState(
		desiredResource("web", "docker", compute.ResContainer),
	)
	desired.Resources[0].Service.Environment = map[string]string{"ENV": "prod"}
	desired.Resources[0].Properties = map[string]any{"custom": "value"}

	plan := planner.Plan(desired, nil, nil)
	a := plan.ActionByName("web")
	if a == nil || a.Desired == nil {
		t.Fatal("expected planned action with desired resource")
	}

	a.Desired.Service.Environment["ENV"] = "mutated"
	a.Desired.Properties["custom"] = "mutated"

	if desired.Resources[0].Service.Environment["ENV"] != "prod" {
		t.Fatal("plan action must not alias desired environment")
	}
	if desired.Resources[0].Properties["custom"] != "value" {
		t.Fatal("plan action must not alias desired properties")
	}
}

func TestPlanner_PerResourceRevisionOnlyUpdatesChangedResource(t *testing.T) {
	planner := NewInfraPlanner()

	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "api", Image: "myapp:v1"},
			{Name: "db", Image: "postgres:16"},
		},
	}
	desired := model.NewDesiredState(cluster)

	apiRev := model.ResourceRevisionForDesired(desired.Resources[0])
	dbRev := model.ResourceRevisionForDesired(desired.Resources[1])
	current := clusterState(
		resourceState("api", "docker", compute.ResContainer, apiRev, model.ResStatusActive),
		resourceState("db", "docker", compute.ResContainer, dbRev, model.ResStatusActive),
	)

	changed := cluster
	changed.Services = append([]model.HService(nil), cluster.Services...)
	for i := range changed.Services {
		if changed.Services[i].Name == "api" {
			changed.Services[i].Image = "myapp:v2"
		}
	}
	desired = model.NewDesiredState(changed)

	plan := planner.Plan(desired, current, nil)
	if len(plan.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
	}

	api := plan.ActionByName("api")
	db := plan.ActionByName("db")
	if api == nil || db == nil {
		t.Fatalf("expected api and db actions, got %#v", plan.Actions)
	}
	if api.Op != InfraOpUpdate {
		t.Errorf("api should be updated, got %s", api.Op)
	}
	if db.Op != InfraOpNoop {
		t.Errorf("db should be untouched, got %s", db.Op)
	}
	if api.DesiredRev != model.ResourceRevisionForDesired(desired.Resources[0]) {
		t.Errorf("api revision should use per-resource hash, got %s", api.DesiredRev)
	}
	if db.DesiredRev != dbRev {
		t.Errorf("db revision should remain unchanged at %s, got %s", dbRev, db.DesiredRev)
	}
}

func TestPlanner_PerResourceRevisionIgnoresOtherResourceChanges(t *testing.T) {
	planner := NewInfraPlanner()

	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "api", Image: "myapp:v1", Environment: map[string]string{"A": "1"}},
			{Name: "db", Image: "postgres:16"},
		},
	}
	desired := model.NewDesiredState(cluster)

	current := clusterState(
		resourceState("api", "docker", compute.ResContainer, model.ResourceRevisionForDesired(desired.Resources[0]), model.ResStatusActive),
		resourceState("db", "docker", compute.ResContainer, model.ResourceRevisionForDesired(desired.Resources[1]), model.ResStatusActive),
	)

	changed := cluster
	changed.Services = append([]model.HService(nil), cluster.Services...)
	for i := range changed.Services {
		if changed.Services[i].Name == "db" {
			changed.Services[i].Image = "postgres:17"
		}
	}
	desired = model.NewDesiredState(changed)

	plan := planner.Plan(desired, current, nil)
	api := plan.ActionByName("api")
	db := plan.ActionByName("db")
	if api == nil || api.Op != InfraOpNoop {
		t.Fatalf("api should be noop, got %#v", api)
	}
	if db == nil || db.Op != InfraOpUpdate {
		t.Fatalf("db should be updated, got %#v", db)
	}
}
