package raft

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestDurable_SubmitOperationPersistsAcceptedBeforeMutation(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))

	resp := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op}))
	submitted, ok := resp.(SubmitOperationResult)
	if !ok {
		t.Fatalf("expected SubmitOperationResult, got %T: %v", resp, resp)
	}
	if submitted.Existing {
		t.Fatal("new submission must not be marked existing")
	}
	if submitted.Operation.Status != model.OpAccepted {
		t.Fatalf("status = %s, want accepted", submitted.Operation.Status)
	}
	if submitted.Operation.FencingToken == 0 {
		t.Fatal("submit must allocate a fencing token")
	}
	if submitted.Operation.AcceptedAt == nil {
		t.Fatal("accepted operation must record AcceptedAt")
	}

	stored := fsm.GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpAccepted {
		t.Fatalf("operation was not persisted as accepted: %#v", stored)
	}
	active := fsm.GetActiveOp("prod")
	if active == nil || active.OperationID != op.ID || active.FencingToken != submitted.Operation.FencingToken {
		t.Fatalf("active op = %#v, want %s/%d", active, op.ID, submitted.Operation.FencingToken)
	}
	for _, task := range stored.Tasks {
		if task.FencingToken != submitted.Operation.FencingToken {
			t.Fatalf("task %s fencing token = %d, want %d", task.ID, task.FencingToken, submitted.Operation.FencingToken)
		}
	}
}

func TestDurable_SubmitOperationDuplicateReturnsOriginal(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	cmd := makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})

	first := mustApply(t, fsm, cmd).(SubmitOperationResult)
	second := mustApply(t, fsm, cmd).(SubmitOperationResult)

	if !second.Existing {
		t.Fatal("duplicate submission must be marked existing")
	}
	if second.Operation.ID != first.Operation.ID {
		t.Fatalf("duplicate returned %s, want original %s", second.Operation.ID, first.Operation.ID)
	}
	if second.Operation.FencingToken != first.Operation.FencingToken {
		t.Fatalf("duplicate token = %d, want %d", second.Operation.FencingToken, first.Operation.FencingToken)
	}
	if len(fsm.ListOperations("prod")) != 1 {
		t.Fatalf("duplicate created an extra operation: %d", len(fsm.ListOperations("prod")))
	}
}

func TestDurable_SubmitOperationIdempotencyConflict(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	first.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first}))

	conflicting := model.NewOperationWithKey("prod", model.OpTypeApply, "rev2", "shared-key")
	conflicting.AddTasks(model.NewTask("", "db", "create"))
	resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *conflicting}))

	if !errors.Is(respAsError(resp), ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", resp)
	}
	if fsm.GetOperation(conflicting.ID) != nil {
		t.Fatal("conflicting operation must not be persisted")
	}
}

func TestDurable_SubmitOperationIdempotencyConflictSameRevisionDifferentTasks(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	first.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first}))

	conflicting := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	conflicting.AddTasks(model.NewTask("", "db", "create"))
	resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *conflicting}))

	if !errors.Is(respAsError(resp), ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", resp)
	}
	if fsm.GetOperation(conflicting.ID) != nil {
		t.Fatal("conflicting same-revision operation must not be persisted")
	}
	if active := fsm.GetActiveOp("prod"); active == nil || active.OperationID != first.ID {
		t.Fatalf("original ownership changed on conflict: %#v", active)
	}
}

func TestDurable_SubmitOperationIdempotencyConflictSameResourceDifferentAction(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	first.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first}))

	conflicting := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	conflicting.AddTasks(model.NewTask("", "web", "delete"))
	resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *conflicting}))

	if !errors.Is(respAsError(resp), ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", resp)
	}
	if fsm.GetOperation(conflicting.ID) != nil {
		t.Fatal("conflicting operation must not be persisted")
	}
}

