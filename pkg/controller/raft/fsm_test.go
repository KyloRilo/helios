package raft

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	hraft "github.com/hashicorp/raft"
)

func applyCmd(t *testing.T, fsm *OperationFSM, cmd Command) interface{} {
	t.Helper()
	data, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("marshal command: %v", err)
	}
	return fsm.Apply(&hraft.Log{Data: data})
}

func mustApply(t *testing.T, fsm *OperationFSM, cmd Command) interface{} {
	t.Helper()
	resp := applyCmd(t, fsm, cmd)
	if err, ok := resp.(error); ok {
		t.Fatalf("apply failed: %v", err)
	}
	return resp
}

func makeCmd(t *testing.T, cmdType CmdType, payload interface{}) Command {
	t.Helper()
	cmd, err := MakeCommand(cmdType, payload)
	if err != nil {
		t.Fatalf("MakeCommand: %v", err)
	}
	return cmd
}

func TestFSM_CreateOperation(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:abc")

	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	got := fsm.GetOperation(op.ID)
	if got == nil {
		t.Fatal("operation not found after create")
	}
	if got.ClusterName != "prod" {
		t.Errorf("ClusterName: got %s", got.ClusterName)
	}
	if got.Status != model.OpPending {
		t.Errorf("Status: got %s", got.Status)
	}
}

func TestFSM_UpdateOperation(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID,
		Status:      model.OpAccepted,
	}))

	got := fsm.GetOperation(op.ID)
	if got.Status != model.OpAccepted {
		t.Errorf("expected accepted, got %s", got.Status)
	}
	if got.AcceptedAt == nil {
		t.Error("AcceptedAt should be set")
	}
}

func TestFSM_UpdateOperation_InvalidTransition(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	resp := applyCmd(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID,
		Status:      model.OpSucceeded, // invalid: pending → succeeded
	}))
	if resp == nil {
		t.Fatal("expected error for invalid transition")
	}
	if _, ok := resp.(error); !ok {
		t.Fatal("expected error response")
	}

	got := fsm.GetOperation(op.ID)
	if got.Status != model.OpPending {
		t.Errorf("status should not have changed, got %s", got.Status)
	}
}

func TestFSM_UpdateOperation_WithError(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpRunning,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpFailed, Error: "docker timeout",
	}))

	got := fsm.GetOperation(op.ID)
	if got.Status != model.OpFailed {
		t.Errorf("expected failed, got %s", got.Status)
	}
	if got.Error != "docker timeout" {
		t.Errorf("expected error 'docker timeout', got %q", got.Error)
	}
}

func TestFSM_UpdateTask(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	task := model.NewTask("", "web", "create")
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	taskID := op.Tasks[0].ID
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskDispatched,
	}))

	got := fsm.GetOperation(op.ID)
	gotTask := got.TaskByID(taskID)
	if gotTask.Status != model.TaskDispatched {
		t.Errorf("expected dispatched, got %s", gotTask.Status)
	}
}

func TestFSM_UpdateTask_WithProviderID(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	task := model.NewTask("", "web", "create")
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	taskID := op.Tasks[0].ID
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskDispatched,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskRunning,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskSucceeded,
		ProviderID: "container-abc123",
	}))

	got := fsm.GetOperation(op.ID)
	gotTask := got.TaskByID(taskID)
	if gotTask.ProviderID != "container-abc123" {
		t.Errorf("expected provider ID container-abc123, got %s", gotTask.ProviderID)
	}
}

func TestFSM_SetActiveOp(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))

	active := fsm.GetActiveOp("prod")
	if active == nil {
		t.Fatal("expected active op")
	}
	if active.OperationID != "op-1" {
		t.Errorf("expected op-1, got %s", active.OperationID)
	}
	if active.FencingToken != 1 {
		t.Errorf("expected token 1, got %d", active.FencingToken)
	}
}

