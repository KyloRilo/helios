package raft

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sync"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/raft"
)

const fsmSchemaVersion = 1

// CmdType identifies a Raft log entry kind.
type CmdType string

const (
	CmdCreateOperation CmdType = "create_operation"
	CmdUpdateOperation CmdType = "update_operation"
	CmdUpdateTask      CmdType = "update_task"
	CmdSetActiveOp     CmdType = "set_active_op"
	CmdClearActiveOp   CmdType = "clear_active_op"
)

// Command is the envelope written to the Raft log.
type Command struct {
	Type    CmdType         `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type CreateOperationPayload struct {
	Operation model.Operation `json:"operation"`
}

type UpdateOperationPayload struct {
	OperationID string         `json:"operation_id"`
	Status      model.OpStatus `json:"status"`
	Error       string         `json:"error,omitempty"`
}

type UpdateTaskPayload struct {
	OperationID string           `json:"operation_id"`
	TaskID      string           `json:"task_id"`
	Status      model.TaskStatus `json:"status"`
	Error       string           `json:"error,omitempty"`
	ProviderID  string           `json:"provider_id,omitempty"`
}

type SetActiveOpPayload struct {
	ClusterName  string `json:"cluster_name"`
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

type ClearActiveOpPayload struct {
	ClusterName  string `json:"cluster_name"`
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

// ActiveOp tracks which operation owns a cluster and the current fencing generation.
type ActiveOp struct {
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

// CreateOperationResult is returned by CmdCreateOperation. If the operation
// was deduplicated against an existing one, Existing is true and OperationID
// refers to the original.
type CreateOperationResult struct {
	OperationID string `json:"operation_id"`
	Existing    bool   `json:"existing"`
}

// fsmSnapshot is the serializable state of the FSM.
type fsmSnapshot struct {
	SchemaVersion int                        `json:"schema_version"`
	Operations    map[string]model.Operation `json:"operations"`
	ActiveOps     map[string]ActiveOp        `json:"active_ops"`
}

// OperationFSM stores operation records replicated through Raft.
type OperationFSM struct {
	mtx            sync.RWMutex
	operations     map[string]*model.Operation // keyed by operation ID
	activeOps      map[string]*ActiveOp        // keyed by cluster name
	idempotencyIdx map[string]string           // idempotency key → operation ID
}

func NewOperationFSM() *OperationFSM {
	return &OperationFSM{
		operations:     make(map[string]*model.Operation),
		activeOps:      make(map[string]*ActiveOp),
		idempotencyIdx: make(map[string]string),
	}
}

func (f *OperationFSM) Apply(rlog *raft.Log) interface{} {
	var cmd Command
	if err := json.Unmarshal(rlog.Data, &cmd); err != nil {
		log.Printf("OperationFSM.Apply: unmarshal command: %v", err)
		return fmt.Errorf("unmarshal command: %w", err)
	}

	f.mtx.Lock()
	defer f.mtx.Unlock()

	switch cmd.Type {
	case CmdCreateOperation:
		return f.applyCreateOperation(cmd.Payload)
	case CmdUpdateOperation:
		return f.applyUpdateOperation(cmd.Payload)
	case CmdUpdateTask:
		return f.applyUpdateTask(cmd.Payload)
	case CmdSetActiveOp:
		return f.applySetActiveOp(cmd.Payload)
	case CmdClearActiveOp:
		return f.applyClearActiveOp(cmd.Payload)
	default:
		return fmt.Errorf("unknown command type: %s", cmd.Type)
	}
}

func (f *OperationFSM) applyCreateOperation(data json.RawMessage) interface{} {
	var p CreateOperationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal create_operation: %w", err)
	}
	op := p.Operation
	if err := validateOperationState(&op); err != nil {
		return fmt.Errorf("create_operation: %w", err)
	}

	if op.IdempotencyKey != "" {
		if existingID, ok := f.idempotencyIdx[op.IdempotencyKey]; ok {
			existing := f.operations[existingID]
			if existing != nil {
				if existing.PayloadFingerprint() != op.PayloadFingerprint() {
					return fmt.Errorf("idempotency conflict: key %s already used by operation %s with different payload", op.IdempotencyKey, existingID)
				}
				return CreateOperationResult{OperationID: existingID, Existing: true}
			}
		}
	}

	if _, exists := f.operations[op.ID]; exists {
		return fmt.Errorf("operation ID already exists: %s", op.ID)
	}

	if op.IdempotencyKey != "" {
		f.idempotencyIdx[op.IdempotencyKey] = op.ID
	}

	clone := op.Clone()
	f.operations[clone.ID] = clone
	return CreateOperationResult{OperationID: clone.ID, Existing: false}
}

func (f *OperationFSM) applyUpdateOperation(data json.RawMessage) interface{} {
	var p UpdateOperationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal update_operation: %w", err)
	}
	op, ok := f.operations[p.OperationID]
	if !ok {
		return fmt.Errorf("operation %s not found", p.OperationID)
	}
	// Idempotent: duplicate status update on a terminal operation is a no-op.
	if op.Status == p.Status && op.Status.IsTerminal() {
		return nil
	}
	if err := op.Transition(p.Status); err != nil {
		return err
	}
	if p.Error != "" {
		op.SetError(p.Error)
	}
	return nil
}

func (f *OperationFSM) applyUpdateTask(data json.RawMessage) interface{} {
	var p UpdateTaskPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal update_task: %w", err)
	}
	op, ok := f.operations[p.OperationID]
	if !ok {
		return fmt.Errorf("operation %s not found", p.OperationID)
	}
	task := op.TaskByID(p.TaskID)
	if task == nil {
		return fmt.Errorf("task %s not found in operation %s", p.TaskID, p.OperationID)
	}
	// Idempotent: duplicate status update on a terminal task is a no-op.
	if task.Status == p.Status && task.Status.IsTerminal() {
		return nil
	}
	if err := task.Transition(p.Status); err != nil {
		return err
	}
	if p.Error != "" {
		task.SetError(p.Error)
	}
	if p.ProviderID != "" {
		task.ProviderID = p.ProviderID
	}
	return nil
}

func (f *OperationFSM) applySetActiveOp(data json.RawMessage) interface{} {
	var p SetActiveOpPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal set_active_op: %w", err)
	}
	if err := validateActiveOp(p.ClusterName, p.OperationID); err != nil {
		return fmt.Errorf("set_active_op: %w", err)
	}
	current := f.activeOps[p.ClusterName]
	if current != nil && current.FencingToken >= p.FencingToken {
		return fmt.Errorf("stale fencing token: current %d >= proposed %d", current.FencingToken, p.FencingToken)
	}
	f.activeOps[p.ClusterName] = &ActiveOp{
		OperationID:  p.OperationID,
		FencingToken: p.FencingToken,
	}
	return nil
}

func (f *OperationFSM) applyClearActiveOp(data json.RawMessage) interface{} {
	var p ClearActiveOpPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal clear_active_op: %w", err)
	}
	current := f.activeOps[p.ClusterName]
	if current == nil {
		return nil
	}
	if current.FencingToken != p.FencingToken || current.OperationID != p.OperationID {
		return fmt.Errorf("active op mismatch: expected %s/%d, got %s/%d",
			p.OperationID, p.FencingToken, current.OperationID, current.FencingToken)
	}
	delete(f.activeOps, p.ClusterName)
	return nil
}

// --- Snapshot / Restore ---

func (f *OperationFSM) Snapshot() (raft.FSMSnapshot, error) {
	f.mtx.RLock()
	defer f.mtx.RUnlock()

	snap := &fsmSnapshot{
		SchemaVersion: fsmSchemaVersion,
		Operations:    make(map[string]model.Operation, len(f.operations)),
		ActiveOps:     make(map[string]ActiveOp, len(f.activeOps)),
	}
	for k, v := range f.operations {
		snap.Operations[k] = *v.Clone()
	}
	for k, v := range f.activeOps {
		snap.ActiveOps[k] = *v
	}
	return snap, nil
}

func (f *OperationFSM) Restore(r io.ReadCloser) error {
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("OperationFSM.Restore: read: %w", err)
	}

	var snap fsmSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("OperationFSM.Restore: unmarshal: %w", err)
	}
	if snap.SchemaVersion != fsmSchemaVersion {
		return fmt.Errorf("OperationFSM.Restore: unsupported schema version %d (supported: %d)", snap.SchemaVersion, fsmSchemaVersion)
	}

	operations := make(map[string]*model.Operation, len(snap.Operations))
	idempotencyIdx := make(map[string]string, len(snap.Operations))
	for key, op := range snap.Operations {
		if err := validateSnapshotOperation(key, &op); err != nil {
			return fmt.Errorf("OperationFSM.Restore: %w", err)
		}
		if _, exists := operations[op.ID]; exists {
			return fmt.Errorf("OperationFSM.Restore: duplicate operation ID %q", op.ID)
		}
		operations[op.ID] = op.Clone()
		if op.IdempotencyKey != "" {
			if existingID, exists := idempotencyIdx[op.IdempotencyKey]; exists && existingID != op.ID {
				return fmt.Errorf("OperationFSM.Restore: idempotency key %q maps to both %q and %q", op.IdempotencyKey, existingID, op.ID)
			}
			idempotencyIdx[op.IdempotencyKey] = op.ID
		}
	}

	activeOps := make(map[string]*ActiveOp, len(snap.ActiveOps))
	for clusterName, active := range snap.ActiveOps {
		if err := validateActiveOp(clusterName, active.OperationID); err != nil {
			return fmt.Errorf("OperationFSM.Restore: %w", err)
		}
		clone := active
		activeOps[clusterName] = &clone
	}

	f.mtx.Lock()
	defer f.mtx.Unlock()

	f.operations = operations
	f.idempotencyIdx = idempotencyIdx
	f.activeOps = activeOps
	return nil
}

func validateSnapshotOperation(key string, op *model.Operation) error {
	if key == "" || op.ID == "" {
		return fmt.Errorf("operation has empty ID")
	}
	if key != op.ID {
		return fmt.Errorf("operation map key %q does not match operation ID %q", key, op.ID)
	}
	return validateOperationState(op)
}

func validateOperationState(op *model.Operation) error {
	if op.ID == "" {
		return fmt.Errorf("operation has empty ID")
	}
	if op.SchemaVersion > fsmSchemaVersion {
		return fmt.Errorf("operation %q has unsupported schema version %d", op.ID, op.SchemaVersion)
	}
	if !validOpStatus(op.Status) {
		return fmt.Errorf("operation %q has invalid status %q", op.ID, op.Status)
	}

	taskIDs := make(map[string]struct{}, len(op.Tasks))
	for _, task := range op.Tasks {
		if task.ID == "" {
			return fmt.Errorf("operation %q has a task with empty ID", op.ID)
		}
		if _, exists := taskIDs[task.ID]; exists {
			return fmt.Errorf("operation %q has duplicate task ID %q", op.ID, task.ID)
		}
		taskIDs[task.ID] = struct{}{}
		if task.OperationID != "" && task.OperationID != op.ID {
			return fmt.Errorf("task %q belongs to operation %q, not %q", task.ID, task.OperationID, op.ID)
		}
		if !validTaskStatus(task.Status) {
			return fmt.Errorf("task %q has invalid status %q", task.ID, task.Status)
		}
	}
	return nil
}

func validateActiveOp(clusterName, operationID string) error {
	if clusterName == "" {
		return fmt.Errorf("active op has empty cluster name")
	}
	if operationID == "" {
		return fmt.Errorf("active op for cluster %q has empty operation ID", clusterName)
	}
	return nil
}

func validOpStatus(status model.OpStatus) bool {
	switch status {
	case model.OpPending, model.OpAccepted, model.OpRunning, model.OpSucceeded,
		model.OpFailed, model.OpInterrupted, model.OpNeedsIntervention,
		model.OpRejected, model.OpSuperseded:
		return true
	default:
		return false
	}
}

func validTaskStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskPending, model.TaskDispatched, model.TaskRunning,
		model.TaskSucceeded, model.TaskFailed, model.TaskUnknown, model.TaskSkipped:
		return true
	default:
		return false
	}
}

// Persist implements raft.FSMSnapshot.
func (s *fsmSnapshot) Persist(sink raft.SnapshotSink) error {
	data, err := json.Marshal(s)
	if err != nil {
		sink.Cancel()
		return fmt.Errorf("fsmSnapshot.Persist: marshal: %w", err)
	}
	if _, err := sink.Write(data); err != nil {
		sink.Cancel()
		return fmt.Errorf("fsmSnapshot.Persist: write: %w", err)
	}
	return sink.Close()
}

// Release implements raft.FSMSnapshot.
func (s *fsmSnapshot) Release() {}

// --- Read queries (not through Raft log) ---

func (f *OperationFSM) GetOperation(id string) *model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	op := f.operations[id]
	if op == nil {
		return nil
	}
	return op.Clone()
}

func (f *OperationFSM) GetOperationByIdempotencyKey(key string) *model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	opID, ok := f.idempotencyIdx[key]
	if !ok {
		return nil
	}
	op := f.operations[opID]
	if op == nil {
		return nil
	}
	return op.Clone()
}

func (f *OperationFSM) GetActiveOp(clusterName string) *ActiveOp {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	a := f.activeOps[clusterName]
	if a == nil {
		return nil
	}
	clone := *a
	return &clone
}

func (f *OperationFSM) ListOperations(clusterName string) []model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	var result []model.Operation
	for _, op := range f.operations {
		if op.ClusterName == clusterName {
			result = append(result, *op.Clone())
		}
	}
	return result
}

func (f *OperationFSM) NonTerminalOperations() []model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	var result []model.Operation
	for _, op := range f.operations {
		if !op.Status.IsTerminal() {
			result = append(result, *op.Clone())
		}
	}
	return result
}

func (f *OperationFSM) CurrentFencingToken(clusterName string) uint64 {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	a := f.activeOps[clusterName]
	if a == nil {
		return 0
	}
	return a.FencingToken
}