func TestDurable_IdempotencyKeysAreScopedByCluster(t *testing.T) {
	fsm := NewOperationFSM()
	prod := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	prod.AddTasks(model.NewTask("", "web", "create"))
	staging := model.NewOperationWithKey("staging", model.OpTypeApply, "rev1", "shared-key")
	staging.AddTasks(model.NewTask("", "web", "create"))

	prodResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *prod})).(SubmitOperationResult)
	stagingResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *staging})).(SubmitOperationResult)
	if prodResult.Existing || stagingResult.Existing {
		t.Fatal("same idempotency key in different clusters must be independent")
	}
	if prodResult.Operation.ID == stagingResult.Operation.ID {
		t.Fatal("different clusters must not share an operation")
	}
	if got := fsm.GetOperationByClusterIdempotencyKey("prod", "shared-key"); got == nil || got.ID != prod.ID {
		t.Fatalf("prod lookup = %#v, want %s", got, prod.ID)
	}
	if got := fsm.GetOperationByClusterIdempotencyKey("staging", "shared-key"); got == nil || got.ID != staging.ID {
		t.Fatalf("staging lookup = %#v, want %s", got, staging.ID)
	}
}

func TestDurable_SubmitOperationRejectsSecondClusterMutation(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first}))

	second := model.NewOperation("prod", model.OpTypeDestroy, "rev2")
	resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *second}))
	if !errors.Is(respAsError(resp), ErrClusterBusy) {
		t.Fatalf("expected ErrClusterBusy, got %v", resp)
	}
	if fsm.GetOperation(second.ID) != nil {
		t.Fatal("rejected operation must not be persisted")
	}
	active := fsm.GetActiveOp("prod")
	if active == nil || active.OperationID != first.ID {
		t.Fatalf("active ownership changed after rejection: %#v", active)
	}
}

func TestDurable_SubmitOperationAllowsIndependentClusters(t *testing.T) {
	fsm := NewOperationFSM()
	prod := model.NewOperation("prod", model.OpTypeApply, "rev1")
	staging := model.NewOperation("staging", model.OpTypeApply, "rev1")

	prodResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *prod})).(SubmitOperationResult)
	stagingResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *staging})).(SubmitOperationResult)

	if prodResult.Existing || stagingResult.Existing {
		t.Fatal("independent cluster submissions must both be accepted")
	}
	if prodResult.Operation.FencingToken != 1 || stagingResult.Operation.FencingToken != 1 {
		t.Fatalf("fencing generations must be per-cluster: prod=%d staging=%d",
			prodResult.Operation.FencingToken, stagingResult.Operation.FencingToken)
	}
}

func TestDurable_FencedUpdatesRejectLegacyUnfencedWriter(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken

	resp := applyCmd(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID,
		Status:      model.OpRunning,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken for unfenced write, got %v", resp)
	}

	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		ClusterName:  "prod",
		OperationID:  op.ID,
		FencingToken: token,
		Status:       model.OpRunning,
	}))
	if got := fsm.GetOperation(op.ID); got.Status != model.OpRunning {
		t.Fatalf("fenced update did not apply: %s", got.Status)
	}
}

func TestDurable_FencedTaskUpdatesRejectOldGeneration(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	taskID := submitted.Operation.Tasks[0].ID

	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token,
	}))

	resp := applyCmd(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		ClusterName:  "prod",
		OperationID:  op.ID,
		FencingToken: token - 1,
		TaskID:       taskID,
		Status:       model.TaskDispatched,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken, got %v", resp)
	}

	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		ClusterName:  "prod",
		OperationID:  op.ID,
		FencingToken: token,
		TaskID:       taskID,
		Status:       model.TaskDispatched,
	}))
	if got := fsm.GetOperation(op.ID).TaskByID(taskID); got.Status != model.TaskDispatched {
		t.Fatalf("task status = %s, want dispatched", got.Status)
	}
}

func TestDurable_CompleteOperationClearsOwnershipWithMatchingLease(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	lease := StartOperationPayload{ClusterName: "prod", OperationID: op.ID, FencingToken: submitted.Operation.FencingToken}
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, lease))

	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName:  lease.ClusterName,
		OperationID:  lease.OperationID,
		FencingToken: lease.FencingToken,
		Status:       model.OpSucceeded,
	}))

	if got := fsm.GetOperation(op.ID); got.Status != model.OpSucceeded {
		t.Fatalf("status = %s, want succeeded", got.Status)
	}
	if active := fsm.GetActiveOp("prod"); active != nil {
		t.Fatalf("terminal completion must clear active ownership: %#v", active)
	}
}

