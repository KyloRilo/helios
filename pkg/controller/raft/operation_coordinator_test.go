package raft

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func newTestOperationCoordinator(t *testing.T) (*OperationCoordinator, *RaftService) {
	t.Helper()
	svc, cleanup, err := NewLeaderRaftServiceForTest()
	if err != nil {
		t.Fatalf("NewLeaderRaftServiceForTest: %v", err)
	}
	t.Cleanup(cleanup)
	return NewOperationCoordinator(svc), svc
}

func TestOperationCoordinator_SubmitPersistsBeforeReturn(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))

	submitted, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if submitted.Existing {
		t.Fatal("new submission marked existing")
	}
	if submitted.Operation.Status != model.OpAccepted {
		t.Fatalf("status = %s, want accepted", submitted.Operation.Status)
	}
	if submitted.Lease.FencingToken == 0 {
		t.Fatal("submission did not allocate a fencing token")
	}

	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpAccepted {
		t.Fatalf("stored operation = %#v", stored)
	}
	active := svc.FSM().GetActiveOp("prod")
	if active == nil || active.OperationID != op.ID || active.FencingToken != submitted.Lease.FencingToken {
		t.Fatalf("active op = %#v", active)
	}
}

func TestOperationCoordinator_DuplicateReturnsOriginal(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))

	first, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	duplicate := model.NewOperation("prod", model.OpTypeApply, "rev1")
	duplicate.AddTasks(model.NewTask("", "web", "create"))
	second, err := coord.Submit(context.Background(), duplicate)
	if err != nil {
		t.Fatalf("duplicate Submit: %v", err)
	}
	if !second.Existing {
		t.Fatal("duplicate submission not marked existing")
	}
	if second.Operation.ID != first.Operation.ID {
		t.Fatalf("duplicate ID = %s, want %s", second.Operation.ID, first.Operation.ID)
	}
	if len(svc.FSM().ListOperations("prod")) != 1 {
		t.Fatalf("duplicate persisted an extra operation: %d", len(svc.FSM().ListOperations("prod")))
	}
}

func TestOperationCoordinator_ConflictingPayloadFails(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	first := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "request-1")
	if _, err := coord.Submit(context.Background(), first); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	conflicting := model.NewOperationWithKey("prod", model.OpTypeApply, "rev2", "request-1")
	_, err := coord.Submit(context.Background(), conflicting)
	if !errors.Is(err, infra.ErrIdempotencyConflict) {
		t.Fatalf("error = %v, want ErrIdempotencyConflict", err)
	}
	if got := svc.FSM().GetOperation(conflicting.ID); got != nil {
		t.Fatal("conflicting operation was persisted")
	}
}

func TestOperationCoordinator_FencedLifecycle(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	submitted, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	lease := submitted.Lease
	taskID := submitted.Operation.Tasks[0].ID

	if err := coord.Start(context.Background(), lease); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := coord.Validate(context.Background(), lease); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	for _, status := range []model.TaskStatus{model.TaskDispatched, model.TaskRunning, model.TaskSucceeded} {
		if err := coord.UpdateTask(context.Background(), lease, taskID, status, "provider-id", ""); err != nil {
			t.Fatalf("UpdateTask(%s): %v", status, err)
		}
	}
	if err := coord.Complete(context.Background(), lease, model.OpSucceeded, ""); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	stored := svc.FSM().GetOperation(op.ID)
	if stored.Status != model.OpSucceeded {
		t.Fatalf("status = %s, want succeeded", stored.Status)
	}
	if got := stored.TaskByID(taskID); got.Status != model.TaskSucceeded || got.ProviderID != "provider-id" {
		t.Fatalf("task = %#v", got)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("active op remained after completion: %#v", active)
	}
}