func TestFSM_SetActiveOp_StaleFencingToken(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 5,
	}))

	resp := applyCmd(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-2", FencingToken: 3,
	}))
	if resp == nil {
		t.Fatal("expected error for stale fencing token")
	}

	active := fsm.GetActiveOp("prod")
	if active.OperationID != "op-1" {
		t.Errorf("active op should still be op-1, got %s", active.OperationID)
	}
}

func TestFSM_SetActiveOp_AdvancingToken(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))
	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-2", FencingToken: 2,
	}))

	active := fsm.GetActiveOp("prod")
	if active.OperationID != "op-2" {
		t.Errorf("expected op-2, got %s", active.OperationID)
	}
}

func TestFSM_ClearActiveOp(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))
	mustApply(t, fsm, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))

	if fsm.GetActiveOp("prod") != nil {
		t.Error("active op should be cleared")
	}
}

func TestFSM_ClearActiveOp_Mismatch(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))

	resp := applyCmd(t, fsm, makeCmd(t, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName: "prod", OperationID: "op-wrong", FencingToken: 1,
	}))
	if resp == nil {
		t.Fatal("expected error for mismatched clear")
	}

	if fsm.GetActiveOp("prod") == nil {
		t.Error("active op should not be cleared on mismatch")
	}
}

func TestFSM_IndependentClusters(t *testing.T) {
	fsm := NewOperationFSM()

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))
	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "staging", OperationID: "op-2", FencingToken: 1,
	}))

	prod := fsm.GetActiveOp("prod")
	staging := fsm.GetActiveOp("staging")
	if prod.OperationID != "op-1" {
		t.Errorf("prod: expected op-1, got %s", prod.OperationID)
	}
	if staging.OperationID != "op-2" {
		t.Errorf("staging: expected op-2, got %s", staging.OperationID)
	}
}

func TestFSM_ListOperations(t *testing.T) {
	fsm := NewOperationFSM()

	op1 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op2 := model.NewOperation("prod", model.OpTypeApply, "rev2")
	op3 := model.NewOperation("staging", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op1}))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op3}))

	prodOps := fsm.ListOperations("prod")
	if len(prodOps) != 2 {
		t.Errorf("expected 2 prod ops, got %d", len(prodOps))
	}
	stagingOps := fsm.ListOperations("staging")
	if len(stagingOps) != 1 {
		t.Errorf("expected 1 staging op, got %d", len(stagingOps))
	}
}

func TestFSM_NonTerminalOperations(t *testing.T) {
	fsm := NewOperationFSM()

	op1 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op2 := model.NewOperation("prod", model.OpTypeApply, "rev2")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op1}))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))

	// Terminate op1
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op1.ID, Status: model.OpRejected,
	}))

	nonTerminal := fsm.NonTerminalOperations()
	if len(nonTerminal) != 1 {
		t.Fatalf("expected 1 non-terminal op, got %d", len(nonTerminal))
	}
	if nonTerminal[0].ID != op2.ID {
		t.Errorf("expected op2, got %s", nonTerminal[0].ID)
	}
}

func TestFSM_CurrentFencingToken(t *testing.T) {
	fsm := NewOperationFSM()

	if fsm.CurrentFencingToken("prod") != 0 {
		t.Error("expected 0 for unknown cluster")
	}

	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 42,
	}))

	if fsm.CurrentFencingToken("prod") != 42 {
		t.Errorf("expected 42, got %d", fsm.CurrentFencingToken("prod"))
	}
}

