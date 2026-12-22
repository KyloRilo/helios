package compute

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

func TestNode(t *testing.T) {
	n := NewNode(
		WithId("test-id"),
		WithName("test-node"),
		WithImage("alpine:latest"),
		WithCmd("echo Hello World"),
		WithPorts(Ports{"8080": "80"}),
		WithEnv(map[string]string{"ENV_VAR": "value"}),
		WithVolumes(map[string]string{"/host/path": "/container/path"}),
		WithTags([]string{"tag1", "tag2"}),
	)

	if n.Name != "test-node" {
		t.Errorf("Expected name 'test-node' but got '%s'", n.Name)
	}

	if n.Image != "alpine:latest" {
		t.Errorf("Expected image 'alpine:latest' but got '%s'", n.Image)
	}

	if n.Cmd != "echo Hello World" {
		t.Errorf("Expected cmd 'echo Hello World' but got '%s'", n.Cmd)
	}

	expectedPorts := Ports{"8080": "80"}
	if !reflect.DeepEqual(n.Ports, expectedPorts) {
		t.Errorf("Expected ports %v but got %v", expectedPorts, n.Ports)
	}

	expectedEnv := map[string]string{"ENV_VAR": "value"}
	if !reflect.DeepEqual(n.Env, expectedEnv) {
		t.Errorf("Expected env %v but got %v", expectedEnv, n.Env)
	}

	expectedVolumes := map[string]string{"/host/path": "/container/path"}
	if !reflect.DeepEqual(n.Volumes, expectedVolumes) {
		t.Errorf("Expected volumes %v but got %v", expectedVolumes, n.Volumes)
	}

	expectedTags := []string{"tag1", "tag2"}
	if !reflect.DeepEqual(n.Tags, expectedTags) {
		t.Errorf("Expected tags %v but got %v", expectedTags, n.Tags)
	}

	if n.Status != Ready {
		t.Errorf("Expected status 'READY' but got '%s'", n.Status)
	}
}

func TestNodeAllOptions(t *testing.T) {
	hc := &Healthcheck{
		Test:        "curl -f http://localhost/",
		Interval:    "30s",
		Timeout:     "10s",
		Retries:     3,
		StartPeriod: "5s",
	}
	res := &Resources{
		CPULimit:          "0.5",
		MemoryLimit:       "512m",
		CPUReservation:    "0.25",
		MemoryReservation: "256m",
	}
	ctx := &Context{Path: "./app", File: "Dockerfile", Args: map[string]string{"ENV": "prod"}, Target: "production"}

	n := NewNode(
		WithName("full-node"),
		WithContext(ctx),
		WithDependsOn([]string{"consul", "core"}),
		WithHostname("myhost"),
		WithRestart("always"),
		WithReplicas(3),
		WithNetworks([]string{"frontend", "backend"}),
		WithHealthcheck(hc),
		WithResources(res),
		WithEntrypoint("/entrypoint.sh"),
		WithWorkingDir("/app"),
		WithUser("node:node"),
		WithLabels(map[string]string{"tier": "web"}),
		WithEnvFile(".env"),
		WithExpose([]string{"3000", "9090"}),
		WithStatus(Created),
	)

	if n.Context != ctx {
		t.Errorf("expected context to be set")
	}
	if n.Context.Args["ENV"] != "prod" {
		t.Errorf("expected context args ENV=prod")
	}
	if n.Context.Target != "production" {
		t.Errorf("expected context target 'production'")
	}
	if n.Hostname != "myhost" {
		t.Errorf("expected hostname 'myhost' but got '%s'", n.Hostname)
	}
	if n.Restart != "always" {
		t.Errorf("expected restart 'always' but got '%s'", n.Restart)
	}
	if n.Replicas != 3 {
		t.Errorf("expected replicas 3 but got %d", n.Replicas)
	}
	if !reflect.DeepEqual(n.Networks, []string{"frontend", "backend"}) {
		t.Errorf("expected networks [frontend, backend] but got %v", n.Networks)
	}
	if n.Healthcheck != hc {
		t.Errorf("expected healthcheck to be set")
	}
	if n.Resources != res {
		t.Errorf("expected resources to be set")
	}
	if n.Entrypoint != "/entrypoint.sh" {
		t.Errorf("expected entrypoint '/entrypoint.sh' but got '%s'", n.Entrypoint)
	}
	if n.WorkingDir != "/app" {
		t.Errorf("expected working_dir '/app' but got '%s'", n.WorkingDir)
	}
	if n.User != "node:node" {
		t.Errorf("expected user 'node:node' but got '%s'", n.User)
	}
	if n.Labels["tier"] != "web" {
		t.Errorf("expected label tier=web but got %v", n.Labels)
	}
	if n.EnvFile != ".env" {
		t.Errorf("expected env_file '.env' but got '%s'", n.EnvFile)
	}
	if !reflect.DeepEqual(n.Expose, []string{"3000", "9090"}) {
		t.Errorf("expected expose [3000, 9090] but got %v", n.Expose)
	}
	if !reflect.DeepEqual(n.DependsOn, []string{"consul", "core"}) {
		t.Errorf("expected depends_on [consul, core] but got %v", n.DependsOn)
	}
	if n.Status != Created {
		t.Errorf("expected status Created but got '%s'", n.Status)
	}
}

