package raft

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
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

func TestFSM_ReadMethods_ReturnDeepCopies(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))

	assertIsolated := func(label string, got *model.Operation) {
		t.Helper()
		if got == nil {
			t.Fatalf("%s: operation not found", label)
		}
		got.Status = model.OpSucceeded
		got.Tasks[0].Status = model.TaskSucceeded
		*got.AcceptedAt = time.Time{}
	}

	assertIsolated("GetOperation", fsm.GetOperation(op.ID))
	assertIsolated("GetOperationByIdempotencyKey", fsm.GetOperationByIdempotencyKey(op.IdempotencyKey))

	list := fsm.ListOperations("prod")
	if len(list) != 1 {
		t.Fatalf("ListOperations: expected 1 operation, got %d", len(list))
	}
	assertIsolated("ListOperations", &list[0])

	nonTerminal := fsm.NonTerminalOperations()
	if len(nonTerminal) != 1 {
		t.Fatalf("NonTerminalOperations: expected 1 operation, got %d", len(nonTerminal))
	}
	assertIsolated("NonTerminalOperations", &nonTerminal[0])

	got := fsm.GetOperation(op.ID)
	if got.Status != model.OpAccepted {
		t.Errorf("operation status was mutated through a read result: %s", got.Status)
	}
	if got.Tasks[0].Status != model.TaskPending {
		t.Errorf("task was mutated through a read result: %s", got.Tasks[0].Status)
	}
	if got.AcceptedAt == nil || got.AcceptedAt.IsZero() {
		t.Error("AcceptedAt was mutated through a read result")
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

func TestFSM_GetOperationByIdempotencyKey_RejectsAmbiguousClusterKey(t *testing.T) {
	fsm := NewOperationFSM()
	prod := model.NewOperationWithKey("prod", model.OpTypeApply, "rev1", "shared-key")
	staging := model.NewOperationWithKey("staging", model.OpTypeApply, "rev1", "shared-key")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *prod}))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *staging}))
	if prod.ID == staging.ID {
		t.Fatalf("test operations must have distinct IDs: %s", prod.ID)
	}

	if got := fsm.GetOperationByIdempotencyKey("shared-key"); got != nil {
		t.Fatalf("key-only lookup across clusters = %#v, want nil", got)
	}
	if got := fsm.GetOperationByClusterIdempotencyKey("prod", "shared-key"); got == nil || got.ID != prod.ID {
		t.Fatalf("prod cluster-scoped lookup = %#v, want %s", got, prod.ID)
	}
	if got := fsm.GetOperationByClusterIdempotencyKey("staging", "shared-key"); got == nil || got.ID != staging.ID {
		t.Fatalf("staging cluster-scoped lookup = %#v, want %s", got, staging.ID)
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

func TestFSM_CreateOperation_RejectsDuplicateID(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	duplicate := *op
	duplicate.IdempotencyKey = ""
	resp := applyCmd(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: duplicate}))
	if resp == nil {
		t.Fatal("expected duplicate operation ID to fail")
	}
	if _, ok := resp.(error); !ok {
		t.Fatalf("expected error, got %T: %v", resp, resp)
	}

	got := fsm.GetOperation(op.ID)
	if got == nil || got.IdempotencyKey != op.IdempotencyKey {
		t.Error("existing operation was modified by duplicate create")
	}
}

func TestFSM_Snapshot_IsDeepCopy(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskDispatched,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpRunning,
	}))

	s := snap.(*fsmSnapshot)
	if s.Operations[op.ID].Status != model.OpAccepted {
		t.Errorf("snapshot operation status changed after mutation: %s", s.Operations[op.ID].Status)
	}
	if s.Operations[op.ID].Tasks[0].Status != model.TaskPending {
		t.Errorf("snapshot task changed after mutation: %s", s.Operations[op.ID].Tasks[0].Status)
	}
	if s.Operations[op.ID].AcceptedAt == nil || s.Operations[op.ID].AcceptedAt.IsZero() {
		t.Error("snapshot AcceptedAt was not preserved")
	}

	snapshotOp := s.Operations[op.ID]
	snapshotCopy := snapshotOp.Clone()
	snapshotCopy.Tasks[0].Status = model.TaskFailed
	if s.Operations[op.ID].Tasks[0].Status != model.TaskPending {
		t.Error("snapshot task slice aliases the snapshot copy")
	}
}

func TestFSM_Restore_RejectsUnsupportedSchemaVersion(t *testing.T) {
	fsm := NewOperationFSM()
	err := fsm.Restore(io.NopCloser(bytes.NewBufferString(`{"schema_version":2,"operations":{},"active_ops":{}}`)))
	if err == nil {
		t.Fatal("expected unsupported schema version error")
	}
}