func TestDurable_CompleteOperationWrongLeaseLeavesStateUntouched(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token,
	}))

	resp := applyCmd(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName:  "prod",
		OperationID:  op.ID,
		FencingToken: token + 1,
		Status:       model.OpSucceeded,
	}))
	if resp == nil {
		t.Fatal("expected stale lease completion to fail")
	}
	if got := fsm.GetOperation(op.ID); got.Status != model.OpRunning {
		t.Fatalf("operation changed on rejected completion: %s", got.Status)
	}
	if active := fsm.GetActiveOp("prod"); active == nil || active.FencingToken != token {
		t.Fatalf("active ownership changed on rejected completion: %#v", active)
	}
}

func TestDurable_AcquireOperationAllocatesMonotonicGeneration(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	first := mustApply(t, fsm, makeCmd(t, CmdAcquireOperation, AcquireOperationPayload{
		ClusterName: "prod", OperationID: op.ID,
	})).(OperationLeaseResult)
	if first.FencingToken == 0 {
		t.Fatal("acquire must allocate a token")
	}

	again := mustApply(t, fsm, makeCmd(t, CmdAcquireOperation, AcquireOperationPayload{
		ClusterName: "prod", OperationID: op.ID,
	})).(OperationLeaseResult)
	if again.FencingToken != first.FencingToken {
		t.Fatalf("idempotent acquire changed token: %d -> %d", first.FencingToken, again.FencingToken)
	}

	mustApply(t, fsm, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: first.FencingToken,
	}))
	next := mustApply(t, fsm, makeCmd(t, CmdAcquireOperation, AcquireOperationPayload{
		ClusterName: "prod", OperationID: op.ID,
	})).(OperationLeaseResult)
	if next.FencingToken <= first.FencingToken {
		t.Fatalf("re-acquire token = %d, want > %d", next.FencingToken, first.FencingToken)
	}
}

func TestDurable_FencingGenerationSurvivesSnapshotRestore(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first})).(SubmitOperationResult)
	oldToken := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: first.ID, FencingToken: oldToken,
	}))
	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: first.ID, FencingToken: oldToken, Status: model.OpSucceeded,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}

	second := model.NewOperation("prod", model.OpTypeApply, "rev2")
	next := mustApply(t, restored, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *second})).(SubmitOperationResult)
	if next.Operation.FencingToken <= oldToken {
		t.Fatalf("token after restore = %d, want > %d", next.Operation.FencingToken, oldToken)
	}
}

func TestDurable_SnapshotRestorePreservesPerClusterGenerations(t *testing.T) {
	fsm := NewOperationFSM()
	prod := model.NewOperation("prod", model.OpTypeApply, "rev1")
	staging := model.NewOperation("staging", model.OpTypeApply, "rev1")
	prodResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *prod})).(SubmitOperationResult)
	stagingResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *staging})).(SubmitOperationResult)
	prodToken := prodResult.Operation.FencingToken
	stagingToken := stagingResult.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: prod.ID, FencingToken: prodToken,
	}))
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "staging", OperationID: staging.ID, FencingToken: stagingToken,
	}))
	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: prod.ID, FencingToken: prodToken, Status: model.OpSucceeded,
	}))
	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "staging", OperationID: staging.ID, FencingToken: stagingToken, Status: model.OpSucceeded,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if got := restored.CurrentFencingToken("prod"); got != prodToken {
		t.Fatalf("restored prod generation = %d, want %d", got, prodToken)
	}
	if got := restored.CurrentFencingToken("staging"); got != stagingToken {
		t.Fatalf("restored staging generation = %d, want %d", got, stagingToken)
	}

	prodNext := mustApply(t, restored, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{
		Operation: *model.NewOperation("prod", model.OpTypeApply, "rev2"),
	})).(SubmitOperationResult)
	if prodNext.Operation.FencingToken <= prodToken {
		t.Fatalf("prod token after restore = %d, want > %d", prodNext.Operation.FencingToken, prodToken)
	}
	if prodNext.Operation.FencingToken != prodToken+1 {
		t.Fatalf("prod token gap after restore = %d, want %d", prodNext.Operation.FencingToken, prodToken+1)
	}

	stagingNext := mustApply(t, restored, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{
		Operation: *model.NewOperation("staging", model.OpTypeApply, "rev2"),
	})).(SubmitOperationResult)
	if stagingNext.Operation.FencingToken != stagingToken+1 {
		t.Fatalf("staging token after restore = %d, want %d", stagingNext.Operation.FencingToken, stagingToken+1)
	}

	mustApply(t, restored, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: prodNext.Operation.ID, FencingToken: prodNext.Operation.FencingToken,
	}))
	mustApply(t, restored, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "staging", OperationID: stagingNext.Operation.ID, FencingToken: stagingNext.Operation.FencingToken,
	}))
	mustApply(t, restored, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: prodNext.Operation.ID, FencingToken: prodNext.Operation.FencingToken, Status: model.OpSucceeded,
	}))
	mustApply(t, restored, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "staging", OperationID: stagingNext.Operation.ID, FencingToken: stagingNext.Operation.FencingToken, Status: model.OpSucceeded,
	}))
	if active := restored.GetActiveOp("prod"); active != nil {
		t.Fatalf("prod ownership after completion = %#v", active)
	}
	if active := restored.GetActiveOp("staging"); active != nil {
		t.Fatalf("staging ownership after completion = %#v", active)
	}

	resp := applyCmd(t, restored, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "prod-reused", FencingToken: prodNext.Operation.FencingToken,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("prod equal-token SetActiveOp error = %v, want ErrStaleFencingToken", resp)
	}
	resp = applyCmd(t, restored, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "staging", OperationID: "staging-reused", FencingToken: stagingNext.Operation.FencingToken,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("staging equal-token SetActiveOp error = %v, want ErrStaleFencingToken", resp)
	}
}

