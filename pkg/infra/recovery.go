package infra

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

// RecoveryAction describes what the recovery coordinator decided for an operation.
type RecoveryAction string

const (
	RecoveryResume      RecoveryAction = "resume"
	RecoverySupersede   RecoveryAction = "supersede"
	RecoveryIntervene   RecoveryAction = "needs_intervention"
	RecoveryNoop        RecoveryAction = "noop"
)

// RecoveryDecision records the outcome for a single recovered operation.
type RecoveryDecision struct {
	OperationID string         `json:"operation_id"`
	ClusterName string         `json:"cluster_name"`
	Action      RecoveryAction `json:"action"`
	Reason      string         `json:"reason"`
}

// RecoveryResult is the aggregate outcome of a recovery pass.
type RecoveryResult struct {
	Decisions []RecoveryDecision `json:"decisions"`
	Errors    []string           `json:"errors,omitempty"`
	Timestamp time.Time          `json:"timestamp"`
}

func (r *RecoveryResult) HasErrors() bool { return len(r.Errors) > 0 }

// OperationStore provides read access to operation state from the Raft FSM.
type OperationStore interface {
	NonTerminalOperations() []model.Operation
	GetActiveOp(clusterName string) *ActiveOp
	CurrentFencingToken(clusterName string) uint64
}

