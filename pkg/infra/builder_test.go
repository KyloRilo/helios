package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestBuild_FluentChain(t *testing.T) {
	c, err := Build("web-tier").
		Container(ContainerConfig{
			Name:  "nginx",
			Image: "nginx:latest",
			Ports: compute.Ports{"80": "80"},
		}).
		Container(ContainerConfig{
			Name:      "app",
			Image:     "myapp:v1",
			DependsOn: []string{"nginx"},
		}).
		Build()

	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if c.Name() != "web-tier" {
		t.Errorf("expected web-tier, got %s", c.Name())
	}
	if len(c.Resources()) != 2 {
		t.Errorf("expected 2 resources, got %d", len(c.Resources()))
	}
}

func TestBuild_InfraResource(t *testing.T) {
	c, err := Build("network").
		InfraResource(InfraResourceConfig{
			Name:       "vpc",
			Type:       compute.ResVPC,
			Properties: map[string]any{"cidr": "10.0.0.0/16"},
		}).
		InfraResource(InfraResourceConfig{
			Name:       "subnet-a",
			Type:       compute.ResSubnet,
			Properties: map[string]any{"cidr": "10.0.1.0/24", "az": "us-east-1a"},
			DependsOn:  []string{"vpc"},
		}).
		Build()

	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(c.Resources()) != 2 {
		t.Errorf("expected 2, got %d", len(c.Resources()))
	}

	for _, r := range c.Resources() {
		if r.Name == "vpc" {
			v, ok := r.GetProperty("cidr")
			if !ok || v != "10.0.0.0/16" {
				t.Errorf("vpc cidr: got %v", v)
			}
		}
	}
}

func TestBuild_WithChild(t *testing.T) {
	child := Build("subnets").
		InfraResource(InfraResourceConfig{
			Name: "public-a",
			Type: compute.ResSubnet,
		}).
		MustBuild()

	c, err := Build("network").
		InfraResource(InfraResourceConfig{
			Name: "vpc",
			Type: compute.ResVPC,
		}).
		Child(child).
		Build()

	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(c.Children()) != 1 {
		t.Errorf("expected 1 child, got %d", len(c.Children()))
	}
}

func TestBuild_ContainerValidation_MissingName(t *testing.T) {
	_, err := Build("tier").
		Container(ContainerConfig{Image: "nginx"}).
		Build()

	if err == nil {
		t.Error("expected error for missing container name")
	}
}

func TestBuild_ContainerValidation_MissingImageAndBuild(t *testing.T) {
	_, err := Build("tier").
		Container(ContainerConfig{Name: "app"}).
		Build()

	if err == nil {
		t.Error("expected error for missing image and build")
	}
}

func TestBuild_ContainerValidation_ImageAndBuildExclusive(t *testing.T) {
	_, err := Build("tier").
		Container(ContainerConfig{
			Name:  "app",
			Image: "myapp",
			Build: &compute.Context{Path: "."},
		}).
		Build()

	if err == nil {
		t.Error("expected error for image+build both set")
	}
}

func TestBuild_InfraValidation_MissingName(t *testing.T) {
	_, err := Build("net").
		InfraResource(InfraResourceConfig{Type: compute.ResVPC}).
		Build()

	if err == nil {
		t.Error("expected error for missing infra resource name")
	}
}

func TestBuild_InfraValidation_MissingType(t *testing.T) {
	_, err := Build("net").
		InfraResource(InfraResourceConfig{Name: "vpc"}).
		Build()

	if err == nil {
		t.Error("expected error for missing infra resource type")
	}
}

func TestBuild_DuplicateResource_CollectedAsError(t *testing.T) {
	_, err := Build("tier").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		Container(ContainerConfig{Name: "web", Image: "apache"}).
		Build()

	if err == nil {
		t.Error("expected error for duplicate resource name")
	}
}

func TestBuild_MustBuild_Panics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic from MustBuild with invalid config")
		}
	}()

	Build("tier").
		Container(ContainerConfig{Name: ""}).
		MustBuild()
}

func TestBuild_MustBuild_Success(t *testing.T) {
	c := Build("tier").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		MustBuild()

	if c.Name() != "tier" {
		t.Errorf("expected tier, got %s", c.Name())
	}
}

