package infra

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
)

// ActionResult captures the outcome of executing a single plan action.
type ActionResult struct {
	ResourceName string  `json:"resource_name"`
	Op           InfraOp `json:"op"`
	ProviderID   string  `json:"provider_id,omitempty"`
	Success      bool    `json:"success"`
	Error        string  `json:"error,omitempty"`
}

// ExecutionResult holds the aggregate outcome of executing a plan.
type ExecutionResult struct {
	ClusterName string         `json:"cluster_name"`
	Results     []ActionResult `json:"results"`
	Interrupted bool           `json:"interrupted,omitempty"`
}

func (r *ExecutionResult) HasFailures() bool {
	for _, ar := range r.Results {
		if !ar.Success {
			return true
		}
	}
	return false
}

func (r *ExecutionResult) FailedResources() []string {
	var names []string
	for _, ar := range r.Results {
		if !ar.Success {
			names = append(names, ar.ResourceName)
		}
	}
	return names
}

// ExecutorOption configures a PlanExecutor.
type ExecutorOption func(*PlanExecutor)

// WithConcurrency sets the maximum number of concurrent provider operations.
func WithConcurrency(n int) ExecutorOption {
	return func(e *PlanExecutor) {
		if n > 0 {
			e.concurrency = n
		}
	}
}

// PlanExecutor executes an InfraPlan through the ResourceController,
// respecting dependency ordering and updating ClusterResourceState as
// operations complete.
type PlanExecutor struct {
	controller  *ResourceController
	concurrency int
}

