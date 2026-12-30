package infra

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type recordedTaskUpdate struct {
	TaskID     string
	Status     model.TaskStatus
	ProviderID string
	Error      string
}

type recordingCoordinator struct {
	mu sync.Mutex

	submitFunc   func(context.Context, *model.Operation) (*SubmittedOperation, error)
	startFunc    func(context.Context, OperationLease) error
	validateFunc func(context.Context, OperationLease) error
	updateFunc   func(context.Context, OperationLease, string, model.TaskStatus, string, string) error
	completeFunc func(context.Context, OperationLease, model.OpStatus, string) error

	submitted     *SubmittedOperation
	operation     *model.Operation
	taskUpdates   []recordedTaskUpdate
	startCalls    int
	completeCalls int
	clearCalls    int
	updateCalls   int
	lastStatus    model.OpStatus
	lastError     string
}

func (c *recordingCoordinator) Submit(ctx context.Context, op *model.Operation) (*SubmittedOperation, error) {
	if c.submitFunc != nil {
		return c.submitFunc(ctx, op)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	op.FencingToken = 1
	_ = op.Transition(model.OpAccepted)
	c.submitted = &SubmittedOperation{
		Operation: *op.Clone(),
		Lease: OperationLease{
			ClusterName:  op.ClusterName,
			OperationID:  op.ID,
			FencingToken: op.FencingToken,
		},
	}
	c.operation = c.submitted.Operation.Clone()
	return c.submitted, nil
}

func (c *recordingCoordinator) Acquire(ctx context.Context, clusterName, operationID string) (*OperationLease, error) {
	return nil, errors.New("not implemented")
}

func (c *recordingCoordinator) Start(ctx context.Context, lease OperationLease) error {
	c.mu.Lock()
	c.startCalls++
	startFunc := c.startFunc
	c.mu.Unlock()
	if startFunc != nil {
		return startFunc(ctx, lease)
	}
	return nil
}

func (c *recordingCoordinator) Validate(ctx context.Context, lease OperationLease) error {
	if c.validateFunc != nil {
		return c.validateFunc(ctx, lease)
	}
	return nil
}

func (c *recordingCoordinator) UpdateTask(ctx context.Context, lease OperationLease, taskID string, status model.TaskStatus, providerID, errMsg string) error {
	c.mu.Lock()
	c.updateCalls++
	c.mu.Unlock()
	if c.updateFunc != nil {
		if err := c.updateFunc(ctx, lease, taskID, status, providerID, errMsg); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.operation == nil {
		return nil
	}
	task := c.operation.TaskByID(taskID)
	if task == nil {
		return nil
	}
	switch status {
	case model.TaskDispatched, model.TaskRunning:
		_ = task.Transition(status)
	case model.TaskSucceeded:
		task.ProviderID = providerID
		_ = task.Transition(status)
	case model.TaskFailed:
		task.SetError(errMsg)
		_ = task.Transition(status)
	}
	return nil
}

func (c *recordingCoordinator) Complete(ctx context.Context, lease OperationLease, status model.OpStatus, errMsg string) error {
	c.mu.Lock()
	c.completeCalls++
	c.lastStatus = status
	op := c.operation
	c.mu.Unlock()
	if c.completeFunc != nil {
		if err := c.completeFunc(ctx, lease, status, errMsg); err != nil {
			return err
		}
	}
	if op != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		_ = op.Transition(status)
		op.SetError(errMsg)
	}
	return nil
}

func (c *recordingCoordinator) Clear(ctx context.Context, lease OperationLease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearCalls++
	return nil
}

func durableTestPlan(actions ...InfraAction) *InfraPlan {
	return &InfraPlan{ClusterName: "prod", DesiredRev: "rev1", Actions: actions}
}

func durableTestState(names ...string) *model.ClusterResourceState {
	state := &model.ClusterResourceState{ClusterName: "prod"}
	for _, name := range names {
		state.Resources = append(state.Resources,
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: name}, "docker", compute.ResContainer, "rev1"))
	}
	return state
}