func TestBuild_ContainerDefaults(t *testing.T) {
	c := Build("tier").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		MustBuild()

	node := c.Resources()[0]
	if node.EffectiveType() != compute.ResContainer {
		t.Errorf("expected container type, got %s", node.EffectiveType())
	}
	if node.Status != compute.Ready {
		t.Errorf("expected Ready, got %s", node.Status)
	}
}

func TestBuild_ContainerAllFields(t *testing.T) {
	c := Build("full").
		Container(ContainerConfig{
			Name:       "app",
			Image:      "myapp:v2",
			Command:    "serve",
			Entrypoint: "/bin/sh",
			Ports:      compute.Ports{"8080": "80"},
			Env:        map[string]string{"ENV": "prod"},
			Volumes:    map[string]string{"/data": "/data"},
			Networks:   []string{"backend"},
			DependsOn:  []string{"db"},
			Restart:    compute.RestartAlways,
			Replicas:   3,
			Labels:     map[string]string{"tier": "api"},
		}).
		MustBuild()

	n := c.Resources()[0]
	if n.Image != "myapp:v2" {
		t.Errorf("image: %s", n.Image)
	}
	if n.Cmd != "serve" {
		t.Errorf("cmd: %s", n.Cmd)
	}
	if n.Entrypoint != "/bin/sh" {
		t.Errorf("entrypoint: %s", n.Entrypoint)
	}
	if n.Ports["8080"] != "80" {
		t.Errorf("ports: %v", n.Ports)
	}
	if n.Env["ENV"] != "prod" {
		t.Errorf("env: %v", n.Env)
	}
	if n.Replicas != 3 {
		t.Errorf("replicas: %d", n.Replicas)
	}
	if n.Labels["tier"] != "api" {
		t.Errorf("labels: %v", n.Labels)
	}
}

func TestBuild_InfraResourceWithInstance(t *testing.T) {
	c := Build("compute").
		InfraResource(InfraResourceConfig{
			Name:       "worker",
			Type:       compute.ResInstance,
			Image:      "ami-123456",
			Properties: map[string]any{"instance_type": "t3.large"},
		}).
		MustBuild()

	n := c.Resources()[0]
	if n.EffectiveType() != compute.ResInstance {
		t.Errorf("type: %s", n.EffectiveType())
	}
	if n.Image != "ami-123456" {
		t.Errorf("image: %s", n.Image)
	}
	v, _ := n.GetProperty("instance_type")
	if v != "t3.large" {
		t.Errorf("instance_type: %v", v)
	}
}

func TestBuild_NoProviderOperations(t *testing.T) {
	c := Build("full-stack").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		InfraResource(InfraResourceConfig{
			Name: "vpc",
			Type: compute.ResVPC,
		}).
		MustBuild()

	nodes := Flatten(c, NewScope("prod"))
	for _, n := range nodes {
		if n.Id != "" {
			t.Errorf("node %s has provider ID — builder should not execute", n.Name)
		}
		if n.Status != compute.Ready {
			t.Errorf("node %s status %s — builder should not change status", n.Name, n.Status)
		}
	}
}

func TestBuild_MultipleErrors(t *testing.T) {
	_, err := Build("bad").
		Container(ContainerConfig{Name: ""}).
		InfraResource(InfraResourceConfig{Name: ""}).
		Build()

	if err == nil {
		t.Fatal("expected error")
	}
	// Should mention error count
	if !contains(err.Error(), "2 error") {
		t.Errorf("expected 2 errors mentioned, got: %s", err.Error())
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestBuild_RawResource(t *testing.T) {
	node := compute.NewNode(
		compute.WithName("custom"),
		compute.WithResourceType(compute.ResVolume),
		compute.WithProperties(map[string]any{"size": "100Gi"}),
	)

	c := Build("storage").
		Resource(node).
		MustBuild()

	if len(c.Resources()) != 1 {
		t.Fatalf("expected 1, got %d", len(c.Resources()))
	}
	if c.Resources()[0].Name != "custom" {
		t.Errorf("expected custom, got %s", c.Resources()[0].Name)
	}
}
