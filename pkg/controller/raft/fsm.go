package raft

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/raft"
)

const fsmSchemaVersion = 1

// CmdType identifies a Raft log entry kind.
type CmdType string

const (
	CmdCreateOperation         CmdType = "create_operation"
	CmdSubmitOperation         CmdType = "submit_operation"
	CmdAcquireOperation        CmdType = "acquire_operation"
	CmdStartOperation          CmdType = "start_operation"
	CmdUpdateOperation         CmdType = "update_operation"
	CmdUpdateTask              CmdType = "update_task"
	CmdCompleteOperation       CmdType = "complete_operation"
	CmdSetActiveOp             CmdType = "set_active_op"
	CmdClearActiveOp           CmdType = "clear_active_op"
	CmdRecoverOperation        CmdType = "recover_operation"
	CmdEstablishRecovery       CmdType = "establish_recovery_generation"
	CmdRecordRecovery          CmdType = "record_recovery"
	CmdDispatchWorkerTask      CmdType = "dispatch_worker_task"
	CmdApplyWorkerTaskResult   CmdType = "apply_worker_task_result"
	CmdRecordWorkerObservation CmdType = "record_worker_observation"
)

// Command is the envelope written to the Raft log.
type Command struct {
	Type    CmdType         `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type CreateOperationPayload struct {
	Operation model.Operation `json:"operation"`
}

type SubmitOperationPayload struct {
	Operation model.Operation `json:"operation"`
}

type OperationMutationPayload struct {
	ClusterName  string `json:"cluster_name"`
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

type AcquireOperationPayload struct {
	ClusterName string `json:"cluster_name"`
	OperationID string `json:"operation_id"`
}

type StartOperationPayload = OperationMutationPayload

type UpdateOperationPayload struct {
	ClusterName  string         `json:"cluster_name"`
	OperationID  string         `json:"operation_id"`
	FencingToken uint64         `json:"fencing_token,omitempty"`
	Status       model.OpStatus `json:"status"`
	Error        string         `json:"error,omitempty"`
}

type UpdateTaskPayload struct {
	ClusterName  string           `json:"cluster_name"`
	OperationID  string           `json:"operation_id"`
	FencingToken uint64           `json:"fencing_token,omitempty"`
	TaskID       string           `json:"task_id"`
	Status       model.TaskStatus `json:"status"`
	Error        string           `json:"error,omitempty"`
	ProviderID   string           `json:"provider_id,omitempty"`
}

type CompleteOperationPayload struct {
	ClusterName  string         `json:"cluster_name"`
	OperationID  string         `json:"operation_id"`
	FencingToken uint64         `json:"fencing_token"`
	Status       model.OpStatus `json:"status"`
	Error        string         `json:"error,omitempty"`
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

// RecoverOperationStatusPayload is a recovery-only status update. It uses the
// normal operation transition validation but deliberately does not require a
// live active lease or fencing token.
type RecoverOperationStatusPayload struct {
	OperationID  string         `json:"operation_id"`
	Status       model.OpStatus `json:"status"`
	Error        string         `json:"error,omitempty"`
	Action       string         `json:"action,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	FencingToken uint64         `json:"fencing_token,omitempty"`
}

type EstablishRecoveryPayload struct {
	ClusterName       string `json:"cluster_name"`
	OwnerOperation    string `json:"owner_operation_id,omitempty"`
	ExpectedOperation string `json:"expected_operation_id,omitempty"`
	ExpectedToken     uint64 `json:"expected_fencing_token,omitempty"`
	ExpectNoActive    bool   `json:"expect_no_active,omitempty"`
}

// RecoveryGenerationResult is returned after an atomic post-election
// generation allocation.
type RecoveryGenerationResult struct {
	ClusterName          string `json:"cluster_name"`
	OperationID          string `json:"operation_id,omitempty"`
	FencingToken         uint64 `json:"fencing_token"`
	PreviousOperationID  string `json:"previous_operation_id,omitempty"`
	PreviousFencingToken uint64 `json:"previous_fencing_token,omitempty"`
}

type RecordRecoveryPayload struct {
	Record model.RecoveryRecord `json:"record"`
}