func TestDurableExecutor_PersistsBeforeFirstProviderMutation(t *testing.T) {
	var coord *recordingCoordinator
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			coord.mu.Lock()
			defer coord.mu.Unlock()
			if coord.submitted == nil {
				t.Fatal("provider mutation happened before operation submission")
			}
			if coord.submitted.Operation.Status != model.OpAccepted {
				t.Fatalf("provider saw operation status %s, want accepted", coord.submitted.Operation.Status)
			}
			if coord.startCalls != 1 {
				t.Fatalf("provider saw %d start calls, want 1", coord.startCalls)
			}
			return "id-" + n.Name, nil
		},
	}
	exec := NewPlanExecutor(newExecRC(provider))
	coord = &recordingCoordinator{}

	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})
	result, op, err := NewOperationExecutor(exec).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable: %v", err)
	}
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if op.Status != model.OpSucceeded {
		t.Fatalf("operation status = %s, want succeeded", op.Status)
	}
	if coord.completeCalls != 1 || coord.lastStatus != model.OpSucceeded {
		t.Fatalf("completion = %d/%s, want 1/succeeded", coord.completeCalls, coord.lastStatus)
	}
	if coord.updateCalls == 0 {
		t.Fatal("durable execution must persist task updates")
	}
}

func TestDurableExecutor_SubmitFailureSkipsProvider(t *testing.T) {
	var createCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			createCalls.Add(1)
			return "id-" + n.Name, nil
		},
	}
	coord := &recordingCoordinator{
		submitFunc: func(ctx context.Context, op *model.Operation) (*SubmittedOperation, error) {
			return nil, ErrClusterBusy
		},
	}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	_, _, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if !errors.Is(err, ErrClusterBusy) {
		t.Fatalf("error = %v, want ErrClusterBusy", err)
	}
	if createCalls.Load() != 0 {
		t.Fatalf("provider called %d times after submit failure", createCalls.Load())
	}
	if coord.startCalls != 0 || coord.completeCalls != 0 {
		t.Fatalf("start/complete called after submit failure: %d/%d", coord.startCalls, coord.completeCalls)
	}
}

func TestDurableExecutor_StaleLeaseStopsBeforeProvider(t *testing.T) {
	var createCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			createCalls.Add(1)
			return "id-" + n.Name, nil
		},
	}
	coord := &recordingCoordinator{
		validateFunc: func(ctx context.Context, lease OperationLease) error {
			return ErrStaleFencingToken
		},
	}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	result, _, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable returned terminal error for stale action: %v", err)
	}
	if createCalls.Load() != 0 {
		t.Fatalf("provider called %d times with stale lease", createCalls.Load())
	}
	if len(result.Results) != 1 || !result.Results[0].FencingError {
		t.Fatalf("expected a fencing-rejected action, got %#v", result.Results)
	}
	if coord.completeCalls != 0 {
		t.Fatal("stale execution must not commit operation completion")
	}
}

func TestDurableExecutor_StaleLeaseStopsLaterLevels(t *testing.T) {
	var createCalls atomic.Int32
	var validateCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			createCalls.Add(1)
			return "id-" + n.Name, nil
		},
	}
	coord := &recordingCoordinator{
		validateFunc: func(ctx context.Context, lease OperationLease) error {
			if validateCalls.Add(1) > 1 {
				return ErrStaleFencingToken
			}
			return nil
		},
	}
	plan := durableTestPlan(
		InfraAction{ResourceName: "db", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		InfraAction{ResourceName: "api", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate, DependsOn: []string{"db"}},
	)

	result, _, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider), WithConcurrency(1))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("db", "api"), model.OpTypeApply,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable: %v", err)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1 before stale lease", createCalls.Load())
	}
	if len(result.Results) != 2 || !result.Results[1].FencingError {
		t.Fatalf("expected later action to be fencing-rejected: %#v", result.Results)
	}
	if coord.completeCalls != 0 {
		t.Fatal("stale execution must not commit operation completion")
	}
}