func TestFSM_SnapshotRestore(t *testing.T) {
	fsm := NewOperationFSM()

	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	task := model.NewTask("", "web", "create")
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))
	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: 5,
	}))

	// Snapshot
	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	var buf bytes.Buffer
	sink := &mockSink{buf: &buf}
	if err := snap.Persist(sink); err != nil {
		t.Fatalf("persist: %v", err)
	}

	// Restore into a new FSM
	fsm2 := NewOperationFSM()
	if err := fsm2.Restore(io.NopCloser(&buf)); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := fsm2.GetOperation(op.ID)
	if got == nil {
		t.Fatal("operation not found after restore")
	}
	if got.Status != model.OpAccepted {
		t.Errorf("expected accepted, got %s", got.Status)
	}
	if len(got.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(got.Tasks))
	}

	active := fsm2.GetActiveOp("prod")
	if active == nil {
		t.Fatal("active op not found after restore")
	}
	if active.FencingToken != 5 {
		t.Errorf("expected fencing token 5, got %d", active.FencingToken)
	}
}

func TestFSM_GetOperation_ReturnsClone(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	got := fsm.GetOperation(op.ID)
	got.Status = model.OpSucceeded // mutate the clone

	original := fsm.GetOperation(op.ID)
	if original.Status != model.OpPending {
		t.Error("mutation of returned clone affected FSM state")
	}
}

func TestFSM_UnknownCommand(t *testing.T) {
	fsm := NewOperationFSM()
	data, _ := json.Marshal(Command{Type: "bogus", Payload: nil})
	resp := fsm.Apply(&hraft.Log{Data: data})
	if resp == nil {
		t.Fatal("expected error for unknown command")
	}
}

func TestFSM_OperationNotFound(t *testing.T) {
	fsm := NewOperationFSM()
	resp := applyCmd(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: "nonexistent", Status: model.OpAccepted,
	}))
	if resp == nil {
		t.Fatal("expected error for nonexistent operation")
	}
}

func TestFSM_CreateOperation_IdempotencyDedup(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:abc")

	resp1 := mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	result1, ok := resp1.(CreateOperationResult)
	if !ok {
		t.Fatalf("expected CreateOperationResult, got %T", resp1)
	}
	if result1.Existing {
		t.Error("first create should not be existing")
	}
	if result1.OperationID != op.ID {
		t.Errorf("expected %s, got %s", op.ID, result1.OperationID)
	}

	// Duplicate submission — same idempotency key and payload
	op2 := model.NewOperation("prod", model.OpTypeApply, "sha256:abc")
	op2.IdempotencyKey = op.IdempotencyKey // same key
	resp2 := mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))
	result2, ok := resp2.(CreateOperationResult)
	if !ok {
		t.Fatalf("expected CreateOperationResult, got %T", resp2)
	}
	if !result2.Existing {
		t.Error("duplicate should return existing")
	}
	if result2.OperationID != op.ID {
		t.Errorf("duplicate should return original ID %s, got %s", op.ID, result2.OperationID)
	}

	// Only one operation should exist
	ops := fsm.ListOperations("prod")
	if len(ops) != 1 {
		t.Errorf("expected 1 operation, got %d", len(ops))
	}
}

func TestFSM_CreateOperation_IdempotencyConflict(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:abc")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	// Different payload with same key — conflict
	op2 := model.NewOperation("prod", model.OpTypeApply, "sha256:different")
	op2.IdempotencyKey = op.IdempotencyKey // force same key but different revision
	resp := applyCmd(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))
	if resp == nil {
		t.Fatal("expected error for idempotency conflict")
	}
	if _, ok := resp.(error); !ok {
		t.Fatalf("expected error, got %T: %v", resp, resp)
	}
}

func TestFSM_CreateOperation_NoKeyNoDedupe(t *testing.T) {
	fsm := NewOperationFSM()
	op1 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op1.IdempotencyKey = "" // no key
	op2 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op2.IdempotencyKey = "" // no key

	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op1}))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))

	ops := fsm.ListOperations("prod")
	if len(ops) != 2 {
		t.Errorf("both ops should be created when no idempotency key; got %d", len(ops))
	}
}

