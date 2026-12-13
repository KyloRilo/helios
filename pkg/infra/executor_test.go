package infra

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type execProvider struct {
	name     string
	types    []compute.ResourceType
	createFn func(ctx context.Context, n *compute.Node) (string, error)
	removeFn func(ctx context.Context, n *compute.Node) error
}

func (p *execProvider) Name() string                           { return p.name }
func (p *execProvider) SupportedTypes() []compute.ResourceType { return p.types }
func (p *execProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(p.types))
	for i, t := range p.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (p *execProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range p.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (p *execProvider) Create(ctx context.Context, n *compute.Node) (string, error) {
	if p.createFn != nil {
		return p.createFn(ctx, n)
	}
	return "id-" + n.Name, nil
}
func (p *execProvider) Start(_ context.Context, _ *compute.Node) error { return nil }
func (p *execProvider) Stop(_ context.Context, _ *compute.Node) error  { return nil }
func (p *execProvider) Remove(ctx context.Context, n *compute.Node) error {
	if p.removeFn != nil {
		return p.removeFn(ctx, n)
	}
	return nil
}
func (p *execProvider) Inspect(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
	r := model.NewFoundResource("test", n.Name, p.name, n.Id, "test")
	return &r, nil
}
func (p *execProvider) List(_ context.Context, _ compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func newExecRC(providers ...Provider) *ResourceController {
	reg := NewRegistry()
	for _, p := range providers {
		reg.Register(p)
	}
	return NewResourceController(reg)
}

func TestExecutor_CreateAll(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "api", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(result.Results))
	}
	for _, r := range result.Results {
		if !r.Success {
			t.Errorf("%s: expected success", r.ResourceName)
		}
		if r.ProviderID == "" {
			t.Errorf("%s: expected provider ID", r.ResourceName)
		}
	}

	web := crs.ResourceByName("web")
	if web.Status != model.ResStatusActive {
		t.Errorf("web status: got %s", web.Status)
	}
}

func TestExecutor_DeleteResource(t *testing.T) {
	removed := false
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		removeFn: func(_ context.Context, _ *compute.Node) error {
			removed = true
			return nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "old-db", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpDelete},
		},
	}

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "old-db"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "container-123"
	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*rs},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if !removed {
		t.Error("remove should have been called")
	}
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}

	oldDB := crs.ResourceByName("old-db")
	if oldDB.Status != model.ResStatusDestroyed {
		t.Errorf("old-db status: got %s", oldDB.Status)
	}
}

func TestExecutor_FailureReported(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			if n.Name == "flaky" {
				return "", fmt.Errorf("image pull failed")
			}
			return "id-" + n.Name, nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "flaky", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "flaky"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if !result.HasFailures() {
		t.Fatal("expected failures")
	}
	failed := result.FailedResources()
	if len(failed) != 1 || failed[0] != "flaky" {
		t.Errorf("expected [flaky], got %v", failed)
	}

	flaky := crs.ResourceByName("flaky")
	if flaky.Status != model.ResStatusFailed {
		t.Errorf("flaky status: got %s", flaky.Status)
	}
}

func TestExecutor_NoopSkipped(t *testing.T) {
	createCalls := int32(0)
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			atomic.AddInt32(&createCalls, 1)
			return "id", nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpNoop},
		},
	}

	crs := &model.ClusterResourceState{ClusterName: "prod"}
	result := executor.Execute(context.Background(), plan, crs)

	if atomic.LoadInt32(&createCalls) != 0 {
		t.Error("noop should not call create")
	}
	if result.HasFailures() {
		t.Error("noop should succeed")
	}
}

