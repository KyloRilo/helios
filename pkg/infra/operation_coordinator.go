package infra

import (
	"context"
	"errors"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

var (
	ErrOperationNotFound     = errors.New("operation not found")
	ErrIdempotencyConflict   = errors.New("idempotency conflict")
	ErrClusterBusy           = errors.New("cluster has an active operation")
	ErrStaleFencingToken     = errors.New("stale fencing token")
	ErrActiveOpMismatch      = errors.New("active operation mismatch")
	ErrInvalidOperationLease = errors.New("invalid operation lease")
	ErrCoordinatorNotLeader  = errors.New("operation coordinator is not the Raft leader")
	ErrOperationFailed       = errors.New("durable operation failed")
	ErrOperationInterrupted  = errors.New("durable operation interrupted")
)

// OperationLease identifies the exclusive per-cluster mutation lease held by
// an operation. All progress and completion writes must present this lease.
type OperationLease struct {
	ClusterName  string
	OperationID  string
	FencingToken uint64
}

// SubmittedOperation is the durable result of submitting a mutation intent.
type SubmittedOperation struct {
	Operation model.Operation
	Lease     OperationLease
	Existing  bool
}

// OperationCoordinator persists operation intent, serializes mutation per
// cluster, and allocates fencing generations before provider side effects.
type OperationCoordinator interface {
	Submit(ctx context.Context, op *model.Operation) (*SubmittedOperation, error)
	Acquire(ctx context.Context, clusterName, operationID string) (*OperationLease, error)
	Start(ctx context.Context, lease OperationLease) error
	Validate(ctx context.Context, lease OperationLease) error
	UpdateTask(ctx context.Context, lease OperationLease, taskID string, status model.TaskStatus, providerID, errMsg string) error
	Complete(ctx context.Context, lease OperationLease, status model.OpStatus, errMsg string) error
	Clear(ctx context.Context, lease OperationLease) error
}

// OperationCoordinatorFunc adapts a function into a lease validator used by
// the plan executor before each provider mutation.
type OperationCoordinatorFunc func(context.Context, OperationLease) error

func coordinatorError(op string, err error) error {
	return coordinatorErrorWithRedactor(op, err, nil)
}

func coordinatorErrorWithRedactor(op string, err error, redactor *secret.Redactor) error {
	if err == nil {
		return nil
	}
	wrapped := fmt.Errorf("%s: %w", op, err)
	return secret.NewSafeError(wrapped, redactor)
}
