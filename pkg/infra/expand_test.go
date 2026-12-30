package infra

import (
	"reflect"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func expandDesiredState(name string, resources ...model.DesiredResource) *model.DesiredState {
	return &model.DesiredState{
		SchemaVersion: 1,
		ClusterID:     "cluster-" + name,
		ClusterName:   name,
		Revision:      "rev1",
		Resources:     resources,
	}
}

func expandServiceResource(name, image string) model.DesiredResource {
	return model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: name},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image: image,
		},
	}
}

func TestExpanderRegistry_RegisterAndGet(t *testing.T) {
	reg := NewExpanderRegistry()
	if err := reg.Register(NewDockerExpander()); err != nil {
		t.Fatal(err)
	}

	e, ok := reg.Get("docker")
	if !ok || e.Provider() != "docker" {
		t.Error("expected docker expander")
	}

	_, ok = reg.Get("aws")
	if ok {
		t.Error("aws expander should not exist")
	}
}

func TestExpanderRegistry_DuplicateReject(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())
	if err := reg.Register(NewDockerExpander()); err == nil {
		t.Error("expected duplicate registration error")
	}
}

func TestExpandServices_NilState(t *testing.T) {
	reg := NewExpanderRegistry()
	_, err := ExpandServices(nil, reg)
	if err == nil {
		t.Error("expected error for nil state")
	}
}

func TestExpandServices_DockerServiceProducesContainer(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	state := expandDesiredState("prod",
		expandServiceResource("web", "nginx:latest"),
	)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}

	r := expanded.Resources[0]
	if r.ID.Name != "web" {
		t.Errorf("expected name web, got %s", r.ID.Name)
	}
	if r.ResourceType != compute.ResContainer {
		t.Errorf("expected container type, got %s", r.ResourceType)
	}
	if r.Service.Image != "nginx:latest" {
		t.Errorf("expected nginx:latest, got %s", r.Service.Image)
	}
}

func TestExpandServices_PreservesMetadata(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	state := expandDesiredState("staging",
		expandServiceResource("api", "myapp:v2"),
	)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if expanded.ClusterName != "staging" {
		t.Errorf("cluster name: got %s", expanded.ClusterName)
	}
	if expanded.Revision != "rev1" {
		t.Errorf("revision: got %s", expanded.Revision)
	}
}

func TestExpandServices_UnknownProviderPassthrough(t *testing.T) {
	reg := NewExpanderRegistry()

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "custom-db"},
		Provider: "custom",
		Service:  model.ServiceSpec{Image: "postgres:15"},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 passthrough resource, got %d", len(expanded.Resources))
	}

	r := expanded.Resources[0]
	if r.Provider != "custom" {
		t.Errorf("passthrough should preserve provider: got %s", r.Provider)
	}
	if r.Service.Image != "postgres:15" {
		t.Errorf("passthrough should preserve service spec")
	}
}

func TestExpandServices_MultipleServices(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	state := expandDesiredState("prod",
		expandServiceResource("api", "myapi:v1"),
		expandServiceResource("web", "nginx:latest"),
		expandServiceResource("db", "postgres:15"),
	)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 3 {
		t.Fatalf("expected 3 resources, got %d", len(expanded.Resources))
	}

	// Should be sorted by name
	if expanded.Resources[0].ID.Name != "api" {
		t.Errorf("expected first resource to be api, got %s", expanded.Resources[0].ID.Name)
	}
	if expanded.Resources[1].ID.Name != "db" {
		t.Errorf("expected second resource to be db, got %s", expanded.Resources[1].ID.Name)
	}
	if expanded.Resources[2].ID.Name != "web" {
		t.Errorf("expected third resource to be web, got %s", expanded.Resources[2].ID.Name)
	}
}

func TestExpandServices_PreservesDependencies(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:        model.ResourceID{Cluster: "prod", Name: "api"},
		Provider:  "docker",
		DependsOn: []string{"db", "cache"},
		Service:   model.ServiceSpec{Image: "myapi:v1"},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	r := expanded.Resources[0]
	if len(r.DependsOn) != 2 {
		t.Fatalf("expected 2 deps, got %d", len(r.DependsOn))
	}
}