func TestExecutor_DependencyOrdering(t *testing.T) {
	var order []string
	prov := &execProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			order = append(order, n.Name)
			return "id-" + n.Name, nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc, WithConcurrency(1))

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "instance", ResourceType: compute.ResInstance, Provider: "aws", Op: InfraOpCreate, DependsOn: []string{"subnet"}},
			{ResourceName: "subnet", ResourceType: compute.ResSubnet, Provider: "aws", Op: InfraOpCreate, DependsOn: []string{"vpc"}},
			{ResourceName: "vpc", ResourceType: compute.ResVPC, Provider: "aws", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "subnet"}, "aws", compute.ResSubnet, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "instance"}, "aws", compute.ResInstance, "rev1"),
		},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if len(order) != 3 {
		t.Fatalf("expected 3 creates, got %d", len(order))
	}
	if order[0] != "vpc" {
		t.Errorf("first should be vpc, got %s", order[0])
	}
	if order[1] != "subnet" {
		t.Errorf("second should be subnet, got %s", order[1])
	}
	if order[2] != "instance" {
		t.Errorf("third should be instance, got %s", order[2])
	}
}

func TestExecutor_ConcurrentIndependent(t *testing.T) {
	var maxConcurrent int32
	var current int32

	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			c := atomic.AddInt32(&current, 1)
			for {
				old := atomic.LoadInt32(&maxConcurrent)
				if c <= old {
					break
				}
				if atomic.CompareAndSwapInt32(&maxConcurrent, old, c) {
					break
				}
			}
			atomic.AddInt32(&current, -1)
			return "id-" + n.Name, nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc, WithConcurrency(4))

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "a", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "b", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "c", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "d", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "a"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "b"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "c"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "d"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if len(result.Results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(result.Results))
	}
}

func TestExecutor_ReplaceFailedResource(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpReplace, Reason: "previous failure"},
		},
	}

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusFailed
	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*rs},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}

	web := crs.ResourceByName("web")
	if web.Status != model.ResStatusActive {
		t.Errorf("web should be active after replace, got %s", web.Status)
	}
}

func TestExecutor_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{ClusterName: "prod"}
	result := executor.Execute(ctx, plan, crs)

	if !result.Interrupted {
		t.Error("should be interrupted")
	}
}

func TestExecutor_ReverseDependencyOrdering_Deletes(t *testing.T) {
	var order []string
	prov := &execProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance},
		removeFn: func(_ context.Context, n *compute.Node) error {
			order = append(order, n.Name)
			return nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc, WithConcurrency(1))

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "vpc", ResourceType: compute.ResVPC, Provider: "aws", Op: InfraOpDelete},
			{ResourceName: "subnet", ResourceType: compute.ResSubnet, Provider: "aws", Op: InfraOpDelete, DependsOn: []string{"vpc"}},
			{ResourceName: "instance", ResourceType: compute.ResInstance, Provider: "aws", Op: InfraOpDelete, DependsOn: []string{"subnet"}},
		},
	}

	vpcRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	vpcRS.Status = model.ResStatusActive
	vpcRS.ProviderID = "vpc-1"
	subnetRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "subnet"}, "aws", compute.ResSubnet, "rev1")
	subnetRS.Status = model.ResStatusActive
	subnetRS.ProviderID = "subnet-1"
	instanceRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "instance"}, "aws", compute.ResInstance, "rev1")
	instanceRS.Status = model.ResStatusActive
	instanceRS.ProviderID = "i-1"

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*vpcRS, *subnetRS, *instanceRS},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if len(order) != 3 {
		t.Fatalf("expected 3 removes, got %d", len(order))
	}
	// Reverse order: instance first (depends on subnet), then subnet (depends on vpc), then vpc
	if order[0] != "instance" {
		t.Errorf("first delete should be instance, got %s", order[0])
	}
	if order[1] != "subnet" {
		t.Errorf("second delete should be subnet, got %s", order[1])
	}
	if order[2] != "vpc" {
		t.Errorf("third delete should be vpc, got %s", order[2])
	}
}

