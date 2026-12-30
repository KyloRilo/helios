package infra

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type execProvider struct {
	name     string
	types    []compute.ResourceType
	createFn func(ctx context.Context, n *compute.Node) (string, error)
	stopFn   func(ctx context.Context, n *compute.Node) error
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
func (p *execProvider) Stop(ctx context.Context, n *compute.Node) error {
	if p.stopFn != nil {
		return p.stopFn(ctx, n)
	}
	return nil
}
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
	allStarted := make(chan struct{})
	releaseCreates := make(chan struct{})

	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			c := atomic.AddInt32(&current, 1)
			for {
				old := atomic.LoadInt32(&maxConcurrent)
				if c <= old || atomic.CompareAndSwapInt32(&maxConcurrent, old, c) {
					break
				}
			}
			if c == 4 {
				close(allStarted)
			}
			<-releaseCreates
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

	done := make(chan struct{})
	go func() {
		result := executor.Execute(context.Background(), plan, crs)
		defer close(done)
		if result.HasFailures() {
			t.Errorf("unexpected failures: %v", result.FailedResources())
		}
		if len(result.Results) != 4 {
			t.Errorf("expected 4 results, got %d", len(result.Results))
		}
	}()

	select {
	case <-allStarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("provider creates were serialized; max concurrent creates = %d", atomic.LoadInt32(&maxConcurrent))
	}

	close(releaseCreates)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not finish after releasing provider creates")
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

type referenceAwareProvider struct {
	base    *execProvider
	nodes   []*compute.Node
	outputs map[string]string
}

func (p *referenceAwareProvider) Name() string { return p.base.Name() }
func (p *referenceAwareProvider) SupportedTypes() []compute.ResourceType {
	return p.base.SupportedTypes()
}
func (p *referenceAwareProvider) Supports(rt compute.ResourceType) bool { return p.base.Supports(rt) }
func (p *referenceAwareProvider) Capabilities() []ResourceCapability {
	return p.base.Capabilities()
}
func (p *referenceAwareProvider) Start(ctx context.Context, n *compute.Node) error {
	return p.base.Start(ctx, n)
}
func (p *referenceAwareProvider) Stop(ctx context.Context, n *compute.Node) error {
	return p.base.Stop(ctx, n)
}
func (p *referenceAwareProvider) Remove(ctx context.Context, n *compute.Node) error {
	return p.base.Remove(ctx, n)
}
func (p *referenceAwareProvider) Inspect(ctx context.Context, n *compute.Node) (*model.ObservedResource, error) {
	return p.base.Inspect(ctx, n)
}
func (p *referenceAwareProvider) List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error) {
	return p.base.List(ctx, rt)
}
func (p *referenceAwareProvider) ValidateResource(model.DesiredResource) error { return nil }
func (p *referenceAwareProvider) Translate(resource model.DesiredResource) (*ResourceTranslation, error) {
	return &ResourceTranslation{
		Source:       resource.ID,
		Provider:     resource.Provider,
		ResourceType: resource.EffectiveType(),
		Node: &compute.Node{
			Name:         resource.ID.Name,
			Scope:        resource.ID.Scope,
			ResourceType: resource.EffectiveType(),
			Properties:   resource.Properties,
		},
	}, nil
}
func (p *referenceAwareProvider) Create(_ context.Context, n *compute.Node) (string, error) {
	p.nodes = append(p.nodes, n)
	if p.outputs != nil {
		n.Outputs = p.outputs
	}
	return "id-" + n.Name, nil
}

