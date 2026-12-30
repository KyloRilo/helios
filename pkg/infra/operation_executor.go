package infra

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

// durableCompletionTimeout bounds post-execution coordinator writes and Start
// cleanup. Cancellation of provider work must not prevent terminal outcomes or
// startup cleanup from being committed, but cleanup must not hang forever.
const durableCompletionTimeout = 10 * time.Second

// OperationExecutor wraps PlanExecutor and integrates with the Operation/Task
// model for durable execution tracking and recovery from partial failures.
type OperationExecutor struct {
	executor *PlanExecutor
	metrics  *Metrics
}

func NewOperationExecutor(executor *PlanExecutor) *OperationExecutor {
	return &OperationExecutor{executor: executor}
}

func NewOperationExecutorWithMetrics(executor *PlanExecutor, m *Metrics) *OperationExecutor {
	return &OperationExecutor{executor: executor, metrics: m}
}

func operationForPlan(plan *InfraPlan, clusterState *model.ClusterResourceState, opType model.OpType) *model.Operation {
	key := plan.IdempotencyKey
	if key == "" && clusterState != nil && clusterState.Incarnation != "" {
		// An operation belongs to one create/teardown lifetime. Keep the
		// revision-derived key for in-lifetime dedup, and append the cluster
		// incarnation so a recreated cluster cannot replay a prior lifetime's
		// operation when its config revision is unchanged.
		key = model.IdempotencyKeyFor(plan.ClusterName, opType, plan.DesiredRev) + ":" + clusterState.Incarnation
	}
	var op *model.Operation
	if key != "" {
		op = model.NewOperationWithKey(plan.ClusterName, opType, plan.DesiredRev, key)
	} else {
		op = model.NewOperation(plan.ClusterName, opType, plan.DesiredRev)
	}
	for _, action := range plan.Actions {
		if action.Op == InfraOpNoop || action.Op == InfraOpUnknown {
			continue
		}
		task := model.NewTask(op.ID, action.ResourceName, string(action.Op))
		op.AddTasks(task)
	}
	return op
}

func ensurePlanResources(plan *InfraPlan, clusterState *model.ClusterResourceState) {
	for _, action := range plan.Actions {
		if action.Op == InfraOpNoop || action.Op == InfraOpUnknown {
			continue
		}
		ensureResourceForAction(clusterState, action, plan.DesiredRev)
	}
}

func (oe *OperationExecutor) redactorForPlan(plan *InfraPlan) *secret.Redactor {
	if oe == nil || oe.executor == nil {
		return secret.NewRedactor()
	}
	return oe.executor.redactorForPlan(plan)
}

func (oe *OperationExecutor) redactor() *secret.Redactor {
	return oe.redactorForPlan(nil)
}

func (oe *OperationExecutor) recordTaskResult(op *model.Operation, ar ActionResult) error {
	task := op.TaskByResource(ar.ResourceName)
	if task == nil {
		return nil
	}
	redactor := op.Redactor()
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	if err := task.Transition(model.TaskDispatched); err != nil {
		return err
	}
	if err := task.Transition(model.TaskRunning); err != nil {
		return err
	}
	if ar.Success {
		task.ProviderID = redactor.Redact(ar.ProviderID)
		return task.Transition(model.TaskSucceeded)
	}
	task.SetErrorWithRedactor(ar.Error, redactor)
	return task.Transition(model.TaskFailed)
}

func (oe *OperationExecutor) completeOperation(op *model.Operation, result *ExecutionResult) error {
	status := model.OpSucceeded
	if result.Interrupted {
		status = model.OpInterrupted
	} else if result.HasFailures() {
		op.Error = "one or more tasks failed"
		status = model.OpFailed
	}
	return op.Transition(status)
}

// persistTaskProgress applies a task result to the in-memory operation and
// writes the full dispatched/running/terminal transition sequence through the
// coordinator. It is called while execution is still in progress so a
// persistence failure can prevent later levels from mutating providers.
func (oe *OperationExecutor) persistTaskProgress(
	ctx context.Context,
	coordinator OperationCoordinator,
	lease OperationLease,
	op *model.Operation,
	ar ActionResult,
) error {
	task := op.TaskByResource(ar.ResourceName)
	if task == nil {
		return nil
	}
	if task.Status.IsTerminal() {
		return nil
	}
	redactor := op.Redactor()
	if err := oe.recordTaskResult(op, ar); err != nil {
		return coordinatorErrorWithRedactor("record task", err, redactor)
	}
	var err error
	if ar.Success {
		err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskDispatched, "", "")
		if err == nil {
			err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskRunning, "", "")
		}
		if err == nil {
			err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskSucceeded, task.ProviderID, "")
		}
	} else {
		err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskDispatched, "", "")
		if err == nil {
			err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskRunning, "", "")
		}
		if err == nil {
			err = coordinator.UpdateTask(ctx, lease, task.ID, model.TaskFailed, "", task.Error)
		}
	}
	if err != nil {
		return coordinatorErrorWithRedactor("persist task progress", err, redactor)
	}
	return nil
}