func TestDurableExecutor_ProviderFailureReleasesOwnershipAndReturnsError(t *testing.T) {
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			return "", errors.New("provider exploded")
		},
	}
	coord := &recordingCoordinator{}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	result, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err == nil {
		t.Fatal("ExecuteDurable returned nil for a provider failure")
	}
	if !result.HasFailures() {
		t.Fatal("execution result must retain provider failure details")
	}
	if op.Status != model.OpFailed {
		t.Fatalf("operation status = %s, want failed", op.Status)
	}
	if coord.completeCalls != 1 || coord.lastStatus != model.OpFailed {
		t.Fatalf("completion = %d/%s, want 1/failed", coord.completeCalls, coord.lastStatus)
	}

	followUp := model.NewOperation("prod", model.OpTypeApply, "rev2")
	followUp.FencingToken = 1
	_ = followUp.Transition(model.OpAccepted)
	submitted, submitErr := coord.Submit(context.Background(), followUp)
	if submitErr != nil {
		t.Fatalf("follow-up submission must not be blocked: %v", submitErr)
	}
	if submitted.Existing {
		t.Fatal("follow-up submission must be new")
	}
}

func TestDurableExecutor_DuplicateSubmissionDoesNotReexecute(t *testing.T) {
	var createCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			createCalls.Add(1)
			return "id-" + n.Name, nil
		},
	}
	existing := model.NewOperation("prod", model.OpTypeApply, "rev1")
	existing.FencingToken = 7
	_ = existing.Transition(model.OpAccepted)
	coord := &recordingCoordinator{
		submitFunc: func(ctx context.Context, op *model.Operation) (*SubmittedOperation, error) {
			return &SubmittedOperation{
				Operation: *existing,
				Lease: OperationLease{
					ClusterName: "prod", OperationID: existing.ID, FencingToken: 7,
				},
				Existing: true,
			}, nil
		},
	}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	_, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable: %v", err)
	}
	if op.ID != existing.ID {
		t.Fatalf("operation = %s, want original %s", op.ID, existing.ID)
	}
	if createCalls.Load() != 0 {
		t.Fatalf("duplicate submission re-executed provider %d times", createCalls.Load())
	}
}

func TestDurableExecutor_PersistsTaskProgressDetails(t *testing.T) {
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			return "id-web", nil
		},
	}
	coord := &recordingCoordinator{}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	result, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable: %v", err)
	}
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	coord.mu.Lock()
	defer coord.mu.Unlock()
	if coord.operation == nil {
		t.Fatal("no operation persisted")
	}
	task := coord.operation.TaskByResource("web")
	if task == nil {
		t.Fatal("web task not persisted")
	}
	if task.Status != model.TaskSucceeded || task.Attempts != 1 || task.ProviderID != "id-web" {
		t.Fatalf("task = %#v", task)
	}
	if task.DispatchedAt == nil || task.StartedAt == nil || task.EndedAt == nil {
		t.Fatalf("task timestamps not persisted: %#v", task)
	}
	if op.Status != model.OpSucceeded {
		t.Fatalf("operation status = %s, want succeeded", op.Status)
	}
}

func TestDurableExecutor_DeleteStopsStartableResourceBeforeRemove(t *testing.T) {
	provider := &lifecycleProvider{name: "docker", types: []compute.ResourceType{compute.ResContainer}}
	coord := &recordingCoordinator{}
	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "id-web"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceID: rs.ID, ResourceType: compute.ResContainer,
		Provider: "docker", Op: InfraOpDelete,
	})

	result, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, state, model.OpTypeDestroy,
	)
	if err != nil {
		t.Fatalf("ExecuteDurable: %v", err)
	}
	if result.HasFailures() {
		t.Fatalf("unexpected failures: %v", result.FailedResources())
	}
	if op.Status != model.OpSucceeded {
		t.Fatalf("operation status = %s, want succeeded", op.Status)
	}
	if task := op.TaskByResource("web"); task == nil || task.Status != model.TaskSucceeded {
		t.Fatalf("destroy task = %#v, want succeeded", task)
	}
	provider.mu.Lock()
	calls := append([]string(nil), provider.calls...)
	provider.mu.Unlock()
	if len(calls) != 2 || calls[0] != "stop:web" || calls[1] != "remove:web" {
		t.Fatalf("destroy calls = %v, want stop then remove", calls)
	}
}