func TestFSM_GetOperationByIdempotencyKey(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	got := fsm.GetOperationByIdempotencyKey(op.IdempotencyKey)
	if got == nil {
		t.Fatal("expected to find operation by idempotency key")
	}
	if got.ID != op.ID {
		t.Errorf("expected ID %s, got %s", op.ID, got.ID)
	}

	if fsm.GetOperationByIdempotencyKey("nonexistent") != nil {
		t.Error("expected nil for unknown key")
	}
}

func TestFSM_IdempotencyIndex_SurvivesSnapshotRestore(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	sink := &mockSink{buf: &buf}
	if err := snap.Persist(sink); err != nil {
		t.Fatalf("persist: %v", err)
	}

	fsm2 := NewOperationFSM()
	if err := fsm2.Restore(io.NopCloser(&buf)); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// Duplicate after restore should still dedup
	op2 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op2.IdempotencyKey = op.IdempotencyKey
	resp := mustApply(t, fsm2, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op2}))
	result, ok := resp.(CreateOperationResult)
	if !ok {
		t.Fatalf("expected CreateOperationResult, got %T", resp)
	}
	if !result.Existing {
		t.Error("duplicate after restore should return existing")
	}
	if result.OperationID != op.ID {
		t.Errorf("expected original ID %s, got %s", op.ID, result.OperationID)
	}
}

func TestFSM_CallerSuppliedIdempotencyKey(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "custom-key-123")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	got := fsm.GetOperationByIdempotencyKey("custom-key-123")
	if got == nil {
		t.Fatal("expected to find operation by custom key")
	}
	if got.ID != op.ID {
		t.Errorf("expected ID %s, got %s", op.ID, got.ID)
	}
}

func TestIdempotencyKeyFor_Deterministic(t *testing.T) {
	k1 := model.IdempotencyKeyFor("prod", model.OpTypeApply, "rev1")
	k2 := model.IdempotencyKeyFor("prod", model.OpTypeApply, "rev1")
	if k1 != k2 {
		t.Errorf("same inputs should produce same key: %s vs %s", k1, k2)
	}
}

func TestFSM_DuplicateTerminalTaskUpdate_IsNoop(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	task := model.NewTask("", "web", "create")
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	taskID := op.Tasks[0].ID
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskDispatched,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskRunning,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskSucceeded,
	}))

	// Duplicate terminal update should be a no-op, not an error
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: taskID, Status: model.TaskSucceeded,
	}))

	got := fsm.GetOperation(op.ID)
	gotTask := got.TaskByID(taskID)
	if gotTask.Status != model.TaskSucceeded {
		t.Errorf("expected succeeded, got %s", gotTask.Status)
	}
}

func TestFSM_DuplicateTerminalOpUpdate_IsNoop(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpRejected,
	}))

	// Duplicate terminal update should be a no-op
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpRejected,
	}))

	got := fsm.GetOperation(op.ID)
	if got.Status != model.OpRejected {
		t.Errorf("expected rejected, got %s", got.Status)
	}
}

func TestIdempotencyKeyFor_DifferentInputs(t *testing.T) {
	k1 := model.IdempotencyKeyFor("prod", model.OpTypeApply, "rev1")
	k2 := model.IdempotencyKeyFor("staging", model.OpTypeApply, "rev1")
	k3 := model.IdempotencyKeyFor("prod", model.OpTypeDestroy, "rev1")
	k4 := model.IdempotencyKeyFor("prod", model.OpTypeApply, "rev2")

	keys := []string{k1, k2, k3, k4}
	seen := make(map[string]bool)
	for _, k := range keys {
		if seen[k] {
			t.Errorf("duplicate key: %s", k)
		}
		seen[k] = true
	}
}

// mockSink implements raft.SnapshotSink for testing.
type mockSink struct {
	buf      *bytes.Buffer
	canceled bool
}

func (s *mockSink) Write(p []byte) (int, error) { return s.buf.Write(p) }
func (s *mockSink) Close() error                 { return nil }
func (s *mockSink) ID() string                   { return "test" }
func (s *mockSink) Cancel() error                { s.canceled = true; return nil }