func (oe *OperationExecutor) abortBeforeExecution(
	ctx context.Context,
	coordinator OperationCoordinator,
	lease OperationLease,
	op *model.Operation,
	cause error,
) (*ExecutionResult, *model.Operation, error) {
	result := &ExecutionResult{ClusterName: op.ClusterName, Interrupted: true}
	redactor := op.Redactor()
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableCompletionTimeout)
	defer cancel()

	cancelled := errors.Is(cause, context.Canceled) || ctx.Err() != nil
	if cancelled {
		op.SetError("execution canceled before start completed")
		_ = op.Transition(model.OpInterrupted)
		if err := coordinator.Complete(cleanupCtx, lease, model.OpInterrupted, op.Error); err == nil {
			return result, op, coordinatorErrorWithRedactor("start operation", ErrOperationInterrupted, redactor)
		}
	}

	if err := coordinator.Clear(cleanupCtx, lease); err != nil {
		return result, op, errors.Join(
			coordinatorErrorWithRedactor("start operation", cause, redactor),
			coordinatorErrorWithRedactor("clear operation ownership", err, redactor),
		)
	}
	return result, op, coordinatorErrorWithRedactor("start operation", cause, redactor)
}

// releaseAfterPersistenceFailure makes a bounded best-effort attempt to drop
// the active-op lock after a progress or completion write fails. Without this,
// the coordinator keeps rejecting every future mutation for the cluster even
// though the executing request has already returned.
func (oe *OperationExecutor) releaseAfterPersistenceFailure(
	ctx context.Context,
	coordinator OperationCoordinator,
	lease OperationLease,
	cause error,
	redactor *secret.Redactor,
) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableCompletionTimeout)
	defer cancel()

	if err := coordinator.Clear(cleanupCtx, lease); err != nil {
		return errors.Join(cause, coordinatorErrorWithRedactor("clear operation ownership", err, redactor))
	}
	return cause
}

