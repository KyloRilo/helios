package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/google/uuid"
)

// OpType identifies the kind of mutating operation.
type OpType string

const (
	OpTypeApply   OpType = "apply"
	OpTypeDestroy OpType = "destroy"
	OpTypeRefresh OpType = "refresh"
)

// OpStatus represents the lifecycle state of an operation.
type OpStatus string

const (
	OpPending           OpStatus = "pending"
	OpAccepted          OpStatus = "accepted"
	OpRunning           OpStatus = "running"
	OpSucceeded         OpStatus = "succeeded"
	OpFailed            OpStatus = "failed"
	OpInterrupted       OpStatus = "interrupted"
	OpNeedsIntervention OpStatus = "needs_intervention"
	OpRejected          OpStatus = "rejected"
	OpSuperseded        OpStatus = "superseded"
)

func (s OpStatus) IsTerminal() bool {
	switch s {
	case OpSucceeded, OpNeedsIntervention, OpRejected, OpSuperseded:
		return true
	}
	return false
}

func (s OpStatus) IsRetryable() bool {
	return s == OpInterrupted || s == OpFailed
}

// validOpTransitions defines the allowed state machine. Each key maps to the
// set of states it may transition to.
var validOpTransitions = map[OpStatus]map[OpStatus]bool{
	OpPending:           {OpAccepted: true, OpRejected: true, OpSuperseded: true},
	OpAccepted:          {OpRunning: true, OpInterrupted: true},
	OpRunning:           {OpSucceeded: true, OpFailed: true, OpInterrupted: true, OpNeedsIntervention: true},
	OpInterrupted:       {OpRunning: true, OpFailed: true, OpNeedsIntervention: true, OpSuperseded: true},
	OpSucceeded:         {},
	OpFailed:            {OpRunning: true, OpSuperseded: true},
	OpNeedsIntervention: {},
	OpRejected:          {},
	OpSuperseded:        {},
}

func ValidOpTransition(from, to OpStatus) bool {
	targets, ok := validOpTransitions[from]
	if !ok {
		return false
	}
	return targets[to]
}

// OpTransitionPath returns the shortest valid state-machine path from one
// operation status to another, excluding the source status.
func OpTransitionPath(from, to OpStatus) []OpStatus {
	if from == to {
		return nil
	}
	type pathNode struct {
		status OpStatus
		path   []OpStatus
	}
	queue := []pathNode{{status: from}}
	visited := map[OpStatus]bool{from: true}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		targets := make([]string, 0, len(validOpTransitions[node.status]))
		for target := range validOpTransitions[node.status] {
			targets = append(targets, string(target))
		}
		sort.Strings(targets)
		for _, raw := range targets {
			target := OpStatus(raw)
			if visited[target] {
				continue
			}
			nextPath := append(append([]OpStatus(nil), node.path...), target)
			if target == to {
				return nextPath
			}
			visited[target] = true
			queue = append(queue, pathNode{status: target, path: nextPath})
		}
	}
	return nil
}

