package infra

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type lifecycleProvider struct {
	name           string
	types          []compute.ResourceType
	mu             sync.Mutex
	calls          []string
	createErr      error
	startErr       error
	stopErr        error
	startsOnCreate map[compute.ResourceType]bool
}

func (p *lifecycleProvider) Name() string                           { return p.name }
func (p *lifecycleProvider) SupportedTypes() []compute.ResourceType { return p.types }
func (p *lifecycleProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range p.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (p *lifecycleProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(p.types))
	for i, t := range p.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (p *lifecycleProvider) StartsOnCreate(rt compute.ResourceType) bool {
	return p.startsOnCreate[rt]
}
func (p *lifecycleProvider) Create(_ context.Context, n *compute.Node) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, "create:"+n.Name)
	if p.createErr != nil {
		return "", p.createErr
	}
	return "id-" + n.Name, nil
}
func (p *lifecycleProvider) Start(_ context.Context, n *compute.Node) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, "start:"+n.Name)
	return p.startErr
}
func (p *lifecycleProvider) Stop(_ context.Context, n *compute.Node) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, "stop:"+n.Name)
	return p.stopErr
}
func (p *lifecycleProvider) Remove(_ context.Context, n *compute.Node) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, "remove:"+n.Name)
	return nil
}
func (p *lifecycleProvider) Inspect(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
	r := model.NewFoundResource("prod", n.Name, p.name, n.Id, "test")
	return &r, nil
}
func (p *lifecycleProvider) List(_ context.Context, _ compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func TestExecutor_StartsStartableResourceAfterCreate(t *testing.T) {
	prov := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1")
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "api", ResourceID: rs.ID, ResourceType: compute.ResContainer,
			Provider: "docker", Op: InfraOpCreate, DesiredRev: "rev1",
		}},
	}

	opExec := NewOperationExecutor(executor)
	result, op := opExec.ExecuteWithOperation(context.Background(), plan, state, model.OpTypeApply)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	if len(calls) != 2 || calls[0] != "create:api" || calls[1] != "start:api" {
		t.Fatalf("expected create then start, got %v", calls)
	}
	if op.Status != model.OpSucceeded {
		t.Fatalf("operation status = %s", op.Status)
	}

	got := state.ResourceByName("api")
	if got.Status != model.ResStatusActive {
		t.Fatalf("resource status = %s", got.Status)
	}
	if got.ProviderID != "id-api" {
		t.Fatalf("provider ID = %q", got.ProviderID)
	}
	if got.DesiredRev == "" {
		t.Fatal("expected desired revision to be recorded")
	}
	if got.LastOperation == nil || got.LastOperation.OperationID != op.ID {
		t.Fatalf("last operation not recorded: %#v", got.LastOperation)
	}
}

func TestExecutor_NonStartableResourceIsNotStarted(t *testing.T) {
	prov := &lifecycleProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC}}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "vpc", ResourceID: rs.ID, ResourceType: compute.ResVPC,
			Provider: "aws", Op: InfraOpCreate, DesiredRev: "rev1",
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	if len(calls) != 1 || calls[0] != "create:vpc" {
		t.Fatalf("create/destroy-only resource should not be started, got %v", calls)
	}
}

func TestExecutor_CreateStartBehaviorSkipsStart(t *testing.T) {
	prov := &lifecycleProvider{
		name:           "aws",
		types:          []compute.ResourceType{compute.ResInstance},
		startsOnCreate: map[compute.ResourceType]bool{compute.ResInstance: true},
	}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "aws", compute.ResInstance, "rev1")
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "web", ResourceID: rs.ID, ResourceType: compute.ResInstance,
			Provider: "aws", Op: InfraOpCreate,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	if len(calls) != 1 || calls[0] != "create:web" {
		t.Fatalf("create-started resource should not be started, got %v", calls)
	}
	if got := state.ResourceByName("web"); got.Status != model.ResStatusActive || got.ProviderID != "id-web" {
		t.Fatalf("unexpected state after create-started resource: %#v", got)
	}
}

func TestExecutor_StartFailureMarksResourceFailed(t *testing.T) {
	prov := &lifecycleProvider{
		name: "docker", types: []compute.ResourceType{compute.ResContainer},
		startErr: fmt.Errorf("start failed"),
	}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1")
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "api", ResourceID: rs.ID, ResourceType: compute.ResContainer,
			Provider: "docker", Op: InfraOpCreate,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if !result.HasFailures() {
		t.Fatal("expected start failure to fail the action")
	}
	if got := state.ResourceByName("api"); got.Status != model.ResStatusFailed {
		t.Fatalf("status = %s, want failed", got.Status)
	}
}