func TestExecutor_MixedCreateAndDelete(t *testing.T) {
	var order []string
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			order = append(order, "create:"+n.Name)
			return "id-" + n.Name, nil
		},
		removeFn: func(_ context.Context, n *compute.Node) error {
			order = append(order, "delete:"+n.Name)
			return nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc, WithConcurrency(1))

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "new-web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "old-db", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpDelete},
		},
	}

	newRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "new-web"}, "docker", compute.ResContainer, "rev1")
	oldRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "old-db"}, "docker", compute.ResContainer, "rev1")
	oldRS.Status = model.ResStatusActive
	oldRS.ProviderID = "old-id"

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*newRS, *oldRS},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	// Creates should come before deletes
	if len(order) < 2 {
		t.Fatalf("expected at least 2 operations, got %d", len(order))
	}
	if order[0] != "create:new-web" {
		t.Errorf("creates should execute before deletes, first was %s", order[0])
	}
	if order[1] != "delete:old-db" {
		t.Errorf("deletes after creates, second was %s", order[1])
	}
}

func TestExecutor_FailedDeleteDoesNotMarkDepsRemoved(t *testing.T) {
	callCount := 0
	prov := &execProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet},
		removeFn: func(_ context.Context, n *compute.Node) error {
			callCount++
			if n.Name == "subnet" {
				return fmt.Errorf("deletion blocked by ENI")
			}
			return nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc, WithConcurrency(1))

	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{
			{ResourceName: "vpc", ResourceType: compute.ResVPC, Provider: "aws", Op: InfraOpDelete},
			{ResourceName: "subnet", ResourceType: compute.ResSubnet, Provider: "aws", Op: InfraOpDelete, DependsOn: []string{"vpc"}},
		},
	}

	vpcRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	vpcRS.Status = model.ResStatusActive
	vpcRS.ProviderID = "vpc-1"
	subnetRS := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "subnet"}, "aws", compute.ResSubnet, "rev1")
	subnetRS.Status = model.ResStatusActive
	subnetRS.ProviderID = "subnet-1"

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*vpcRS, *subnetRS},
	}

	result := executor.Execute(context.Background(), plan, crs)

	if !result.HasFailures() {
		t.Fatal("expected failure from subnet deletion")
	}

	subnet := crs.ResourceByName("subnet")
	if subnet.Status != model.ResStatusFailed {
		t.Errorf("subnet should be failed, got %s", subnet.Status)
	}

	vpc := crs.ResourceByName("vpc")
	if vpc.Status == model.ResStatusDestroyed {
		t.Error("vpc should NOT be destroyed — subnet (which depends on vpc) failed to delete, so vpc still has live dependents")
	}
	if vpc.Status != model.ResStatusActive {
		t.Errorf("vpc should remain active (skipped), got %s", vpc.Status)
	}
}

type capturingExecProvider struct {
	base       *execProvider
	translated *model.DesiredResource
	created    *compute.Node
}

func (p *capturingExecProvider) Name() string { return p.base.Name() }
func (p *capturingExecProvider) SupportedTypes() []compute.ResourceType {
	return p.base.SupportedTypes()
}
func (p *capturingExecProvider) Supports(rt compute.ResourceType) bool { return p.base.Supports(rt) }
func (p *capturingExecProvider) Capabilities() []ResourceCapability    { return p.base.Capabilities() }
func (p *capturingExecProvider) Start(ctx context.Context, n *compute.Node) error {
	return p.base.Start(ctx, n)
}
func (p *capturingExecProvider) Stop(ctx context.Context, n *compute.Node) error {
	return p.base.Stop(ctx, n)
}
func (p *capturingExecProvider) Remove(ctx context.Context, n *compute.Node) error {
	return p.base.Remove(ctx, n)
}
func (p *capturingExecProvider) Inspect(ctx context.Context, n *compute.Node) (*model.ObservedResource, error) {
	return p.base.Inspect(ctx, n)
}
func (p *capturingExecProvider) List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error) {
	return p.base.List(ctx, rt)
}