// ActiveOp tracks which operation owns a cluster and the current fencing
// generation. ClusterName is populated only by enumeration responses.
type ActiveOp struct {
	ClusterName  string `json:"cluster_name,omitempty"`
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

// OperationLeaseResult identifies the operation that currently owns a cluster.
type OperationLeaseResult struct {
	OperationID  string `json:"operation_id"`
	ClusterName  string `json:"cluster_name"`
	FencingToken uint64 `json:"fencing_token"`
}

// SubmitOperationResult is returned by CmdSubmitOperation. Existing is true
// when an idempotency-key match returned the already-persisted operation.
type SubmitOperationResult struct {
	Operation model.Operation `json:"operation"`
	Existing  bool            `json:"existing"`
}

var (
	ErrOperationNotFound        = errors.New("operation not found")
	ErrIdempotencyConflict      = errors.New("idempotency conflict")
	ErrClusterBusy              = errors.New("cluster has an active operation")
	ErrStaleFencingToken        = errors.New("stale fencing token")
	ErrActiveOpMismatch         = errors.New("active operation mismatch")
	ErrInvalidOperationLease    = errors.New("invalid operation lease")
	ErrInvalidOperationRecovery = errors.New("invalid recovery operation transition")
)

// fsmSnapshot is the serializable state of the FSM. ActiveLeases is keyed by
// cluster name and retains the last allocated fencing generation even after
// the active operation completes. RecoveryHistory is optional so snapshots
// written before recovery reconciliation remain valid at the same schema
// version.
type fsmSnapshot struct {
	SchemaVersion   int                               `json:"schema_version"`
	Operations      map[string]model.Operation        `json:"operations"`
	ActiveOps       map[string]ActiveOp               `json:"active_ops"`
	ActiveLeases    map[string]OperationLeaseResult   `json:"active_leases,omitempty"`
	RecoveryHistory map[string][]model.RecoveryRecord `json:"recovery_history,omitempty"`
}

// OperationFSM stores operation records replicated through Raft.
type OperationFSM struct {
	mtx             sync.RWMutex
	operations      map[string]*model.Operation       // keyed by operation ID
	activeOps       map[string]*ActiveOp              // keyed by cluster name
	activeLeases    map[string]OperationLeaseResult   // keyed by cluster name
	recoveryHistory map[string][]model.RecoveryRecord // keyed by cluster name
	idempotencyIdx  map[string]string                 // cluster + "\x00" + idempotency key → operation ID
}

func idempotencyIndexKey(clusterName, key string) string {
	return clusterName + "\x00" + key
}

func NewOperationFSM() *OperationFSM {
	return &OperationFSM{
		operations:      make(map[string]*model.Operation),
		activeOps:       make(map[string]*ActiveOp),
		activeLeases:    make(map[string]OperationLeaseResult),
		recoveryHistory: make(map[string][]model.RecoveryRecord),
		idempotencyIdx:  make(map[string]string),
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
	case CmdSubmitOperation:
		return f.applySubmitOperation(cmd.Payload)
	case CmdAcquireOperation:
		return f.applyAcquireOperation(cmd.Payload)
	case CmdStartOperation:
		return f.applyStartOperation(cmd.Payload)
	case CmdUpdateOperation:
		return f.applyUpdateOperation(cmd.Payload)
	case CmdUpdateTask:
		return f.applyUpdateTask(cmd.Payload)
	case CmdCompleteOperation:
		return f.applyCompleteOperation(cmd.Payload)
	case CmdSetActiveOp:
		return f.applySetActiveOp(cmd.Payload)
	case CmdClearActiveOp:
		return f.applyClearActiveOp(cmd.Payload)
	case CmdRecoverOperation:
		return f.applyRecoverOperation(cmd.Payload)
	case CmdEstablishRecovery:
		return f.applyEstablishRecovery(cmd.Payload)
	case CmdRecordRecovery:
		return f.applyRecordRecovery(cmd.Payload)
	case CmdDispatchWorkerTask:
		return f.applyDispatchWorkerTask(cmd.Payload)
	case CmdApplyWorkerTaskResult:
		return f.applyWorkerTaskResult(cmd.Payload)
	case CmdRecordWorkerObservation:
		return f.applyRecordWorkerObservation(cmd.Payload)
	default:
		return fmt.Errorf("unknown command type: %s", cmd.Type)
	}
}

func (f *OperationFSM) applySubmitOperation(data json.RawMessage) interface{} {
	var p SubmitOperationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal submit_operation: %w", err)
	}
	op := p.Operation.Clone()
	if op == nil {
		return fmt.Errorf("submit_operation: missing operation")
	}
	if err := validateOperationState(op); err != nil {
		return fmt.Errorf("submit_operation: %w", err)
	}
	if op.IdempotencyKey != "" {
		if existingID, ok := f.idempotencyIdx[idempotencyIndexKey(op.ClusterName, op.IdempotencyKey)]; ok {
			existing := f.operations[existingID]
			if existing != nil {
				if existing.PayloadFingerprint() != op.PayloadFingerprint() {
					return fmt.Errorf("%w: key %s already used by operation %s with different payload", ErrIdempotencyConflict, op.IdempotencyKey, existingID)
				}
				return SubmitOperationResult{Operation: *existing.Clone(), Existing: true}
			}
		}
	}

	if _, exists := f.operations[op.ID]; exists {
		return fmt.Errorf("operation ID already exists: %s", op.ID)
	}
	if active := f.activeOps[op.ClusterName]; active != nil {
		return fmt.Errorf("%w: %s is owned by operation %s", ErrClusterBusy, op.ClusterName, active.OperationID)
	}

	token := f.activeLeases[op.ClusterName].FencingToken + 1
	op.FencingToken = token
	if err := op.Transition(model.OpAccepted); err != nil {
		return fmt.Errorf("submit_operation: %w", err)
	}
	for i := range op.Tasks {
		op.Tasks[i].FencingToken = token
	}

	clone := op.Clone()
	f.operations[clone.ID] = clone
	if clone.IdempotencyKey != "" {
		f.idempotencyIdx[idempotencyIndexKey(clone.ClusterName, clone.IdempotencyKey)] = clone.ID
	}
	lease := OperationLeaseResult{
		OperationID:  clone.ID,
		ClusterName:  clone.ClusterName,
		FencingToken: token,
	}
	f.activeLeases[clone.ClusterName] = lease
	f.activeOps[clone.ClusterName] = &ActiveOp{
		OperationID:  clone.ID,
		FencingToken: token,
	}
	return SubmitOperationResult{Operation: *clone.Clone()}
}

