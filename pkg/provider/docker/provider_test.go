package docker

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type fakeController struct {
	created  map[string]*compute.Node
	started  map[string]bool
	stopped  map[string]bool
	removed  map[string]bool
	networks map[string]bool
	built    []*compute.Node
}

func newFakeController() *fakeController {
	return &fakeController{
		created:  make(map[string]*compute.Node),
		started:  make(map[string]bool),
		stopped:  make(map[string]bool),
		removed:  make(map[string]bool),
		networks: make(map[string]bool),
	}
}

func (f *fakeController) CreateNetwork(_ context.Context, name string) error {
	f.networks[name] = true
	return nil
}

func (f *fakeController) RemoveNetwork(_ context.Context, name string) error {
	delete(f.networks, name)
	return nil
}

func (f *fakeController) ConnectNetwork(_ context.Context, _, networkName string) error {
	f.networks[networkName] = true
	return nil
}

func (f *fakeController) BuildImage(_ context.Context, node *compute.Node) (string, error) {
	f.built = append(f.built, node)
	return node.Image, nil
}

func (f *fakeController) CreateNode(_ context.Context, node *compute.Node) (string, error) {
	id := "fake-" + node.Name
	node.Id = id
	node.Status = compute.Created
	f.created[node.Name] = node
	return id, nil
}

func (f *fakeController) StartNode(_ context.Context, node *compute.Node) error {
	f.started[node.Name] = true
	node.Status = compute.Up
	return nil
}

