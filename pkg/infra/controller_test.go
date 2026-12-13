package infra

import (
	"context"
	"fmt"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type testProvider struct {
	name      string
	types     []compute.ResourceType
	createErr error
	startErr  error
	stopErr   error
	removeErr error
}

func (p *testProvider) Name() string                              { return p.name }
func (p *testProvider) SupportedTypes() []compute.ResourceType    { return p.types }
func (p *testProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(p.types))
	for i, t := range p.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (p *testProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range p.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (p *testProvider) Create(_ context.Context, _ *compute.Node) (string, error) {
	if p.createErr != nil {
		return "", p.createErr
	}
	return "test-id", nil
}
func (p *testProvider) Start(_ context.Context, _ *compute.Node) error  { return p.startErr }
func (p *testProvider) Stop(_ context.Context, _ *compute.Node) error   { return p.stopErr }
func (p *testProvider) Remove(_ context.Context, _ *compute.Node) error { return p.removeErr }
func (p *testProvider) Inspect(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
	r := model.NewFoundResource("test", n.Name, p.name, n.Id, "test")
	return &r, nil
}
func (p *testProvider) List(_ context.Context, _ compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func newTestRC(providers ...Provider) *ResourceController {
	reg := NewRegistry()
	for _, p := range providers {
		reg.Register(p)
	}
	return NewResourceController(reg)
}

func TestResourceController_Create_Container(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx"))
	id, err := rc.Create(t.Context(), n)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if id != "test-id" {
		t.Errorf("expected test-id, got %s", id)
	}
	if n.Status != compute.Created {
		t.Errorf("expected Created, got %s", n.Status)
	}
	if n.Id != "test-id" {
		t.Errorf("expected node.Id test-id, got %s", n.Id)
	}
}

func TestResourceController_Create_VPC(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
	})

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
	)
	_, err := rc.Create(t.Context(), n)
	if err != nil {
		t.Fatalf("create vpc: %v", err)
	}
	if n.Status != compute.Created {
		t.Errorf("expected Created, got %s", n.Status)
	}
}

func TestResourceController_Start_Container(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithStatus(compute.Created))
	if err := rc.Start(t.Context(), n); err != nil {
		t.Fatalf("start: %v", err)
	}
	if n.Status != compute.Up {
		t.Errorf("expected Up, got %s", n.Status)
	}
}

func TestResourceController_Start_VPC_Rejected(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
	})

	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Created),
	)
	err := rc.Start(t.Context(), n)
	if err == nil {
		t.Error("expected error starting a VPC")
	}
}

func TestResourceController_Stop_VPC_Rejected(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
	})

	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Up),
	)
	err := rc.Stop(t.Context(), n)
	if err == nil {
		t.Error("expected error stopping a VPC")
	}
}

func TestResourceController_Remove_Container(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithStatus(compute.Created))
	if err := rc.Remove(t.Context(), n); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if n.Status != compute.Destroyed {
		t.Errorf("expected Destroyed, got %s", n.Status)
	}
}

func TestResourceController_Remove_VPC_FromCreated(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
	})

	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Created),
	)
	if err := rc.Remove(t.Context(), n); err != nil {
		t.Fatalf("remove vpc: %v", err)
	}
	if n.Status != compute.Destroyed {
		t.Errorf("expected Destroyed, got %s", n.Status)
	}
}

func TestResourceController_Remove_VPC_FromDown_Rejected(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
	})

	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Down),
	)
	err := rc.Remove(t.Context(), n)
	if err == nil {
		t.Error("expected error removing VPC from Down")
	}
}

func TestResourceController_Inspect(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithId("abc"))
	obs, err := rc.Inspect(t.Context(), n)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if obs.ID.Name != "web" {
		t.Errorf("expected web, got %s", obs.ID.Name)
	}
}

func TestResourceController_UnsupportedType_Rejected(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
	)
	_, err := rc.Create(t.Context(), n)
	if err == nil {
		t.Error("expected error for unsupported resource type")
	}
}