func TestPortsToStringArray(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		p := Ports{}
		result := p.ToStringArray()
		if len(result) != 0 {
			t.Errorf("expected empty array but got %v", result)
		}
	})

	t.Run("single", func(t *testing.T) {
		p := Ports{"8080": "80"}
		result := p.ToStringArray()
		if len(result) != 1 || result[0] != "8080:80/tcp" {
			t.Errorf("expected ['8080:80/tcp'] but got %v", result)
		}
	})

	t.Run("multiple", func(t *testing.T) {
		p := Ports{"8080": "80", "443": "443"}
		result := p.ToStringArray()
		if len(result) != 2 {
			t.Fatalf("expected 2 entries but got %d", len(result))
		}
		sort.Strings(result)
		if result[0] != "443:443/tcp" || result[1] != "8080:80/tcp" {
			t.Errorf("unexpected port strings: %v", result)
		}
	})

	t.Run("nil", func(t *testing.T) {
		var p Ports
		result := p.ToStringArray()
		if len(result) != 0 {
			t.Errorf("expected empty array for nil ports but got %v", result)
		}
	})
}

func TestNewNodeDefaults(t *testing.T) {
	n := NewNode()
	if n.Status != Ready {
		t.Errorf("expected default status Ready but got '%s'", n.Status)
	}
	if n.Name != "" {
		t.Errorf("expected empty name but got '%s'", n.Name)
	}
}

func TestNode_EffectiveType_DefaultsToContainer(t *testing.T) {
	n := NewNode(WithName("web"))
	if n.EffectiveType() != ResContainer {
		t.Errorf("expected container, got %s", n.EffectiveType())
	}
}

func TestNode_EffectiveType_ExplicitType(t *testing.T) {
	n := NewNode(WithName("main-vpc"), WithResourceType(ResVPC))
	if n.EffectiveType() != ResVPC {
		t.Errorf("expected vpc, got %s", n.EffectiveType())
	}
}

func TestResourceType_IsStartable(t *testing.T) {
	startable := []ResourceType{ResContainer, ResInstance, ""}
	for _, rt := range startable {
		if !rt.IsStartable() {
			t.Errorf("%q should be startable", rt)
		}
	}

	notStartable := []ResourceType{ResVPC, ResSubnet, ResSecurityGroup, ResNetwork, ResVolume, ResEBSVolume, ResIAMRole}
	for _, rt := range notStartable {
		if rt.IsStartable() {
			t.Errorf("%q should not be startable", rt)
		}
	}
}

func TestNode_Properties(t *testing.T) {
	n := NewNode(
		WithName("vpc"),
		WithResourceType(ResVPC),
		WithProperties(map[string]any{"cidr": "10.0.0.0/16"}),
	)

	v, ok := n.GetProperty("cidr")
	if !ok || v != "10.0.0.0/16" {
		t.Errorf("expected cidr 10.0.0.0/16, got %v", v)
	}

	_, ok = n.GetProperty("nonexistent")
	if ok {
		t.Error("expected false for nonexistent property")
	}
}

func TestNode_WithProperty_SingleKey(t *testing.T) {
	n := NewNode(
		WithName("instance"),
		WithProperty("instance_type", "t3.large"),
		WithProperty("az", "us-east-1a"),
	)

	v, ok := n.GetProperty("instance_type")
	if !ok || v != "t3.large" {
		t.Errorf("expected t3.large, got %v", v)
	}
	v, ok = n.GetProperty("az")
	if !ok || v != "us-east-1a" {
		t.Errorf("expected us-east-1a, got %v", v)
	}
}