func TestExecutor_ResolvesReferencesFromState(t *testing.T) {
	prov := &referenceAwareProvider{
		base: &execProvider{
			name:  "aws",
			types: []compute.ResourceType{compute.ResInstance},
		},
		outputs: map[string]string{"instance_id": "i-123"},
	}
	executor := NewPlanExecutor(newExecRC(prov))

	vpc := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	vpc.Status = model.ResStatusActive
	vpc.ProviderID = "vpc-123"
	vpc.Outputs = map[string]string{"vpc_id": "vpc-123"}

	desired := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "instance"},
		Provider:     "aws",
		ResourceType: compute.ResInstance,
		Properties: map[string]any{
			"vpc_id":             ResourceRef{ResourceName: "vpc", OutputKey: "vpc_id", Ref: true},
			"security_group_ids": []any{ResourceRef{ResourceName: "sg", OutputKey: "group_id", Ref: true}},
		},
	}
	state := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*vpc,
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "sg"},
				Provider:     "aws",
				ResourceType: compute.ResSecurityGroup,
				Status:       model.ResStatusActive,
				ProviderID:   "sg-123",
				Outputs:      map[string]string{"group_id": "sg-123"},
			},
			*model.NewResourceState(desired.ID, "aws", compute.ResInstance, "rev1"),
		},
	}
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "instance",
			ResourceID:   desired.ID,
			Desired:      &desired,
			ResourceType: compute.ResInstance,
			Provider:     "aws",
			Op:           InfraOpCreate,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if len(prov.nodes) != 1 {
		t.Fatalf("expected one provider node, got %d", len(prov.nodes))
	}
	created := prov.nodes[0]
	if created.Properties["vpc_id"] != "vpc-123" {
		t.Fatalf("vpc_id was not resolved: %#v", created.Properties["vpc_id"])
	}
	sgIDs := created.Properties["security_group_ids"].([]any)
	if len(sgIDs) != 1 || sgIDs[0] != "sg-123" {
		t.Fatalf("security_group_ids not resolved: %#v", sgIDs)
	}
}

func TestExpandPlanExecute_DockerServiceFieldsAndOutputs(t *testing.T) {
	reg := NewExpanderRegistry()
	if err := reg.Register(NewDockerExpander()); err != nil {
		t.Fatal(err)
	}
	desired := expandDesiredState("prod", model.DesiredResource{
		ID:        model.ResourceID{Cluster: "prod", Name: "api"},
		Provider:  "docker",
		DependsOn: []string{"db"},
		Service: model.ServiceSpec{
			Image:       "myapp:v1",
			Command:     "serve",
			Entrypoint:  "/entrypoint",
			WorkingDir:  "/app",
			User:        "app",
			Hostname:    "api-host",
			Restart:     "always",
			Replicas:    2,
			EnvFile:     ".env",
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/data": "/mnt"},
			Environment: map[string]string{"A": "B"},
			Labels:      map[string]string{"tier": "web"},
			Expose:      []string{"9090"},
			Networks:    []string{"frontend"},
			Healthchecks: []model.HealthcheckSpec{
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "cmd", Test: "curl localhost", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Interval: "10s"},
			},
			Resources: &model.ResourcesSpec{CPULimit: "1.0", MemoryLimit: "512m"},
		},
	})

	expanded, err := ExpandServices(desired, reg)
	if err != nil {
		t.Fatal(err)
	}
	if !expanded.Expanded {
		t.Fatal("expanded state must be marked to avoid re-expansion")
	}
	if _, err := ExpandServices(expanded, reg); err != nil {
		t.Fatalf("re-expansion should be idempotent: %v", err)
	}

	execProv := &lifecycleCapturingProvider{
		providerName: "docker",
		types:        []compute.ResourceType{compute.ResContainer},
		created:      make(map[string]*compute.Node),
	}
	planner := NewInfraPlanner()
	plan := planner.Plan(expanded, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if len(plan.Actions) != 1 {
		t.Fatalf("expected one action, got %#v", plan.Actions)
	}
	action := plan.Actions[0]
	if action.Desired == nil {
		t.Fatal("action must carry desired resource")
	}
	if action.Desired.Provider != "docker" || action.Desired.Service.Image != "myapp:v1" {
		t.Fatalf("provider/service lost: %#v", action.Desired)
	}
	if action.Desired.Service.Build != nil {
		t.Fatal("image service should not have build")
	}
	if action.Desired.Service.Healthchecks[0].Name != "http" ||
		action.Desired.Service.Resources == nil || action.Desired.Service.Replicas != 2 {
		t.Fatalf("service fields lost: %#v", action.Desired.Service)
	}

	executor := NewPlanExecutor(newExecRC(execProv))
	state := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(expanded.Resources[0].ID, "docker", compute.ResContainer, "rev1"),
		},
	}
	result := executor.Execute(t.Context(), plan, state)
	if result.HasFailures() {
		t.Fatalf("execution failed: %#v", result.FailedResources())
	}
	node := execProv.created["api"]
	if node == nil {
		t.Fatalf("provider did not receive api: %#v", execProv.created)
	}
	if node.Image != "myapp:v1" || node.Cmd != "serve" || node.Entrypoint != "/entrypoint" ||
		node.WorkingDir != "/app" || node.User != "app" || node.Hostname != "api-host" ||
		node.Restart != compute.RestartPolicy("always") || node.Replicas != 2 ||
		node.EnvFile != ".env" || node.Ports["8080"] != "80" || node.Volumes["/data"] != "/mnt" ||
		node.Env["A"] != "B" || node.Labels["tier"] != "web" || node.Expose[0] != "9090" {
		t.Fatalf("provider node lost service fields: %#v", node)
	}
	foundNetwork := false
	for _, network := range node.Networks {
		if network == "frontend" {
			foundNetwork = true
		}
	}
	if !foundNetwork {
		t.Fatalf("network missing: %v", node.Networks)
	}
	if node.Healthcheck == nil || node.Healthcheck.Name != "cmd" ||
		node.Resources == nil || node.Resources.CPULimit != "1.0" {
		t.Fatalf("healthcheck/resources lost: %#v %#v", node.Healthcheck, node.Resources)
	}
	if len(node.Healthchecks) != 3 {
		t.Fatalf("executor node lost healthchecks: %#v", node.Healthchecks)
	}
	if state.ResourceByName("api").ProviderID == "" || state.ResourceByName("api").Status != model.ResStatusActive {
		t.Fatalf("state not updated: %#v", state.ResourceByName("api"))
	}
}

