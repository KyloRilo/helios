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

// preHELIOS301* constants are real ResourceState.DesiredRev values from the
// base implementation at fd70143, before provider identity entered revision
// hashing. They exercise upgrade planning against persisted old state rather
// than recomputing both sides with the new implementation.
const (
	preHELIOS301WebResourceRevision = "sha256:09a0e137526833fff30a330d58fb71471ea5835efd57c28e996f0436a9eabe25"
	preHELIOS301DBResourceRevision  = "sha256:4269aedf3062ec948284ce4b8dab45088fdeb14d5451989190f8a39e28c04846"
)

func preHELIOS301UpgradeCluster() model.HCluster {
	return model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "web", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "db", Image: "postgres:16"},
		},
	}
}

func TestPlanner_PreHELIOS301DefaultProviderStateNoopAcrossUpgrade(t *testing.T) {
	tests := []struct {
		name     string
		provider string
	}{
		{name: "empty provider stays noop", provider: ""},
		{name: "explicit docker stays noop", provider: "docker"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := NewInfraPlanner()
			cluster := preHELIOS301UpgradeCluster()
			cluster.Services[0].Provider = tt.provider
			cluster.Services[1].Provider = tt.provider
			desired := model.NewDesiredState(cluster)

			if desired.Revision != "sha256:9124c915a49116144d058ccb2b6d9e6b66e71195ca79a7b3643b7f74deb9e847" {
				t.Fatalf("fixture error: config revision no longer matches pre-PR-157 value: %s", desired.Revision)
			}
			if got := model.ResourceRevisionForDesired(desired.Resources[0]); got != preHELIOS301DBResourceRevision {
				t.Fatalf("fixture error: db revision no longer matches pre-PR-157 value: %s", got)
			}
			if got := model.ResourceRevisionForDesired(desired.Resources[1]); got != preHELIOS301WebResourceRevision {
				t.Fatalf("fixture error: web revision no longer matches pre-PR-157 value: %s", got)
			}

			// These revisions come directly from the pre-PR-157 implementation,
			// not from the new hash. They model state persisted before upgrade.
			current := clusterState(
				resourceState("web", tt.provider, compute.ResContainer, preHELIOS301WebResourceRevision, model.ResStatusActive),
				resourceState("db", tt.provider, compute.ResContainer, preHELIOS301DBResourceRevision, model.ResStatusActive),
			)

			plan := planner.Plan(desired, current, nil)
			if len(plan.Actions) != 2 {
				t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
			}
			for _, action := range plan.Actions {
				if action.Op != InfraOpNoop {
					t.Fatalf("%s: expected noop across upgrade, got %s", action.ResourceName, action.Op)
				}
			}
			if plan.HasChanges() {
				t.Fatal("unchanged default-provider state must not churn on upgrade")
			}
		})
	}
}

func TestPlanner_PreHELIOS301NonDefaultProviderStateOneTimeUpdate(t *testing.T) {
	planner := NewInfraPlanner()
	cluster := preHELIOS301UpgradeCluster()
	cluster.Services[0].Provider = "aws"
	cluster.Services[1].Provider = "aws"
	desired := model.NewDesiredState(cluster)

	// Before PR #157 provider was omitted, so the persisted old revisions are
	// the same legacy values. Non-default providers intentionally change once
	// because their identity was previously absent from the hash.
	current := clusterState(
		resourceState("web", "aws", compute.ResContainer, preHELIOS301WebResourceRevision, model.ResStatusActive),
		resourceState("db", "aws", compute.ResContainer, preHELIOS301DBResourceRevision, model.ResStatusActive),
	)

	plan := planner.Plan(desired, current, nil)
	for _, action := range plan.Actions {
		if action.Op != InfraOpUpdate {
			t.Fatalf("%s: expected documented one-time update for non-default provider, got %s", action.ResourceName, action.Op)
		}
	}
}

