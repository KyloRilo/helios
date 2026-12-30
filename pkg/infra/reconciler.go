package infra

import (
	"context"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

// ReconcilePolicy controls whether the reconciler may execute corrective actions.
type ReconcilePolicy string

const (
	PolicyReportOnly  ReconcilePolicy = "report_only"
	PolicyAutoCorrect ReconcilePolicy = "auto_correct"
)

// ReconcileStatus describes the outcome of a reconciliation pass.
type ReconcileStatus string

const (
	ReconcileConverged ReconcileStatus = "converged"
	ReconcileDrifted   ReconcileStatus = "drifted"
	ReconcileCorrected ReconcileStatus = "corrected"
	ReconcileFailed    ReconcileStatus = "failed"
	ReconcileBlocked   ReconcileStatus = "blocked"
	ReconcilePaused    ReconcileStatus = "paused"
	ReconcileUnknown   ReconcileStatus = "unknown"
)

// ReconcileResult captures the full output of a reconciliation pass.
type ReconcileResult struct {
	ClusterName string           `json:"cluster_name"`
	Status      ReconcileStatus  `json:"status"`
	DriftReport *DriftReport     `json:"drift_report,omitempty"`
	Plan        *InfraPlan       `json:"plan,omitempty"`
	Execution   *ExecutionResult `json:"execution,omitempty"`
	Operation   *model.Operation `json:"operation,omitempty"`
	Error       string           `json:"error,omitempty"`
	Timestamp   time.Time        `json:"timestamp"`
}

// IsConverged returns true if no changes were needed.
func (r *ReconcileResult) IsConverged() bool { return r.Status == ReconcileConverged }

// NeedsRetry returns true if the result indicates a retriable failure.
func (r *ReconcileResult) NeedsRetry() bool {
	return r.Status == ReconcileFailed || r.Status == ReconcileUnknown
}

// DesiredStateLoader retrieves the current desired state for a cluster.
type DesiredStateLoader interface {
	LoadDesiredState(clusterName string) (*model.DesiredState, error)
}

// ResourceStateLoader retrieves the current resource state for a cluster.
type ResourceStateLoader interface {
	LoadResourceState(clusterName string) (*model.ClusterResourceState, error)
}

// ReconcilerOption configures a Reconciler.
type ReconcilerOption func(*Reconciler)

func WithReconcilePolicy(p ReconcilePolicy) ReconcilerOption {
	return func(r *Reconciler) { r.policy = p }
}

func WithBackoff(initial, max time.Duration) ReconcilerOption {
	return func(r *Reconciler) {
		r.backoffInitial = initial
		r.backoffMax = max
	}
}

func WithDriftDetector(d *DriftDetector) ReconcilerOption {
	return func(r *Reconciler) { r.driftDetector = d }
}

func WithExpanders(reg *ExpanderRegistry) ReconcilerOption {
	return func(r *Reconciler) { r.expanders = reg }
}

func WithMetrics(m *Metrics) ReconcilerOption {
	return func(r *Reconciler) { r.metrics = m }
}

func WithOperationCoordinator(coordinator OperationCoordinator) ReconcilerOption {
	return func(r *Reconciler) { r.operationCoordinator = coordinator }
}

// Reconciler implements the observe-plan-execute reconciliation loop.
// It compares desired state against observed state, detects drift,
// generates corrective plans, and optionally executes them through
// the durable operation lifecycle.
type Reconciler struct {
	observer             *ClusterObserver
	planner              *InfraPlanner
	opExecutor           *OperationExecutor
	driftDetector        *DriftDetector
	expanders            *ExpanderRegistry
	metrics              *Metrics
	operationCoordinator OperationCoordinator

	policy         ReconcilePolicy
	backoffInitial time.Duration
	backoffMax     time.Duration

	paused           map[string]bool
	lastResult       map[string]*ReconcileResult
	consecutiveFails map[string]int
}

func NewReconciler(
	observer *ClusterObserver,
	planner *InfraPlanner,
	opExecutor *OperationExecutor,
	opts ...ReconcilerOption,
) *Reconciler {
	r := &Reconciler{
		observer:         observer,
		planner:          planner,
		opExecutor:       opExecutor,
		driftDetector:    NewDriftDetector(),
		policy:           PolicyReportOnly,
		backoffInitial:   5 * time.Second,
		backoffMax:       5 * time.Minute,
		paused:           make(map[string]bool),
		lastResult:       make(map[string]*ReconcileResult),
		consecutiveFails: make(map[string]int),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Pause disables reconciliation for a cluster.
func (r *Reconciler) Pause(clusterName string) { r.paused[clusterName] = true }

// Resume re-enables reconciliation for a cluster.
func (r *Reconciler) Resume(clusterName string) { delete(r.paused, clusterName) }

// SetOperationCoordinator installs the durable operation coordinator used by
// subsequent auto-correct passes. It is safe to call after construction.
func (r *Reconciler) SetOperationCoordinator(coordinator OperationCoordinator) {
	r.operationCoordinator = coordinator
}

// IsPaused returns whether reconciliation is paused for a cluster.
func (r *Reconciler) IsPaused(clusterName string) bool { return r.paused[clusterName] }

// LastResult returns the most recent reconciliation result for a cluster.
func (r *Reconciler) LastResult(clusterName string) *ReconcileResult {
	return r.lastResult[clusterName]
}

// BackoffDuration returns the current backoff duration for a cluster based
// on consecutive failure count. Returns zero if no backoff is needed.
func (r *Reconciler) BackoffDuration(clusterName string) time.Duration {
	fails := r.consecutiveFails[clusterName]
	if fails == 0 {
		return 0
	}
	d := r.backoffInitial
	for i := 1; i < fails; i++ {
		d *= 2
		if d > r.backoffMax {
			return r.backoffMax
		}
	}
	return d
}

// Reconcile performs a single reconciliation pass for a cluster. It observes
// current state, detects drift, plans corrective actions, and optionally
// executes them based on the configured policy.
func (r *Reconciler) Reconcile(
	ctx context.Context,
	desired *model.DesiredState,
	clusterState *model.ClusterResourceState,
) *ReconcileResult {
	start := time.Now()
	result := &ReconcileResult{
		ClusterName: desired.ClusterName,
		Timestamp:   start.UTC(),
	}
	defer func() {
		r.metrics.RecordReconcile(ctx, desired.ClusterName, time.Since(start), string(result.Status), nil)
	}()

	// Expand services into provider-specific resources if expanders are configured
	if r.expanders != nil {
		expanded, err := ExpandServices(desired, r.expanders)
		if err != nil {
			result.Status = ReconcileFailed
			result.Error = fmt.Sprintf("service expansion failed: %v", err)
			r.recordFailure(desired.ClusterName, result)
			return result
		}
		desired = expanded
	}

	if r.paused[desired.ClusterName] {
		result.Status = ReconcilePaused
		r.lastResult[desired.ClusterName] = result
		return result
	}

	// Step 1: Observe current provider state
	obsResult := r.observer.ObserveAndUpdate(ctx, clusterState)
	if ctx.Err() != nil {
		result.Status = ReconcileBlocked
		result.Error = "context cancelled during observation"
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	// Step 2: Detect drift
	drift := r.driftDetector.Detect(desired, obsResult.Observed)
	result.DriftReport = drift

	// Mark drifted resources in cluster state
	for _, d := range drift.Drifted {
		rs := clusterState.ResourceByName(d.ResourceName)
		if rs != nil && rs.Status == model.ResStatusActive {
			rs.Transition(model.ResStatusDrifted)
		}
	}

	// Step 3: Plan corrective actions
	plan := r.planner.Plan(desired, clusterState, obsResult.Observed)
	result.Plan = plan

	if plan.Err != nil {
		result.Status = ReconcileFailed
		result.Error = plan.Err.Error()
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	if !plan.HasChanges() {
		result.Status = ReconcileConverged
		r.consecutiveFails[desired.ClusterName] = 0
		r.lastResult[desired.ClusterName] = result
		return result
	}

	// If report-only, stop here
	if r.policy == PolicyReportOnly {
		result.Status = ReconcileDrifted
		r.lastResult[desired.ClusterName] = result
		return result
	}

	// Check for unknown observations — don't execute if any resources are unknown
	if drift.HasUnknown() {
		result.Status = ReconcileBlocked
		result.Error = fmt.Sprintf("%d resources have unknown observation status", len(drift.Unknown))
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	// Step 4: Execute corrective plan through the durable operation coordinator
	// when one is configured; legacy/test construction retains the in-memory
	// executor path.
	var execResult *ExecutionResult
	var op *model.Operation
	var execErr error
	if r.operationCoordinator != nil {
		execResult, op, execErr = r.opExecutor.ExecuteDurable(ctx, r.operationCoordinator, plan, clusterState, model.OpTypeApply)
	} else {
		execResult, op = r.opExecutor.ExecuteWithOperation(ctx, plan, clusterState, model.OpTypeApply)
	}
	result.Execution = execResult
	result.Operation = op

	if execErr != nil {
		result.Status = ReconcileFailed
		result.Error = execErr.Error()
		r.recordFailure(desired.ClusterName, result)
		return result
	}
	if op != nil && op.Status != model.OpSucceeded {
		// ExecuteDurable returns an existing operation without re-executing a
		// duplicate submission. Only a previously succeeded operation can be
		// treated as a successful reconciliation outcome.
		result.Status = ReconcileFailed
		result.Error = fmt.Sprintf("durable operation %s already exists with status %s", op.ID, op.Status)
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	if execResult.Interrupted {
		result.Status = ReconcileFailed
		result.Error = "execution interrupted"
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	if execResult.HasFailures() {
		result.Status = ReconcileFailed
		result.Error = fmt.Sprintf("%d resources failed", len(execResult.FailedResources()))
		r.recordFailure(desired.ClusterName, result)
		return result
	}

	result.Status = ReconcileCorrected
	r.consecutiveFails[desired.ClusterName] = 0
	r.lastResult[desired.ClusterName] = result
	return result
}

// ShouldReconcile returns whether a reconciliation pass should be attempted,
// considering pause state and backoff timing.
func (r *Reconciler) ShouldReconcile(clusterName string) (bool, string) {
	if r.paused[clusterName] {
		return false, "paused"
	}

	backoff := r.BackoffDuration(clusterName)
	if backoff > 0 {
		last := r.lastResult[clusterName]
		if last != nil && time.Since(last.Timestamp) < backoff {
			return false, fmt.Sprintf("backing off for %s", backoff)
		}
	}

	return true, ""
}

func (r *Reconciler) recordFailure(clusterName string, result *ReconcileResult) {
	r.consecutiveFails[clusterName]++
	r.lastResult[clusterName] = result
}