func TestExecutor_LocalDevConfigVolumesReachCreatedNodes(t *testing.T) {
	desired := &model.DesiredState{
		ClusterID:   "local-dev",
		ClusterName: "local-dev",
		Revision:    "rev1",
		Resources: []model.DesiredResource{
			{
				ID:       model.ResourceID{Cluster: "local-dev", Name: "helios-worker-1"},
				Provider: "docker",
				Service: model.ServiceSpec{
					Image:    "helios:local",
					Hostname: "helios-worker-1",
					Volumes: map[string]string{
						".helios/tmp/worker_cfg-0": "/helios/config/config.hcl",
						"/var/run/docker.sock":     "/var/run/docker.sock",
					},
					Environment: map[string]string{"CONSUL_NODE_NAME": "helios-worker-1"},
				},
			},
			{
				ID:       model.ResourceID{Cluster: "local-dev", Name: "otel-collector"},
				Provider: "docker",
				Service: model.ServiceSpec{
					Image:   "otel/opentelemetry-collector-contrib:latest",
					Volumes: map[string]string{".helios/tmp/otel_cfg": "/etc/otelcol/config.yaml"},
				},
			},
		},
	}
	expanded, err := ExpandServices(desired, NewDefaultExpanderRegistry())
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	created := make(map[string]*compute.Node)
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			created[n.Name] = n
			return "id-" + n.Name, nil
		},
	}
	plan := NewInfraPlanner().Plan(expanded, &model.ClusterResourceState{ClusterName: "local-dev"}, nil)
	result := NewPlanExecutor(newExecRC(prov)).Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "local-dev"})
	if result.HasFailures() {
		t.Fatalf("execution failed: %#v", result.FailedResources())
	}

	worker := created["helios-worker-1"]
	if worker == nil {
		t.Fatalf("worker not created: %#v", created)
	}
	if worker.Volumes[".helios/tmp/worker_cfg-0"] != "/helios/config/config.hcl" {
		t.Errorf("worker config mount missing: %v", worker.Volumes)
	}
	otel := created["otel-collector"]
	if otel == nil {
		t.Fatalf("otel collector not created: %#v", created)
	}
	if otel.Volumes[".helios/tmp/otel_cfg"] != "/etc/otelcol/config.yaml" {
		t.Errorf("otel config mount missing: %v", otel.Volumes)
	}
}

