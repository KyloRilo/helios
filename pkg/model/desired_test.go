package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func testCluster() HCluster {
	return HCluster{
		Name: "prod",
		Services: []HService{
			{
				Name:        "api",
				Image:       "myapp:latest",
				Command:     "serve",
				Entrypoint:  "/entrypoint.sh",
				WorkingDir:  "/app",
				User:        "node",
				Hostname:    "api.local",
				Restart:     "always",
				Replicas:    3,
				EnvFile:     ".env",
				Ports:       map[string]string{"8080": "80"},
				Volumes:     map[string]string{"/data": "/data"},
				Environment: map[string]string{"ENV": "prod"},
				Labels:      map[string]string{"tier": "backend"},
				Expose:      []string{"3000"},
				Networks:    []string{"backend"},
				DependsOn:   []string{"db"},
				Healthchecks: []Healthcheck{{
					Name: "http", Test: "curl localhost", Interval: "10s",
				}},
				Resources: &Resources{CPULimit: "1.0", MemoryLimit: "512m"},
			},
			{
				Name:  "db",
				Image: "postgres:16",
			},
			{
				Name:      "worker",
				Build:     &Build{Context: ".", Dockerfile: "Dockerfile", Target: "prod", Args: map[string]string{"GO": "1.22"}},
				DependsOn: []string{"db"},
			},
		},
	}
}

func TestNewDesiredState_Identity(t *testing.T) {
	ds := NewDesiredState(testCluster())

	if ds.ClusterID != ClusterID("prod") {
		t.Errorf("expected ClusterID %s, got %s", ClusterID("prod"), ds.ClusterID)
	}
	if ds.ClusterName != "prod" {
		t.Errorf("expected ClusterName prod, got %s", ds.ClusterName)
	}
	if ds.Revision != ConfigRevision(testCluster()) {
		t.Error("revision mismatch")
	}
}

func TestNewDesiredState_ResourcesSortedByName(t *testing.T) {
	ds := NewDesiredState(testCluster())

	if len(ds.Resources) != 3 {
		t.Fatalf("expected 3 resources, got %d", len(ds.Resources))
	}
	names := []string{ds.Resources[0].ID.Name, ds.Resources[1].ID.Name, ds.Resources[2].ID.Name}
	if names[0] != "api" || names[1] != "db" || names[2] != "worker" {
		t.Errorf("expected sorted [api, db, worker], got %v", names)
	}
}

func TestNewDesiredState_ResourceID(t *testing.T) {
	ds := NewDesiredState(testCluster())

	for _, r := range ds.Resources {
		if r.ID.Cluster != "prod" {
			t.Errorf("resource %s: expected cluster prod, got %s", r.ID.Name, r.ID.Cluster)
		}
		expected := "prod/" + r.ID.Name
		if r.ID.String() != expected {
			t.Errorf("expected ID string %s, got %s", expected, r.ID.String())
		}
	}
}

func TestResourceID_WithScope(t *testing.T) {
	id := ResourceID{Cluster: "prod", Name: "public-a", Scope: "network/subnets"}
	expected := "prod/network/subnets/public-a"
	if id.String() != expected {
		t.Errorf("expected %s, got %s", expected, id.String())
	}
}

func TestResourceID_WithoutScope(t *testing.T) {
	id := ResourceID{Cluster: "prod", Name: "web"}
	if id.String() != "prod/web" {
		t.Errorf("expected prod/web, got %s", id.String())
	}
}

func TestResourceID_QualifiedName(t *testing.T) {
	scoped := ResourceID{Cluster: "prod", Name: "subnet-a", Scope: "network"}
	if scoped.QualifiedName() != "network/subnet-a" {
		t.Errorf("expected network/subnet-a, got %s", scoped.QualifiedName())
	}

	unscoped := ResourceID{Cluster: "prod", Name: "web"}
	if unscoped.QualifiedName() != "web" {
		t.Errorf("expected web, got %s", unscoped.QualifiedName())
	}
}