func (f *OperationFSM) applyAcquireOperation(data json.RawMessage) interface{} {
	var p AcquireOperationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal acquire_operation: %w", err)
	}
	if err := validateActiveOp(p.ClusterName, p.OperationID); err != nil {
		return fmt.Errorf("acquire_operation: %w", err)
	}
	op := f.operations[p.OperationID]
	if op == nil {
		return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OperationID)
	}
	if op.ClusterName != p.ClusterName {
		return fmt.Errorf("%w: operation %s belongs to cluster %s", ErrInvalidOperationLease, op.ID, op.ClusterName)
	}
	if active := f.activeOps[p.ClusterName]; active != nil {
		if active.OperationID == p.OperationID {
			return f.activeLeases[p.ClusterName]
		}
		return fmt.Errorf("%w: %s is owned by operation %s", ErrClusterBusy, p.ClusterName, active.OperationID)
	}

	token := f.activeLeases[p.ClusterName].FencingToken + 1
	op.FencingToken = token
	for i := range op.Tasks {
		op.Tasks[i].FencingToken = token
	}
	lease := OperationLeaseResult{
		OperationID:  op.ID,
		ClusterName:  p.ClusterName,
		FencingToken: token,
	}
	f.activeLeases[p.ClusterName] = lease
	f.activeOps[p.ClusterName] = &ActiveOp{OperationID: op.ID, FencingToken: token}
	return lease
}

func (f *OperationFSM) applyStartOperation(data json.RawMessage) interface{} {
	var p OperationMutationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal start_operation: %w", err)
	}
	op, err := f.operationForMutation(p.ClusterName, p.OperationID, p.FencingToken)
	if err != nil {
		return err
	}
	if op.Status == model.OpRunning {
		return nil
	}
	if err := op.Transition(model.OpRunning); err != nil {
		return err
	}
	return nil
}