func TestOperationCoordinator_StaleLeaseCannotWrite(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	submitted, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	lease := submitted.Lease
	taskID := submitted.Operation.Tasks[0].ID
	if err := coord.Start(context.Background(), lease); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := coord.Clear(context.Background(), lease); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	if err := coord.Validate(context.Background(), lease); !errors.Is(err, infra.ErrStaleFencingToken) {
		t.Fatalf("Validate error = %v, want ErrStaleFencingToken", err)
	}
	if err := coord.UpdateTask(context.Background(), lease, taskID, model.TaskDispatched, "", ""); !errors.Is(err, infra.ErrStaleFencingToken) {
		t.Fatalf("UpdateTask error = %v, want ErrStaleFencingToken", err)
	}
	if err := coord.Complete(context.Background(), lease, model.OpSucceeded, ""); !errors.Is(err, infra.ErrStaleFencingToken) {
		t.Fatalf("Complete error = %v, want ErrStaleFencingToken", err)
	}
	if got := svc.FSM().GetOperation(op.ID); got.Status != model.OpRunning {
		t.Fatalf("stale writes changed operation status: %s", got.Status)
	}
}

func TestOperationCoordinator_AcquireAllocatesMonotonicToken(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	cmd, err := MakeCommand(CmdCreateOperation, CreateOperationPayload{Operation: *op})
	if err != nil {
		t.Fatalf("MakeCommand: %v", err)
	}
	if err := svc.ApplyCommand(cmd, coordinatorApplyTimeout); err != nil {
		t.Fatalf("ApplyCommand: %v", err)
	}

	first, err := coord.Acquire(context.Background(), "prod", op.ID)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	again, err := coord.Acquire(context.Background(), "prod", op.ID)
	if err != nil {
		t.Fatalf("Acquire again: %v", err)
	}
	if again.FencingToken != first.FencingToken {
		t.Fatalf("idempotent acquire changed token: %d -> %d", first.FencingToken, again.FencingToken)
	}
	if err := coord.Clear(context.Background(), *first); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	next, err := coord.Acquire(context.Background(), "prod", op.ID)
	if err != nil {
		t.Fatalf("Acquire after clear: %v", err)
	}
	if next.FencingToken <= first.FencingToken {
		t.Fatalf("token after re-acquire = %d, want > %d", next.FencingToken, first.FencingToken)
	}
}

func TestOperationCoordinator_ConcurrentDuplicateSubmission(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	base := model.NewOperation("prod", model.OpTypeApply, "rev1")
	base.AddTasks(model.NewTask("", "web", "create"))

	const callers = 12
	var wg sync.WaitGroup
	results := make([]*infra.SubmittedOperation, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			op := base.Clone()
			results[idx], errs[idx] = coord.Submit(context.Background(), op)
		}(i)
	}
	wg.Wait()

	var originalID string
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if i == 0 {
			originalID = results[i].Operation.ID
			continue
		}
		if results[i].Operation.ID != originalID {
			t.Fatalf("caller %d got operation %s, want %s", i, results[i].Operation.ID, originalID)
		}
	}
	if len(svc.FSM().ListOperations("prod")) != 1 {
		t.Fatalf("concurrent duplicates persisted %d operations", len(svc.FSM().ListOperations("prod")))
	}
}

type durableTestProvider struct {
	create func(context.Context, *compute.Node) (string, error)
}