// RecoveryOperationRecord describes the recovery decision applied to one
// operation during leadership reconciliation.
type RecoveryOperationRecord struct {
	OperationID  string `json:"operation_id"`
	Action       string `json:"action"`
	Status       string `json:"status,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Error        string `json:"error,omitempty"`
	FencingToken uint64 `json:"fencing_token,omitempty"`
}

// RecoveryRecord is the durable cluster-level result of one recovery pass.
type RecoveryRecord struct {
	ClusterName          string                    `json:"cluster_name"`
	PreviousOperationID  string                    `json:"previous_operation_id,omitempty"`
	PreviousFencingToken uint64                    `json:"previous_fencing_token,omitempty"`
	NewGeneration        uint64                    `json:"new_generation"`
	RecoveredOperations  []RecoveryOperationRecord `json:"recovered_operations,omitempty"`
	Errors               []string                  `json:"errors,omitempty"`
	Timestamp            time.Time                 `json:"timestamp"`
}

// OperationRecovery is the per-operation marker left by leadership recovery.
type OperationRecovery struct {
	ClusterName          string    `json:"cluster_name"`
	Generation           uint64    `json:"generation"`
	PreviousOperationID  string    `json:"previous_operation_id,omitempty"`
	PreviousFencingToken uint64    `json:"previous_fencing_token,omitempty"`
	Action               string    `json:"action,omitempty"`
	Reason               string    `json:"reason,omitempty"`
	Error                string    `json:"error,omitempty"`
	RecoveredAt          time.Time `json:"recovered_at"`
}

// Operation represents a durable, identifiable mutating request against a cluster.
type Operation struct {
	ID                  string                    `json:"id"`
	ClusterID           string                    `json:"cluster_id"`
	ClusterName         string                    `json:"cluster_name"`
	Type                OpType                    `json:"type"`
	Revision            string                    `json:"revision,omitempty"`
	IdempotencyKey      string                    `json:"idempotency_key,omitempty"`
	FencingToken        uint64                    `json:"fencing_token,omitempty"`
	Status              OpStatus                  `json:"status"`
	Error               string                    `json:"error,omitempty"`
	Tasks               []Task                    `json:"tasks,omitempty"`
	Recovery            *OperationRecovery        `json:"recovery,omitempty"`
	Observations        []WorkerResultObservation `json:"worker_observations,omitempty"`
	CoordinatorID       string                    `json:"coordinator_id,omitempty"`
	CoordinatorInstance string                    `json:"coordinator_instance,omitempty"`

	CreatedAt  time.Time  `json:"created_at"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`

	SchemaVersion int `json:"schema_version"`

	redactor *secret.Redactor
}

const operationSchemaVersion = 1

// IdempotencyKeyFor derives a deterministic idempotency key from the
// operation's immutable identity: cluster, type, and config revision.
// Two submissions with the same triple are considered the same intent.
func IdempotencyKeyFor(clusterName string, opType OpType, revision string) string {
	h := sha256.New()
	h.Write([]byte(clusterName))
	h.Write([]byte{0})
	h.Write([]byte(string(opType)))
	h.Write([]byte{0})
	h.Write([]byte(revision))
	return fmt.Sprintf("idem:%x", h.Sum(nil)[:16])
}

// NewOperation creates a pending operation with a unique ID and a derived
// idempotency key.
func NewOperation(clusterName string, opType OpType, revision string) *Operation {
	now := time.Now().UTC()
	return &Operation{
		ID:             uuid.New().String(),
		ClusterID:      ClusterID(clusterName),
		ClusterName:    clusterName,
		Type:           opType,
		Revision:       revision,
		IdempotencyKey: IdempotencyKeyFor(clusterName, opType, revision),
		Status:         OpPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		SchemaVersion:  operationSchemaVersion,
	}
}

// NewOperationWithKey creates a pending operation using a caller-supplied
// idempotency key instead of deriving one.
func NewOperationWithKey(clusterName string, opType OpType, revision string, idempotencyKey string) *Operation {
	op := NewOperation(clusterName, opType, revision)
	op.IdempotencyKey = idempotencyKey
	return op
}

// PayloadFingerprint returns a hash of the operation's immutable request fields.
// Used by idempotency checks to detect conflicts: same key, different payload.
func (op *Operation) PayloadFingerprint() string {
	h := sha256.New()
	h.Write([]byte(op.ClusterName))
	h.Write([]byte{0})
	h.Write([]byte(string(op.Type)))
	h.Write([]byte{0})
	h.Write([]byte(op.Revision))
	h.Write([]byte{0})
	tasks := append([]Task(nil), op.Tasks...)
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].ResourceName == tasks[j].ResourceName {
			return tasks[i].Action < tasks[j].Action
		}
		return tasks[i].ResourceName < tasks[j].ResourceName
	})
	for _, task := range tasks {
		h.Write([]byte(task.ResourceName))
		h.Write([]byte{0})
		h.Write([]byte(task.Action))
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:16])
}

// Transition advances the operation to a new status, enforcing the state machine.
// Returns an error if the transition is invalid.
func (op *Operation) Transition(to OpStatus) error {
	if !ValidOpTransition(op.Status, to) {
		return fmt.Errorf("invalid operation transition: %s → %s", op.Status, to)
	}
	now := time.Now().UTC()
	op.Status = to
	op.UpdatedAt = now

	switch to {
	case OpAccepted:
		op.AcceptedAt = &now
	case OpRunning:
		if op.StartedAt == nil {
			op.StartedAt = &now
		}
	case OpSucceeded, OpFailed, OpNeedsIntervention, OpRejected, OpSuperseded:
		op.EndedAt = &now
	}
	return nil
}

// SetRedactor installs the execution-scoped redactor used by defensive
// serialization and error setters.
func (op *Operation) SetRedactor(redactor *secret.Redactor) {
	op.redactor = redactor
}

// Redactor returns the operation's configured redactor, if any.
func (op *Operation) Redactor() *secret.Redactor {
	if op == nil {
		return nil
	}
	return op.redactor
}

// SetError records a diagnostic error message on the operation, applying
// common assignment redaction before persistence.
func (op *Operation) SetError(msg string) {
	op.SetErrorWithRedactor(msg, op.redactor)
}

// SetErrorWithRedactor records an error with configured exact values removed.
func (op *Operation) SetErrorWithRedactor(msg string, redactor *secret.Redactor) {
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	op.redactor = redactor
	op.Error = redactor.Redact(msg)
	op.UpdatedAt = time.Now().UTC()
}

// MarshalJSON defends persistence and diagnostics against callers that write
// Error directly instead of using SetError.
func (op Operation) MarshalJSON() ([]byte, error) {
	type alias Operation
	out := alias(op)
	redactor := op.redactor
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	out.Error = redactor.Redact(op.Error)
	out.Observations = append([]WorkerResultObservation(nil), op.Observations...)
	for i := range out.Observations {
		out.Observations[i].ProviderID = redactor.Redact(out.Observations[i].ProviderID)
		out.Observations[i].Error = redactor.Redact(out.Observations[i].Error)
	}
	for i := range out.Tasks {
		out.Tasks[i].ProviderID = redactor.Redact(out.Tasks[i].ProviderID)
		out.Tasks[i].Error = redactor.Redact(out.Tasks[i].Error)
		if out.Tasks[i].WorkerResult != nil {
			result := *out.Tasks[i].WorkerResult
			result.ProviderID = redactor.Redact(result.ProviderID)
			result.Error = redactor.Redact(result.Error)
			out.Tasks[i].WorkerResult = &result
		}
	}
	return json.Marshal(out)
}

// TaskStatus represents the lifecycle state of an individual task within an operation.
type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskDispatched TaskStatus = "dispatched"
	TaskRunning    TaskStatus = "running"
	TaskSucceeded  TaskStatus = "succeeded"
	TaskFailed     TaskStatus = "failed"
	TaskUnknown    TaskStatus = "unknown"
	TaskSkipped    TaskStatus = "skipped"
)

func (s TaskStatus) IsTerminal() bool {
	switch s {
	case TaskSucceeded, TaskFailed, TaskSkipped:
		return true
	}
	return false
}

func (s TaskStatus) IsRetryable() bool {
	return s == TaskUnknown
}

var validTaskTransitions = map[TaskStatus]map[TaskStatus]bool{
	TaskPending:    {TaskDispatched: true, TaskSkipped: true},
	TaskDispatched: {TaskRunning: true, TaskFailed: true, TaskUnknown: true},
	TaskRunning:    {TaskSucceeded: true, TaskFailed: true, TaskUnknown: true},
	TaskUnknown:    {TaskRunning: true, TaskSucceeded: true, TaskFailed: true},
	TaskSucceeded:  {},
	TaskFailed:     {},
	TaskSkipped:    {},
}

func ValidTaskTransition(from, to TaskStatus) bool {
	targets, ok := validTaskTransitions[from]
	if !ok {
		return false
	}
	return targets[to]
}

// Task represents a unit of work within an operation.
type Task struct {
	ID           string     `json:"id"`
	OperationID  string     `json:"operation_id"`
	ResourceName string     `json:"resource_name"`
	Action       string     `json:"action"`
	FencingToken uint64     `json:"fencing_token,omitempty"`
	Status       TaskStatus `json:"status"`
	Error        string     `json:"error,omitempty"`
	ProviderID   string     `json:"provider_id,omitempty"`
	Attempts     int        `json:"attempts"`

	CreatedAt        time.Time             `json:"created_at"`
	DispatchedAt     *time.Time            `json:"dispatched_at,omitempty"`
	StartedAt        *time.Time            `json:"started_at,omitempty"`
	EndedAt          *time.Time            `json:"ended_at,omitempty"`
	UpdatedAt        time.Time             `json:"updated_at"`
	WorkerAssignment *WorkerTaskAssignment `json:"worker_assignment,omitempty"`
	WorkerResult     *WorkerTaskResult     `json:"worker_result,omitempty"`

	redactor *secret.Redactor
}

// WorkerTaskAssignment is the exact durable binding of a pending task to one
// worker dispatch. It lives in the operation snapshot and never carries key or
// proof material.
type WorkerTaskAssignment struct {
	DispatchID            string    `json:"dispatch_id"`
	Generation            uint64    `json:"generation"`
	CoordinatorID         string    `json:"coordinator_id"`
	CoordinatorInstance   string    `json:"coordinator_instance"`
	WorkerID              string    `json:"worker_id"`
	WorkerInstance        string    `json:"worker_instance"`
	PayloadSHA256         string    `json:"payload_sha256"`
	EstablishmentSequence uint64    `json:"establishment_sequence"`
	HeartbeatSequence     uint64    `json:"heartbeat_sequence"`
	AssignedAt            time.Time `json:"assigned_at"`
}

// WorkerTaskResult is the exact accepted result envelope persisted on a task.
type WorkerTaskResult struct {
	DispatchID            string `json:"dispatch_id"`
	ResultID              string `json:"result_id"`
	TaskID                string `json:"task_id"`
	OperationID           string `json:"operation_id"`
	ResourceName          string `json:"resource_name"`
	Action                string `json:"action"`
	Generation            uint64 `json:"generation"`
	CoordinatorID         string `json:"coordinator_id"`
	CoordinatorInstance   string `json:"coordinator_instance"`
	WorkerID              string `json:"worker_id"`
	WorkerInstance        string `json:"worker_instance"`
	Success               bool   `json:"success"`
	ProviderID            string `json:"provider_id,omitempty"`
	Error                 string `json:"error,omitempty"`
	PayloadSHA256         string `json:"payload_sha256"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
}