func TestResourceID_ScopePreservedInJSON(t *testing.T) {
	id := ResourceID{Cluster: "prod", Name: "vpc", Scope: "network"}
	ds := &DesiredState{
		ClusterID:   "test",
		ClusterName: "prod",
		Revision:    "sha256:abc",
		Resources: []DesiredResource{{
			ID:       id,
			Provider: "aws",
		}},
	}

	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	restored, err := UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.Resources[0].ID.Scope != "network" {
		t.Errorf("scope not preserved: got %q", restored.Resources[0].ID.Scope)
	}
}

func TestNewDesiredState_Provider(t *testing.T) {
	ds := NewDesiredState(testCluster())
	for _, r := range ds.Resources {
		if r.Provider != "docker" {
			t.Errorf("resource %s: expected provider docker, got %s", r.ID.Name, r.Provider)
		}
	}
}

func TestNewDesiredState_ServiceSpec(t *testing.T) {
	ds := NewDesiredState(testCluster())
	rm := ds.ResourceMap()

	api := rm["api"]
	if api.Service.Image != "myapp:latest" {
		t.Errorf("api image: got %s", api.Service.Image)
	}
	if api.Service.Command != "serve" {
		t.Errorf("api command: got %s", api.Service.Command)
	}
	if api.Service.Restart != "always" {
		t.Errorf("api restart: got %s", api.Service.Restart)
	}
	if api.Service.Replicas != 3 {
		t.Errorf("api replicas: got %d", api.Service.Replicas)
	}
	if api.Service.Ports["8080"] != "80" {
		t.Errorf("api ports: got %v", api.Service.Ports)
	}
	if api.Service.Environment["ENV"] != "prod" {
		t.Errorf("api env: got %v", api.Service.Environment)
	}
	if len(api.Service.Healthchecks) != 1 || api.Service.Healthchecks[0].Name != "http" {
		t.Errorf("api healthchecks: got %v", api.Service.Healthchecks)
	}
	if api.Service.Resources == nil || api.Service.Resources.CPULimit != "1.0" {
		t.Errorf("api resources: got %v", api.Service.Resources)
	}
}

func TestNewDesiredState_BuildSpec(t *testing.T) {
	ds := NewDesiredState(testCluster())
	rm := ds.ResourceMap()

	worker := rm["worker"]
	if worker.Service.Build == nil {
		t.Fatal("worker should have build spec")
	}
	if worker.Service.Build.Context != "." {
		t.Errorf("build context: got %s", worker.Service.Build.Context)
	}
	if worker.Service.Build.Target != "prod" {
		t.Errorf("build target: got %s", worker.Service.Build.Target)
	}
	if worker.Service.Build.Args["GO"] != "1.22" {
		t.Errorf("build args: got %v", worker.Service.Build.Args)
	}
}

func TestNewDesiredState_Dependencies(t *testing.T) {
	ds := NewDesiredState(testCluster())
	rm := ds.ResourceMap()

	if len(rm["api"].DependsOn) != 1 || rm["api"].DependsOn[0] != "db" {
		t.Errorf("api depends_on: got %v", rm["api"].DependsOn)
	}
	if len(rm["db"].DependsOn) != 0 {
		t.Errorf("db depends_on: got %v", rm["db"].DependsOn)
	}
	if len(rm["worker"].DependsOn) != 1 || rm["worker"].DependsOn[0] != "db" {
		t.Errorf("worker depends_on: got %v", rm["worker"].DependsOn)
	}
}

func TestDesiredState_DependencyMap(t *testing.T) {
	ds := NewDesiredState(testCluster())
	deps := ds.DependencyMap()

	if len(deps) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(deps))
	}
	if len(deps["api"]) != 1 || deps["api"][0] != "db" {
		t.Errorf("api deps: %v", deps["api"])
	}
	if deps["db"] != nil && len(deps["db"]) != 0 {
		t.Errorf("db deps: %v", deps["db"])
	}
}

func TestDesiredState_DiffTargets(t *testing.T) {
	ds := NewDesiredState(testCluster())
	targets := ds.DiffTargets()

	if len(targets) != 3 {
		t.Fatalf("expected 3 targets, got %d", len(targets))
	}

	targetMap := make(map[string]struct {
		image, cmd string
		replicas   int
	})
	for _, tgt := range targets {
		targetMap[tgt.Name] = struct {
			image, cmd string
			replicas   int
		}{tgt.Image, tgt.Command, tgt.Replicas}
	}

	api := targetMap["api"]
	if api.image != "myapp:latest" || api.cmd != "serve" || api.replicas != 3 {
		t.Errorf("api diff target: %+v", api)
	}
}

