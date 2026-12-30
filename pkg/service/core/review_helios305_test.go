package core

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func reviewCoreCloneDesired() *model.DesiredState {
	return &model.DesiredState{
		SchemaVersion: 2,
		ClusterID:     model.ClusterID("prod"),
		ClusterName:   "prod",
		Revision:      "rev-review",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password"},
			Ref:        model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
			References: []model.SecretRef{{Namespace: "apps", Name: "db", Field: "password"}},
		}},
		SecretRefs: map[string]model.ServiceSecretRefs{
			"api": {Environment: map[string]model.SecretRef{
				"PUBLIC": {Namespace: "apps", Name: "db", Field: "password"},
			}},
		},
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service: model.ServiceSpec{
				Image:         "nginx",
				Environment:   map[string]string{"PUBLIC": "secret.db.password"},
				SecretEnvRefs: map[string]model.SecretRef{"PUBLIC": {Namespace: "apps", Name: "db", Field: "password"}},
			},
		}},
	}
}

func TestReview_CloneClusterSecretMetadataIsDeepAndPreservesDerivedRefs(t *testing.T) {
	desired := reviewCoreCloneDesired()
	cluster := cloneClusterSecretMetadata(desired.ToHCluster(), desired)

	cluster.Secrets[0].Fields[0] = "changed"
	cluster.Secrets[0].References[0].Name = "changed"
	cluster.SecretRefs["api"].Environment["PUBLIC"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Secrets[0].Fields[0] != "password" {
		t.Fatal("declaration fields shared with desired state")
	}
	if desired.Secrets[0].References[0].Name != "db" {
		t.Fatal("declaration references shared with desired state")
	}
	if desired.SecretRefs["api"].Environment["PUBLIC"].Name != "db" {
		t.Fatal("aggregate refs shared with desired state")
	}

	withoutAggregate := reviewCoreCloneDesired()
	withoutAggregate.SecretRefs = map[string]model.ServiceSecretRefs{}
	derived := cloneClusterSecretMetadata(withoutAggregate.ToHCluster(), withoutAggregate)
	if len(derived.SecretRefs) == 0 || derived.SecretRefs["api"].Environment["PUBLIC"].Name != "db" {
		t.Fatalf("empty desired aggregate refs erased derived service refs: %#v", derived.SecretRefs)
	}
}

func TestReview_MergeRuntimeConfigDoesNotShareSecretMetadata(t *testing.T) {
	desired := reviewCoreCloneDesired()
	stored := model.HCluster{Name: "prod", Services: []model.HService{{
		Name: "api", Image: "nginx", Environment: map[string]string{"PUBLIC": "[REDACTED]"},
	}}}
	effective := mergeRuntimeConfig(stored, desired)

	effective.Secrets[0].Fields[0] = "changed"
	effective.Secrets[0].References[0].Name = "changed"
	effective.SecretRefs["api"].Environment["PUBLIC"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Secrets[0].Fields[0] != "password" {
		t.Fatal("hydration shared declaration fields with desired state")
	}
	if desired.Secrets[0].References[0].Name != "db" {
		t.Fatal("hydration shared declaration references with desired state")
	}
	if desired.SecretRefs["api"].Environment["PUBLIC"].Name != "db" {
		t.Fatal("hydration shared aggregate refs with desired state")
	}

	noAggregate := reviewCoreCloneDesired()
	noAggregate.SecretRefs = map[string]model.ServiceSecretRefs{}
	effective = mergeRuntimeConfig(stored, noAggregate)
	if len(effective.SecretRefs) == 0 || effective.SecretRefs["api"].Environment["PUBLIC"].Name != "db" {
		t.Fatalf("hydration erased derived aggregate refs: %#v", effective.SecretRefs)
	}
}

func TestReview_CloneDesiredStateDeepCopiesSecretMetadata(t *testing.T) {
	desired := reviewCoreCloneDesired()
	clone := cloneDesiredState(desired)
	clone.Secrets[0].Fields[0] = "changed"
	clone.SecretRefs["api"].Environment["PUBLIC"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Secrets[0].Fields[0] != "password" {
		t.Fatal("desired snapshot clone shared declarations")
	}
	if desired.SecretRefs["api"].Environment["PUBLIC"].Name != "db" {
		t.Fatal("desired snapshot clone shared aggregate refs")
	}
}