func TestDurable_SnapshotRestorePreservesActiveOwnershipPerCluster(t *testing.T) {
	fsm := NewOperationFSM()
	prod := model.NewOperation("prod", model.OpTypeApply, "rev1")
	staging := model.NewOperation("staging", model.OpTypeApply, "rev1")
	prodResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *prod})).(SubmitOperationResult)
	stagingResult := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *staging})).(SubmitOperationResult)
	prodToken := prodResult.Operation.FencingToken
	stagingToken := stagingResult.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: prod.ID, FencingToken: prodToken,
	}))
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "staging", OperationID: staging.ID, FencingToken: stagingToken,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}

	prodActive := restored.GetActiveOp("prod")
	if prodActive == nil || prodActive.OperationID != prod.ID || prodActive.FencingToken != prodToken {
		t.Fatalf("restored prod active = %#v", prodActive)
	}
	stagingActive := restored.GetActiveOp("staging")
	if stagingActive == nil || stagingActive.OperationID != staging.ID || stagingActive.FencingToken != stagingToken {
		t.Fatalf("restored staging active = %#v", stagingActive)
	}

	mustApply(t, restored, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: prod.ID, FencingToken: prodToken,
	}))
	mustApply(t, restored, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "staging", OperationID: staging.ID, FencingToken: stagingToken,
	}))
	if active := restored.GetActiveOp("prod"); active != nil {
		t.Fatalf("prod clear after restore = %#v", active)
	}
	if active := restored.GetActiveOp("staging"); active != nil {
		t.Fatalf("staging clear after restore = %#v", active)
	}
}

func TestDurable_ConcurrentSubmitSameIdempotencyKey(t *testing.T) {
	fsm := NewOperationFSM()
	base := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "same-request")
	base.AddTasks(model.NewTask("", "web", "create"))

	const callers = 16
	var wg sync.WaitGroup
	results := make([]SubmitOperationResult, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			op := *base.Clone()
			op.ID = model.NewOperation("prod", model.OpTypeApply, "rev1").ID
			for i := range op.Tasks {
				op.Tasks[i].ID = model.NewTask(op.ID, op.Tasks[i].ResourceName, op.Tasks[i].Action).ID
				op.Tasks[i].OperationID = op.ID
			}
			resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: op}))
			if err := respAsError(resp); err != nil {
				errs[idx] = err
				return
			}
			results[idx] = resp.(SubmitOperationResult)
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
	if len(fsm.ListOperations("prod")) != 1 {
		t.Fatalf("concurrent duplicate submissions persisted %d operations", len(fsm.ListOperations("prod")))
	}
}