func (f *OperationFSM) applyCompleteOperation(data json.RawMessage) interface{} {
	var p CompleteOperationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal complete_operation: %w", err)
	}
	op := f.operations[p.OperationID]
	if op == nil {
		return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OperationID)
	}
	if op.ClusterName != p.ClusterName {
		return fmt.Errorf("%w: operation %s belongs to cluster %s", ErrInvalidOperationLease, op.ID, op.ClusterName)
	}
	if p.FencingToken == 0 {
		return fmt.Errorf("%w: mutation for operation %s requires a fencing token", ErrInvalidOperationLease, p.OperationID)
	}
	if op.FencingToken != p.FencingToken {
		return fmt.Errorf("%w: operation %s has token %d", ErrStaleFencingToken, p.OperationID, op.FencingToken)
	}

	// A completion command may be retried after it already committed. Accept
	// only the exact operation/token/status replay, and only when it does not
	// conflict with a newer active owner.
	if op.Status == p.Status {
		active := f.activeOps[p.ClusterName]
		if active != nil && (active.OperationID != p.OperationID || active.FencingToken != p.FencingToken) {
			return fmt.Errorf("%w: cluster %s is owned by operation %s", ErrStaleFencingToken, p.ClusterName, active.OperationID)
		}
		if p.Status.IsTerminal() || p.Status.IsRetryable() {
			return f.clearActiveLease(p.ClusterName, p.OperationID, p.FencingToken)
		}
		return nil
	}

	op, err := f.operationForMutation(p.ClusterName, p.OperationID, p.FencingToken)
	if err != nil {
		return err
	}
	if err := op.Transition(p.Status); err != nil {
		return err
	}
	if p.Error != "" {
		op.SetError(p.Error)
	}
	if p.Status.IsTerminal() || p.Status.IsRetryable() {
		return f.clearActiveLease(p.ClusterName, p.OperationID, p.FencingToken)
	}
	return nil
}

func (f *OperationFSM) clearActiveLease(clusterName, operationID string, fencingToken uint64) error {
	current := f.activeOps[clusterName]
	if current == nil {
		return nil
	}
	if current.OperationID != operationID || current.FencingToken != fencingToken {
		return fmt.Errorf("%w: expected %s/%d, got %s/%d",
			ErrActiveOpMismatch, operationID, fencingToken, current.OperationID, current.FencingToken)
	}
	delete(f.activeOps, clusterName)
	return nil
}

func (f *OperationFSM) operationForMutation(clusterName, operationID string, fencingToken uint64) (*model.Operation, error) {
	op := f.operations[operationID]
	if op == nil {
		return nil, fmt.Errorf("%w: %s", ErrOperationNotFound, operationID)
	}
	if op.ClusterName != clusterName {
		return nil, fmt.Errorf("%w: operation %s belongs to cluster %s", ErrInvalidOperationLease, operationID, op.ClusterName)
	}
	if fencingToken == 0 {
		return nil, fmt.Errorf("%w: mutation for operation %s requires a fencing token", ErrInvalidOperationLease, operationID)
	}
	active := f.activeOps[clusterName]
	if active == nil {
		return nil, fmt.Errorf("%w: cluster %s has no active operation", ErrStaleFencingToken, clusterName)
	}
	if active.OperationID != operationID || active.FencingToken != fencingToken {
		return nil, fmt.Errorf("%w: expected %s/%d, got %s/%d",
			ErrStaleFencingToken, operationID, fencingToken, active.OperationID, active.FencingToken)
	}
	if op.FencingToken != fencingToken {
		return nil, fmt.Errorf("%w: operation %s has token %d", ErrStaleFencingToken, operationID, op.FencingToken)
	}
	return op, nil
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
		if existingID, ok := f.idempotencyIdx[idempotencyIndexKey(op.ClusterName, op.IdempotencyKey)]; ok {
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
		f.idempotencyIdx[idempotencyIndexKey(op.ClusterName, op.IdempotencyKey)] = op.ID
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
		return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OperationID)
	}
	if op.FencingToken != 0 {
		if p.FencingToken == 0 {
			return fmt.Errorf("%w: operation %s requires a fencing token", ErrStaleFencingToken, op.ID)
		}
		var err error
		op, err = f.operationForMutation(p.ClusterName, p.OperationID, p.FencingToken)
		if err != nil {
			return err
		}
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
		return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OperationID)
	}
	if op.FencingToken != 0 {
		if p.FencingToken == 0 {
			return fmt.Errorf("%w: operation %s requires a fencing token", ErrStaleFencingToken, op.ID)
		}
		var err error
		op, err = f.operationForMutation(p.ClusterName, p.OperationID, p.FencingToken)
		if err != nil {
			return err
		}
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
	lease := f.activeLeases[p.ClusterName]
	if lease.FencingToken >= p.FencingToken {
		return fmt.Errorf("%w: current %d >= proposed %d", ErrStaleFencingToken, lease.FencingToken, p.FencingToken)
	}
	lease.OperationID = p.OperationID
	lease.ClusterName = p.ClusterName
	lease.FencingToken = p.FencingToken
	f.activeLeases[p.ClusterName] = lease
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
		return fmt.Errorf("%w: expected %s/%d, got %s/%d",
			ErrActiveOpMismatch, p.OperationID, p.FencingToken, current.OperationID, current.FencingToken)
	}
	delete(f.activeOps, p.ClusterName)
	return nil
}

