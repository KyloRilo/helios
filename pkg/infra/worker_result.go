package infra

import (
	"context"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

const (
	WorkerCheckpointCanceled            = "canceled"
	WorkerCheckpointUnknown             = "unknown"
	WorkerCheckpointCompletedUnreported = "completed_unreported"
)

// WorkerTaskResult is the exact fenced outcome of a worker task.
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

// WorkerCheckpoint is in-memory coordinator-loss evidence. It is never
// persisted by the worker and is acknowledged only after a leader durably
// records its observation marker.
type WorkerCheckpoint struct {
	BatchID             string    `json:"batch_id"`
	ClusterName         string    `json:"cluster_name"`
	CoordinatorID       string    `json:"coordinator_id"`
	CoordinatorInstance string    `json:"coordinator_instance"`
	WorkerID            string    `json:"worker_id"`
	WorkerInstance      string    `json:"worker_instance"`
	Generation          uint64    `json:"generation"`
	DispatchID          string    `json:"dispatch_id"`
	TaskID              string    `json:"task_id"`
	OperationID         string    `json:"operation_id"`
	ResourceName        string    `json:"resource_name"`
	Action              string    `json:"action"`
	ResultID            string    `json:"result_id,omitempty"`
	Outcome             string    `json:"outcome"`
	ProviderID          string    `json:"provider_id,omitempty"`
	Error               string    `json:"error,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

type WorkerCheckpointBatch struct {
	BatchID     string             `json:"batch_id"`
	Generation  uint64             `json:"generation"`
	Checkpoints []WorkerCheckpoint `json:"checkpoints"`
}

// WorkerResultObservation is the durable, non-acceptance marker handed to
// HELIOS-256. It deliberately carries no state mutation authority.
type WorkerResultObservation struct {
	ObservationID       string             `json:"observation_id"`
	ResultID            string             `json:"result_id"`
	BatchID             string             `json:"batch_id,omitempty"`
	ClusterName         string             `json:"cluster_name"`
	CoordinatorID       string             `json:"coordinator_id"`
	CoordinatorInstance string             `json:"coordinator_instance"`
	WorkerID            string             `json:"worker_id"`
	WorkerInstance      string             `json:"worker_instance"`
	Generation          uint64             `json:"generation"`
	DispatchID          string             `json:"dispatch_id"`
	TaskID              string             `json:"task_id"`
	OperationID         string             `json:"operation_id"`
	ResourceName        string             `json:"resource_name"`
	Action              string             `json:"action"`
	Outcome             string             `json:"outcome"`
	ProviderID          string             `json:"provider_id,omitempty"`
	Error               string             `json:"error,omitempty"`
	ObservedAt          time.Time          `json:"observed_at"`
	Checkpoints         []WorkerCheckpoint `json:"checkpoints,omitempty"`
}

// WorkerResultDisposition classifies a result before any acceptance write.
type WorkerResultDisposition string

const (
	WorkerResultAccepted    WorkerResultDisposition = "accepted"
	WorkerResultRejected    WorkerResultDisposition = "rejected"
	WorkerResultObserved    WorkerResultDisposition = "observed"
	WorkerResultReplayed    WorkerResultDisposition = "replayed"
	WorkerResultCheckpoints WorkerResultDisposition = "checkpoints"
)

// WorkerResultSink is the only accepted-result write path. Implementations
// must not expose resource-state writes to worker-originated results.
type WorkerResultSink interface {
	ApplyWorkerTaskResult(ctx context.Context, result WorkerTaskResult) error
}

// WorkerObservationSink durably appends post-loss observations without
// changing operation, task, provider, lease, resource, or retry state.
type WorkerObservationSink interface {
	RecordWorkerObservation(ctx context.Context, observation WorkerResultObservation) error
}

// LateResultObserver adapts post-loss/stale results to the observation sink.
type LateResultObserver interface {
	ObserveLateResult(ctx context.Context, result WorkerTaskResult) error
}

// WorkerResultCoordinator is the narrow coordinator surface needed by the
// dispatcher. It deliberately omits all resource-state methods.
type WorkerResultCoordinator interface {
	DispatchWorkerTask(ctx context.Context, req WorkerDispatchRequest) error
	ApplyWorkerTaskResult(ctx context.Context, result WorkerTaskResult) error
	RecordWorkerObservation(ctx context.Context, observation WorkerResultObservation) error
}

// WorkerLeaseValidator is the optional active-lease check used before a worker
// request. It is deliberately separate so read-only/test coordinators do not
// need to implement it.
type WorkerLeaseValidator interface {
	ValidateWorkerLease(ctx context.Context, lease OperationLease) error
}

type WorkerDispatchRequest struct {
	ClusterName           string
	OperationID           string
	TaskID                string
	ResourceName          string
	Action                string
	DispatchID            string
	Generation            uint64
	CoordinatorID         string
	CoordinatorInstance   string
	WorkerID              string
	WorkerInstance        string
	PayloadSHA256         string
	EstablishmentSequence uint64
	HeartbeatSequence     uint64
}

func ObservationFromCheckpoint(batch WorkerCheckpointBatch, checkpoint WorkerCheckpoint) WorkerResultObservation {
	return WorkerResultObservation{
		ObservationID:       checkpoint.ResultID,
		ResultID:            checkpoint.ResultID,
		BatchID:             batch.BatchID,
		ClusterName:         checkpoint.ClusterName,
		CoordinatorID:       checkpoint.CoordinatorID,
		CoordinatorInstance: checkpoint.CoordinatorInstance,
		WorkerID:            checkpoint.WorkerID,
		WorkerInstance:      checkpoint.WorkerInstance,
		Generation:          checkpoint.Generation,
		DispatchID:          checkpoint.DispatchID,
		TaskID:              checkpoint.TaskID,
		OperationID:         checkpoint.OperationID,
		ResourceName:        checkpoint.ResourceName,
		Action:              checkpoint.Action,
		Outcome:             checkpoint.Outcome,
		ProviderID:          checkpoint.ProviderID,
		Error:               checkpoint.Error,
		ObservedAt:          checkpoint.Timestamp,
		Checkpoints:         append([]WorkerCheckpoint(nil), batch.Checkpoints...),
	}
}

var _ = model.TaskUnknown