func TestNode_Outputs(t *testing.T) {
	n := NewNode(WithName("vpc"))

	_, ok := n.GetOutput("id")
	if ok {
		t.Error("expected false for unset output")
	}

	n.SetOutput("id", "vpc-123abc")
	v, ok := n.GetOutput("id")
	if !ok || v != "vpc-123abc" {
		t.Errorf("expected vpc-123abc, got %s", v)
	}
}

func TestNode_Scope(t *testing.T) {
	n := NewNode(WithName("web"), WithScope("prod/compute"))
	if n.Scope != "prod/compute" {
		t.Errorf("expected prod/compute, got %s", n.Scope)
	}
}

func TestNode_PropertiesNilSafe(t *testing.T) {
	n := NewNode(WithName("web"))
	_, ok := n.GetProperty("anything")
	if ok {
		t.Error("nil properties should return false")
	}
}

func TestNode_OutputsNilSafe(t *testing.T) {
	n := NewNode(WithName("web"))
	_, ok := n.GetOutput("anything")
	if ok {
		t.Error("nil outputs should return false")
	}
}

func TestResourceType_LifecycleCategory(t *testing.T) {
	full := []ResourceType{ResContainer, ResInstance, ""}
	for _, rt := range full {
		if rt.LifecycleCategory() != LifecycleFull {
			t.Errorf("%q should be full lifecycle", rt)
		}
	}

	createOnly := []ResourceType{ResVPC, ResSubnet, ResSecurityGroup, ResNetwork, ResVolume}
	for _, rt := range createOnly {
		if rt.LifecycleCategory() != LifecycleCreateOnly {
			t.Errorf("%q should be create_destroy lifecycle", rt)
		}
	}
}

func TestValidTransitions_FullLifecycle(t *testing.T) {
	trans := ValidTransitions(ResContainer)

	if !IsValidTransition(ResContainer, Ready, Created) {
		t.Error("Ready → Created should be valid for container")
	}
	if !IsValidTransition(ResContainer, Created, Up) {
		t.Error("Created → Up should be valid for container")
	}
	if !IsValidTransition(ResContainer, Up, Down) {
		t.Error("Up → Down should be valid for container")
	}
	if !IsValidTransition(ResContainer, Down, Destroyed) {
		t.Error("Down → Destroyed should be valid for container")
	}
	if IsValidTransition(ResContainer, Ready, Up) {
		t.Error("Ready → Up should not be valid for container")
	}
	_ = trans
}

func TestValidTransitions_CreateOnlyLifecycle(t *testing.T) {
	if !IsValidTransition(ResVPC, Ready, Created) {
		t.Error("Ready → Created should be valid for VPC")
	}
	if !IsValidTransition(ResVPC, Created, Destroyed) {
		t.Error("Created → Destroyed should be valid for VPC")
	}
	if IsValidTransition(ResVPC, Created, Up) {
		t.Error("Created → Up should NOT be valid for VPC")
	}
	if IsValidTransition(ResVPC, Up, Down) {
		t.Error("Up → Down should NOT be valid for VPC (Up is not a valid state)")
	}
}

func TestIsValidTransition_ErrorRecovery(t *testing.T) {
	if !IsValidTransition(ResContainer, Error, Ready) {
		t.Error("Error → Ready should be valid")
	}
	if !IsValidTransition(ResVPC, Error, Destroyed) {
		t.Error("Error → Destroyed should be valid for create-only")
	}
}

func TestNode_AddTags_FirstTagsPersist(t *testing.T) {
	n := NewNode(WithName("web"))
	n.AddTags("blue", "green")

	want := []string{"blue", "green"}
	if !reflect.DeepEqual(n.Tags, want) {
		t.Fatalf("Tags = %v, want %v", n.Tags, want)
	}
}

func TestNode_AddTags_AppendsToExistingTagsInOrder(t *testing.T) {
	n := NewNode(WithName("web"), WithTags([]string{"blue", "green"}))
	n.AddTags("yellow", "black")

	want := []string{"blue", "green", "yellow", "black"}
	if !reflect.DeepEqual(n.Tags, want) {
		t.Fatalf("Tags = %v, want %v", n.Tags, want)
	}
}