// ExecuteDurable submits the operation to the coordinator before any provider
// mutation, executes with the allocated fencing lease, and persists progress
// and completion through the coordinator. Duplicate submissions return the
// original operation without re-executing the plan.
func (oe *OperationExecutor) ExecuteDurable(
	ctx context.Context,
	coordinator OperationCoordinator,
	plan *InfraPlan,
	clusterState *model.ClusterResourceState,
	opType model.OpType,
) (*ExecutionResult, *model.Operation, error) {
	result := &ExecutionResult{ClusterName: plan.ClusterName}
	if coordinator == nil {
		return result, nil, ErrInvalidOperationLease
	}

	op := operationForPlan(plan, clusterState, opType)
	redactor := oe.redactorForPlan(plan)
	op.SetRedactor(redactor)
	submitted, err := coordinator.Submit(ctx, op)
	if err != nil {
		return result, nil, coordinatorErrorWithRedactor("submit operation", err, redactor)
	}
	if submitted == nil {
		return result, nil, coordinatorErrorWithRedactor("submit operation", ErrInvalidOperationLease, redactor)
	}
	if submitted.Existing {
		return result, submitted.Operation.Clone(), nil
	}

	op = submitted.Operation.Clone()
	op.SetRedactor(redactor)
	if err := coordinator.Start(ctx, submitted.Lease); err != nil {
		return oe.abortBeforeExecution(ctx, coordinator, submitted.Lease, op, err)
	}
	if err := op.Transition(model.OpRunning); err != nil {
		return result, op, coordinatorErrorWithRedactor("start operation", err, redactor)
	}
	if plan.Err != nil {
		op.SetErrorWithRedactor(plan.Err.Error(), redactor)
		if err := op.Transition(model.OpFailed); err != nil {
			return result, op, coordinatorErrorWithRedactor("complete operation", err, redactor)
		}
		completionCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableCompletionTimeout)
		defer cancel()
		if err := coordinator.Complete(completionCtx, submitted.Lease, op.Status, redactor.Redact(op.Error)); err != nil {
			return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease,
				coordinatorErrorWithRedactor("complete operation", err, redactor), redactor)
		}
		return result, op, coordinatorErrorWithRedactor("execute operation",
			fmt.Errorf("%w: %s", ErrOperationFailed, redactor.Redact(op.Error)), redactor)
	}
	ensurePlanResources(plan, clusterState)

	opCtx := &operationContext{
		id:          op.ID,
		opType:      op.Type,
		revision:    op.Revision,
		lease:       &submitted.Lease,
		coordinator: coordinator,
		redactor:    redactor,
	}
	// Each task progress write gets a bounded detached context. Provider work
	// observes caller cancellation, but a cancellation that races a completed
	// provider action must still commit that action's terminal task state. The
	// interrupted operation outcome is committed below with the same bound.
	persistTask := func(ar ActionResult) error {
		progressCtx, cancelProgress := context.WithTimeout(context.WithoutCancel(ctx), durableCompletionTimeout)
		defer cancelProgress()
		return oe.persistTaskProgress(progressCtx, coordinator, submitted.Lease, op, ar)
	}
	opCtx.persistResult = persistTask
	result = oe.executor.execute(ctx, plan, clusterState, opCtx)
	if err := opCtx.persistenceFailed(); err != nil {
		return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, err, redactor)
	}

	// Provider execution observes the caller's cancellation, but terminal
	// bookkeeping must still be committed when that cancellation interrupts the
	// operation. Detach only the post-execution coordinator writes and bound them
	// so a failed coordinator cannot hang the caller forever.
	completionCtx, cancelCompletion := context.WithTimeout(context.WithoutCancel(ctx), durableCompletionTimeout)
	defer cancelCompletion()

	persistedTerminal := make(map[string]bool)
	for _, ar := range result.Results {
		if ar.FencingError {
			continue
		}
		if ar.Success && ar.Error != "" {
			continue
		}
		if err := oe.persistTaskProgress(completionCtx, coordinator, submitted.Lease, op, ar); err != nil {
			return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, err, redactor)
		}
		if task := op.TaskByResource(ar.ResourceName); task != nil && task.Status == model.TaskSucceeded {
			persistedTerminal[ar.ResourceName] = true
		}
	}
	if err := opCtx.persistenceFailed(); err != nil {
		return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, err, redactor)
	}
	for _, ar := range result.Results {
		if ar.FencingError || !ar.Success || ar.Error != "" {
			continue
		}
		if persistedTerminal[ar.ResourceName] {
			continue
		}
		if err := oe.persistTaskProgress(completionCtx, coordinator, submitted.Lease, op, ar); err != nil {
			return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, err, redactor)
		}
	}

	if err := opCtx.persistenceFailed(); err != nil {
		return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, err, redactor)
	}
	if opCtx.fencingRejected.Load() {
		return result, op, nil
	}

	if err := oe.completeOperation(op, result); err != nil {
		completeErr := coordinatorErrorWithRedactor("complete operation", err, redactor)
		return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, completeErr, redactor)
	}
	if err := coordinator.Complete(completionCtx, submitted.Lease, op.Status, redactor.Redact(op.Error)); err != nil {
		completeErr := coordinatorErrorWithRedactor("complete operation", err, redactor)
		return result, op, oe.releaseAfterPersistenceFailure(ctx, coordinator, submitted.Lease, completeErr, redactor)
	}
	switch op.Status {
	case model.OpFailed:
		return result, op, coordinatorErrorWithRedactor("execute operation", fmt.Errorf("%w: %s", ErrOperationFailed, redactor.Redact(op.Error)), redactor)
	case model.OpInterrupted:
		return result, op, coordinatorErrorWithRedactor("execute operation", ErrOperationInterrupted, redactor)
	}
	return result, op, nil
}