func TestResourceController_MultiProvider_Dispatch(t *testing.T) {
	docker := &testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer, compute.ResNetwork},
	}
	aws := &testProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance},
	}
	rc := newTestRC(docker, aws)

	container := compute.NewNode(compute.WithName("web"))
	_, err := rc.Create(t.Context(), container)
	if err != nil {
		t.Fatalf("create container: %v", err)
	}

	vpc := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
	)
	_, err = rc.Create(t.Context(), vpc)
	if err != nil {
		t.Fatalf("create vpc: %v", err)
	}

	instance := compute.NewNode(
		compute.WithName("worker"),
		compute.WithResourceType(compute.ResInstance),
	)
	_, err = rc.Create(t.Context(), instance)
	if err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if err := rc.Start(t.Context(), instance); err != nil {
		t.Fatalf("start instance: %v", err)
	}
	if instance.Status != compute.Up {
		t.Errorf("expected Up, got %s", instance.Status)
	}
}

func TestResourceController_CreateError_SetsErrorStatus(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:      "docker",
		types:     []compute.ResourceType{compute.ResContainer},
		createErr: fmt.Errorf("docker daemon unreachable"),
	})

	n := compute.NewNode(compute.WithName("web"))
	_, err := rc.Create(t.Context(), n)
	if err == nil {
		t.Fatal("expected error")
	}
	if n.Status != compute.Error {
		t.Errorf("expected Error status, got %s", n.Status)
	}
}

func TestResourceController_StartError_SetsErrorStatus(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:     "docker",
		types:    []compute.ResourceType{compute.ResContainer},
		startErr: fmt.Errorf("port conflict"),
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithStatus(compute.Created))
	err := rc.Start(t.Context(), n)
	if err == nil {
		t.Fatal("expected error")
	}
	if n.Status != compute.Error {
		t.Errorf("expected Error status, got %s", n.Status)
	}
}

func TestResourceController_InvalidStatus_Rejected(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"), compute.WithStatus(compute.Up))
	_, err := rc.Create(t.Context(), n)
	if err == nil {
		t.Error("expected error creating from Up status")
	}
}

func TestResourceController_Build_Unsupported(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"))
	err := rc.Build(t.Context(), n)
	if err == nil {
		t.Error("expected error — testProvider does not implement Builder")
	}
}

func TestResourceController_WaitForExit_Unsupported(t *testing.T) {
	rc := newTestRC(&testProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	n := compute.NewNode(compute.WithName("web"))
	_, err := rc.WaitForExit(t.Context(), n)
	if err == nil {
		t.Error("expected error — testProvider does not implement Waiter")
	}
}

func TestDefaultCapabilities_Startable(t *testing.T) {
	cap := DefaultCapabilities(compute.ResContainer)
	if !cap.SupportsOp(OpCreate) || !cap.SupportsOp(OpStart) || !cap.SupportsOp(OpStop) || !cap.SupportsOp(OpRemove) || !cap.SupportsOp(OpInspect) {
		t.Error("startable resource should support all operations")
	}
}

func TestDefaultCapabilities_NonStartable(t *testing.T) {
	cap := DefaultCapabilities(compute.ResVPC)
	if !cap.SupportsOp(OpCreate) || !cap.SupportsOp(OpRemove) || !cap.SupportsOp(OpInspect) {
		t.Error("non-startable should support create, remove, inspect")
	}
	if cap.SupportsOp(OpStart) || cap.SupportsOp(OpStop) {
		t.Error("non-startable should not support start or stop")
	}
}

func TestRegistry_ValidateNode(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}})

	good := compute.NewNode(compute.WithName("web"))
	if err := reg.ValidateNode(good); err != nil {
		t.Errorf("valid node rejected: %v", err)
	}

	bad := compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC))
	if err := reg.ValidateNode(bad); err == nil {
		t.Error("expected error for unregistered type")
	}
}

func TestRegistry_ValidateOperation(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&fakeProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC}})

	vpc := compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC))
	if err := reg.ValidateOperation(vpc, OpCreate); err != nil {
		t.Errorf("create should be valid: %v", err)
	}
	if err := reg.ValidateOperation(vpc, OpStart); err == nil {
		t.Error("start should be invalid for VPC")
	}
}

func TestRegistry_CapabilityFor(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&fakeProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}})

	cap, err := reg.CapabilityFor(compute.ResContainer)
	if err != nil {
		t.Fatalf("capability lookup: %v", err)
	}
	if !cap.SupportsOp(OpStart) {
		t.Error("container should support start")
	}

	_, err = reg.CapabilityFor(compute.ResVPC)
	if err == nil {
		t.Error("expected error for unregistered type")
	}
}