func (f *fakeController) ListNodes(_ context.Context) ([]*compute.Node, error) {
	nodes := make([]*compute.Node, 0, len(f.created))
	for _, node := range f.created {
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func (f *fakeController) StopNode(_ context.Context, node *compute.Node) error {
	f.stopped[node.Name] = true
	node.Status = compute.Down
	return nil
}

func (f *fakeController) RemoveNode(_ context.Context, node *compute.Node) error {
	f.removed[node.Name] = true
	node.Status = compute.Destroyed
	delete(f.created, node.Name)
	return nil
}

func (f *fakeController) NodeStatus(_ context.Context, node *compute.Node) (compute.Status, error) {
	if node.Status == compute.Destroyed {
		return compute.Error, fmt.Errorf("not found")
	}
	return compute.Up, nil
}

func (f *fakeController) WaitForExit(_ context.Context, _ *compute.Node) (int64, error) {
	return 0, nil
}

func TestProviderCapabilities(t *testing.T) {
	provider, err := NewWithController(newFakeController())
	if err != nil {
		t.Fatal(err)
	}

	if provider.Name() != "docker" {
		t.Fatalf("name = %q", provider.Name())
	}
	if !provider.Supports(compute.ResContainer) {
		t.Fatal("expected container support")
	}
	if provider.Supports(compute.ResVPC) {
		t.Fatal("did not expect vpc support")
	}
	caps := provider.Capabilities()
	if len(caps) != 1 || caps[0].Type != compute.ResContainer {
		t.Fatalf("unexpected capabilities: %#v", caps)
	}
}

func TestProviderLifecycle(t *testing.T) {
	fake := newFakeController()
	provider, _ := NewWithController(fake)
	ctx := t.Context()

	node := compute.NewNode(compute.WithName("api"), compute.WithImage("nginx:alpine"))
	id, err := provider.Create(ctx, node)
	if err != nil {
		t.Fatal(err)
	}
	if id != "fake-api" || node.Id != "fake-api" {
		t.Fatalf("unexpected id %q", id)
	}
	if err := provider.Start(ctx, node); err != nil {
		t.Fatal(err)
	}
	if !fake.started["api"] {
		t.Fatal("expected start call")
	}
	obs, err := provider.Inspect(ctx, node)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != model.ObsFound || obs.Health != model.HealthHealthy {
		t.Fatalf("unexpected observation: %#v", obs)
	}
	if err := provider.Stop(ctx, node); err != nil {
		t.Fatal(err)
	}
	if !fake.stopped["api"] {
		t.Fatal("expected stop call")
	}
	if err := provider.Remove(ctx, node); err != nil {
		t.Fatal(err)
	}
	if !fake.removed["api"] {
		t.Fatal("expected remove call")
	}
}

func TestProviderNetworksAndBuild(t *testing.T) {
	fake := newFakeController()
	provider, _ := NewWithController(fake)
	ctx := t.Context()

	if err := provider.CreateNetwork(ctx, "helios-test"); err != nil {
		t.Fatal(err)
	}
	if err := provider.ConnectNetwork(ctx, "bootstrap", "helios-test"); err != nil {
		t.Fatal(err)
	}
	if !fake.networks["helios-test"] {
		t.Fatal("expected network operation")
	}

	node := compute.NewNode(compute.WithName("built"), compute.WithContext(&compute.Context{Path: ".", File: "Dockerfile"}))
	if err := provider.Build(ctx, node); err != nil {
		t.Fatal(err)
	}
	if len(fake.built) != 1 {
		t.Fatalf("expected one build, got %d", len(fake.built))
	}
}

func TestProviderTranslatePreservesServiceSpec(t *testing.T) {
	provider, _ := NewWithController(newFakeController())
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "demo", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:       "nginx:alpine",
			Command:     "serve",
			Entrypoint:  "/entrypoint",
			Environment: map[string]string{"A": "B"},
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/tmp": "/data"},
			Networks:    []string{"helios-demo"},
			Healthchecks: []model.HealthcheckSpec{{
				Test:     "curl -f localhost",
				Interval: "10s",
			}},
			Resources: &model.ResourcesSpec{MemoryLimit: "128m"},
		},
		DependsOn: []string{"db"},
	}

	translation, err := provider.Translate(resource)
	if err != nil {
		t.Fatal(err)
	}
	node := translation.Node
	if node.Name != "api" || node.Scope != "app" || node.Image != "nginx:alpine" {
		t.Fatalf("unexpected translated identity/image: %#v", node)
	}
	if node.Env["A"] != "B" || node.Ports["8080"] != "80" || node.Volumes["/tmp"] != "/data" {
		t.Fatalf("service fields not preserved: %#v", node)
	}
	if node.Healthcheck == nil || node.Healthcheck.Test != "curl -f localhost" {
		t.Fatalf("healthcheck not preserved: %#v", node.Healthcheck)
	}
	if node.Resources == nil || node.Resources.MemoryLimit != "128m" {
		t.Fatalf("resources not preserved: %#v", node.Resources)
	}
	if len(node.DependsOn) != 1 || node.DependsOn[0] != "db" {
		t.Fatalf("dependencies not preserved: %#v", node.DependsOn)
	}
}

func TestProviderCreateBuildValidateImageSource(t *testing.T) {
	cases := []struct {
		name  string
		image string
		build *compute.Context
	}{
		{name: "both", image: "nginx:alpine", build: &compute.Context{Path: ".", File: "Dockerfile"}},
		{name: "neither"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeController()
			provider, _ := NewWithController(fake)
			node := compute.NewNode(compute.WithName("invalid"), compute.WithContext(tc.build))
			node.Image = tc.image

			if _, err := provider.Create(t.Context(), node); err == nil {
				t.Fatal("expected direct Create to reject image/build combination")
			}
			if err := provider.Build(t.Context(), node); err == nil {
				t.Fatal("expected direct Build to reject image/build combination")
			}
			if len(fake.created) != 0 || len(fake.built) != 0 {
				t.Fatalf("invalid node reached controller: created=%d built=%d", len(fake.created), len(fake.built))
			}
		})
	}

	fake := newFakeController()
	provider, _ := NewWithController(fake)
	imageOnly := compute.NewNode(compute.WithName("image-only"), compute.WithImage("nginx:alpine"))
	if _, err := provider.Create(t.Context(), imageOnly); err != nil {
		t.Fatalf("image-only create: %v", err)
	}
	if len(fake.created) != 1 {
		t.Fatalf("image-only create calls = %d, want 1", len(fake.created))
	}

	buildOnly := compute.NewNode(compute.WithName("build-only"), compute.WithContext(&compute.Context{Path: ".", File: "Dockerfile"}))
	if err := provider.Build(t.Context(), buildOnly); err != nil {
		t.Fatalf("build-only build: %v", err)
	}
	if len(fake.built) != 1 {
		t.Fatalf("build-only build calls = %d, want 1", len(fake.built))
	}
}