// ExecuteWithOperation creates an Operation from the plan, executes it,
// and returns both the execution result and the updated operation.
func (oe *OperationExecutor) ExecuteWithOperation(
	ctx context.Context,
	plan *InfraPlan,
	clusterState *model.ClusterResourceState,
	opType model.OpType,
) (*ExecutionResult, *model.Operation) {
	start := time.Now()
	op := model.NewOperation(plan.ClusterName, opType, plan.DesiredRev)
	redactor := oe.redactorForPlan(plan)
	op.SetRedactor(redactor)
	ctx, span := oe.metrics.RecordOperationStart(ctx, plan.ClusterName, string(opType), op.ID, plan.DesiredRev)
	defer func() {
		span.End()
		oe.metrics.RecordOperationEnd(ctx, plan.ClusterName, string(opType), string(op.Status), time.Since(start))
	}()

	for _, action := range plan.Actions {
		if action.Op == InfraOpNoop || action.Op == InfraOpUnknown {
			continue
		}
		ensureResourceForAction(clusterState, action, plan.DesiredRev)
		task := model.NewTask(op.ID, action.ResourceName, string(action.Op))
		op.AddTasks(task)
	}

	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)

	if plan.Err != nil {
		op.SetErrorWithRedactor(plan.Err.Error(), redactor)
		_ = op.Transition(model.OpFailed)
		return &ExecutionResult{ClusterName: plan.ClusterName}, op
	}

	opCtx := &operationContext{id: op.ID, opType: op.Type, revision: op.Revision, redactor: redactor}
	result := oe.executor.execute(ctx, plan, clusterState, opCtx)

	for _, ar := range result.Results {
		task := op.TaskByResource(ar.ResourceName)
		if task == nil {
			continue
		}
		task.Transition(model.TaskDispatched)
		task.Transition(model.TaskRunning)

		if ar.Success {
			task.ProviderID = redactor.Redact(ar.ProviderID)
			task.Transition(model.TaskSucceeded)
		} else {
			task.SetErrorWithRedactor(ar.Error, redactor)
			task.Transition(model.TaskFailed)
		}
	}

	if result.Interrupted {
		op.Transition(model.OpInterrupted)
	} else if result.HasFailures() {
		op.Error = "one or more tasks failed"
		op.Transition(model.OpFailed)
	} else {
		op.Transition(model.OpSucceeded)
	}

	return result, op
}

// ResumeOperation re-executes an interrupted or failed operation, skipping
// tasks that already succeeded. Returns a new execution result and the
// updated operation.
func (oe *OperationExecutor) ResumeOperation(
	ctx context.Context,
	op *model.Operation,
	plan *InfraPlan,
	clusterState *model.ClusterResourceState,
) (*ExecutionResult, *model.Operation) {
	if plan.Err != nil {
		redactor := oe.redactorForPlan(plan)
		op.SetErrorWithRedactor(plan.Err.Error(), redactor)
		for _, status := range model.OpTransitionPath(op.Status, model.OpFailed) {
			if err := op.Transition(status); err != nil {
				break
			}
		}
		return &ExecutionResult{ClusterName: plan.ClusterName}, op
	}

	succeededTasks := make(map[string]bool)
	for _, t := range op.Tasks {
		if t.Status == model.TaskSucceeded {
			succeededTasks[t.ResourceName] = true
		}
	}

	var resumeActions []InfraAction
	for _, action := range plan.Actions {
		if action.Op == InfraOpNoop || action.Op == InfraOpUnknown {
			continue
		}
		if succeededTasks[action.ResourceName] {
			continue
		}
		resumeActions = append(resumeActions, action)
	}

	resumePlan := &InfraPlan{
		ClusterName: plan.ClusterName,
		DesiredRev:  plan.DesiredRev,
		Actions:     resumeActions,
		Outputs:     plan.Outputs,
	}

	for _, action := range resumeActions {
		ensureResourceForAction(clusterState, action, plan.DesiredRev)
	}

	// Reset failed/unknown tasks to pending for re-execution
	for i := range op.Tasks {
		t := &op.Tasks[i]
		if t.Status == model.TaskFailed || t.Status == model.TaskUnknown {
			t.Status = model.TaskPending
			t.Error = ""
		}
	}

	if op.Status != model.OpRunning {
		op.Transition(model.OpRunning)
	}

	redactor := oe.redactorForPlan(resumePlan)
	opCtx := &operationContext{id: op.ID, opType: op.Type, revision: op.Revision, redactor: redactor}
	result := oe.executor.execute(ctx, resumePlan, clusterState, opCtx)

	for _, ar := range result.Results {
		task := op.TaskByResource(ar.ResourceName)
		if task == nil {
			continue
		}
		if task.Status == model.TaskPending {
			task.Transition(model.TaskDispatched)
			task.Transition(model.TaskRunning)
		}

		if ar.Success {
			task.ProviderID = redactor.Redact(ar.ProviderID)
			task.Transition(model.TaskSucceeded)
		} else {
			task.SetErrorWithRedactor(ar.Error, redactor)
			task.Transition(model.TaskFailed)
		}
	}

	if result.Interrupted {
		op.Transition(model.OpInterrupted)
	} else if op.HasFailedTasks() {
		op.Error = "one or more tasks failed"
		op.Transition(model.OpFailed)
	} else if op.AllTasksTerminal() {
		op.Transition(model.OpSucceeded)
	}

	return result, op
}
