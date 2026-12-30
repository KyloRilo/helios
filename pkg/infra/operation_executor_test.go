package infra

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

func TestOperationExecutor_NamedRefPlanOperationHasNoSecretPayload(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	cluster := model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password"},
			Ref: model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []model.HService{{
			Name: "api", Image: "example/api:1",
			Environment:   map[string]string{"DB_PASSWORD": "secret.db.password"},
			SecretEnvRefs: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}},
		}},
		SecretRefs: map[string]model.ServiceSecretRefs{
			"api": {Environment: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}}},
		},
	}
	desired := model.NewDesiredState(cluster)
	desired.Resources[0].Properties = map[string]any{
		"credentials": []any{"HELIOS305-MAP-2d71f4", map[string]any{"value": "HELIOS305-MAP-2d71f4"}},
	}
	plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if plan.Err != nil {
		t.Fatalf("plan: %v", plan.Err)
	}

	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			return "provider-" + sentinel, nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider), WithSecretRedactor(sentinel))
	opExec := NewOperationExecutor(executor)
	state := &model.ClusterResourceState{ClusterName: "prod"}

	invalid := *desired
	invalid.Resources = append([]model.DesiredResource(nil), desired.Resources...)
	invalid.Resources[0].Service.Environment = map[string]string{"DB_PASSWORD": sentinel}
	invalidPlan := NewInfraPlanner().Plan(&invalid, state, nil)
	if invalidPlan.Err == nil {
		t.Fatal("planner accepted a literal secret")
	}
	result := executor.Execute(context.Background(), invalidPlan, state)
	if len(result.Results) != 0 {
		t.Fatalf("invalid plan executed: %#v", result.Results)
	}
	if provider.createFn == nil {
		t.Fatal("provider callback missing")
	}
	if len(state.Resources) != 0 {
		t.Fatalf("invalid plan mutated resource state: %#v", state.Resources)
	}

	invalidOp := model.NewOperation("prod", model.OpTypeApply, plan.DesiredRev)
	invalidOp.SetRedactor(secret.NewRedactor(sentinel))
	_, resumed := opExec.ResumeOperation(context.Background(), invalidOp, invalidPlan, state)
	if resumed.Revision != plan.DesiredRev {
		t.Fatalf("resumed revision = %q, want %q", resumed.Revision, plan.DesiredRev)
	}
	resumedData, err := json.Marshal(resumed)
	if err != nil {
		t.Fatalf("marshal resumed: %v", err)
	}
	assertExecNoSecretForms(t, string(resumedData), sentinel)
	for name, value := range map[string]any{
		"result": result,
		"state":  state,
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		assertExecNoSecretForms(t, string(data), sentinel)
		if strings.Contains(string(data), "secret_env_refs") || strings.Contains(string(data), "secret_arg_refs") || strings.Contains(string(data), "secret_refs") {
			t.Fatalf("%s gained a secret payload: %s", name, data)
		}
	}
}

func TestOperationExecutor_CreatesOperationAndTasks(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "api", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "unchanged", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpNoop},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	result, op := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeApply)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}

	if op.Status != model.OpSucceeded {
		t.Errorf("operation status: got %s, want succeeded", op.Status)
	}
	if op.Type != model.OpTypeApply {
		t.Errorf("operation type: got %s, want apply", op.Type)
	}
	if op.Revision != "rev1" {
		t.Errorf("operation revision: got %s, want rev1", op.Revision)
	}
	if op.ClusterName != "prod" {
		t.Errorf("cluster name: got %s, want prod", op.ClusterName)
	}

	// Noop actions should not create tasks
	if len(op.Tasks) != 2 {
		t.Fatalf("expected 2 tasks (noop excluded), got %d", len(op.Tasks))
	}

	for _, task := range op.Tasks {
		if task.Status != model.TaskSucceeded {
			t.Errorf("task %s: got %s, want succeeded", task.ResourceName, task.Status)
		}
		if task.Action != string(InfraOpCreate) {
			t.Errorf("task %s action: got %s, want create", task.ResourceName, task.Action)
		}
	}
}

func TestOperationExecutor_TaskStatusTracking(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	_, op := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeApply)

	task := op.TaskByResource("web")
	if task == nil {
		t.Fatal("expected task for web")
	}
	if task.ProviderID != "id-web" {
		t.Errorf("provider ID: got %s, want id-web", task.ProviderID)
	}
	if task.OperationID != op.ID {
		t.Errorf("task operation ID should match operation")
	}
}

func TestOperationExecutor_FailedTaskSetsOpFailed(t *testing.T) {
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
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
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

	_, op := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeApply)

	if op.Status != model.OpFailed {
		t.Errorf("operation status: got %s, want failed", op.Status)
	}
	if op.Error == "" {
		t.Error("expected error message on failed operation")
	}

	webTask := op.TaskByResource("web")
	if webTask.Status != model.TaskSucceeded {
		t.Errorf("web task: got %s, want succeeded", webTask.Status)
	}

	flakyTask := op.TaskByResource("flaky")
	if flakyTask.Status != model.TaskFailed {
		t.Errorf("flaky task: got %s, want failed", flakyTask.Status)
	}
	if flakyTask.Error == "" {
		t.Error("expected error on failed task")
	}
}