func TestExpandedHealthcheckOrderDoesNotChangeResourceRevision(t *testing.T) {
	reg := NewExpanderRegistry()
	if err := reg.Register(NewDockerExpander()); err != nil {
		t.Fatal(err)
	}
	newResource := func(healthchecks []model.HealthcheckSpec) model.DesiredResource {
		return model.DesiredResource{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service: model.ServiceSpec{
				Image:        "myapp:v1",
				Healthchecks: healthchecks,
			},
		}
	}
	http := model.HealthcheckSpec{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"}
	cmd := model.HealthcheckSpec{Name: "cmd", Test: "curl -f localhost", Interval: "5s"}
	first := newResource([]model.HealthcheckSpec{http, cmd})
	second := newResource([]model.HealthcheckSpec{cmd, http})

	expand := func(resource model.DesiredResource) model.DesiredResource {
		expanded, err := ExpandServices(expandDesiredState("prod", resource), reg)
		if err != nil {
			t.Fatal(err)
		}
		if len(expanded.Resources) != 1 {
			t.Fatalf("expanded resources = %d, want 1", len(expanded.Resources))
		}
		if len(expanded.Resources[0].Service.Healthchecks) != 2 {
			t.Fatalf("expanded healthchecks = %#v, want 2", expanded.Resources[0].Service.Healthchecks)
		}
		return expanded.Resources[0]
	}

	firstExpanded := expand(first)
	secondExpanded := expand(second)
	if model.ResourceRevisionForDesired(firstExpanded) != model.ResourceRevisionForDesired(secondExpanded) {
		t.Fatal("reordering healthchecks must not change the expanded resource revision")
	}

	desired := expandDesiredState("prod", firstExpanded)
	desired.Revision = model.ConfigRevision(model.HCluster{Name: "prod", Services: []model.HService{{
		Name:  "api",
		Image: first.Service.Image,
		Healthchecks: []model.Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
			{Name: "cmd", Test: "curl -f localhost", Interval: "5s"},
		},
	}}})
	plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if len(plan.Actions) != 1 || plan.Actions[0].DesiredRev != model.ResourceRevisionForDesired(firstExpanded) {
		t.Fatalf("plan revision does not match the expanded resource revision: %#v", plan.Actions)
	}
}

type lifecycleCapturingProvider struct {
	providerName string
	types        []compute.ResourceType
	created      map[string]*compute.Node
}

func (p *lifecycleCapturingProvider) Name() string { return p.providerName }
func (p *lifecycleCapturingProvider) SupportedTypes() []compute.ResourceType {
	return p.types
}
func (p *lifecycleCapturingProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range p.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (p *lifecycleCapturingProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(p.types))
	for i, t := range p.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (p *lifecycleCapturingProvider) Create(_ context.Context, n *compute.Node) (string, error) {
	p.created[n.Name] = n
	return "id-" + n.Name, nil
}
func (p *lifecycleCapturingProvider) Start(context.Context, *compute.Node) error { return nil }
func (p *lifecycleCapturingProvider) Stop(context.Context, *compute.Node) error  { return nil }
func (p *lifecycleCapturingProvider) Remove(context.Context, *compute.Node) error {
	return nil
}
func (p *lifecycleCapturingProvider) Inspect(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
	r := model.NewFoundResource("prod", n.Name, p.providerName, n.Id, "test")
	return &r, nil
}
func (p *lifecycleCapturingProvider) List(context.Context, compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func TestExtractResolveReferences_TypedCollectionsAndArrays(t *testing.T) {
	node := compute.NewNode(compute.WithName("instance"))
	node.Properties = map[string]any{
		"array": [3]any{1, ResourceRef{ResourceName: "sg", OutputKey: "group_id", Ref: true}, "x"},
		"typed_map": map[string]map[string]any{
			"ref": {"value": ResourceRef{ResourceName: "subnet", OutputKey: "subnet_id", Ref: true}},
		},
	}
	refs := ExtractReferences(node)
	if len(refs) != 2 {
		t.Fatalf("expected two refs, got %#v", refs)
	}
	resolved := map[string]map[string]string{
		"sg":     {"group_id": "sg-1"},
		"subnet": {"subnet_id": "subnet-1"},
	}
	if err := ResolveReferences(node, resolved); err != nil {
		t.Fatal(err)
	}
	arr := node.Properties["array"].([3]any)
	if arr[1] != "sg-1" {
		t.Fatalf("array ref not resolved: %#v", arr)
	}
	typed := node.Properties["typed_map"].(map[string]map[string]any)
	if typed["ref"]["value"] != "subnet-1" {
		t.Fatalf("typed map ref not resolved: %#v", typed)
	}
}