func TestDesiredState_DiffTargets_RestartPolicy(t *testing.T) {
	ds := NewDesiredState(testCluster())
	targets := ds.DiffTargets()

	for _, tgt := range targets {
		if tgt.Name == "api" {
			if tgt.Restart != compute.RestartAlways {
				t.Errorf("expected restart always, got %s", tgt.Restart)
			}
			return
		}
	}
	t.Fatal("api target not found")
}

func TestDesiredState_ToHServices(t *testing.T) {
	original := testCluster()
	ds := NewDesiredState(original)
	svcs := ds.ToHServices()

	if len(svcs) != 3 {
		t.Fatalf("expected 3 services, got %d", len(svcs))
	}

	svcMap := make(map[string]HService)
	for _, s := range svcs {
		svcMap[s.Name] = s
	}

	api := svcMap["api"]
	if api.Image != "myapp:latest" {
		t.Errorf("api image: %s", api.Image)
	}
	if api.Ports["8080"] != "80" {
		t.Errorf("api ports: %v", api.Ports)
	}
	if api.Environment["ENV"] != "prod" {
		t.Errorf("api env: %v", api.Environment)
	}
	if len(api.Healthchecks) != 1 || api.Healthchecks[0].Test != "curl localhost" {
		t.Errorf("api healthchecks: %v", api.Healthchecks)
	}
	if api.Resources == nil || api.Resources.MemoryLimit != "512m" {
		t.Errorf("api resources: %v", api.Resources)
	}

	worker := svcMap["worker"]
	if worker.Build == nil || worker.Build.Target != "prod" {
		t.Errorf("worker build: %v", worker.Build)
	}
	if worker.Build.Args["GO"] != "1.22" {
		t.Errorf("worker build args: %v", worker.Build.Args)
	}
}

func TestDesiredState_RoundTrip(t *testing.T) {
	ds := NewDesiredState(testCluster())

	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	restored, err := UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.ClusterID != ds.ClusterID {
		t.Errorf("ClusterID: %s vs %s", ds.ClusterID, restored.ClusterID)
	}
	if restored.Revision != ds.Revision {
		t.Errorf("Revision: %s vs %s", ds.Revision, restored.Revision)
	}
	if len(restored.Resources) != len(ds.Resources) {
		t.Fatalf("resource count: %d vs %d", len(ds.Resources), len(restored.Resources))
	}

	for i, r := range ds.Resources {
		rr := restored.Resources[i]
		if r.ID != rr.ID {
			t.Errorf("resource[%d] ID: %v vs %v", i, r.ID, rr.ID)
		}
		if r.Service.Image != rr.Service.Image {
			t.Errorf("resource[%d] image: %s vs %s", i, r.Service.Image, rr.Service.Image)
		}
	}
}

func TestDesiredState_RevisionMatchesConfigRevision(t *testing.T) {
	cluster := testCluster()
	ds := NewDesiredState(cluster)

	if ds.Revision != ConfigRevision(cluster) {
		t.Errorf("desired state revision %s != ConfigRevision %s", ds.Revision, ConfigRevision(cluster))
	}
}

func TestDesiredState_IndependentOfHCLParserDetails(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "web", Image: "nginx"},
			{Name: "db", Image: "postgres"},
		},
	}
	// Same logical config, different service ordering
	c2 := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "db", Image: "postgres"},
			{Name: "web", Image: "nginx"},
		},
	}

	ds1 := NewDesiredState(c1)
	ds2 := NewDesiredState(c2)

	if ds1.Revision != ds2.Revision {
		t.Error("service order should not affect revision")
	}
	if ds1.Resources[0].ID.Name != ds2.Resources[0].ID.Name {
		t.Error("resources should be in the same sorted order regardless of input order")
	}
}