// WorkerResultFingerprint returns a deterministic hash of the accepted result
// binding. It intentionally excludes proof/key material.
func WorkerResultFingerprint(result WorkerTaskResult) string {
	sum := sha256.Sum256([]byte(result.ResultID + "\x00" + result.DispatchID + "\x00" + result.TaskID + "\x00" +
		result.OperationID + "\x00" + result.ResourceName + "\x00" + result.Action + "\x00" +
		result.CoordinatorID + "\x00" + result.CoordinatorInstance + "\x00" + result.WorkerID + "\x00" +
		result.WorkerInstance + "\x00" + result.PayloadSHA256 + "\x00" +
		fmt.Sprintf("%d/%d/%d/%t/%s/%s", result.Generation, result.EstablishmentSequence,
			result.HeartbeatSequence, result.Success, result.ProviderID, result.Error)))
	return hex.EncodeToString(sum[:])
}

// NewTask creates a pending task within an operation.
func NewTask(operationID, resourceName, action string) *Task {
	now := time.Now().UTC()
	return &Task{
		ID:           uuid.New().String(),
		OperationID:  operationID,
		ResourceName: resourceName,
		Action:       action,
		Status:       TaskPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// Transition advances the task to a new status, enforcing the state machine.
func (t *Task) Transition(to TaskStatus) error {
	if !ValidTaskTransition(t.Status, to) {
		return fmt.Errorf("invalid task transition: %s → %s", t.Status, to)
	}
	now := time.Now().UTC()
	t.Status = to
	t.UpdatedAt = now

	switch to {
	case TaskDispatched:
		t.DispatchedAt = &now
		t.Attempts++
	case TaskRunning:
		if t.StartedAt == nil {
			t.StartedAt = &now
		}
	case TaskSucceeded, TaskFailed, TaskSkipped:
		t.EndedAt = &now
	}
	return nil
}

// SetRedactor installs the execution-scoped redactor used by defensive task
// serialization and error setters.
func (t *Task) SetRedactor(redactor *secret.Redactor) {
	t.redactor = redactor
}

// SetError records a diagnostic error message on the task, applying common
// assignment redaction before persistence.
func (t *Task) SetError(msg string) {
	t.SetErrorWithRedactor(msg, t.redactor)
}

// SetErrorWithRedactor records an error with configured exact values removed.
func (t *Task) SetErrorWithRedactor(msg string, redactor *secret.Redactor) {
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	t.redactor = redactor
	t.Error = redactor.Redact(msg)
	t.UpdatedAt = time.Now().UTC()
}

// MarshalJSON defends task errors even when callers set Error directly.
func (t Task) MarshalJSON() ([]byte, error) {
	type alias Task
	out := alias(t)
	redactor := t.redactor
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	out.Error = redactor.Redact(t.Error)
	out.ProviderID = redactor.Redact(t.ProviderID)
	return json.Marshal(out)
}

// AddTasks appends tasks to the operation and returns the operation for chaining.
func (op *Operation) AddTasks(tasks ...*Task) {
	for _, t := range tasks {
		t.OperationID = op.ID
		op.Tasks = append(op.Tasks, *t)
	}
	op.UpdatedAt = time.Now().UTC()
}

// TaskByID returns a pointer to the task with the given ID, or nil.
func (op *Operation) TaskByID(taskID string) *Task {
	for i := range op.Tasks {
		if op.Tasks[i].ID == taskID {
			return &op.Tasks[i]
		}
	}
	return nil
}

// TaskByResource returns a pointer to the task for the given resource, or nil.
func (op *Operation) TaskByResource(resourceName string) *Task {
	for i := range op.Tasks {
		if op.Tasks[i].ResourceName == resourceName {
			return &op.Tasks[i]
		}
	}
	return nil
}

// PendingTasks returns tasks that have not reached a terminal state.
func (op *Operation) PendingTasks() []*Task {
	var result []*Task
	for i := range op.Tasks {
		if !op.Tasks[i].Status.IsTerminal() {
			result = append(result, &op.Tasks[i])
		}
	}
	return result
}

// AllTasksTerminal returns true when every task has reached a terminal state.
func (op *Operation) AllTasksTerminal() bool {
	for _, t := range op.Tasks {
		if !t.Status.IsTerminal() {
			return false
		}
	}
	return len(op.Tasks) > 0
}

// HasFailedTasks returns true if any task has failed.
func (op *Operation) HasFailedTasks() bool {
	for _, t := range op.Tasks {
		if t.Status == TaskFailed {
			return true
		}
	}
	return false
}