func TestNode_AddTags_AfterJSONRoundTrip(t *testing.T) {
	original := NewNode(WithName("web"), WithTags([]string{"blue"}))
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	restored.AddTags("green")

	want := []string{"blue", "green"}
	if !reflect.DeepEqual(restored.Tags, want) {
		t.Fatalf("Tags after JSON round-trip and AddTags = %v, want %v", restored.Tags, want)
	}
	if !reflect.DeepEqual(original.Tags, []string{"blue"}) {
		t.Fatalf("original tags changed through round-trip: %v", original.Tags)
	}
}

func TestNode_AddTags_CopyKeepsVisibleTagsIndependent(t *testing.T) {
	original := NewNode(WithName("web"), WithTags([]string{"blue"}))
	copied := *original
	copied.AddTags("green")

	if want := []string{"blue"}; !reflect.DeepEqual(original.Tags, want) {
		t.Fatalf("original visible Tags = %v, want %v", original.Tags, want)
	}
	if want := []string{"blue", "green"}; !reflect.DeepEqual(copied.Tags, want) {
		t.Fatalf("copied visible Tags = %v, want %v", copied.Tags, want)
	}
}

func TestNode_JSONRoundTrip(t *testing.T) {
	original := NewNode(
		WithName("web"),
		WithImage("nginx:latest"),
		WithResourceType(ResContainer),
		WithCmd("serve"),
		WithEntrypoint("/entrypoint.sh"),
		WithPorts(Ports{"8080": "80"}),
		WithEnv(map[string]string{"APP_ENV": "prod"}),
		WithVolumes(map[string]string{"/data": "/mnt/data"}),
		WithLabels(map[string]string{"team": "platform"}),
		WithHostname("web-1"),
		WithRestart(RestartAlways),
		WithReplicas(3),
		WithNetworks([]string{"frontend"}),
		WithExpose([]string{"8080"}),
		WithDependsOn([]string{"db"}),
		WithScope("prod/app"),
		WithWorkingDir("/app"),
		WithUser("nobody"),
		WithProperties(map[string]any{"custom": "value", "count": float64(42)}),
	)
	original.Id = "container-abc123"
	original.Outputs = map[string]string{"ip": "10.0.0.5"}
	original.Healthcheck = &Healthcheck{Test: "curl localhost", Interval: "10s"}
	original.Resources = &Resources{CPULimit: "0.5", MemoryLimit: "256m"}
	original.Context = &Context{Path: "./app", File: "Dockerfile"}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.Name != original.Name {
		t.Errorf("Name: %q != %q", restored.Name, original.Name)
	}
	if restored.Image != original.Image {
		t.Errorf("Image: %q != %q", restored.Image, original.Image)
	}
	if restored.ResourceType != original.ResourceType {
		t.Errorf("ResourceType: %q != %q", restored.ResourceType, original.ResourceType)
	}
	if restored.Status != original.Status {
		t.Errorf("Status: %q != %q", restored.Status, original.Status)
	}
	if restored.Scope != original.Scope {
		t.Errorf("Scope: %q != %q", restored.Scope, original.Scope)
	}
	if restored.Id != original.Id {
		t.Errorf("Id: %q != %q", restored.Id, original.Id)
	}
	if restored.Replicas != original.Replicas {
		t.Errorf("Replicas: %d != %d", restored.Replicas, original.Replicas)
	}
	if restored.Healthcheck == nil || restored.Healthcheck.Test != "curl localhost" {
		t.Errorf("Healthcheck not preserved")
	}
	if restored.Resources == nil || restored.Resources.CPULimit != "0.5" {
		t.Errorf("Resources not preserved")
	}
	if restored.Context == nil || restored.Context.Path != "./app" {
		t.Errorf("Context not preserved")
	}
	if restored.Outputs["ip"] != "10.0.0.5" {
		t.Errorf("Outputs not preserved")
	}
	if len(restored.DependsOn) != 1 || restored.DependsOn[0] != "db" {
		t.Errorf("DependsOn not preserved: %v", restored.DependsOn)
	}
	if v, ok := restored.Properties["custom"]; !ok || v != "value" {
		t.Errorf("Properties not preserved: %v", restored.Properties)
	}
}

func TestNode_JSONMinimal(t *testing.T) {
	original := NewNode(WithName("bare"))

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.Name != "bare" {
		t.Errorf("Name: %q", restored.Name)
	}
	if restored.Status != Ready {
		t.Errorf("Status: %q", restored.Status)
	}
	if restored.Image != "" {
		t.Errorf("Image should be empty, got %q", restored.Image)
	}
	if restored.Properties != nil {
		t.Errorf("Properties should be nil, got %v", restored.Properties)
	}
}