// --- Snapshot / Restore ---

func (f *OperationFSM) Snapshot() (raft.FSMSnapshot, error) {
	f.mtx.RLock()
	defer f.mtx.RUnlock()

	snap := &fsmSnapshot{
		SchemaVersion:   fsmSchemaVersion,
		Operations:      make(map[string]model.Operation, len(f.operations)),
		ActiveOps:       make(map[string]ActiveOp, len(f.activeOps)),
		ActiveLeases:    make(map[string]OperationLeaseResult, len(f.activeLeases)),
		RecoveryHistory: make(map[string][]model.RecoveryRecord, len(f.recoveryHistory)),
	}
	for k, v := range f.operations {
		snap.Operations[k] = *v.Clone()
	}
	for k, v := range f.activeOps {
		snap.ActiveOps[k] = *v
	}
	for k, v := range f.activeLeases {
		snap.ActiveLeases[k] = v
	}
	for k, v := range f.recoveryHistory {
		snap.RecoveryHistory[k] = cloneRecoveryRecords(v)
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
			indexKey := idempotencyIndexKey(op.ClusterName, op.IdempotencyKey)
			if existingID, exists := idempotencyIdx[indexKey]; exists && existingID != op.ID {
				return fmt.Errorf("OperationFSM.Restore: idempotency key %q in cluster %q maps to both %q and %q", op.IdempotencyKey, op.ClusterName, existingID, op.ID)
			}
			idempotencyIdx[indexKey] = op.ID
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

	activeLeases := make(map[string]OperationLeaseResult, len(snap.ActiveLeases))
	for clusterName, lease := range snap.ActiveLeases {
		if err := validateActiveOp(clusterName, lease.OperationID); err != nil {
			return fmt.Errorf("OperationFSM.Restore: %w", err)
		}
		lease.ClusterName = clusterName
		activeLeases[clusterName] = lease
	}
	for clusterName, active := range activeOps {
		lease := activeLeases[clusterName]
		if lease.FencingToken < active.FencingToken {
			activeLeases[clusterName] = OperationLeaseResult{
				OperationID:  active.OperationID,
				ClusterName:  clusterName,
				FencingToken: active.FencingToken,
			}
		}
	}
	for _, op := range operations {
		lease := activeLeases[op.ClusterName]
		if lease.FencingToken < op.FencingToken {
			activeLeases[op.ClusterName] = OperationLeaseResult{
				OperationID:  op.ID,
				ClusterName:  op.ClusterName,
				FencingToken: op.FencingToken,
			}
		}
	}

	f.mtx.Lock()
	defer f.mtx.Unlock()

	f.operations = operations
	f.idempotencyIdx = idempotencyIdx
	f.activeOps = activeOps
	f.activeLeases = activeLeases
	f.recoveryHistory = make(map[string][]model.RecoveryRecord, len(snap.RecoveryHistory))
	for clusterName, history := range snap.RecoveryHistory {
		validated := make([]model.RecoveryRecord, 0, len(history))
		for _, record := range history {
			if record.ClusterName == "" {
				record.ClusterName = clusterName
			}
			if record.ClusterName != clusterName {
				return fmt.Errorf("OperationFSM.Restore: recovery record cluster %q does not match key %q", record.ClusterName, clusterName)
			}
			validated = append(validated, cloneRecoveryRecord(record))
		}
		f.recoveryHistory[clusterName] = validated
	}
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

// GetOperationByIdempotencyKey returns the operation for key only when it is
// unambiguous across clusters. It returns nil when multiple clusters use key.
//
// Deprecated: use GetOperationByClusterIdempotencyKey.
func (f *OperationFSM) GetOperationByIdempotencyKey(key string) *model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	var match *model.Operation
	for indexKey, opID := range f.idempotencyIdx {
		_, indexedKey, ok := strings.Cut(indexKey, "\x00")
		if !ok || indexedKey != key {
			continue
		}
		op := f.operations[opID]
		if op == nil {
			continue
		}
		if match != nil && match.ID != op.ID {
			return nil
		}
		match = op
	}
	if match == nil {
		return nil
	}
	return match.Clone()
}

func (f *OperationFSM) GetOperationByClusterIdempotencyKey(clusterName, key string) *model.Operation {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	opID, ok := f.idempotencyIdx[idempotencyIndexKey(clusterName, key)]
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
	return f.activeLeases[clusterName].FencingToken
}
