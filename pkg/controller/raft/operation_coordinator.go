package raft

import (
	"context"
	"errors"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

const coordinatorApplyTimeout = 10 * time.Second

// OperationCoordinator adapts the replicated OperationFSM to the durable
// operation coordinator used by mutation workflows.
type OperationCoordinator struct {
	raft            *RaftService
	timeout         time.Duration
	coordinatorID   string
	workerID        string
	coordinatorInst string
}

func NewOperationCoordinator(raft *RaftService) *OperationCoordinator {
	return &OperationCoordinator{raft: raft, timeout: coordinatorApplyTimeout}
}

// ConfigureWorkerContext supplies non-secret coordinator/worker identity to
// executor resource metadata writes. It does not affect Raft ownership.
func (c *OperationCoordinator) ConfigureWorkerContext(coordinatorID, workerID, coordinatorInstance string) {
	c.coordinatorID = coordinatorID
	c.workerID = workerID
	c.coordinatorInst = coordinatorInstance
}

// WorkerCoordinatorContext returns the configured identity tuple.
func (c *OperationCoordinator) WorkerCoordinatorContext() (string, string, string) {
	return c.coordinatorID, c.workerID, c.coordinatorInst
}

func (c *OperationCoordinator) ValidateWorkerLease(ctx context.Context, lease infra.OperationLease) error {
	return c.Validate(ctx, lease)
}

func (c *OperationCoordinator) Submit(ctx context.Context, op *model.Operation) (*infra.SubmittedOperation, error) {
	if op == nil {
		return nil, infra.ErrInvalidOperationLease
	}
	resp, err := c.apply(ctx, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})
	if err != nil {
		return nil, err
	}
	result, ok := resp.(SubmitOperationResult)
	if !ok {
		return nil, infra.ErrInvalidOperationLease
	}
	return &infra.SubmittedOperation{
		Operation: result.Operation,
		Lease: infra.OperationLease{
			ClusterName:  result.Operation.ClusterName,
			OperationID:  result.Operation.ID,
			FencingToken: result.Operation.FencingToken,
		},
		Existing: result.Existing,
	}, nil
}

func (c *OperationCoordinator) Acquire(ctx context.Context, clusterName, operationID string) (*infra.OperationLease, error) {
	resp, err := c.apply(ctx, CmdAcquireOperation, AcquireOperationPayload{
		ClusterName: clusterName,
		OperationID: operationID,
	})
	if err != nil {
		return nil, err
	}
	result, ok := resp.(OperationLeaseResult)
	if !ok {
		return nil, infra.ErrInvalidOperationLease
	}
	lease := infra.OperationLease{
		ClusterName:  result.ClusterName,
		OperationID:  result.OperationID,
		FencingToken: result.FencingToken,
	}
	return &lease, nil
}

func (c *OperationCoordinator) Start(ctx context.Context, lease infra.OperationLease) error {
	_, err := c.apply(ctx, CmdStartOperation, OperationMutationPayload{
		ClusterName:  lease.ClusterName,
		OperationID:  lease.OperationID,
		FencingToken: lease.FencingToken,
	})
	return err
}

func (c *OperationCoordinator) Validate(ctx context.Context, lease infra.OperationLease) error {
	if err := c.raft.VerifyLeader(); err != nil {
		return err
	}
	active := c.raft.FSM().GetActiveOp(lease.ClusterName)
	if active == nil {
		return infra.ErrStaleFencingToken
	}
	if active.OperationID != lease.OperationID || active.FencingToken != lease.FencingToken {
		return infra.ErrStaleFencingToken
	}
	return nil
}

func (c *OperationCoordinator) UpdateTask(
	ctx context.Context,
	lease infra.OperationLease,
	taskID string,
	status model.TaskStatus,
	providerID, errMsg string,
) error {
	_, err := c.apply(ctx, CmdUpdateTask, UpdateTaskPayload{
		ClusterName:  lease.ClusterName,
		OperationID:  lease.OperationID,
		FencingToken: lease.FencingToken,
		TaskID:       taskID,
		Status:       status,
		ProviderID:   providerID,
		Error:        errMsg,
	})
	return err
}

func (c *OperationCoordinator) Complete(ctx context.Context, lease infra.OperationLease, status model.OpStatus, errMsg string) error {
	_, err := c.apply(ctx, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName:  lease.ClusterName,
		OperationID:  lease.OperationID,
		FencingToken: lease.FencingToken,
		Status:       status,
		Error:        errMsg,
	})
	return err
}

func (c *OperationCoordinator) Clear(ctx context.Context, lease infra.OperationLease) error {
	_, err := c.apply(ctx, CmdClearActiveOp, ClearActiveOpPayload{
		ClusterName:  lease.ClusterName,
		OperationID:  lease.OperationID,
		FencingToken: lease.FencingToken,
	})
	return err
}

