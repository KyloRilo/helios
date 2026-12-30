package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func helios305ExpandCluster() model.HCluster {
	return model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password", "token"}, HasValue: true,
			Ref:        model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
			References: []model.SecretRef{{Namespace: "apps", Name: "db", Field: "password"}, {Namespace: "apps", Name: "db", Field: "token"}},
		}},
		Services: []model.HService{{
			Name:  "api",
			Image: "example/api:1",
			Environment: map[string]string{
				"DB_PASSWORD": "secret.db.password",
			},
			SecretEnvRefs: map[string]model.SecretRef{
				"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
			Build: &model.Build{
				Context:    ".",
				Dockerfile: "Dockerfile",
				Args:       map[string]string{"BUILD_TOKEN": "secret.db.token"},
				SecretBuildArgRefs: map[string]model.SecretRef{
					"BUILD_TOKEN": {Namespace: "apps", Name: "db", Field: "token"},
				},
			},
		}},
	}
}

func TestExpandServices_PreservesNamedSecretDeclarationsAndRefs(t *testing.T) {
	desired := model.NewDesiredState(helios305ExpandCluster())
	expanded, err := ExpandServices(desired, NewDefaultExpanderRegistry())
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if len(expanded.Secrets) != 1 || expanded.Secrets[0].Name != "db" {
		t.Fatalf("expanded declarations = %#v", expanded.Secrets)
	}
	if expanded.Revision != desired.Revision {
		t.Fatal("expansion changed desired revision")
	}
	if len(expanded.Resources) == 0 {
		t.Fatal("no expanded resources")
	}
	for _, resource := range expanded.Resources {
		if resource.Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/password" {
			t.Fatalf("resource %s lost env ref: %#v", resource.ID.Key(), resource.Service.SecretEnvRefs)
		}
		if resource.Service.Environment["DB_PASSWORD"] != "secret.db.password" {
			t.Fatalf("resource %s lost env rendering", resource.ID.Key())
		}
		if resource.Service.Build == nil {
			continue
		}
		if resource.Service.Build.SecretArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/token" {
			t.Fatalf("resource %s lost build ref: %#v", resource.ID.Key(), resource.Service.Build.SecretArgRefs)
		}
		if resource.Service.Build.Args["BUILD_TOKEN"] != "secret.db.token" {
			t.Fatalf("resource %s lost build rendering", resource.ID.Key())
		}
	}
}

func TestExpandServices_PassthroughPreservesRefsAndIsolation(t *testing.T) {
	cluster := helios305ExpandCluster()
	cluster.Services[0].Provider = "unknown-provider"
	desired := model.NewDesiredState(cluster)
	expanded, err := ExpandServices(desired, NewDefaultExpanderRegistry())
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	if len(expanded.Resources) != 1 {
		t.Fatalf("resources = %d", len(expanded.Resources))
	}
	resource := expanded.Resources[0]
	if resource.Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("passthrough lost env refs")
	}
	resource.Service.SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	expanded.Secrets[0].Fields[0] = "changed"
	if desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("expanded passthrough shares ref maps with source")
	}
	if desired.Secrets[0].Fields[0] != "password" {
		t.Fatal("expanded declarations share fields with source")
	}
}

func TestExpandServices_LegacyInlineSnapshotRemainsReadable(t *testing.T) {
	desired := model.NewDesiredState(model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:  "api",
			Image: "nginx",
			Environment: map[string]string{
				"DB_PASSWORD": "vault:secret/data/db#password",
			},
		}},
	})
	expanded, err := ExpandServices(desired, NewDefaultExpanderRegistry())
	if err != nil {
		t.Fatalf("expand legacy inline: %v", err)
	}
	if len(expanded.Secrets) != 0 {
		t.Fatal("legacy inline expansion gained named declarations")
	}
	if expanded.Resources[0].Service.Environment["DB_PASSWORD"] != "vault:secret/data/db#password" {
		t.Fatal("legacy inline reference changed")
	}
}