// ActiveOp tracks which operation owns a cluster (re-exported for the interface).
// Matches the raft package type.
type ActiveOp struct {
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

// OperationWriter persists recovery decisions back through the Raft log.
type OperationWriter interface {
	UpdateOperationStatus(operationID string, status model.OpStatus, errMsg string) error
	ClearActiveOp(clusterName, operationID string, fencingToken uint64) error
	SetActiveOp(clusterName, operationID string, fencingToken uint64) error
}

// RecoveryOption configures an OperationRecovery.
type RecoveryOption func(*OperationRecovery)

func WithRecoveryObserver(o *ClusterObserver) RecoveryOption {
	return func(r *OperationRecovery) { r.observer = o }
}

func WithRecoveryTimeout(d time.Duration) RecoveryOption {
	return func(r *OperationRecovery) { r.timeout = d }
}

// OperationRecovery coordinates the recovery of interrupted operations after
// a leader election. It inspects non-terminal operations, refreshes provider
// state for uncertain tasks, and decides whether to resume, supersede, or
// escalate each operation.
type OperationRecovery struct {
	store    OperationStore
	writer   OperationWriter
	stateLoader model.ResourceStateStore
	observer    *ClusterObserver
	timeout     time.Duration
}

func NewOperationRecovery(
	store OperationStore,
	writer OperationWriter,
	stateLoader model.ResourceStateStore,
	opts ...RecoveryOption,
) *OperationRecovery {
	r := &OperationRecovery{
		store:       store,
		writer:      writer,
		stateLoader: stateLoader,
		timeout:     30 * time.Second,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Recover performs a single recovery pass. It should be called once after a
// new leader is elected. The method is synchronous — the caller should run
// it in a goroutine if needed.
func (r *OperationRecovery) Recover(ctx context.Context) *RecoveryResult {
	result := &RecoveryResult{Timestamp: time.Now().UTC()}

	ops := r.store.NonTerminalOperations()
	if len(ops) == 0 {
		return result
	}

	log.Printf("recovery: found %d non-terminal operations", len(ops))

	// Group by cluster for per-cluster serialization
	byCluster := make(map[string][]model.Operation)
	for _, op := range ops {
		byCluster[op.ClusterName] = append(byCluster[op.ClusterName], op)
	}

	for clusterName, clusterOps := range byCluster {
		decisions, errs := r.recoverCluster(ctx, clusterName, clusterOps)
		result.Decisions = append(result.Decisions, decisions...)
		result.Errors = append(result.Errors, errs...)
	}

	return result
}

func (r *OperationRecovery) recoverCluster(
	ctx context.Context,
	clusterName string,
	ops []model.Operation,
) ([]RecoveryDecision, []string) {
	var decisions []RecoveryDecision
	var errs []string

	// If there's an active op lock, check if it's stale
	activeOp := r.store.GetActiveOp(clusterName)

	// Find the most recent non-terminal operation (by CreatedAt)
	var latest *model.Operation
	for i := range ops {
		if latest == nil || ops[i].CreatedAt.After(latest.CreatedAt) {
			latest = &ops[i]
		}
	}

	for i := range ops {
		op := &ops[i]
		decision := r.recoverOperation(ctx, clusterName, op, latest, activeOp)
		decisions = append(decisions, decision)

		if err := r.applyDecision(clusterName, op, decision, activeOp); err != nil {
			errs = append(errs, fmt.Sprintf("applying recovery for %s: %v", op.ID, err))
		}
	}

	return decisions, errs
}

func (r *OperationRecovery) recoverOperation(
	ctx context.Context,
	clusterName string,
	op *model.Operation,
	latest *model.Operation,
	activeOp *ActiveOp,
) RecoveryDecision {
	decision := RecoveryDecision{
		OperationID: op.ID,
		ClusterName: clusterName,
	}

	// Pending or accepted operations that never started running can be superseded
	// if there's a newer operation, or resumed if they're the latest.
	if op.Status == model.OpPending || op.Status == model.OpAccepted {
		if latest != nil && latest.ID != op.ID {
			decision.Action = RecoverySupersede
			decision.Reason = "newer operation exists"
			return decision
		}
		decision.Action = RecoverySupersede
		decision.Reason = "operation never started executing"
		return decision
	}

	// Interrupted operations are explicitly retryable
	if op.Status == model.OpInterrupted {
		if latest != nil && latest.ID != op.ID {
			decision.Action = RecoverySupersede
			decision.Reason = "newer operation supersedes interrupted one"
			return decision
		}
		decision.Action = r.checkAndDecideResume(ctx, clusterName, op)
		if decision.Action == RecoveryResume {
			decision.Reason = "interrupted operation can be resumed"
		} else {
			decision.Reason = "interrupted operation has uncertain provider state"
		}
		return decision
	}

	// Running operations from a dead leader — check provider state
	if op.Status == model.OpRunning {
		if latest != nil && latest.ID != op.ID {
			decision.Action = RecoverySupersede
			decision.Reason = "newer operation supersedes running one from dead leader"
			return decision
		}
		decision.Action = r.checkAndDecideResume(ctx, clusterName, op)
		if decision.Action == RecoveryResume {
			decision.Reason = "running operation from dead leader can be resumed after provider check"
		} else {
			decision.Reason = "running operation has uncertain provider state, needs intervention"
		}
		return decision
	}

	// Failed operations (now retryable) — supersede if newer exists
	if op.Status == model.OpFailed {
		if latest != nil && latest.ID != op.ID {
			decision.Action = RecoverySupersede
			decision.Reason = "newer operation supersedes failed one"
			return decision
		}
		decision.Action = RecoveryResume
		decision.Reason = "failed operation can be retried"
		return decision
	}

	decision.Action = RecoveryNoop
	decision.Reason = "no recovery action needed"
	return decision
}

// checkAndDecideResume verifies provider state for tasks with uncertain
// outcomes. If all uncertain tasks can be resolved, the operation can be
// resumed. Otherwise, it needs intervention.
func (r *OperationRecovery) checkAndDecideResume(
	ctx context.Context,
	clusterName string,
	op *model.Operation,
) RecoveryAction {
	if r.observer == nil || r.stateLoader == nil {
		return RecoveryResume
	}

	// Check tasks with uncertain outcomes (running, dispatched, unknown)
	hasUncertain := false
	for _, t := range op.Tasks {
		if t.Status == model.TaskRunning || t.Status == model.TaskDispatched || t.Status == model.TaskUnknown {
			hasUncertain = true
			break
		}
	}

	if !hasUncertain {
		return RecoveryResume
	}

	// Load cluster resource state and observe provider state
	clusterState, err := r.stateLoader.LoadResourceState(clusterName)
	if err != nil {
		log.Printf("recovery: loading resource state for %s: %v", clusterName, err)
		return RecoveryIntervene
	}

	obsCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	obsResult := r.observer.Observe(obsCtx, clusterState)
	if len(obsResult.Errors) > 0 {
		log.Printf("recovery: observation errors for %s: %d", clusterName, len(obsResult.Errors))
	}

	obsMap := obsResult.Observed.ResourceMap()

	// Check each uncertain task against observed state
	for _, t := range op.Tasks {
		if t.Status != model.TaskRunning && t.Status != model.TaskDispatched && t.Status != model.TaskUnknown {
			continue
		}

		obs := obsMap[t.ResourceName]
		if obs == nil || obs.Status == model.ObsUnknown {
			return RecoveryIntervene
		}
	}

	return RecoveryResume
}

func (r *OperationRecovery) applyDecision(
	clusterName string,
	op *model.Operation,
	decision RecoveryDecision,
	activeOp *ActiveOp,
) error {
	switch decision.Action {
	case RecoverySupersede:
		if err := r.writer.UpdateOperationStatus(op.ID, model.OpSuperseded, decision.Reason); err != nil {
			return err
		}
		// Clear active op if this operation held the lock
		if activeOp != nil && activeOp.OperationID == op.ID {
			return r.writer.ClearActiveOp(clusterName, op.ID, activeOp.FencingToken)
		}

	case RecoveryIntervene:
		if err := r.writer.UpdateOperationStatus(op.ID, model.OpNeedsIntervention, decision.Reason); err != nil {
			return err
		}
		if activeOp != nil && activeOp.OperationID == op.ID {
			return r.writer.ClearActiveOp(clusterName, op.ID, activeOp.FencingToken)
		}

	case RecoveryResume:
		// Resume is handled by the caller — the recovery coordinator just
		// identifies resumable operations. The actual resume happens through
		// the normal OperationExecutor.ResumeOperation path.
		return nil

	case RecoveryNoop:
		return nil
	}

	return nil
}