func (p *capturingExecProvider) ValidateResource(resource model.DesiredResource) error {
	return nil
}

func (p *capturingExecProvider) Translate(resource model.DesiredResource) (*ResourceTranslation, error) {
	p.translated = &resource
	return &ResourceTranslation{
		Source:       resource.ID,
		Provider:     "docker",
		ResourceType: resource.EffectiveType(),
		Node: &compute.Node{
			Name:         resource.ID.Name,
			Scope:        resource.ID.Scope,
			ResourceType: resource.EffectiveType(),
			Image:        resource.Service.Image,
			Cmd:          resource.Service.Command,
			Entrypoint:   resource.Service.Entrypoint,
			Env:          resource.Service.Environment,
			Ports:        resource.Service.Ports,
			Volumes:      resource.Service.Volumes,
			Labels:       resource.Service.Labels,
			Networks:     resource.Service.Networks,
			Properties:   resource.Properties,
		},
	}, nil
}

func (p *capturingExecProvider) Create(ctx context.Context, n *compute.Node) (string, error) {
	p.created = n
	return p.base.Create(ctx, n)
}

func TestExecutor_PassesFullDesiredResourceToProvider(t *testing.T) {
	capturing := &capturingExecProvider{
		base: &execProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	}
	executor := NewPlanExecutor(newExecRC(capturing))

	desired := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:       "nginx:1.27",
			Command:     "serve",
			Entrypoint:  "/entrypoint.sh",
			Environment: map[string]string{"ENV": "prod"},
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/data": "/var/lib/data"},
			Labels:      map[string]string{"tier": "backend"},
			Networks:    []string{"helios-prod"},
			Healthchecks: []model.HealthcheckSpec{{
				Test:     "curl -f localhost/health",
				Interval: "10s",
			}},
			Resources: &model.ResourcesSpec{CPULimit: "1.5", MemoryLimit: "512m"},
		},
		Properties: map[string]any{"custom": "value"},
	}
	state := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(desired.ID, "docker", compute.ResContainer, "rev1"),
		},
	}
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "app/api",
			ResourceID:   desired.ID,
			Desired:      &desired,
			ResourceType: compute.ResContainer,
			Provider:     "docker",
			Op:           InfraOpCreate,
			DependsOn:    []string{"app/db"},
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if capturing.translated == nil {
		t.Fatal("expected provider translation to be called")
	}
	if capturing.translated.Service.Image != "nginx:1.27" ||
		capturing.translated.Service.Command != "serve" ||
		capturing.translated.Service.Entrypoint != "/entrypoint.sh" {
		t.Fatalf("service identity fields not passed: %#v", capturing.translated.Service)
	}
	if capturing.translated.Service.Environment["ENV"] != "prod" ||
		capturing.translated.Service.Ports["8080"] != "80" ||
		capturing.translated.Service.Volumes["/data"] != "/var/lib/data" ||
		capturing.translated.Service.Labels["tier"] != "backend" {
		t.Fatalf("service maps not passed: %#v", capturing.translated.Service)
	}
	if capturing.translated.Properties["custom"] != "value" {
		t.Fatalf("provider properties not passed: %#v", capturing.translated.Properties)
	}

	captured := capturing.created
	if captured == nil {
		t.Fatal("expected provider create to receive a node")
	}
	captured.Env["ENV"] = "mutated"
	captured.Labels["tier"] = "mutated"
	captured.Properties["custom"] = "mutated"

	if desired.Service.Environment["ENV"] != "prod" || desired.Service.Labels["tier"] != "backend" || desired.Properties["custom"] != "value" {
		t.Fatal("provider mutations must not alter the original desired resource")
	}
	if plan.Actions[0].Desired.Service.Environment["ENV"] != "prod" ||
		plan.Actions[0].Desired.Properties["custom"] != "value" {
		t.Fatal("provider mutations must not alter the planned desired resource")
	}
}