func TestExpandServices_PreservesServiceFields(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:       "myapp:v1",
			Command:     "/start.sh",
			Entrypoint:  "/entrypoint.sh",
			WorkingDir:  "/app",
			User:        "appuser",
			Hostname:    "app-host",
			Restart:     "always",
			EnvFile:     ".env",
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/data": "/mnt/data"},
			Environment: map[string]string{"FOO": "bar"},
			Labels:      map[string]string{"tier": "web"},
			Expose:      []string{"3000"},
			Networks:    []string{"frontend"},
		},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	r := expanded.Resources[0]
	if r.Service.Command != "/start.sh" {
		t.Errorf("command: got %s", r.Service.Command)
	}
	if r.Service.Entrypoint != "/entrypoint.sh" {
		t.Errorf("entrypoint: got %s", r.Service.Entrypoint)
	}
	if r.Service.WorkingDir != "/app" {
		t.Errorf("working_dir: got %s", r.Service.WorkingDir)
	}
	if r.Service.User != "appuser" {
		t.Errorf("user: got %s", r.Service.User)
	}
	if r.Service.Hostname != "app-host" {
		t.Errorf("hostname: got %s", r.Service.Hostname)
	}
	if r.Service.Restart != "always" {
		t.Errorf("restart: got %s", r.Service.Restart)
	}
	if r.Service.EnvFile != ".env" {
		t.Errorf("env_file: got %s", r.Service.EnvFile)
	}
	if r.Service.Environment["FOO"] != "bar" {
		t.Error("environment not preserved")
	}
	if r.Service.Ports["8080"] != "80" {
		t.Error("ports not preserved")
	}
}

func TestExpandServices_BuildContext(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Build: &model.BuildSpec{
				Context:    "./app",
				Dockerfile: "Dockerfile.prod",
				Args:       map[string]string{"VERSION": "1.0"},
				Target:     "runtime",
			},
		},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	// The expanded resource won't have service.Image set, but the node's
	// Context was set — verify it round-trips through the expansion
	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}
}

func TestExpandServices_MixedProviders(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	docker := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "web"},
		Provider: "docker",
		Service:  model.ServiceSpec{Image: "nginx:latest"},
	}
	aws := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "compute"},
		Provider: "aws",
		Service:  model.ServiceSpec{Image: "ami-123"},
	}

	state := expandDesiredState("prod", docker, aws)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(expanded.Resources))
	}

	// One expanded (docker), one passthrough (aws)
	var hasDocker, hasAws bool
	for _, r := range expanded.Resources {
		if r.ID.Name == "web" && r.ResourceType == compute.ResContainer {
			hasDocker = true
		}
		if r.ID.Name == "compute" && r.Provider == "aws" {
			hasAws = true
		}
	}
	if !hasDocker {
		t.Error("missing expanded docker resource")
	}
	if !hasAws {
		t.Error("missing passthrough aws resource")
	}
}

func TestDockerExpander_Provider(t *testing.T) {
	e := NewDockerExpander()
	if e.Provider() != "docker" {
		t.Errorf("expected docker, got %s", e.Provider())
	}
}

func TestDockerExpander_HealthcheckPreserved(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image: "myapp:v1",
			Healthchecks: []model.HealthcheckSpec{
				{
					Name:     "http",
					HTTP:     "http://localhost:8080/health",
					Interval: "10s",
				},
				{
					Name:        "cmd",
					Test:        "curl -f http://localhost/health",
					Interval:    "10s",
					Timeout:     "5s",
					Retries:     3,
					StartPeriod: "2s",
				},
				{
					Name: "tcp",
					TCP:  "localhost:9090",
				},
			},
		},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}
	got := expanded.Resources[0]
	if len(got.Service.Healthchecks) != 3 {
		t.Fatalf("healthchecks not preserved: %#v", got.Service.Healthchecks)
	}
	for i, want := range resource.Service.Healthchecks {
		if !reflect.DeepEqual(got.Service.Healthchecks[i], want) {
			t.Fatalf("healthcheck %d = %#v, want %#v", i, got.Service.Healthchecks[i], want)
		}
	}
}

func TestMergeDesiredServicePreservesAllHealthchecks(t *testing.T) {
	node := &compute.Node{}
	resource := model.DesiredResource{
		Service: model.ServiceSpec{
			Healthchecks: []model.HealthcheckSpec{
				{Name: "http", HTTP: "http://localhost:8080/health"},
				{Name: "cmd", Test: "curl -f localhost", Args: []string{"--retry", "3"}},
			},
		},
	}

	mergeDesiredService(node, resource)

	if len(node.Healthchecks) != 2 {
		t.Fatalf("merged healthchecks = %#v, want 2", node.Healthchecks)
	}
	if node.Healthcheck == nil || node.Healthcheck.Name != "cmd" {
		t.Fatalf("legacy healthcheck = %#v, want cmd", node.Healthcheck)
	}
	resource.Service.Healthchecks[1].Args[0] = "--changed"
	if node.Healthchecks[1].Args[0] != "--retry" {
		t.Fatal("merged healthchecks must not alias source args")
	}
}

