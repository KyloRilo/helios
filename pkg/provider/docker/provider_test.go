package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/containerd/errdefs"
)

type fakeController struct {
	created    map[string]*compute.Node
	started    map[string]bool
	stopped    map[string]bool
	removed    map[string]bool
	networks   map[string]bool
	built      []*compute.Node
	inspected  *compute.Node
	inspectErr error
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

func (f *fakeController) InspectNode(_ context.Context, node *compute.Node) (*compute.Node, error) {
	if f.inspectErr != nil {
		return nil, f.inspectErr
	}
	if f.inspected != nil {
		inspected := *f.inspected
		return &inspected, nil
	}
	if created := f.created[node.Name]; created != nil {
		inspected := *created
		inspected.Status = compute.Up
		return &inspected, nil
	}
	return &compute.Node{Name: node.Name, Id: node.Id, Scope: node.Scope, ResourceType: node.ResourceType, Status: compute.Up}, nil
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

func TestProviderInspectPopulatesDockerAttrs(t *testing.T) {
	fake := newFakeController()
	fake.inspected = &compute.Node{
		Name:         "api",
		Id:           "container-123",
		Scope:        "app",
		ResourceType: compute.ResContainer,
		Status:       compute.Up,
		Image:        "nginx:1.25",
		Ports:        compute.Ports{"8080": "80"},
		Env:          map[string]string{"API_TOKEN": "test-secret-do-not-leak"},
	}
	provider, _ := NewWithController(fake)
	node := compute.NewNode(compute.WithName("api"))
	node.Id = "container-123"

	obs, err := provider.Inspect(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != model.ObsFound || obs.Health != model.HealthHealthy {
		t.Fatalf("unexpected observation: %#v", obs)
	}
	if obs.Attrs["status"] != string(compute.Up) {
		t.Fatalf("status attr = %q, want %q", obs.Attrs["status"], compute.Up)
	}
	if obs.Attrs["image"] != "nginx:1.25" {
		t.Fatalf("image attr = %q, want nginx:1.25", obs.Attrs["image"])
	}
}

func TestProviderInspectOmitsEmptyImage(t *testing.T) {
	fake := newFakeController()
	fake.inspected = &compute.Node{Name: "api", Id: "container-123", Status: compute.Created}
	provider, _ := NewWithController(fake)
	node := compute.NewNode(compute.WithName("api"))
	node.Id = "container-123"

	obs, err := provider.Inspect(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := obs.Attrs["image"]; ok {
		t.Fatalf("image attr must be omitted when configured image is empty: %#v", obs.Attrs)
	}
	if obs.Attrs["status"] != string(compute.Created) {
		t.Fatalf("status attr = %q, want %q", obs.Attrs["status"], compute.Created)
	}
}

func TestProviderInspectNotFoundSemantics(t *testing.T) {
	fake := newFakeController()
	fake.inspectErr = fmt.Errorf("inspect missing: %w", errdefs.ErrNotFound)
	provider, _ := NewWithController(fake)
	node := compute.NewNode(compute.WithName("api"))
	node.Id = "missing"

	obs, err := provider.Inspect(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != model.ObsNotFound {
		t.Fatalf("status = %q, want %q", obs.Status, model.ObsNotFound)
	}
	if obs.ID.Name != "api" {
		t.Fatalf("name = %q, want api", obs.ID.Name)
	}
}

func TestProviderInspectImageDriftDefaultComparator(t *testing.T) {
	fake := newFakeController()
	fake.inspected = &compute.Node{Name: "api", Id: "container-123", Status: compute.Up, Image: "nginx:1.24"}
	provider, _ := NewWithController(fake)
	node := compute.NewNode(compute.WithName("api"))
	node.Id = "container-123"

	obs, err := provider.Inspect(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	desired := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service:  model.ServiceSpec{Image: "nginx:1.25"},
		}},
	}
	want := []infra.DriftField{{Field: "image", Expected: "nginx:1.25", Actual: "nginx:1.24"}}
	if got := (infra.DefaultComparator{}).Compare(&desired.Resources[0], obs); !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultComparator fields = %#v, want %#v", got, want)
	}

	observed := model.NewObservedState("prod", "test")
	observed.AddResource(*obs)
	report := infra.NewDriftDetector().Detect(desired, observed)
	if len(report.Drifted) != 1 {
		t.Fatalf("drifted = %d, want 1 (%#v)", len(report.Drifted), report)
	}
	if !reflect.DeepEqual(report.Drifted[0].Fields, want) {
		t.Fatalf("drift fields = %#v, want %#v", report.Drifted[0].Fields, want)
	}
}

func TestProviderInspectPortsAndEnvAreIntentionallyAbsent(t *testing.T) {
	const secret = "test-secret-do-not-leak"
	fake := newFakeController()
	fake.inspected = &compute.Node{
		Name:   "api",
		Id:     "container-123",
		Status: compute.Up,
		Image:  "nginx:1.25",
		Ports:  compute.Ports{"8080": "80"},
		Env:    map[string]string{"API_TOKEN": secret},
	}
	provider, _ := NewWithController(fake)
	node := compute.NewNode(compute.WithName("api"))
	node.Id = "container-123"

	obs, err := provider.Inspect(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := obs.Attrs["ports"]; ok {
		t.Fatalf("ports must not be observed: %#v", obs.Attrs)
	}
	if _, ok := obs.Attrs["env"]; ok {
		t.Fatalf("env must not be observed: %#v", obs.Attrs)
	}
	if formatted := fmt.Sprintf("%v", obs.Attrs); strings.Contains(formatted, secret) {
		t.Fatalf("secret leaked in attrs: %s", formatted)
	}
	attrsJSON, err := json.Marshal(obs.Attrs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(attrsJSON), secret) {
		t.Fatalf("secret leaked in marshaled attrs: %s", attrsJSON)
	}

	desired := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service: model.ServiceSpec{
				Image:       "nginx:1.25",
				Ports:       map[string]string{"9090": "90"},
				Environment: map[string]string{"API_TOKEN": secret},
			},
		}},
	}
	observed := model.NewObservedState("prod", "test")
	observed.AddResource(*obs)
	report := infra.NewDriftDetector().Detect(desired, observed)
	if report.HasDrift() {
		t.Fatalf("ports/env-only differences must not be drift: %#v", report.Drifted)
	}
	if len(report.Clean) != 1 {
		t.Fatalf("clean = %d, want 1 (%#v)", len(report.Clean), report)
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

func TestProviderTranslatePreservesAllHealthchecks(t *testing.T) {
	provider, _ := NewWithController(newFakeController())
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "demo", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image: "nginx:alpine",
			Healthchecks: []model.HealthcheckSpec{
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s", Timeout: "2s"},
				{
					Name:        "cmd",
					Test:        "curl -f localhost",
					Interval:    "5s",
					Timeout:     "1s",
					Retries:     3,
					StartPeriod: "2s",
				},
				{Name: "tcp", TCP: "localhost:9090", Interval: "15s", Timeout: "3s"},
			},
		},
	}

	translation, err := provider.Translate(resource)
	if err != nil {
		t.Fatal(err)
	}
	node := translation.Node
	if len(node.Healthchecks) != 3 {
		t.Fatalf("translated node lost healthchecks: %#v", node.Healthchecks)
	}
	for i, want := range resource.Service.Healthchecks {
		if !reflect.DeepEqual(node.Healthchecks[i], want.ToCompute()) {
			t.Fatalf("healthcheck %d = %#v, want %#v", i, node.Healthchecks[i], want.ToCompute())
		}
	}
	if node.Healthcheck == nil || node.Healthcheck.Name != "cmd" {
		t.Fatalf("legacy runtime healthcheck = %#v, want cmd", node.Healthcheck)
	}
}