func TestPlanner_PreHELIOS301NonDefaultToDefaultProviderUpdatesDespiteLegacyHash(t *testing.T) {
	tests := []struct {
		name            string
		desiredProvider string
	}{
		{name: "old aws to empty provider", desiredProvider: ""},
		{name: "old aws to explicit docker", desiredProvider: "docker"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := NewInfraPlanner()
			cluster := preHELIOS301UpgradeCluster()
			cluster.Services[0].Provider = tt.desiredProvider
			cluster.Services[1].Provider = tt.desiredProvider
			desired := model.NewDesiredState(cluster)

			// NewDesiredState canonicalizes an empty HService provider to
			// "docker". Set DesiredResource.Provider explicitly so the two
			// cases exercise both accepted spellings of the default provider.
			for i := range desired.Resources {
				desired.Resources[i].Provider = tt.desiredProvider
				if desired.Resources[i].Provider != tt.desiredProvider {
					t.Fatalf("fixture error: desired provider = %q, want %q", desired.Resources[i].Provider, tt.desiredProvider)
				}
			}

			// The cluster revision also retains its pre-HELIOS-301 value because
			// provider was omitted from that hash, so it cannot expose this
			// transition. The per-resource provider discriminator must do it.
			if desired.Revision != "sha256:9124c915a49116144d058ccb2b6d9e6b66e71195ca79a7b3643b7f74deb9e847" {
				t.Fatalf("fixture error: config revision no longer matches pre-PR-157 value: %s", desired.Revision)
			}

			// Pre-PR-157 state omitted provider from the hash for every
			// provider, so the old aws state has the same DesiredRev as the
			// new default-provider hash. ResourceState.Provider is the
			// migration discriminator that keeps this transition visible.
			current := clusterState(
				resourceState("web", "aws", compute.ResContainer, preHELIOS301WebResourceRevision, model.ResStatusActive),
				resourceState("db", "aws", compute.ResContainer, preHELIOS301DBResourceRevision, model.ResStatusActive),
			)

			plan := planner.Plan(desired, current, nil)
			if len(plan.Actions) != 2 {
				t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
			}
			for _, action := range plan.Actions {
				if action.Op != InfraOpUpdate {
					t.Fatalf("%s: old non-default to %q must update, got %s", action.ResourceName, tt.desiredProvider, action.Op)
				}
				if action.CurrentRev != action.DesiredRev {
					t.Fatalf("%s: fixture should exercise the legacy hash collision, current=%s desired=%s", action.ResourceName, action.CurrentRev, action.DesiredRev)
				}
			}
		})
	}
}

func TestPlanner_SyntheticRevisionCompatibilityIgnoresProvider(t *testing.T) {
	tests := []struct {
		name            string
		desiredProvider string
		currentProvider string
	}{
		{name: "non-default provider change", desiredProvider: "aws", currentProvider: "gcp"},
		{name: "old non-default to empty provider", desiredProvider: "", currentProvider: "aws"},
		{name: "old non-default to explicit docker", desiredProvider: "docker", currentProvider: "aws"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := NewInfraPlanner()
			desired := desiredState(desiredResource("web", tt.desiredProvider, compute.ResContainer))
			current := clusterState(
				resourceState("web", tt.currentProvider, compute.ResContainer, "rev2", model.ResStatusActive),
			)

			plan := planner.Plan(desired, current, nil)
			action := plan.ActionByName("web")
			if action == nil {
				t.Fatal("expected web action")
			}
			if action.DesiredRev != "rev2" {
				t.Fatalf("synthetic cluster revision must be preserved, got %s", action.DesiredRev)
			}
			if action.Op != InfraOpNoop {
				t.Fatalf("synthetic/non-SHA revision path must stay provider-independent, got %s", action.Op)
			}
		})
	}
}

func TestPlanner_ProviderOnlyChangeUpdatesWithSHARevision(t *testing.T) {
	planner := NewInfraPlanner()
	base := model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "web", Image: "nginx:1.27", Provider: "docker", DependsOn: nil},
		},
	}
	before := model.NewDesiredState(base)
	current := clusterState(
		resourceState("web", "docker", compute.ResContainer, model.ResourceRevisionForDesired(before.Resources[0]), model.ResStatusActive),
	)

	changed := base
	changed.Services = append([]model.HService(nil), base.Services...)
	changed.Services[0].Provider = "aws"
	after := model.NewDesiredState(changed)

	if before.Revision == after.Revision {
		t.Fatal("fixture error: ConfigRevision must change when provider changes")
	}
	if model.ResourceRevisionForDesired(before.Resources[0]) == model.ResourceRevisionForDesired(after.Resources[0]) {
		t.Fatal("fixture error: per-resource revision must change when provider changes")
	}

	plan := planner.Plan(after, current, nil)
	action := plan.ActionByName("web")
	if action == nil {
		t.Fatal("expected web action")
	}
	if action.Op != InfraOpUpdate {
		t.Fatalf("expected update for provider-only change, got %s", action.Op)
	}
	if action.CurrentRev == action.DesiredRev {
		t.Fatalf("expected current and desired revisions to differ, both %s", action.DesiredRev)
	}
	if action.Provider != "aws" {
		t.Fatalf("expected desired provider aws, got %q", action.Provider)
	}
	if !plan.HasChanges() {
		t.Fatal("plan should have changes")
	}
}

