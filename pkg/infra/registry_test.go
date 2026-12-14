package infra

import (
	"context"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type fakeProvider struct {
	name  string
	types []compute.ResourceType
}

func (f *fakeProvider) Name() string                           { return f.name }
func (f *fakeProvider) SupportedTypes() []compute.ResourceType { return f.types }
func (f *fakeProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range f.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (f *fakeProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(f.types))
	for i, t := range f.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (f *fakeProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	return "fake-id", nil
}
func (f *fakeProvider) Start(ctx context.Context, node *compute.Node) error  { return nil }
func (f *fakeProvider) Stop(ctx context.Context, node *compute.Node) error   { return nil }
func (f *fakeProvider) Remove(ctx context.Context, node *compute.Node) error { return nil }
func (f *fakeProvider) Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	return nil, nil
}
func (f *fakeProvider) List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func TestRegistry_Register(t *testing.T) {
	r := NewRegistry()
	p := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer, compute.ResNetwork}}

	if err := r.Register(p); err != nil {
		t.Fatalf("register: %v", err)
	}

	got, ok := r.Get("docker")
	if !ok || got.Name() != "docker" {
		t.Error("expected to find docker provider")
	}
}

func TestRegistry_DuplicateProviderRejected(t *testing.T) {
	r := NewRegistry()
	p1 := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	p2 := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResNetwork}}

	r.Register(p1)
	if err := r.Register(p2); err == nil {
		t.Error("expected error for duplicate provider name")
	}
}

func TestRegistry_DuplicateTypeRejected(t *testing.T) {
	r := NewRegistry()
	p1 := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	p2 := &fakeProvider{name: "podman", types: []compute.ResourceType{compute.ResContainer}}

	r.Register(p1)
	if err := r.Register(p2); err == nil {
		t.Error("expected error for duplicate resource type claim")
	}
}

func TestRegistry_ForType(t *testing.T) {
	r := NewRegistry()
	docker := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer, compute.ResNetwork}}
	aws := &fakeProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance}}

	r.Register(docker)
	r.Register(aws)

	p, err := r.ForType(compute.ResContainer)
	if err != nil || p.Name() != "docker" {
		t.Errorf("container should resolve to docker, got %v %v", p, err)
	}

	p, err = r.ForType(compute.ResVPC)
	if err != nil || p.Name() != "aws" {
		t.Errorf("vpc should resolve to aws, got %v %v", p, err)
	}

	_, err = r.ForType(compute.ResourceType("unknown"))
	if err == nil {
		t.Error("expected error for unregistered type")
	}
}

func TestRegistry_ForType_EmptyDefaultsToContainer(t *testing.T) {
	r := NewRegistry()
	docker := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	r.Register(docker)

	p, err := r.ForType("")
	if err != nil || p.Name() != "docker" {
		t.Errorf("empty type should default to container/docker, got %v %v", p, err)
	}
}

func TestRegistry_ForNode(t *testing.T) {
	r := NewRegistry()
	docker := &fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	aws := &fakeProvider{name: "aws", types: []compute.ResourceType{compute.ResInstance}}
	r.Register(docker)
	r.Register(aws)

	containerNode := compute.NewNode(compute.WithName("web"))
	p, err := r.ForNode(containerNode)
	if err != nil || p.Name() != "docker" {
		t.Errorf("untyped node should resolve to docker, got %v %v", p, err)
	}

	instanceNode := compute.NewNode(compute.WithName("worker"), compute.WithResourceType(compute.ResInstance))
	p, err = r.ForNode(instanceNode)
	if err != nil || p.Name() != "aws" {
		t.Errorf("ec2_instance node should resolve to aws, got %v %v", p, err)
	}
}

func TestRegistry_SupportedTypes(t *testing.T) {
	r := NewRegistry()
	r.Register(&fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer, compute.ResNetwork}})
	r.Register(&fakeProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC}})

	types := r.SupportedTypes()
	if len(types) != 3 {
		t.Errorf("expected 3 types, got %d", len(types))
	}
}

func TestRegistry_Providers(t *testing.T) {
	r := NewRegistry()
	r.Register(&fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}})
	r.Register(&fakeProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC}})

	providers := r.Providers()
	if len(providers) != 2 {
		t.Errorf("expected 2 providers, got %d", len(providers))
	}
}