func (c *OperationCoordinator) apply(ctx context.Context, cmdType CmdType, payload interface{}) (interface{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.raft.VerifyLeader(); err != nil {
		return nil, err
	}
	cmd, err := MakeCommand(cmdType, payload)
	if err != nil {
		return nil, err
	}
	resp, err := c.raft.ApplyCommandResult(cmd, c.timeout)
	if err != nil {
		return nil, mapCoordinatorError(err)
	}
	return resp, nil
}

func mapCoordinatorError(err error) error {
	switch {
	case errors.Is(err, ErrOperationNotFound):
		return infra.ErrOperationNotFound
	case errors.Is(err, ErrIdempotencyConflict):
		return infra.ErrIdempotencyConflict
	case errors.Is(err, ErrClusterBusy):
		return infra.ErrClusterBusy
	case errors.Is(err, ErrStaleFencingToken):
		return infra.ErrStaleFencingToken
	case errors.Is(err, ErrActiveOpMismatch):
		return infra.ErrActiveOpMismatch
	case errors.Is(err, ErrInvalidOperationLease):
		return infra.ErrInvalidOperationLease
	case errors.Is(err, ErrInvalidOperationRecovery):
		return infra.ErrInvalidOperationLease
	case errors.Is(err, ErrNotLeader):
		return infra.ErrCoordinatorNotLeader
	default:
		return err
	}
}

// OperationStore exposes the FSM reads needed by recovery.
func (c *OperationCoordinator) NonTerminalOperations() []model.Operation {
	return c.raft.FSM().NonTerminalOperations()
}

func (c *OperationCoordinator) GetActiveOp(clusterName string) *infra.ActiveOp {
	active := c.raft.FSM().GetActiveOp(clusterName)
	if active == nil {
		return nil
	}
	return &infra.ActiveOp{OperationID: active.OperationID, FencingToken: active.FencingToken}
}

func (c *OperationCoordinator) CurrentFencingToken(clusterName string) uint64 {
	return c.raft.FSM().CurrentFencingToken(clusterName)
}

// UpdateOperationStatus applies a recovery transition through the Raft log.
// It deliberately does not require the old active lease: after leader death
// that lease may be stale or absent. The FSM still validates the operation
// state transition before mutating the record.
func (c *OperationCoordinator) UpdateOperationStatus(operationID string, status model.OpStatus, errMsg string) error {
	op := c.raft.FSM().GetOperation(operationID)
	if op == nil {
		return infra.ErrOperationNotFound
	}
	_, err := c.apply(context.Background(), CmdRecoverOperation, RecoverOperationStatusPayload{
		OperationID: operationID,
		Status:      status,
		Error:       errMsg,
		Reason:      errMsg,
	})
	return err
}

func (c *OperationCoordinator) DispatchWorkerTask(ctx context.Context, req infra.WorkerDispatchRequest) error {
	_, err := c.apply(ctx, CmdDispatchWorkerTask, DispatchWorkerTaskPayload{
		ClusterName:           req.ClusterName,
		OperationID:           req.OperationID,
		TaskID:                req.TaskID,
		ResourceName:          req.ResourceName,
		Action:                req.Action,
		DispatchID:            req.DispatchID,
		FencingToken:          req.Generation,
		CoordinatorID:         req.CoordinatorID,
		CoordinatorInstance:   req.CoordinatorInstance,
		WorkerID:              req.WorkerID,
		WorkerInstance:        req.WorkerInstance,
		PayloadSHA256:         req.PayloadSHA256,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
	})
	return err
}

func (c *OperationCoordinator) ApplyWorkerTaskResult(ctx context.Context, result infra.WorkerTaskResult) error {
	_, err := c.apply(ctx, CmdApplyWorkerTaskResult, ApplyWorkerTaskResultPayload{WorkerTaskResult: result})
	return err
}

func (c *OperationCoordinator) RecordWorkerObservation(ctx context.Context, observation infra.WorkerResultObservation) error {
	_, err := c.apply(ctx, CmdRecordWorkerObservation, RecordWorkerObservationPayload{WorkerResultObservation: observation})
	return err
}

func (c *OperationCoordinator) SetActiveOp(clusterName, operationID string, fencingToken uint64) error {
	_, err := c.apply(context.Background(), CmdSetActiveOp, SetActiveOpPayload{
		ClusterName:  clusterName,
		OperationID:  operationID,
		FencingToken: fencingToken,
	})
	return err
}

func (c *OperationCoordinator) ClearActiveOp(clusterName, operationID string, fencingToken uint64) error {
	return c.Clear(context.Background(), infra.OperationLease{
		ClusterName:  clusterName,
		OperationID:  operationID,
		FencingToken: fencingToken,
	})
}