func TestPlanner_SameProviderUnchangedNoopWithSHARevision(t *testing.T) {
	tests := []struct {
		name     string
		provider string
	}{
		{name: "default omitted", provider: ""},
		{name: "explicit docker", provider: "docker"},
		{name: "unchanged aws", provider: "aws"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := NewInfraPlanner()
			cluster := model.HCluster{
				Name: "prod",
				Services: []model.HService{
					{Name: "web", Image: "nginx:1.27", Provider: tt.provider, DependsOn: []string{"db"}},
					{Name: "db", Image: "postgres:16", Provider: tt.provider},
				},
			}
			desired := model.NewDesiredState(cluster)
			current := clusterState(
				resourceState("web", desired.Resources[1].Provider, compute.ResContainer, model.ResourceRevisionForDesired(desired.Resources[1]), model.ResStatusActive),
				resourceState("db", desired.Resources[0].Provider, compute.ResContainer, model.ResourceRevisionForDesired(desired.Resources[0]), model.ResStatusActive),
			)

			plan := planner.Plan(desired, current, nil)
			if len(plan.Actions) != 2 {
				t.Fatalf("expected 2 actions, got %d", len(plan.Actions))
			}
			web := plan.ActionByName("web")
			db := plan.ActionByName("db")
			if web == nil || db == nil {
				t.Fatalf("expected web and db actions, got %#v", plan.Actions)
			}
			if web.Op != InfraOpNoop || db.Op != InfraOpNoop {
				t.Fatalf("expected noop for same provider and inputs, got web=%s db=%s", web.Op, db.Op)
			}
			if plan.HasChanges() {
				t.Fatal("same-provider plan should have no changes")
			}
			if web.DesiredRev != model.ResourceRevisionForDesired(desired.Resources[1]) {
				t.Fatalf("web desired revision mismatch: %s", web.DesiredRev)
			}
			if web.CurrentRev != web.DesiredRev {
				t.Fatalf("web current revision should match desired: current=%s desired=%s", web.CurrentRev, web.DesiredRev)
			}
			if web.Provider != desired.Resources[1].Provider {
				t.Fatalf("web provider = %q, want %q", web.Provider, desired.Resources[1].Provider)
			}
			if len(web.DependsOn) != 1 || web.DependsOn[0] != "db" {
				t.Fatalf("web dependencies should be preserved, got %v", web.DependsOn)
			}
			if len(db.DependsOn) != 0 {
				t.Fatalf("db dependencies should be empty, got %v", db.DependsOn)
			}
		})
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

func TestPlanner_NamedRefOnlyChangeProducesUpdate(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password"}, Ref: model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []model.HService{{
			Name: "api", Image: "example/api:1",
			Environment:   map[string]string{"DB_PASSWORD": "secret.db.password"},
			SecretEnvRefs: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}},
		}},
		SecretRefs: map[string]model.ServiceSecretRefs{
			"api": {Environment: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}}},
		},
	}
	before := model.NewDesiredState(cluster)
	beforeJSON, err := before.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	after, err := model.UnmarshalDesiredState(beforeJSON)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	after.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "other", Name: "db", Field: "password"}
	after.Secrets[0].Namespace = "other"
	after.Secrets[0].Ref.Namespace = "other"
	for i := range after.Secrets[0].References {
		after.Secrets[0].References[i].Namespace = "other"
	}
	aggregate := after.SecretRefs["api"]
	aggregate.Environment["DB_PASSWORD"] = model.SecretRef{Namespace: "other", Name: "db", Field: "password"}
	after.SecretRefs["api"] = aggregate
	after.Revision = model.ConfigRevision(after.ToHCluster())

	if before.Resources[0].Service.Environment["DB_PASSWORD"] != after.Resources[0].Service.Environment["DB_PASSWORD"] {
		t.Fatal("redacted rendering must stay identical for this test")
	}
	if model.ResourceRevisionForDesired(before.Resources[0]) == model.ResourceRevisionForDesired(after.Resources[0]) {
		t.Fatal("ref-only change did not alter resource revision")
	}
	current := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{{
			ID:         model.ResourceID{Cluster: "prod", Name: "api"},
			Provider:   "docker",
			Status:     model.ResStatusActive,
			DesiredRev: model.ResourceRevisionForDesired(before.Resources[0]),
		}},
	}
	plan := NewInfraPlanner().Plan(after, current, nil)
	if plan.Err != nil {
		t.Fatalf("plan: %v", plan.Err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Op != InfraOpUpdate {
		t.Fatalf("expected update action, got %#v", plan.Actions)
	}
	if plan.Actions[0].Desired.Service.SecretEnvRefs["DB_PASSWORD"].Namespace != "other" {
		t.Fatal("plan action lost structured ref")
	}
}

func TestPlanner_ValueOnlyChangeDoesNotPlanUpdate(t *testing.T) {
	parse := func(t *testing.T, sentinel string) *model.HCluster {
		t.Helper()
		cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  service "api" {
    image = "example/api:1"
    environment = { DB_PASSWORD = secret.db.value }
  }
}`)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		return cluster
	}
	before := model.NewDesiredState(*parse(t, "HELIOS305-ENV-7f3a91"))
	after := model.NewDesiredState(*parse(t, "HELIOS305-BUILD-9c4e28"))
	if model.ResourceRevisionForDesired(before.Resources[0]) != model.ResourceRevisionForDesired(after.Resources[0]) {
		t.Fatal("value-only change altered resource revision")
	}
	current := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{{
			ID:         model.ResourceID{Cluster: "prod", Name: "api"},
			Provider:   "docker",
			Status:     model.ResStatusActive,
			DesiredRev: model.ResourceRevisionForDesired(before.Resources[0]),
		}},
	}
	plan := NewInfraPlanner().Plan(after, current, nil)
	if len(plan.Actions) != 1 || plan.Actions[0].Op != InfraOpNoop {
		t.Fatalf("value-only change should remain noop, got %#v", plan.Actions)
	}
}

func TestPlanner_PlanAndResumePreserveRefsWithoutMutatingSource(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password"},
			Ref: model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []model.HService{{
			Name: "api", Image: "example/api:1",
			Environment:   map[string]string{"DB_PASSWORD": "secret.db.password"},
			SecretEnvRefs: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}},
		}},
		SecretRefs: map[string]model.ServiceSecretRefs{
			"api": {Environment: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}}},
		},
	}
	desired := model.NewDesiredState(cluster)
	original := desired.Resources[0].Clone()
	plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if plan.Err != nil {
		t.Fatalf("plan: %v", plan.Err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Desired == nil {
		t.Fatalf("actions = %#v", plan.Actions)
	}
	action := plan.Actions[0]
	if action.Desired.Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/password" {
		t.Fatal("plan action lost structured ref")
	}
	action.Desired.Service.SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("plan action shares ref map with source")
	}
	if desired.Resources[0].Service.Environment["DB_PASSWORD"] != original.Service.Environment["DB_PASSWORD"] {
		t.Fatal("plan mutated source env")
	}

	resumePlan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if resumePlan.Err != nil {
		t.Fatalf("resume plan: %v", resumePlan.Err)
	}
	prov := &execProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	executor := NewPlanExecutor(newExecRC(prov))
	opExec := NewOperationExecutor(executor)
	op := model.NewOperation("prod", model.OpTypeApply, resumePlan.DesiredRev)
	result, resumed := opExec.ResumeOperation(t.Context(), op, resumePlan, &model.ClusterResourceState{ClusterName: "prod"})
	_ = result
	if resumed.Revision != resumePlan.DesiredRev {
		t.Fatalf("resume lost revision linkage: %q != %q", resumed.Revision, resumePlan.DesiredRev)
	}
	for _, resumedAction := range resumePlan.Actions {
		if resumedAction.Desired.Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/password" {
			t.Fatal("resume plan lost structured ref")
		}
	}
}