func TestFSM_Restore_RejectsMissingSchemaVersion(t *testing.T) {
	fsm := NewOperationFSM()
	err := fsm.Restore(io.NopCloser(bytes.NewBufferString(`{"operations":{},"active_ops":{}}`)))
	if err == nil {
		t.Fatal("expected missing schema version error")
	}
}

func TestFSM_Restore_RejectsMalformedJSON(t *testing.T) {
	fsm := NewOperationFSM()
	err := fsm.Restore(io.NopCloser(bytes.NewBufferString(`{"schema_version":1`)))
	if err == nil {
		t.Fatal("expected malformed JSON error")
	}
}

func TestFSM_Restore_RejectsMismatchedOperationKey(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	data, err := json.Marshal(fsmSnapshot{
		SchemaVersion: fsmSchemaVersion,
		Operations:    map[string]model.Operation{"wrong-key": *op},
		ActiveOps:     map[string]ActiveOp{},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	err = fsm.Restore(io.NopCloser(bytes.NewReader(data)))
	if err == nil {
		t.Fatal("expected mismatched operation key error")
	}
}

func TestFSM_Restore_RejectsDuplicateIdempotencyKeys(t *testing.T) {
	fsm := NewOperationFSM()
	op1 := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op2 := model.NewOperation("prod", model.OpTypeApply, "rev2")
	op2.IdempotencyKey = op1.IdempotencyKey
	data, err := json.Marshal(fsmSnapshot{
		SchemaVersion: fsmSchemaVersion,
		Operations: map[string]model.Operation{
			op1.ID: *op1,
			op2.ID: *op2,
		},
		ActiveOps: map[string]ActiveOp{},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	err = fsm.Restore(io.NopCloser(bytes.NewReader(data)))
	if err == nil {
		t.Fatal("expected duplicate idempotency key error")
	}
}

func TestFSM_Restore_RejectsInvalidTaskStatus(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	op.Tasks[0].Status = model.TaskStatus("bogus")
	data, err := json.Marshal(fsmSnapshot{
		SchemaVersion: fsmSchemaVersion,
		Operations:    map[string]model.Operation{op.ID: *op},
		ActiveOps:     map[string]ActiveOp{},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	err = fsm.Restore(io.NopCloser(bytes.NewReader(data)))
	if err == nil {
		t.Fatal("expected invalid task status error")
	}
}

func TestFSM_Restore_FailureLeavesExistingStateUntouched(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	err := fsm.Restore(io.NopCloser(bytes.NewBufferString(`{"schema_version":2}`)))
	if err == nil {
		t.Fatal("expected restore error")
	}
	if got := fsm.GetOperation(op.ID); got == nil {
		t.Fatal("failed restore modified the existing FSM state")
	}
}

func TestFSM_ConcurrentTaskUpdatesReadsAndSnapshotPersist(t *testing.T) {
	fsm := NewOperationFSM()
	const opCount = 25
	ops := make([]*model.Operation, 0, opCount)
	for i := 0; i < opCount; i++ {
		op := model.NewOperation("prod", model.OpTypeApply, fmt.Sprintf("rev-%d", i))
		op.AddTasks(model.NewTask("", "web", "create"))
		mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
		ops = append(ops, op)
	}

	apply := func(cmdType CmdType, payload interface{}) error {
		cmd, err := MakeCommand(cmdType, payload)
		if err != nil {
			return err
		}
		data, err := json.Marshal(cmd)
		if err != nil {
			return err
		}
		if resp := fsm.Apply(&hraft.Log{Data: data}); resp != nil {
			if err, ok := resp.(error); ok {
				return err
			}
		}
		return nil
	}

	start := make(chan struct{})
	done := make(chan struct{})
	errCh := make(chan error, 3)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		<-start
		for _, op := range ops {
			commands := []struct {
				type_   CmdType
				payload interface{}
			}{
				{CmdUpdateOperation, UpdateOperationPayload{OperationID: op.ID, Status: model.OpAccepted}},
				{CmdUpdateOperation, UpdateOperationPayload{OperationID: op.ID, Status: model.OpRunning}},
				{CmdUpdateTask, UpdateTaskPayload{OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskDispatched}},
				{CmdUpdateTask, UpdateTaskPayload{OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskRunning}},
				{CmdUpdateTask, UpdateTaskPayload{OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskSucceeded}},
				{CmdUpdateOperation, UpdateOperationPayload{OperationID: op.ID, Status: model.OpSucceeded}},
			}
			for _, cmd := range commands {
				if err := apply(cmd.type_, cmd.payload); err != nil {
					errCh <- err
					return
				}
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			op := ops[i%len(ops)]
			got := fsm.GetOperation(op.ID)
			_ = fsm.GetOperationByIdempotencyKey(op.IdempotencyKey)
			_ = fsm.ListOperations("prod")
			_ = fsm.NonTerminalOperations()
			if got != nil && len(got.Tasks) > 0 {
				got.Tasks[0].Status = model.TaskFailed
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for {
			select {
			case <-done:
				return
			default:
			}
			snap, err := fsm.Snapshot()
			if err != nil {
				errCh <- err
				return
			}
			var buf bytes.Buffer
			if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
				errCh <- err
				return
			}
		}
	}()

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent FSM operation: %v", err)
	}

	for _, op := range ops {
		got := fsm.GetOperation(op.ID)
		if got == nil || got.Status != model.OpSucceeded {
			t.Fatalf("final operation state for %s: %#v", op.ID, got)
		}
		if len(got.Tasks) != 1 || got.Tasks[0].Status != model.TaskSucceeded {
			t.Fatalf("final task state for %s: %#v", op.ID, got.Tasks)
		}
	}
}

func TestFSM_SnapshotPersistOutsideLock(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskDispatched,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpRunning,
	}))

	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	var decoded fsmSnapshot
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal persisted snapshot: %v", err)
	}
	if decoded.Operations[op.ID].Status != model.OpAccepted {
		t.Errorf("persisted snapshot observes later mutation: %s", decoded.Operations[op.ID].Status)
	}
	if decoded.Operations[op.ID].Tasks[0].Status != model.TaskPending {
		t.Errorf("persisted snapshot observes later task mutation: %s", decoded.Operations[op.ID].Tasks[0].Status)
	}
}

func TestFSM_Restore_RestoresValidSnapshot(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	if err := fsm.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore valid snapshot: %v", err)
	}
	got := fsm.GetOperation(op.ID)
	if got == nil {
		t.Fatal("operation missing after valid restore")
	}
	if got.ID == "" || len(got.Tasks) != 1 || got.Tasks[0].ID == "" {
		t.Errorf("restored operation malformed: %#v", got)
	}
}

func TestFSM_CreateOperation_RejectsInvalidOperationState(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(op *model.Operation)
	}{
		{
			name: "empty operation ID",
			mutate: func(op *model.Operation) {
				op.ID = ""
			},
		},
		{
			name: "unsupported schema version",
			mutate: func(op *model.Operation) {
				op.SchemaVersion = fsmSchemaVersion + 1
			},
		},
		{
			name: "invalid operation status",
			mutate: func(op *model.Operation) {
				op.Status = model.OpStatus("bogus")
			},
		},
		{
			name: "empty task ID",
			mutate: func(op *model.Operation) {
				op.Tasks[0].ID = ""
			},
		},
		{
			name: "duplicate task IDs",
			mutate: func(op *model.Operation) {
				op.Tasks[1].ID = op.Tasks[0].ID
			},
		},
		{
			name: "task belongs to another operation",
			mutate: func(op *model.Operation) {
				op.Tasks[0].OperationID = "another-op"
			},
		},
		{
			name: "invalid task status",
			mutate: func(op *model.Operation) {
				op.Tasks[0].Status = model.TaskStatus("bogus")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsm := NewOperationFSM()
			op := model.NewOperation("prod", model.OpTypeApply, "rev1")
			op.AddTasks(
				model.NewTask("", "web", "create"),
				model.NewTask("", "db", "create"),
			)
			tt.mutate(op)

			resp := applyCmd(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
			if _, ok := resp.(error); !ok {
				t.Fatalf("expected error, got %T: %v", resp, resp)
			}
			if ops := fsm.ListOperations("prod"); len(ops) != 0 {
				t.Fatalf("invalid operation was admitted: %#v", ops)
			}
			if got := fsm.GetOperationByIdempotencyKey(op.IdempotencyKey); got != nil {
				t.Fatalf("invalid operation populated idempotency index: %#v", got)
			}
		})
	}
}

func TestFSM_SetActiveOp_RejectsMissingIdentity(t *testing.T) {
	fsm := NewOperationFSM()
	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "op-1", FencingToken: 1,
	}))

	if resp := applyCmd(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "", OperationID: "op-2", FencingToken: 2,
	})); resp == nil {
		t.Fatal("expected empty cluster name error")
	}
	if resp := applyCmd(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: "", FencingToken: 2,
	})); resp == nil {
		t.Fatal("expected empty operation ID error")
	}

	active := fsm.GetActiveOp("prod")
	if active == nil || active.OperationID != "op-1" || active.FencingToken != 1 {
		t.Fatalf("invalid set_active_op mutated active operation: %#v", active)
	}
}

