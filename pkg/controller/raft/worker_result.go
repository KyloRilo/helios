package raft

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

type DispatchWorkerTaskPayload struct {
	ClusterName           string `json:"cluster_name"`
	OperationID           string `json:"operation_id"`
	TaskID                string `json:"task_id"`
	ResourceName          string `json:"resource_name"`
	Action                string `json:"action"`
	DispatchID            string `json:"dispatch_id"`
	FencingToken          uint64 `json:"fencing_token"`
	CoordinatorID         string `json:"coordinator_id"`
	CoordinatorInstance   string `json:"coordinator_instance"`
	WorkerID              string `json:"worker_id"`
	WorkerInstance        string `json:"worker_instance"`
	PayloadSHA256         string `json:"payload_sha256"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
}

type ApplyWorkerTaskResultPayload struct {
	infra.WorkerTaskResult
}

type RecordWorkerObservationPayload struct {
	infra.WorkerResultObservation
}

func assignmentForTask(op *model.Operation, taskID string) (*model.Task, *model.WorkerTaskAssignment, bool) {
	for i := range op.Tasks {
		task := &op.Tasks[i]
		if task.ID != taskID {
			continue
		}
		if task.WorkerAssignment == nil {
			return task, nil, false
		}
		assignment := *task.WorkerAssignment
		return task, &assignment, true
	}
	return nil, nil, false
}

func (f *OperationFSM) applyDispatchWorkerTask(data json.RawMessage) interface{} {
	var p DispatchWorkerTaskPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal dispatch_worker_task: %w", err)
	}
	if p.DispatchID == "" || p.OperationID == "" || p.TaskID == "" || p.ResourceName == "" ||
		p.Action == "" || p.PayloadSHA256 == "" || p.CoordinatorID == "" || p.CoordinatorInstance == "" ||
		p.WorkerID == "" || p.WorkerInstance == "" || p.FencingToken == 0 {
		return fmt.Errorf("%w: incomplete worker dispatch", infra.ErrInvalidOperationLease)
	}
	op, err := f.operationForMutation(p.ClusterName, p.OperationID, p.FencingToken)
	if err != nil {
		return err
	}
	if op.Status != model.OpRunning {
		return fmt.Errorf("%w: operation %s is %s", infra.ErrInvalidOperationLease, op.ID, op.Status)
	}
	if op.CoordinatorID == "" || op.CoordinatorInstance == "" {
		return fmt.Errorf("%w: operation %s has no coordinator binding", infra.ErrInvalidOperationLease, op.ID)
	}
	if op.CoordinatorID != p.CoordinatorID || op.CoordinatorInstance != p.CoordinatorInstance {
		return fmt.Errorf("%w: operation %s belongs to coordinator %s/%s", infra.ErrInvalidOperationLease, op.ID, op.CoordinatorID, op.CoordinatorInstance)
	}
	task, assignment, hasAssignment := assignmentForTask(op, p.TaskID)
	if task == nil {
		return fmt.Errorf("%w: task %s in operation %s", infra.ErrOperationNotFound, p.TaskID, p.OperationID)
	}
	if task.ResourceName != p.ResourceName || task.Action != p.Action {
		return fmt.Errorf("%w: task %s is %s/%s", infra.ErrInvalidOperationLease, p.TaskID, task.ResourceName, task.Action)
	}
	if hasAssignment {
		if assignment.DispatchID == p.DispatchID && assignment.Generation == p.FencingToken &&
			assignment.CoordinatorID == p.CoordinatorID && assignment.CoordinatorInstance == p.CoordinatorInstance &&
			assignment.WorkerID == p.WorkerID && assignment.WorkerInstance == p.WorkerInstance &&
			assignment.PayloadSHA256 == p.PayloadSHA256 {
			return nil
		}
		return fmt.Errorf("%w: task %s already assigned to dispatch %s", infra.ErrInvalidOperationLease, p.TaskID, assignment.DispatchID)
	}
	if task.Status != model.TaskPending {
		return fmt.Errorf("%w: task %s is %s", infra.ErrInvalidOperationLease, p.TaskID, task.Status)
	}

	clone := op.Clone()
	cloneTask, cloneAssignment, _ := assignmentForTask(clone, p.TaskID)
	if cloneTask == nil {
		return fmt.Errorf("%w: task %s in operation %s", infra.ErrOperationNotFound, p.TaskID, p.OperationID)
	}
	if cloneAssignment != nil {
		return fmt.Errorf("%w: task %s already assigned", infra.ErrInvalidOperationLease, p.TaskID)
	}
	if err := cloneTask.Transition(model.TaskDispatched); err != nil {
		return err
	}
	cloneTask.WorkerAssignment = &model.WorkerTaskAssignment{
		DispatchID:            p.DispatchID,
		Generation:            p.FencingToken,
		CoordinatorID:         p.CoordinatorID,
		CoordinatorInstance:   p.CoordinatorInstance,
		WorkerID:              p.WorkerID,
		WorkerInstance:        p.WorkerInstance,
		PayloadSHA256:         p.PayloadSHA256,
		EstablishmentSequence: p.EstablishmentSequence,
		HeartbeatSequence:     p.HeartbeatSequence,
		AssignedAt:            time.Now().UTC(),
	}
	clone.UpdatedAt = time.Now().UTC()
	f.operations[clone.ID] = clone
	return nil
}

func validateWorkerResultBinding(op *model.Operation, assignment *model.WorkerTaskAssignment, task *model.Task, result infra.WorkerTaskResult) error {
	if result.ResultID == "" || result.DispatchID == "" || result.TaskID == "" || result.OperationID == "" ||
		result.ResourceName == "" || result.Action == "" || result.PayloadSHA256 == "" ||
		result.CoordinatorID == "" || result.CoordinatorInstance == "" || result.WorkerID == "" ||
		result.WorkerInstance == "" || result.Generation == 0 || result.EstablishmentSequence == 0 ||
		result.HeartbeatSequence == 0 {
		return fmt.Errorf("%w: incomplete worker result", infra.ErrInvalidOperationLease)
	}
	if op.ID != result.OperationID || task.ID != result.TaskID || task.ResourceName != result.ResourceName || task.Action != result.Action {
		return fmt.Errorf("%w: result task binding mismatch", infra.ErrInvalidOperationLease)
	}
	if assignment.Generation != result.Generation || assignment.CoordinatorID != result.CoordinatorID ||
		assignment.CoordinatorInstance != result.CoordinatorInstance || assignment.WorkerID != result.WorkerID ||
		assignment.WorkerInstance != result.WorkerInstance || assignment.DispatchID != result.DispatchID ||
		assignment.PayloadSHA256 != result.PayloadSHA256 || assignment.EstablishmentSequence != result.EstablishmentSequence {
		return fmt.Errorf("%w: result assignment mismatch", infra.ErrInvalidOperationLease)
	}
	if result.HeartbeatSequence > assignment.HeartbeatSequence {
		return fmt.Errorf("%w: result heartbeat sequence exceeds assignment", infra.ErrStaleFencingToken)
	}
	if task.FencingToken != result.Generation || op.FencingToken != result.Generation {
		return fmt.Errorf("%w: result generation mismatch", infra.ErrStaleFencingToken)
	}
	return nil
}

func (f *OperationFSM) applyWorkerTaskResult(data json.RawMessage) interface{} {
	var p ApplyWorkerTaskResultPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal apply_worker_task_result: %w", err)
	}
	result := p.WorkerTaskResult
	op := f.operations[result.OperationID]
	if op == nil {
		return fmt.Errorf("%w: %s", ErrOperationNotFound, result.OperationID)
	}
	if op.CoordinatorID == "" || op.CoordinatorInstance == "" {
		return fmt.Errorf("%w: operation %s has no coordinator binding", infra.ErrInvalidOperationLease, op.ID)
	}
	active := f.activeOps[op.ClusterName]
	if active == nil || active.OperationID != op.ID || active.FencingToken != result.Generation {
		return fmt.Errorf("%w: operation %s is not the active generation", infra.ErrStaleFencingToken, op.ID)
	}
	task, assignment, hasAssignment := assignmentForTask(op, result.TaskID)
	if task == nil {
		return fmt.Errorf("%w: task %s in operation %s", ErrOperationNotFound, result.TaskID, result.OperationID)
	}
	if !hasAssignment || assignment == nil {
		return fmt.Errorf("%w: task %s has no worker assignment", infra.ErrInvalidOperationLease, result.TaskID)
	}
	if err := validateWorkerResultBinding(op, assignment, task, result); err != nil {
		return err
	}

	if task.WorkerResult != nil {
		existing := *task.WorkerResult
		if existing.ResultID == result.ResultID && model.WorkerResultFingerprint(existing) == model.WorkerResultFingerprint(modelWorkerResult(result)) {
			return nil
		}
		return fmt.Errorf("%w: task %s already has result %s", infra.ErrInvalidOperationLease, result.TaskID, existing.ResultID)
	}
	if f.workerResultIDUsed(result.ResultID) {
		return fmt.Errorf("%w: result ID %s already used", infra.ErrInvalidOperationLease, result.ResultID)
	}

	target := model.TaskFailed
	if result.Success {
		target = model.TaskSucceeded
	}
	clone := op.Clone()
	cloneTask, _, _ := assignmentForTask(clone, result.TaskID)
	if cloneTask == nil {
		return fmt.Errorf("%w: task %s in operation %s", ErrOperationNotFound, result.TaskID, result.OperationID)
	}
	if cloneTask.Status == model.TaskDispatched || cloneTask.Status == model.TaskUnknown {
		if err := cloneTask.Transition(model.TaskRunning); err != nil {
			return err
		}
	}
	if err := cloneTask.Transition(target); err != nil {
		return err
	}
	cloneTask.ProviderID = result.ProviderID
	cloneTask.Error = result.Error
	storedResult := modelWorkerResult(result)
	cloneTask.WorkerResult = &storedResult
	clone.UpdatedAt = time.Now().UTC()
	f.operations[clone.ID] = clone
	return nil
}

func modelWorkerResult(result infra.WorkerTaskResult) model.WorkerTaskResult {
	return model.WorkerTaskResult{
		DispatchID:            result.DispatchID,
		ResultID:              result.ResultID,
		TaskID:                result.TaskID,
		OperationID:           result.OperationID,
		ResourceName:          result.ResourceName,
		Action:                result.Action,
		Generation:            result.Generation,
		CoordinatorID:         result.CoordinatorID,
		CoordinatorInstance:   result.CoordinatorInstance,
		WorkerID:              result.WorkerID,
		WorkerInstance:        result.WorkerInstance,
		Success:               result.Success,
		ProviderID:            result.ProviderID,
		Error:                 result.Error,
		PayloadSHA256:         result.PayloadSHA256,
		EstablishmentSequence: result.EstablishmentSequence,
		HeartbeatSequence:     result.HeartbeatSequence,
	}
}

func (f *OperationFSM) applyRecordWorkerObservation(data json.RawMessage) interface{} {
	var p RecordWorkerObservationPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal record_worker_observation: %w", err)
	}
	observation := p.WorkerResultObservation
	if observation.ObservationID == "" || observation.ResultID == "" || observation.OperationID == "" {
		return fmt.Errorf("%w: incomplete worker observation", infra.ErrInvalidOperationLease)
	}
	op := f.operations[observation.OperationID]
	if op == nil {
		return fmt.Errorf("%w: %s", ErrOperationNotFound, observation.OperationID)
	}
	for _, existing := range op.Observations {
		if existing.ResultID == observation.ResultID {
			if existing.ObservationID == observation.ObservationID && existing.Outcome == observation.Outcome &&
				existing.Generation == observation.Generation && existing.DispatchID == observation.DispatchID &&
				existing.TaskID == observation.TaskID && existing.WorkerInstance == observation.WorkerInstance &&
				existing.CoordinatorInstance == observation.CoordinatorInstance {
				return nil
			}
			return fmt.Errorf("%w: result %s", infra.ErrInvalidOperationLease, observation.ResultID)
		}
	}
	if f.workerResultIDUsed(observation.ResultID) {
		return fmt.Errorf("%w: result %s already used", infra.ErrInvalidOperationLease, observation.ResultID)
	}
	redactor := op.Redactor()
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	observation.ProviderID = redactor.Redact(observation.ProviderID)
	observation.Error = redactor.Redact(observation.Error)
	clone := op.Clone()
	clone.Observations = append(clone.Observations, model.WorkerResultObservation{
		ObservationID:       observation.ObservationID,
		ResultID:            observation.ResultID,
		BatchID:             observation.BatchID,
		ClusterName:         observation.ClusterName,
		CoordinatorID:       observation.CoordinatorID,
		CoordinatorInstance: observation.CoordinatorInstance,
		WorkerID:            observation.WorkerID,
		WorkerInstance:      observation.WorkerInstance,
		Generation:          observation.Generation,
		DispatchID:          observation.DispatchID,
		TaskID:              observation.TaskID,
		OperationID:         observation.OperationID,
		ResourceName:        observation.ResourceName,
		Action:              observation.Action,
		Outcome:             observation.Outcome,
		ProviderID:          observation.ProviderID,
		Error:               observation.Error,
		ObservedAt:          observation.ObservedAt,
	})
	clone.UpdatedAt = time.Now().UTC()
	f.operations[clone.ID] = clone
	return nil
}