func (p *durableTestProvider) Name() string { return "docker" }
func (p *durableTestProvider) SupportedTypes() []compute.ResourceType {
	return []compute.ResourceType{compute.ResContainer}
}
func (p *durableTestProvider) Supports(rt compute.ResourceType) bool {
	return rt == compute.ResContainer
}
func (p *durableTestProvider) Capabilities() []infra.ResourceCapability {
	return []infra.ResourceCapability{infra.DefaultCapabilities(compute.ResContainer)}
}
func (p *durableTestProvider) Create(ctx context.Context, n *compute.Node) (string, error) {
	return p.create(ctx, n)
}
func (p *durableTestProvider) Start(context.Context, *compute.Node) error { return nil }
func (p *durableTestProvider) Stop(context.Context, *compute.Node) error  { return nil }
func (p *durableTestProvider) Remove(context.Context, *compute.Node) error {
	return nil
}
func (p *durableTestProvider) Inspect(context.Context, *compute.Node) (*model.ObservedResource, error) {
	obs := model.NewFoundResource("test", "web", "docker", "id-web", "test")
	return &obs, nil
}
func (p *durableTestProvider) List(context.Context, compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func newRealDurableExecutor(provider infra.Provider) *infra.OperationExecutor {
	reg := infra.NewRegistry()
	_ = reg.Register(provider)
	return infra.NewOperationExecutor(infra.NewPlanExecutor(
		infra.NewResourceController(reg),
		infra.WithConcurrency(1),
	))
}

func durableAction(name string) infra.InfraAction {
	return infra.InfraAction{
		ResourceName: name,
		ResourceID:   model.ResourceID{Cluster: "prod", Name: name},
		ResourceType: compute.ResContainer,
		Provider:     "docker",
		Op:           infra.InfraOpCreate,
	}
}

func durablePlan(actions ...infra.InfraAction) *infra.InfraPlan {
	return &infra.InfraPlan{ClusterName: "prod", DesiredRev: "rev1", Actions: actions}
}

func durableState(names ...string) *model.ClusterResourceState {
	state := &model.ClusterResourceState{ClusterName: "prod"}
	for _, name := range names {
		state.Resources = append(state.Resources, *model.NewResourceState(
			model.ResourceID{Cluster: "prod", Name: name}, "docker", compute.ResContainer, "rev1",
		))
	}
	return state
}

type cancelAfterSubmitCoordinator struct {
	*OperationCoordinator
	cancel context.CancelFunc
	start  func(context.Context, infra.OperationLease) error
}

func (c *cancelAfterSubmitCoordinator) Submit(ctx context.Context, op *model.Operation) (*infra.SubmittedOperation, error) {
	submitted, err := c.OperationCoordinator.Submit(ctx, op)
	if err == nil {
		c.cancel()
	}
	return submitted, err
}

func (c *cancelAfterSubmitCoordinator) Start(ctx context.Context, lease infra.OperationLease) error {
	if c.start != nil {
		return c.start(ctx, lease)
	}
	return c.OperationCoordinator.Start(ctx, lease)
}

type failingStartCoordinator struct {
	*OperationCoordinator
	startErr    error
	completeErr error
}

func (c *failingStartCoordinator) Start(context.Context, infra.OperationLease) error {
	return c.startErr
}

func (c *failingStartCoordinator) Complete(ctx context.Context, lease infra.OperationLease, status model.OpStatus, errMsg string) error {
	if c.completeErr != nil {
		return c.completeErr
	}
	return c.OperationCoordinator.Complete(ctx, lease, status, errMsg)
}

func TestOperationCoordinator_CancelAfterSubmitCleansUpBeforeStart(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	ctx, cancel := context.WithCancel(context.Background())
	wrapped := &cancelAfterSubmitCoordinator{OperationCoordinator: coord, cancel: cancel}
	provider := &durableTestProvider{
		create: func(context.Context, *compute.Node) (string, error) {
			return "id-web", nil
		},
	}
	plan := durablePlan(durableAction("web"))

	result, op, err := newRealDurableExecutor(provider).ExecuteDurable(
		ctx, wrapped, plan, durableState("web"), model.OpTypeApply,
	)
	if !errors.Is(err, infra.ErrOperationInterrupted) {
		t.Fatalf("error = %v, want ErrOperationInterrupted", err)
	}
	if result == nil || !result.Interrupted {
		t.Fatalf("execution result = %#v, want interrupted", result)
	}
	if op == nil || op.Status != model.OpInterrupted {
		t.Fatalf("operation = %#v, want interrupted", op)
	}
	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpInterrupted {
		t.Fatalf("stored operation = %#v, want interrupted", stored)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("start cleanup left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after start cleanup: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}

func TestOperationCoordinator_StartFailureReleasesOwnership(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	wrapped := &failingStartCoordinator{
		OperationCoordinator: coord,
		startErr:             infra.ErrCoordinatorNotLeader,
		completeErr:          infra.ErrCoordinatorNotLeader,
	}
	provider := &durableTestProvider{
		create: func(context.Context, *compute.Node) (string, error) {
			return "id-web", nil
		},
	}
	plan := durablePlan(durableAction("web"))

	_, op, err := newRealDurableExecutor(provider).ExecuteDurable(
		context.Background(), wrapped, plan, durableState("web"), model.OpTypeApply,
	)
	if !errors.Is(err, infra.ErrCoordinatorNotLeader) {
		t.Fatalf("error = %v, want ErrCoordinatorNotLeader", err)
	}
	if op == nil || op.Status != model.OpAccepted {
		t.Fatalf("operation = %#v, want persisted accepted record", op)
	}
	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpAccepted {
		t.Fatalf("stored operation = %#v, want accepted for recovery", stored)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("start failure left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after start failure: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}

func TestOperationCoordinator_CanceledExecutionCommitsInterruptedAndReleasesOwnership(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	ctx, cancel := context.WithCancel(context.Background())
	provider := &durableTestProvider{
		create: func(ctx context.Context, n *compute.Node) (string, error) {
			cancel()
			return "id-" + n.Name, nil
		},
	}
	plan := durablePlan(
		durableAction("web"),
		infra.InfraAction{
			ResourceName: "api",
			ResourceID:   model.ResourceID{Cluster: "prod", Name: "api"},
			ResourceType: compute.ResContainer,
			Provider:     "docker",
			Op:           infra.InfraOpCreate,
			DependsOn:    []string{"web"},
		},
	)

	result, op, err := newRealDurableExecutor(provider).ExecuteDurable(
		ctx, coord, plan, durableState("web", "api"), model.OpTypeApply,
	)
	if !errors.Is(err, infra.ErrOperationInterrupted) {
		t.Fatalf("error = %v, want ErrOperationInterrupted", err)
	}
	if result == nil || !result.Interrupted {
		t.Fatalf("execution result = %#v, want interrupted", result)
	}
	if op == nil || op.Status != model.OpInterrupted {
		t.Fatalf("operation = %#v, want interrupted", op)
	}
	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpInterrupted {
		t.Fatalf("stored operation = %#v, want interrupted", stored)
	}
	webTask := stored.TaskByResource("web")
	if webTask == nil || webTask.Status != model.TaskSucceeded || webTask.ProviderID != "id-web" || webTask.Attempts != 1 {
		t.Fatalf("completed task = %#v, want succeeded id-web with one attempt", webTask)
	}
	if webTask.DispatchedAt == nil || webTask.StartedAt == nil || webTask.EndedAt == nil {
		t.Fatalf("completed task timestamps missing: %#v", webTask)
	}
	apiTask := stored.TaskByResource("api")
	if apiTask == nil || apiTask.Status != model.TaskPending || apiTask.Attempts != 0 {
		t.Fatalf("unscheduled task = %#v, want pending with no attempts", apiTask)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("interrupted completion left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after interrupted completion: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}

func TestOperationCoordinator_ProviderFailureCompletesAndAllowsFollowUp(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	provider := &durableTestProvider{
		create: func(context.Context, *compute.Node) (string, error) {
			return "", errors.New("provider exploded")
		},
	}
	plan := durablePlan(durableAction("web"))

	result, op, err := newRealDurableExecutor(provider).ExecuteDurable(
		context.Background(), coord, plan, durableState("web"), model.OpTypeApply,
	)
	if !errors.Is(err, infra.ErrOperationFailed) {
		t.Fatalf("error = %v, want ErrOperationFailed", err)
	}
	if result == nil || !result.HasFailures() {
		t.Fatalf("execution result = %#v, want provider failure", result)
	}
	if op == nil || op.Status != model.OpFailed {
		t.Fatalf("operation = %#v, want failed", op)
	}
	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpFailed {
		t.Fatalf("stored operation = %#v, want failed", stored)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("failed completion left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after provider failure: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}

func TestOperationCoordinator_ConcurrentDifferentSubmissionsSerialize(t *testing.T) {
	coord, _ := newTestOperationCoordinator(t)

	const callers = 12
	var wg sync.WaitGroup
	successes := make(chan *infra.SubmittedOperation, callers)
	failures := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			op := model.NewOperation("prod", model.OpTypeApply, string(rune('a'+idx)))
			submitted, err := coord.Submit(context.Background(), op)
			if err != nil {
				failures <- err
				return
			}
			successes <- submitted
		}(i)
	}
	wg.Wait()
	close(successes)
	close(failures)

	if len(successes) != 1 {
		t.Fatalf("successful submissions = %d, want exactly 1", len(successes))
	}
	for err := range failures {
		if !errors.Is(err, infra.ErrClusterBusy) {
			t.Fatalf("error = %v, want ErrClusterBusy", err)
		}
	}
}