func TestFSM_CommandAdmission_SnapshotRestoreRoundTrip(t *testing.T) {
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(
		model.NewTask("", "web", "create"),
		model.NewTask("", "db", "create"),
	)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID, Status: model.OpAccepted,
	}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateTask, UpdateTaskPayload{
		OperationID: op.ID, TaskID: op.Tasks[0].ID, Status: model.TaskDispatched,
	}))
	mustApply(t, fsm, makeCmd(t, CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: op.ID, FencingToken: 7,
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

	got := restored.GetOperation(op.ID)
	if got == nil {
		t.Fatal("operation not found after restore")
	}
	if got.Status != model.OpAccepted {
		t.Errorf("operation status: got %s", got.Status)
	}
	if len(got.Tasks) != 2 {
		t.Fatalf("tasks: got %d", len(got.Tasks))
	}
	if got.Tasks[0].Status != model.TaskDispatched {
		t.Errorf("first task status: got %s", got.Tasks[0].Status)
	}
	if got.Tasks[1].Status != model.TaskPending {
		t.Errorf("second task status: got %s", got.Tasks[1].Status)
	}
	active := restored.GetActiveOp("prod")
	if active == nil || active.OperationID != op.ID || active.FencingToken != 7 {
		t.Errorf("active op after restore: %#v", active)
	}

	resp := mustApply(t, restored, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	result, ok := resp.(CreateOperationResult)
	if !ok {
		t.Fatalf("expected CreateOperationResult, got %T", resp)
	}
	if !result.Existing || result.OperationID != op.ID {
		t.Errorf("idempotency after restore: %#v", result)
	}
}

func TestFSM_NamedReferenceRecoveryMetadataSurvivesSnapshot(t *testing.T) {
	const sentinel = "HELIOS305-BUILD-9c4e28"
	redactor := secret.NewRedactor(sentinel)
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:named-ref-revision")
	op.SetRedactor(redactor)
	op.SetError("password=" + sentinel)
	task := model.NewTask(op.ID, "api", "create")
	task.SetRedactor(redactor)
	task.ProviderID = redactor.Redact("provider-" + sentinel)
	task.Error = redactor.Redact("token=" + sentinel)
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID,
		Status:      model.OpAccepted,
	}))

	record := model.RecoveryRecord{
		ClusterName: "prod",
		Errors:      []string{redactor.Redact("recovery failed " + sentinel)},
		RecoveredOperations: []model.RecoveryOperationRecord{{
			OperationID: op.ID,
			Action:      "resume",
			Reason:      redactor.Redact("reason " + sentinel),
			Error:       redactor.Redact("error " + sentinel),
		}},
	}
	record.SetRedactor(redactor)
	mustApply(t, fsm, makeCmd(t, CmdRecordRecovery, RecordRecoveryPayload{Record: record}))
	mustApply(t, fsm, makeCmd(t, CmdRecoverOperation, RecoverOperationStatusPayload{
		OperationID: op.ID,
		Status:      model.OpRunning,
		Error:       redactor.Redact("recovery error " + sentinel),
		Action:      "resume",
		Reason:      redactor.Redact("reason " + sentinel),
	}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&mockSink{buf: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	assertRaftNoSecretForms(t, buf.String(), sentinel)

	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("restore: %v", err)
	}
	got := restored.GetOperation(op.ID)
	if got == nil {
		t.Fatal("operation missing after restore")
	}
	if got.Revision != "sha256:named-ref-revision" {
		t.Fatalf("revision linkage = %q", got.Revision)
	}
	if got.Recovery == nil || got.Recovery.Action != "resume" {
		t.Fatalf("recovery metadata = %#v", got.Recovery)
	}
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal restored operation: %v", err)
	}
	assertRaftNoSecretForms(t, string(gotJSON), sentinel)
	history := restored.RecoveryHistory("prod")
	if len(history) != 1 {
		t.Fatalf("recovery history = %d", len(history))
	}
	historyJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatalf("marshal recovery history: %v", err)
	}
	assertRaftNoSecretForms(t, string(historyJSON), sentinel)
}

// mockSink implements raft.SnapshotSink for testing.
type mockSink struct {
	buf      *bytes.Buffer
	canceled bool
}

func (s *mockSink) Write(p []byte) (int, error) { return s.buf.Write(p) }
func (s *mockSink) Close() error                { return nil }
func (s *mockSink) ID() string                  { return "test" }
func (s *mockSink) Cancel() error               { s.canceled = true; return nil }