func TestExecutor_DeleteStopsStartableResourceBeforeRemove(t *testing.T) {
	prov := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "id-api"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "api", ResourceID: rs.ID, ResourceType: compute.ResContainer,
			Provider: "docker", Op: InfraOpDelete,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	want := []string{"stop:api", "remove:api"}
	if len(calls) != len(want) || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("delete calls = %v, want %v", calls, want)
	}
	if got := state.ResourceByName("api"); got.Status != model.ResStatusDestroyed {
		t.Fatalf("status = %s, want destroyed", got.Status)
	}
}

func TestExecutor_DeleteNonStartableResourceSkipsStop(t *testing.T) {
	prov := &lifecycleProvider{name: "aws", types: []compute.ResourceType{compute.ResVPC}}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "vpc-1"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "vpc", ResourceID: rs.ID, ResourceType: compute.ResVPC,
			Provider: "aws", Op: InfraOpDelete,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	if len(calls) != 1 || calls[0] != "remove:vpc" {
		t.Fatalf("delete calls = %v, want remove only", calls)
	}
}

func TestExecutor_DeleteStopFailureSkipsRemoveAndFailsTask(t *testing.T) {
	prov := &lifecycleProvider{
		name: "docker", types: []compute.ResourceType{compute.ResContainer},
		stopErr: fmt.Errorf("stop failed"),
	}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "id-api"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "api", ResourceID: rs.ID, ResourceType: compute.ResContainer,
			Provider: "docker", Op: InfraOpDelete,
		}},
	}

	result := executor.Execute(context.Background(), plan, state)
	if !result.HasFailures() {
		t.Fatal("expected stop failure to fail the delete action")
	}
	if !strings.Contains(result.Results[0].Error, "stop for delete") {
		t.Fatalf("error = %q, want stop for delete", result.Results[0].Error)
	}
	prov.mu.Lock()
	calls := append([]string(nil), prov.calls...)
	prov.mu.Unlock()
	if len(calls) != 1 || calls[0] != "stop:api" {
		t.Fatalf("delete calls = %v, want stop only", calls)
	}
	if got := state.ResourceByName("api"); got.Status != model.ResStatusFailed {
		t.Fatalf("status = %s, want failed", got.Status)
	}
}

func TestExecutor_InvalidTransitionIsReported(t *testing.T) {
	prov := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	executor := NewPlanExecutor(newExecRC(prov))

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := &InfraPlan{
		ClusterName: "prod",
		Actions: []InfraAction{{
			ResourceName: "api", ResourceID: rs.ID, ResourceType: compute.ResContainer,
			Provider: "docker", Op: InfraOpUpdate,
		}},
	}

	// Destroyed resources must be recreated, not updated. The executor must
	// surface the invalid transition instead of silently continuing.
	state.Resources[0].Status = model.ResStatusDestroyed
	result := executor.Execute(context.Background(), plan, state)
	if !result.HasFailures() {
		t.Fatal("expected invalid transition to fail")
	}
	if result.Results[0].Error == "" {
		t.Fatal("expected an explicit transition error")
	}
}

func TestExecutor_ReplanAfterApplyIsNoop(t *testing.T) {
	prov := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	planner := NewInfraPlanner()
	executor := NewPlanExecutor(newExecRC(prov))

	desired := &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev1",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service:  model.ServiceSpec{Image: "nginx:latest"},
		}},
	}
	state := &model.ClusterResourceState{ClusterName: "prod"}

	plan := planner.Plan(desired, state, nil)
	opExec := NewOperationExecutor(executor)
	result, _ := opExec.ExecuteWithOperation(context.Background(), plan, state, model.OpTypeApply)
	if result.HasFailures() {
		t.Fatalf("apply failed: %v", result.FailedResources())
	}

	replan := planner.Plan(desired, state, nil)
	if replan.HasChanges() {
		t.Fatalf("expected no-op replan, got %#v", replan.Actions)
	}
}

func TestExecutor_NewResourceStateInsertedBeforeExecution(t *testing.T) {
	prov := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	planner := NewInfraPlanner()
	executor := NewPlanExecutor(newExecRC(prov))

	desired := &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev1",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "api"},
			Provider: "docker",
			Service:  model.ServiceSpec{Image: "nginx:latest"},
		}},
	}
	state := &model.ClusterResourceState{ClusterName: "prod"}

	plan := planner.Plan(desired, state, nil)
	opExec := NewOperationExecutor(executor)
	_, op := opExec.ExecuteWithOperation(context.Background(), plan, state, model.OpTypeApply)

	rs := state.ResourceByName("api")
	if rs == nil {
		t.Fatal("resource state should exist before/during execution")
	}
	if rs.ProviderID != "id-api" || rs.DesiredRev == "" {
		t.Fatalf("state not fully updated: %#v", rs)
	}
	if rs.LastOperation == nil || rs.LastOperation.OperationID != op.ID {
		t.Fatalf("operation metadata not recorded: %#v", rs.LastOperation)
	}
}