func TestProviderTranslateBuildAndHealthchecksAreIndependent(t *testing.T) {
	provider, _ := NewWithController(newFakeController())
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "demo", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Build: &model.BuildSpec{
				Context:    "./app",
				Dockerfile: "Dockerfile.prod",
				Args:       map[string]string{"TOKEN": "secret"},
				Target:     "runtime",
			},
			Healthchecks: []model.HealthcheckSpec{
				{Name: "cmd", Test: "curl -f localhost"},
				{Name: "http", HTTP: "http://localhost:8080/health"},
			},
		},
	}

	translation, err := provider.Translate(resource)
	if err != nil {
		t.Fatal(err)
	}
	node := translation.Node
	if node.Image != "" || node.Context == nil {
		t.Fatalf("build translation must not set image or drop context: %#v", node)
	}
	if node.Context.Path != "./app" || node.Context.File != "Dockerfile.prod" ||
		node.Context.Target != "runtime" || node.Context.Args["TOKEN"] != "secret" {
		t.Fatalf("build options not preserved: %#v", node.Context)
	}
	if len(node.Healthchecks) != 2 || node.Healthcheck == nil || node.Healthcheck.Name != "cmd" {
		t.Fatalf("healthchecks not preserved: %#v %#v", node.Healthchecks, node.Healthcheck)
	}

	resource.Service.Build.Args["TOKEN"] = "mutated"
	if node.Context.Args["TOKEN"] != "secret" {
		t.Fatal("build args must not alias the source resource")
	}
}