func NewPlanExecutor(controller *ResourceController, opts ...ExecutorOption) *PlanExecutor {
	e := &PlanExecutor{
		controller:  controller,
		concurrency: 4,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// Execute runs the plan actions in dependency order, executing independent
// actions concurrently up to the configured concurrency limit. It updates
// clusterState as operations complete. Context cancellation interrupts
// remaining operations.
func (e *PlanExecutor) Execute(
	ctx context.Context,
	plan *InfraPlan,
	clusterState *model.ClusterResourceState,
) *ExecutionResult {
	result := &ExecutionResult{ClusterName: plan.ClusterName}

	levels := e.buildLevels(plan)
	failed := make(map[string]bool)

	// For delete actions, build a reverse-dep map so we know that if
	// "subnet" (which depends on "vpc") fails to delete, "vpc" should
	// be blocked (you can't delete a VPC while its subnet still exists).
	dependents := make(map[string][]string)
	for _, a := range plan.Actions {
		for _, dep := range a.DependsOn {
			dependents[dep] = append(dependents[dep], a.ResourceName)
		}
	}

	for _, level := range levels {
		if ctx.Err() != nil {
			result.Interrupted = true
			break
		}

		// Filter out actions blocked by prior failures
		var runnable []InfraAction
		for _, a := range level {
			blocked := false
			if a.Op == InfraOpDelete {
				// For deletes: blocked if any of our dependents failed
				// (can't delete VPC if subnet deletion failed)
				for _, dep := range dependents[a.ResourceName] {
					if failed[dep] {
						blocked = true
						break
					}
				}
			} else {
				// For creates: blocked if any of our dependencies failed
				for _, dep := range a.DependsOn {
					if failed[dep] {
						blocked = true
						break
					}
				}
			}
			if blocked {
				result.Results = append(result.Results, ActionResult{
					ResourceName: a.ResourceName,
					Op:           a.Op,
					Error:        "skipped: dependency failed",
				})
				failed[a.ResourceName] = true
			} else {
				runnable = append(runnable, a)
			}
		}

		if len(runnable) == 0 {
			continue
		}

		levelResults := e.executeLevel(ctx, runnable, clusterState)
		result.Results = append(result.Results, levelResults...)

		for _, lr := range levelResults {
			if !lr.Success {
				failed[lr.ResourceName] = true
			}
		}
	}

	return result
}

func (e *PlanExecutor) buildLevels(plan *InfraPlan) [][]InfraAction {
	var creates, deletes []*InfraAction
	for i := range plan.Actions {
		a := &plan.Actions[i]
		switch a.Op {
		case InfraOpNoop, InfraOpUnknown:
			continue
		case InfraOpDelete:
			deletes = append(deletes, a)
		default:
			creates = append(creates, a)
		}
	}

	var levels [][]InfraAction

	// Forward dependency order for create/update/replace
	levels = append(levels, actionLevels(creates, false)...)

	// Reverse dependency order for deletes — dependents removed before deps
	levels = append(levels, actionLevels(deletes, true)...)

	return levels
}

// actionLevels groups actions into topological levels using model/graph.Graph.
// When reverse is true, the graph is reversed so dependents are ordered before
// their dependencies (used for deletions).
func actionLevels(actions []*InfraAction, reverse bool) [][]InfraAction {
	if len(actions) == 0 {
		return nil
	}

	nameSet := make(map[string]bool, len(actions))
	actionMap := make(map[string]*InfraAction, len(actions))
	for _, a := range actions {
		nameSet[a.ResourceName] = true
		actionMap[a.ResourceName] = a
	}

	deps := make(map[string][]string, len(actions))
	for _, a := range actions {
		var filtered []string
		for _, dep := range a.DependsOn {
			if nameSet[dep] {
				filtered = append(filtered, dep)
			}
		}
		deps[a.ResourceName] = filtered
	}

	g, err := graph.New(deps)
	if err != nil {
		log.Printf("actionLevels: graph construction error: %v", err)
		return dumpAllActions(actionMap)
	}

	if reverse {
		g = g.Reverse()
	}

	stringLevels, err := g.Levels()
	if err != nil {
		log.Printf("actionLevels: cycle detected: %v", err)
		return dumpAllActions(actionMap)
	}

	levels := make([][]InfraAction, 0, len(stringLevels))
	for _, names := range stringLevels {
		level := make([]InfraAction, 0, len(names))
		for _, name := range names {
			if a := actionMap[name]; a != nil {
				level = append(level, *a)
			}
		}
		if len(level) > 0 {
			levels = append(levels, level)
		}
	}
	return levels
}

func dumpAllActions(actionMap map[string]*InfraAction) [][]InfraAction {
	level := make([]InfraAction, 0, len(actionMap))
	for _, a := range actionMap {
		level = append(level, *a)
	}
	return [][]InfraAction{level}
}

func (e *PlanExecutor) executeLevel(
	ctx context.Context,
	level []InfraAction,
	clusterState *model.ClusterResourceState,
) []ActionResult {
	if len(level) == 1 {
		ar := e.executeAction(ctx, level[0], clusterState)
		return []ActionResult{ar}
	}

	results := make([]ActionResult, len(level))
	sem := make(chan struct{}, e.concurrency)
	var wg sync.WaitGroup

	for i, action := range level {
		wg.Add(1)
		go func(idx int, a InfraAction) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = e.executeAction(ctx, a, clusterState)
		}(i, action)
	}

	wg.Wait()
	return results
}

func (e *PlanExecutor) executeAction(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
) ActionResult {
	ar := ActionResult{
		ResourceName: action.ResourceName,
		Op:           action.Op,
	}

	node := &compute.Node{
		Name:         action.ResourceID.Name,
		ResourceType: action.ResourceType,
		Status:       compute.Ready,
		Scope:        action.ResourceID.Scope,
	}
	if node.Name == "" {
		node.Name = action.ResourceID.Name
	}
	if node.Name == "" {
		node.Name = action.ResourceName
	}

	rs := clusterState.ResourceByName(action.ResourceName)
	if rs != nil && rs.ProviderID != "" {
		node.Id = rs.ProviderID
	}

	switch action.Op {
	case InfraOpCreate:
		if rs != nil {
			rs.Transition(model.ResStatusCreating)
		}
		id, err := e.controller.Create(ctx, node)
		if err != nil {
			ar.Error = err.Error()
			if rs != nil {
				rs.Transition(model.ResStatusFailed)
			}
			return ar
		}
		ar.ProviderID = id
		ar.Success = true
		if rs != nil {
			rs.SetProviderID(id)
			rs.Transition(model.ResStatusActive)
		}

	case InfraOpUpdate:
		if rs != nil && rs.Status == model.ResStatusActive {
			rs.Transition(model.ResStatusUpdating)
		} else if rs != nil && rs.Status == model.ResStatusDrifted {
			rs.Transition(model.ResStatusUpdating)
		}
		node.Status = compute.Created
		err := e.controller.Remove(ctx, node)
		if err != nil {
			ar.Error = fmt.Sprintf("remove for update: %v", err)
			if rs != nil {
				rs.Transition(model.ResStatusFailed)
			}
			return ar
		}
		node.Status = compute.Ready
		id, err := e.controller.Create(ctx, node)
		if err != nil {
			ar.Error = fmt.Sprintf("recreate for update: %v", err)
			if rs != nil {
				rs.Transition(model.ResStatusFailed)
			}
			return ar
		}
		ar.ProviderID = id
		ar.Success = true
		if rs != nil {
			rs.SetProviderID(id)
			rs.Transition(model.ResStatusActive)
		}

	case InfraOpReplace:
		if rs != nil && (rs.Status == model.ResStatusFailed) {
			rs.Transition(model.ResStatusCreating)
		}
		id, err := e.controller.Create(ctx, node)
		if err != nil {
			ar.Error = err.Error()
			if rs != nil {
				rs.Transition(model.ResStatusFailed)
			}
			return ar
		}
		ar.ProviderID = id
		ar.Success = true
		if rs != nil {
			rs.SetProviderID(id)
			rs.Transition(model.ResStatusActive)
		}

	case InfraOpDelete:
		if rs != nil {
			rs.Transition(model.ResStatusDestroying)
		}
		node.Status = compute.Created
		err := e.controller.Remove(ctx, node)
		if err != nil {
			ar.Error = err.Error()
			if rs != nil {
				rs.Transition(model.ResStatusFailed)
			}
			return ar
		}
		ar.Success = true
		if rs != nil {
			rs.Transition(model.ResStatusDestroyed)
		}

	case InfraOpNoop, InfraOpUnknown:
		ar.Success = true
	}

	return ar
}