func TestProviderValidateResourceRejectsInvalidHealthchecks(t *testing.T) {
	provider, _ := NewWithController(newFakeController())
	resource := model.DesiredResource{
		ID: model.ResourceID{Name: "api"},
		Service: model.ServiceSpec{
			Image: "nginx:alpine",
			Healthchecks: []model.HealthcheckSpec{
				{Name: "http", HTTP: "http://localhost:8080/health", Test: "curl localhost"},
			},
		},
	}
	if err := provider.ValidateResource(resource); err == nil {
		t.Fatal("expected mixed healthcheck types to be rejected")
	}

	resource.Service.Healthchecks = []model.HealthcheckSpec{
		{Name: "cmd-a", Test: "curl localhost"},
		{Name: "cmd-b", Test: "wget localhost"},
	}
	if err := provider.ValidateResource(resource); err == nil {
		t.Fatal("expected multiple test healthchecks to be rejected")
	}
}

func TestProviderValidateResource(t *testing.T) {
	provider, _ := NewWithController(newFakeController())

	if err := provider.ValidateResource(model.DesiredResource{
		ID:      model.ResourceID{Name: "bad"},
		Service: model.ServiceSpec{},
	}); err == nil {
		t.Fatal("expected missing image/build error")
	}

	if err := provider.ValidateResource(model.DesiredResource{
		ID:           model.ResourceID{Name: "both"},
		Service:      model.ServiceSpec{Image: "nginx"},
		ResourceType: compute.ResVPC,
	}); err == nil {
		t.Fatal("expected unsupported resource type error")
	}
}

func TestProviderDockerLifecycle(t *testing.T) {
	if os.Getenv("HELIOS_DOCKER_TESTS") != "1" {
		t.Skip("set HELIOS_DOCKER_TESTS=1 to run Docker lifecycle tests")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	provider, err := New(ctx)
	if err != nil {
		t.Fatalf("creating Docker provider: %v", err)
	}

	name := fmt.Sprintf("helios-provider-test-%d", time.Now().UnixNano())
	node := compute.NewNode(
		compute.WithName(name),
		compute.WithImage("alpine:latest"),
		compute.WithCmd("sleep 30"),
	)

	id, err := provider.Create(ctx, node)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer func() {
		node.Status = compute.Down
		_ = provider.Remove(context.Background(), node)
	}()

	if id == "" {
		t.Fatal("expected container ID")
	}
	if err := provider.Start(ctx, node); err != nil {
		t.Fatalf("start: %v", err)
	}
	obs, err := provider.Inspect(ctx, node)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if obs.Status != model.ObsFound || obs.Health != model.HealthHealthy {
		t.Fatalf("unexpected observation: %#v", obs)
	}
	if err := provider.Stop(ctx, node); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := provider.Remove(ctx, node); err != nil {
		t.Fatalf("remove: %v", err)
	}
}

func TestProviderTranslateBuildOnlyHasNoImage(t *testing.T) {
	provider, _ := NewWithController(newFakeController())
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "demo", Scope: "app", Name: "api"},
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

	translation, err := provider.Translate(resource)
	if err != nil {
		t.Fatal(err)
	}
	node := translation.Node
	if node.Context == nil {
		t.Fatal("expected build context")
	}
	if node.Context.Path != "./app" || node.Context.File != "Dockerfile.prod" ||
		node.Context.Target != "runtime" || node.Context.Args["VERSION"] != "1.0" {
		t.Fatalf("build context not preserved: %#v", node.Context)
	}
	if node.Image != "" {
		t.Fatalf("build-only node must not have image set, got %q", node.Image)
	}
}