func TestSecretRedaction_DesiredStatePersistence(t *testing.T) {
	const sentinel = "helios-test-secret-7f3a91"
	cluster := HCluster{
		Name: "test",
		Services: []HService{{
			Name:  "app",
			Image: "myapp",
			Environment: map[string]string{
				"DB_HOST":         "db.internal",
				"DB_PASSWORD":     sentinel,
				"DB_PASSWORD_REF": "vault:secret/data/db#password",
			},
			Build: &Build{
				Context: ".",
				Args:    map[string]string{"API_TOKEN": sentinel},
			},
		}},
	}

	ds := NewDesiredState(cluster)
	env := ds.ResourceMap()["app"].Service.Environment
	if env["DB_HOST"] != "db.internal" {
		t.Fatal("ordinary environment value changed")
	}
	if env["DB_PASSWORD"] != "[REDACTED]" {
		t.Fatal("literal sensitive value was not redacted")
	}
	if env["DB_PASSWORD_REF"] != "vault:secret/data/db#password" {
		t.Fatal("vault reference was not preserved")
	}
	if ds.ResourceMap()["app"].Service.Build.Args["API_TOKEN"] != "[REDACTED]" {
		t.Fatal("literal build arg was not redacted")
	}

	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertModelNoSecret(t, string(data), sentinel)
	if !strings.Contains(string(data), "vault:secret/data/db#password") {
		t.Fatal("serialized state lost vault reference")
	}

	direct, err := json.Marshal(ds)
	if err != nil {
		t.Fatalf("direct marshal: %v", err)
	}
	assertModelNoSecret(t, string(direct), sentinel)

	var decoded map[string]any
	if err := json.Unmarshal(direct, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	encoded := string(direct)
	decoded["cluster_name"] = "mutated"
	if strings.Contains(encoded, sentinel) {
		t.Fatal("mutated copy exposed literal secret")
	}
	if ds.ResourceMap()["app"].Service.Environment["DB_PASSWORD"] != "[REDACTED]" {
		t.Fatal("serialization mutated source desired state")
	}
}

func TestDesiredState_SchemaVersion(t *testing.T) {
	ds := NewDesiredState(testCluster())
	if ds.SchemaVersion != 1 {
		t.Errorf("expected legacy schema version 1 for a cluster without named refs, got %d", ds.SchemaVersion)
	}

	data, err := ds.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := UnmarshalDesiredState(data)
	if err != nil {
		t.Fatal(err)
	}
	if restored.SchemaVersion != 1 {
		t.Errorf("schema version not preserved: got %d", restored.SchemaVersion)
	}
}

func TestDesiredState_NamedRefsUseSchemaVersionTwo(t *testing.T) {
	cluster := helios305NamedCluster()
	ds := NewDesiredState(cluster)
	if ds.SchemaVersion != 2 {
		t.Fatalf("named-ref schema version = %d, want 2", ds.SchemaVersion)
	}
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"schema_version":2`) {
		t.Fatalf("named-ref envelope is not schema 2: %s", data)
	}
	restored, err := UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if restored.SchemaVersion != 2 {
		t.Fatalf("restored schema = %d", restored.SchemaVersion)
	}
	if restored.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/password" {
		t.Fatal("env ref did not round-trip")
	}
	if restored.Resources[0].Service.Build.SecretArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/token" {
		t.Fatal("build-arg ref did not round-trip")
	}
}

func TestDesiredState_UnsupportedSchemaVersion(t *testing.T) {
	raw := `{"schema_version":999,"cluster_id":"x","cluster_name":"test","revision":"sha256:abc","resources":[]}`
	_, err := UnmarshalDesiredState([]byte(raw))
	if err == nil {
		t.Fatal("expected error for unsupported schema version")
	}
}

func TestDesiredState_SchemaVersionZeroAccepted(t *testing.T) {
	raw := `{"cluster_id":"x","cluster_name":"test","revision":"sha256:abc","resources":[]}`
	ds, err := UnmarshalDesiredState([]byte(raw))
	if err != nil {
		t.Fatalf("schema version 0 (legacy) should be accepted: %v", err)
	}
	if ds.SchemaVersion != 0 {
		t.Errorf("expected 0, got %d", ds.SchemaVersion)
	}
}

func TestDesiredState_EmptyCluster(t *testing.T) {
	ds := NewDesiredState(HCluster{Name: "empty", Services: []HService{}})
	if len(ds.Resources) != 0 {
		t.Errorf("expected 0 resources, got %d", len(ds.Resources))
	}
	if ds.ClusterID == "" {
		t.Error("ClusterID should still be set for empty cluster")
	}
}