func TestOperationExecutor_InterruptedOperation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{ClusterName: "prod"}

	_, op := opExec.ExecuteWithOperation(ctx, plan, crs, model.OpTypeApply)

	if op.Status != model.OpInterrupted {
		t.Errorf("operation status: got %s, want interrupted", op.Status)
	}
}

func TestOperationExecutor_IdempotencyKey(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	_, op1 := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeApply)

	expectedKey := model.IdempotencyKeyFor("prod", model.OpTypeApply, "rev1")
	if op1.IdempotencyKey != expectedKey {
		t.Errorf("idempotency key: got %s, want %s", op1.IdempotencyKey, expectedKey)
	}

	// Same inputs produce same key
	crs2 := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	_, op2 := opExec.ExecuteWithOperation(context.Background(), plan, crs2, model.OpTypeApply)

	if op1.IdempotencyKey != op2.IdempotencyKey {
		t.Error("same inputs should produce same idempotency key")
	}
	if op1.ID == op2.ID {
		t.Error("different operations should have different IDs")
	}
}

func TestOperationExecutor_ResumeSkipsSucceeded(t *testing.T) {
	createCalls := map[string]int{}
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			createCalls[n.Name]++
			return "id-" + n.Name, nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "api", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	// Simulate a previous operation where "web" succeeded but "api" failed
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	webTask := model.NewTask(op.ID, "web", string(InfraOpCreate))
	webTask.Transition(model.TaskDispatched)
	webTask.Transition(model.TaskRunning)
	webTask.Transition(model.TaskSucceeded)
	webTask.ProviderID = "id-web"

	apiTask := model.NewTask(op.ID, "api", string(InfraOpCreate))
	apiTask.Transition(model.TaskDispatched)
	apiTask.Transition(model.TaskRunning)
	apiTask.Transition(model.TaskFailed)
	apiTask.Error = "timeout"

	op.AddTasks(webTask, apiTask)
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	op.Transition(model.OpFailed)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	result, resumedOp := opExec.ResumeOperation(context.Background(), op, plan, crs)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}

	// Web should NOT have been called again — it already succeeded
	if createCalls["web"] != 0 {
		t.Errorf("web should not be re-created, got %d calls", createCalls["web"])
	}
	// Api should have been retried
	if createCalls["api"] != 1 {
		t.Errorf("api should be created once on resume, got %d calls", createCalls["api"])
	}

	if resumedOp.Status != model.OpSucceeded {
		t.Errorf("operation status: got %s, want succeeded", resumedOp.Status)
	}

	apiTaskResult := resumedOp.TaskByResource("api")
	if apiTaskResult.Status != model.TaskSucceeded {
		t.Errorf("api task: got %s, want succeeded", apiTaskResult.Status)
	}
	if apiTaskResult.ProviderID != "id-api" {
		t.Errorf("api provider ID: got %s, want id-api", apiTaskResult.ProviderID)
	}
}

func TestOperationExecutor_ResumeResetsPendingFromFailed(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "db", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		},
	}

	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	dbTask := model.NewTask(op.ID, "db", string(InfraOpCreate))
	dbTask.Transition(model.TaskDispatched)
	dbTask.Transition(model.TaskRunning)
	dbTask.Transition(model.TaskFailed)
	dbTask.Error = "disk full"

	op.AddTasks(dbTask)
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	op.Transition(model.OpFailed)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "db"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	_, resumedOp := opExec.ResumeOperation(context.Background(), op, plan, crs)

	dbResult := resumedOp.TaskByResource("db")
	if dbResult.Status != model.TaskSucceeded {
		t.Errorf("db task: got %s, want succeeded", dbResult.Status)
	}
	if dbResult.Error != "" {
		t.Errorf("db task error should be cleared on resume success, got %q", dbResult.Error)
	}
}

func TestOperationExecutor_DestroyOperation(t *testing.T) {
	removed := map[string]bool{}
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		removeFn: func(_ context.Context, n *compute.Node) error {
			removed[n.Name] = true
			return nil
		},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpDelete},
		},
	}

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "container-123"
	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*rs},
	}

	result, op := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeDestroy)

	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if !removed["web"] {
		t.Error("web should have been removed")
	}
	if op.Type != model.OpTypeDestroy {
		t.Errorf("operation type: got %s, want destroy", op.Type)
	}
	if op.Status != model.OpSucceeded {
		t.Errorf("operation status: got %s, want succeeded", op.Status)
	}

	task := op.TaskByResource("web")
	if task.Action != string(InfraOpDelete) {
		t.Errorf("task action: got %s, want delete", task.Action)
	}
}

func TestOperationExecutor_UnknownActionsExcluded(t *testing.T) {
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	executor := NewPlanExecutor(rc)
	opExec := NewOperationExecutor(executor)

	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{
			{ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
			{ResourceName: "mystery", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpUnknown},
			{ResourceName: "stable", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpNoop},
		},
	}

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}

	_, op := opExec.ExecuteWithOperation(context.Background(), plan, crs, model.OpTypeApply)

	// Only create action should become a task; noop and unknown excluded
	if len(op.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(op.Tasks))
	}
	if op.Tasks[0].ResourceName != "web" {
		t.Errorf("task resource: got %s, want web", op.Tasks[0].ResourceName)
	}
}
