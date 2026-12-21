package raft

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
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
