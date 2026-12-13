package infra

import (
	"context"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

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

	opCtx := &operationContext{id: op.ID, opType: op.Type, revision: op.Revision}
	result := oe.executor.execute(ctx, plan, clusterState, opCtx)

	for _, ar := range result.Results {
		task := op.TaskByResource(ar.ResourceName)
		if task == nil {
			continue
		}
		task.Transition(model.TaskDispatched)
		task.Transition(model.TaskRunning)

		if ar.Success {
			task.ProviderID = ar.ProviderID
			task.Transition(model.TaskSucceeded)
		} else {
			task.SetError(ar.Error)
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

	opCtx := &operationContext{id: op.ID, opType: op.Type, revision: op.Revision}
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
			task.ProviderID = ar.ProviderID
			task.Transition(model.TaskSucceeded)
		} else {
			task.SetError(ar.Error)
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