func TestHealthcheckValidationAgreement(t *testing.T) {
	cases := []struct {
		name         string
		healthchecks []model.Healthcheck
		valid        bool
	}{
		{name: "test only", healthchecks: []model.Healthcheck{{Name: "cmd", Test: "true"}}, valid: true},
		{name: "test plus consul", healthchecks: []model.Healthcheck{
			{Name: "cmd", Test: "true"},
			{Name: "http", HTTP: "http://localhost"},
			{Name: "tcp", TCP: "localhost:9090"},
		}, valid: true},
		{name: "consul only", healthchecks: []model.Healthcheck{
			{Name: "http", HTTP: "http://localhost"},
			{Name: "tcp", TCP: "localhost:9090"},
		}, valid: true},
		{name: "two test", healthchecks: []model.Healthcheck{
			{Name: "cmd-a", Test: "true"},
			{Name: "cmd-b", Test: "false"},
		}},
		{name: "mixed type", healthchecks: []model.Healthcheck{{Name: "bad", Test: "true", HTTP: "http://localhost"}}},
		{name: "no type", healthchecks: []model.Healthcheck{{Name: "empty"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hservice := model.HService{Name: "api", Image: "nginx", Healthchecks: tc.healthchecks}
			valid, _ := hservice.IsValid()
			if valid != tc.valid {
				t.Fatalf("HService.IsValid() = %v, want %v", valid, tc.valid)
			}

			provider, _ := NewWithController(newFakeController())
			resource := model.NewDesiredState(model.HCluster{Name: "demo", Services: []model.HService{hservice}}).Resources[0]
			resourceErr := provider.ValidateResource(resource)
			if (resourceErr == nil) != tc.valid {
				t.Fatalf("ValidateResource() error = %v, want valid %v", resourceErr, tc.valid)
			}

			node := model.NewDesiredState(model.HCluster{Name: "demo", Services: []model.HService{hservice}}).Resources[0].ToNode()
			_, createErr := provider.Create(t.Context(), node)
			if (createErr == nil) != tc.valid {
				t.Fatalf("Create() error = %v, want valid %v", createErr, tc.valid)
			}

			_, runtimeErr := compute.RuntimeHealthcheck(model.HealthchecksToCompute(tc.healthchecks))
			if (runtimeErr == nil) != tc.valid {
				t.Fatalf("RuntimeHealthcheck() error = %v, want valid %v", runtimeErr, tc.valid)
			}
		})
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

	createFake := newFakeController()
	createProvider, _ := NewWithController(createFake)
	if _, err := createProvider.Create(t.Context(), buildOnly); err != nil {
		t.Fatalf("build-only create: %v", err)
	}
	if len(createFake.created) != 1 {
		t.Fatalf("build-only create calls = %d, want 1", len(createFake.created))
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
	if got := obs.Attrs["image"]; got != "alpine:latest" {
		t.Fatalf("image attr = %q, want configured image %q", got, "alpine:latest")
	}
	if got := obs.Attrs["status"]; got != string(compute.Up) {
		t.Fatalf("status attr = %q, want %q", got, compute.Up)
	}
	if _, ok := obs.Attrs["ports"]; ok {
		t.Fatalf("ports must not be observed: %#v", obs.Attrs)
	}
	if _, ok := obs.Attrs["env"]; ok {
		t.Fatalf("env must not be observed: %#v", obs.Attrs)
	}
	for key := range obs.Attrs {
		if key != "image" && key != "status" {
			t.Fatalf("unexpected attr %q must not be observed: %#v", key, obs.Attrs)
		}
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