func TestDurableExecutor_DeleteStopFailureMarksTaskFailed(t *testing.T) {
	provider := &lifecycleProvider{
		name: "docker", types: []compute.ResourceType{compute.ResContainer},
		stopErr: errors.New("container still running"),
	}
	coord := &recordingCoordinator{}
	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "id-web"
	state := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceID: rs.ID, ResourceType: compute.ResContainer,
		Provider: "docker", Op: InfraOpDelete,
	})

	result, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, state, model.OpTypeDestroy,
	)
	if err == nil {
		t.Fatal("ExecuteDurable returned nil for a stop failure")
	}
	if !result.HasFailures() {
		t.Fatal("execution result must retain stop failure details")
	}
	if op.Status != model.OpFailed {
		t.Fatalf("operation status = %s, want failed", op.Status)
	}
	task := op.TaskByResource("web")
	if task == nil || task.Status != model.TaskFailed {
		t.Fatalf("destroy task = %#v, want failed", task)
	}
	if !strings.Contains(task.Error, "stop for delete") || !strings.Contains(task.Error, "container still running") {
		t.Fatalf("task error = %q, want stop failure details", task.Error)
	}
	provider.mu.Lock()
	calls := append([]string(nil), provider.calls...)
	provider.mu.Unlock()
	if len(calls) != 1 || calls[0] != "stop:web" {
		t.Fatalf("destroy calls = %v, want stop only", calls)
	}
}

func TestDurableExecutor_UpdateTaskFailureStopsAndReturnsError(t *testing.T) {
	var createCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			createCalls.Add(1)
			return "id-" + n.Name, nil
		},
	}
	coord := &recordingCoordinator{
		updateFunc: func(ctx context.Context, lease OperationLease, taskID string, status model.TaskStatus, providerID, errMsg string) error {
			if status == model.TaskSucceeded {
				return errors.New("injected task persistence failure")
			}
			return nil
		},
	}
	plan := durableTestPlan(
		InfraAction{ResourceName: "db", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate},
		InfraAction{ResourceName: "api", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate, DependsOn: []string{"db"}},
	)

	_, _, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("db", "api"), model.OpTypeApply,
	)
	if err == nil || !strings.Contains(err.Error(), "injected task persistence failure") {
		t.Fatalf("error = %v, want injected persistence failure", err)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1 before persistence failure stops later work", createCalls.Load())
	}
	if coord.completeCalls != 0 {
		t.Fatalf("Complete called %d times after task persistence failure", coord.completeCalls)
	}
}

func TestDurableExecutor_CompleteFailureReturnsError(t *testing.T) {
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(ctx context.Context, n *compute.Node) (string, error) {
			return "id-web", nil
		},
	}
	coord := &recordingCoordinator{
		completeFunc: func(ctx context.Context, lease OperationLease, status model.OpStatus, errMsg string) error {
			return errors.New("injected completion failure")
		},
	}
	plan := durableTestPlan(InfraAction{
		ResourceName: "web", ResourceType: compute.ResContainer, Provider: "docker", Op: InfraOpCreate,
	})

	_, _, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, durableTestState("web"), model.OpTypeApply,
	)
	if err == nil || !strings.Contains(err.Error(), "injected completion failure") {
		t.Fatalf("error = %v, want injected completion failure", err)
	}
	if coord.completeCalls != 1 {
		t.Fatalf("Complete called %d times, want 1", coord.completeCalls)
	}
}
