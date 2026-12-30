package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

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