func TestDurable_ConcurrentDifferentSubmissionsSerialize(t *testing.T) {
	fsm := NewOperationFSM()
	const callers = 16

	var wg sync.WaitGroup
	successes := make(chan SubmitOperationResult, callers)
	busy := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			op := model.NewOperation("prod", model.OpTypeApply, "rev-"+string(rune('a'+idx)))
			resp := applyCmd(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op}))
			if err := respAsError(resp); err != nil {
				busy <- err
				return
			}
			successes <- resp.(SubmitOperationResult)
		}(i)
	}
	wg.Wait()
	close(successes)
	close(busy)

	if len(successes) != 1 {
		t.Fatalf("successful submissions = %d, want exactly 1", len(successes))
	}
	for err := range busy {
		if !errors.Is(err, ErrClusterBusy) {
			t.Fatalf("expected ErrClusterBusy, got %v", err)
		}
	}
}

func TestDurable_FailedCompletionReleasesOwnership(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token,
	}))

	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token, Status: model.OpFailed, Error: "boom",
	}))

	stored := fsm.GetOperation(op.ID)
	if stored.Status != model.OpFailed {
		t.Fatalf("status = %s, want failed", stored.Status)
	}
	if stored.Error != "boom" {
		t.Fatalf("error = %q, want boom", stored.Error)
	}
	if active := fsm.GetActiveOp("prod"); active != nil {
		t.Fatalf("failed completion must release ownership: %#v", active)
	}
	if got := fsm.CurrentFencingToken("prod"); got != token {
		t.Fatalf("current fencing token = %d, want %d", got, token)
	}

	second := model.NewOperation("prod", model.OpTypeApply, "rev2")
	next := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *second})).(SubmitOperationResult)
	if next.Existing {
		t.Fatal("new submission must not be marked existing")
	}
	if next.Operation.FencingToken <= token {
		t.Fatalf("follow-up token = %d, want > %d", next.Operation.FencingToken, token)
	}
}

func TestDurable_CompleteOperationRetryIsIdempotent(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token,
	}))
	complete := makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token, Status: model.OpSucceeded,
	})
	mustApply(t, fsm, complete)
	mustApply(t, fsm, complete)

	if got := fsm.GetOperation(op.ID); got.Status != model.OpSucceeded {
		t.Fatalf("status = %s, want succeeded", got.Status)
	}

	resp := applyCmd(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token + 1, Status: model.OpSucceeded,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("stale retry error = %v, want ErrStaleFencingToken", resp)
	}
}

func TestDurable_SetActiveOpRejectsPreviouslyUsedEqualToken(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: first.ID, FencingToken: token,
	}))
	if got := fsm.CurrentFencingToken("prod"); got != token {
		t.Fatalf("current token after clear = %d, want %d", got, token)
	}

	resp := applyCmd(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "next-op", FencingToken: token,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken, got %v", resp)
	}
	if active := fsm.GetActiveOp("prod"); active != nil {
		t.Fatalf("rejected SetActiveOp changed ownership: %#v", active)
	}

	next := mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "next-op", FencingToken: token + 1,
	}))
	if next != nil {
		t.Fatalf("SetActiveOp response = %v", next)
	}
	if active := fsm.GetActiveOp("prod"); active == nil || active.FencingToken != token+1 {
		t.Fatalf("active after newer token = %#v", active)
	}
}

func TestDurable_CurrentFencingTokenAfterClearAndRestore(t *testing.T) {
	fsm := NewOperationFSM()
	first := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *first})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: first.ID, FencingToken: token,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.CurrentFencingToken("prod"); got != token {
		t.Fatalf("restored current token = %d, want %d", got, token)
	}
	resp := applyCmd(t, restored, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "reused", FencingToken: token,
	}))
	if !errors.Is(respAsError(resp), ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken after restore, got %v", resp)
	}
}

func TestDurable_ActiveLeasesRetainGenerationAfterRestore(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	submitted := mustApply(t, fsm, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	token := submitted.Operation.FencingToken
	mustApply(t, fsm, makeCmd(t, CmdStartOperation, StartOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token,
	}))
	mustApply(t, fsm, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: token, Status: model.OpFailed,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.CurrentFencingToken("prod"); got != token {
		t.Fatalf("restored token after failed completion = %d, want %d", got, token)
	}
	second := model.NewOperation("prod", model.OpTypeApply, "rev2")
	next := mustApply(t, restored, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *second})).(SubmitOperationResult)
	if next.Operation.FencingToken <= token {
		t.Fatalf("post-restore token = %d, want > %d", next.Operation.FencingToken, token)
	}
}

func respAsError(resp interface{}) error {
	if resp == nil {
		return nil
	}
	err, _ := resp.(error)
	return err
}