func TestFlattenDeepCopiesHealthchecks(t *testing.T) {
	resource := compute.NewNode(
		compute.WithName("api"),
		compute.WithHealthchecks([]compute.Healthcheck{
			{Name: "cmd", Test: "curl -f localhost", Args: []string{"--retry", "3"}},
			{Name: "script", Args: []string{"/bin/check", "--ready"}},
		}),
	)
	construct := &testConstruct{name: "app", resources: []*compute.Node{resource}}

	nodes := Flatten(construct, NewScope("prod"))
	if len(nodes) != 1 || len(nodes[0].Healthchecks) != 2 {
		t.Fatalf("flattened healthchecks = %#v, want 2", nodes)
	}
	resource.Healthchecks[0].Args[0] = "--changed"
	resource.Healthchecks[1].Args[0] = "/bin/changed"
	resource.Healthcheck.Args[0] = "--legacy-changed"
	if nodes[0].Healthchecks[0].Args[0] != "--retry" {
		t.Fatal("flattened runtime healthcheck must not alias the source args")
	}
	if nodes[0].Healthchecks[1].Args[0] != "/bin/check" {
		t.Fatal("flattened healthchecks must not alias the source slice")
	}
	if nodes[0].Healthcheck.Args[0] != "--retry" {
		t.Fatal("flattened legacy healthcheck must not alias the source args")
	}
}

func TestDockerExpander_ResourceLimits(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image: "myapp:v1",
			Resources: &model.ResourcesSpec{
				CPULimit:    "2.0",
				MemoryLimit: "512m",
			},
		},
	}

	state := expandDesiredState("prod", resource)

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}

	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}
}

func TestExpandServices_PreservesProviderAndBuild(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(NewDockerExpander())

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Build: &model.BuildSpec{
				Context:    "./api",
				Dockerfile: "Dockerfile",
				Args:       map[string]string{"GO": "1.26"},
				Target:     "runtime",
			},
			Environment: map[string]string{"A": "B"},
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/data": "/data"},
			Healthchecks: []model.HealthcheckSpec{{
				Test:     "curl localhost",
				Interval: "10s",
			}},
			Resources: &model.ResourcesSpec{CPULimit: "1.0", MemoryLimit: "512m"},
		},
	}

	expanded, err := ExpandServices(expandDesiredState("prod", resource), reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}
	r := expanded.Resources[0]
	if r.Provider != "docker" {
		t.Errorf("provider = %q, want docker", r.Provider)
	}
	if r.Service.Build == nil || r.Service.Build.Context != "./api" ||
		r.Service.Build.Dockerfile != "Dockerfile" || r.Service.Build.Target != "runtime" {
		t.Fatalf("build not preserved: %#v", r.Service.Build)
	}
	if r.Service.Environment["A"] != "B" || r.Service.Ports["8080"] != "80" ||
		r.Service.Volumes["/data"] != "/data" {
		t.Fatalf("service fields not preserved: %#v", r.Service)
	}
	if len(r.Service.Healthchecks) != 1 || r.Service.Healthchecks[0].Test != "curl localhost" {
		t.Fatalf("healthchecks not preserved: %#v", r.Service.Healthchecks)
	}
	if r.Service.Resources == nil || r.Service.Resources.CPULimit != "1.0" {
		t.Fatalf("resources not preserved: %#v", r.Service.Resources)
	}
	if _, leaked := r.Properties[ProviderMetadataKey]; leaked {
		t.Fatal("internal provider metadata should not leak into desired properties")
	}
}

func TestExpandServices_AWSProviderPreserved(t *testing.T) {
	reg := NewExpanderRegistry()
	reg.Register(&fakeExpander{provider: "aws"})

	state := expandDesiredState("prod", model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "db"},
		Provider: "aws",
		Service:  model.ServiceSpec{Image: "ami-123"},
	})

	expanded, err := ExpandServices(state, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(expanded.Resources))
	}
	if expanded.Resources[0].Provider != "aws" {
		t.Fatalf("provider = %q, want aws", expanded.Resources[0].Provider)
	}
}

type fakeExpander struct {
	provider string
}

func (f *fakeExpander) Provider() string { return f.provider }
func (f *fakeExpander) Expand(string, model.DesiredResource) (Construct, error) {
	c := NewConstruct("child")
	c.AddResource(&compute.Node{
		Name:         "res",
		ResourceType: compute.ResContainer,
		Properties: map[string]any{
			ProviderMetadataKey: f.provider,
		},
	})
	return c, nil
}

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
