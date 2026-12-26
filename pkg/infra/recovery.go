package infra

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

// RecoveryAction describes what the recovery coordinator decided for an operation.
type RecoveryAction string

const (
	RecoveryResume    RecoveryAction = "resume"
	RecoverySupersede RecoveryAction = "supersede"
	RecoveryIntervene RecoveryAction = "needs_intervention"
	RecoveryNoop      RecoveryAction = "noop"
)

// RecoveryDecision records the outcome for a single recovered operation.
type RecoveryDecision struct {
	OperationID string         `json:"operation_id"`
	ClusterName string         `json:"cluster_name"`
	Action      RecoveryAction `json:"action"`
	Reason      string         `json:"reason"`
}

// RecoveryOperationRecord describes the recovery action recorded for one
// operation in durable operation history.
type RecoveryOperationRecord = model.RecoveryOperationRecord

// RecoveryRecord is the durable cluster-level result of one recovery pass.
type RecoveryRecord = model.RecoveryRecord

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

// OperationGetter resolves operations that are not in the non-terminal list,
// including terminal active owners.
type OperationGetter interface {
	GetOperation(operationID string) *model.Operation
}

// ActiveOpLister enumerates every active lock independently of the operation
// status list. The production Raft coordinator implements it.
type ActiveOpLister interface {
	ActiveOperations() []ActiveOp
}

// ActiveOp tracks which operation owns a cluster. ClusterName is populated by
// ActiveOperations and omitted by per-cluster reads.
type ActiveOp struct {
	ClusterName  string `json:"cluster_name,omitempty"`
	OperationID  string `json:"operation_id"`
	FencingToken uint64 `json:"fencing_token"`
}

// OperationWriter persists recovery decisions back through the Raft log.
type OperationWriter interface {
	UpdateOperationStatus(operationID string, status model.OpStatus, errMsg string) error
	ClearActiveOp(clusterName, operationID string, fencingToken uint64) error
	SetActiveOp(clusterName, operationID string, fencingToken uint64) error
}

// RecoveryGeneration identifies the fresh ownership generation established
// for a cluster during recovery.
type RecoveryGeneration struct {
	ClusterName          string
	OperationID          string
	FencingToken         uint64
	PreviousOperationID  string
	PreviousFencingToken uint64
}

// RecoveryGenerationWriter establishes a new ownership generation after an
// election. Implementations must allocate strictly above all restored state
// inside one Raft FSM apply.
type RecoveryGenerationWriter interface {
	EstablishRecoveryGeneration(ctx context.Context, clusterName, ownerOperationID string) (RecoveryGeneration, error)
}

// GuardedRecoveryGenerationWriter adds a compare-and-swap guard so a recovery
// pass cannot overwrite an owner that appeared after its snapshot.
type GuardedRecoveryGenerationWriter interface {
	EstablishRecoveryGenerationGuarded(ctx context.Context, clusterName, ownerOperationID string, expected *ActiveOp, expectNoActive bool) (RecoveryGeneration, error)
}

// RecoveryRecordWriter persists the final recovery marker through Raft.
type RecoveryRecordWriter interface {
	RecordRecovery(ctx context.Context, record model.RecoveryRecord) error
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
// a leader election. It inspects non-terminal operations, reconciles active
// ownership independently, and decides whether to resume, supersede, or
// escalate each operation. RecoveryResume is a decision only; execution is
// owned by HELIOS-256.
type OperationRecovery struct {
	store       OperationStore
	writer      OperationWriter
	stateLoader model.ResourceStateStore
	observer    *ClusterObserver
	timeout     time.Duration
	now         func() time.Time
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
		now:         time.Now,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

type recoveryClusterWork struct {
	name   string
	ops    []model.Operation
	active *ActiveOp
}

// Recover performs a single recovery pass. It should be called once after a
// new leader is elected. The method is synchronous — the caller should run
// it in a goroutine if needed.
func (r *OperationRecovery) Recover(ctx context.Context) *RecoveryResult {
	result := &RecoveryResult{Timestamp: r.now().UTC()}

	ops := r.store.NonTerminalOperations()
	clusters := r.clustersForRecovery(ops)
	clusterNames := make([]string, 0, len(clusters))
	for clusterName := range clusters {
		clusterNames = append(clusterNames, clusterName)
	}
	sort.Strings(clusterNames)

	for _, clusterName := range clusterNames {
		decisions, errs := r.recoverCluster(ctx, clusters[clusterName])
		result.Decisions = append(result.Decisions, decisions...)
		result.Errors = append(result.Errors, errs...)
	}
	sort.Strings(result.Errors)

	log.Printf("recovery: reconciled %d operations across %d clusters", len(ops), len(clusterNames))
	return result
}

func (r *OperationRecovery) clustersForRecovery(ops []model.Operation) map[string]*recoveryClusterWork {
	clusters := make(map[string]*recoveryClusterWork)
	for _, op := range ops {
		work := clusters[op.ClusterName]
		if work == nil {
			work = &recoveryClusterWork{name: op.ClusterName}
			clusters[op.ClusterName] = work
		}
		work.ops = append(work.ops, op)
	}
	for _, active := range r.activeOperations(ops) {
		work := clusters[active.ClusterName]
		if work == nil {
			work = &recoveryClusterWork{name: active.ClusterName}
			clusters[active.ClusterName] = work
		}
		activeCopy := active
		work.active = &activeCopy
	}
	return clusters
}

func (r *OperationRecovery) activeOperations(ops []model.Operation) []ActiveOp {
	if lister, ok := r.store.(ActiveOpLister); ok {
		return lister.ActiveOperations()
	}
	seen := make(map[string]bool)
	var active []ActiveOp
	for _, op := range ops {
		if seen[op.ClusterName] {
			continue
		}
		seen[op.ClusterName] = true
		if lock := r.store.GetActiveOp(op.ClusterName); lock != nil {
			active = append(active, ActiveOp{
				ClusterName:  op.ClusterName,
				OperationID:  lock.OperationID,
				FencingToken: lock.FencingToken,
			})
		}
	}
	return active
}

func (r *OperationRecovery) recoverCluster(ctx context.Context, work *recoveryClusterWork) ([]RecoveryDecision, []string) {
	var errs []string

	latest := latestOperation(work.ops)
	decisions := make([]RecoveryDecision, len(work.ops))
	for i := range work.ops {
		decisions[i] = r.recoverOperation(ctx, work.name, &work.ops[i], latest)
	}

	activeOp := r.store.GetActiveOp(work.name)
	if activeOp == nil {
		activeOp = work.active
	}
	if activeOp != nil && activeOp.ClusterName == "" {
		activeOp.ClusterName = work.name
	}
	activeDecision := r.decisionFor(activeOp, decisions)

	// Clear a terminal/missing/unrecoverable owner before allocating a new
	// generation. Re-read the owner immediately before clearing so a newer
	// owner that appeared after the recovery snapshot is never removed.
	generationAllowed := true
	expectNoActive := activeOp == nil
	if activeOp != nil && r.shouldClearActive(work, activeOp, activeDecision) {
		current := r.store.GetActiveOp(work.name)
		switch {
		case current == nil:
			activeOp = nil
			activeDecision = nil
			expectNoActive = true
		case current.OperationID != activeOp.OperationID || current.FencingToken != activeOp.FencingToken:
			// A newer owner appeared; leave it untouched and do not let this
			// recovery pass replace or clear it.
			activeOp = current
			activeDecision = r.decisionFor(current, decisions)
			generationAllowed = false
			expectNoActive = false
		default:
			if err := r.clearActiveLock(work.name, current); err != nil {
				errs = append(errs, err.Error())
				generationAllowed = false
				expectNoActive = false
			} else {
				activeOp = nil
				activeDecision = nil
				expectNoActive = true
			}
		}
	}

	generation := RecoveryGeneration{ClusterName: work.name, FencingToken: r.store.CurrentFencingToken(work.name)}
	generationAttempted := false
	generationEstablished := true
	if generationAllowed {
		generationAttempted = true
		owner := r.generationOwner(work, activeOp, decisions)
		generation, generationEstablished = r.establishGeneration(ctx, work.name, owner, activeOp, expectNoActive, &errs)
		if !generationEstablished {
			generationAllowed = false
		}
	}

	// A failed generation establishment is a blocker for the rest of this
	// recovery pass: no operation reconciliation and no lock clearing.
	if generationAttempted && !generationEstablished {
		r.recordRecovery(ctx, work, activeOp, generation, decisions, errs)
		return decisions, errs
	}

	for i := range work.ops {
		if err := r.applyDecision(&work.ops[i], decisions[i]); err != nil {
			errs = append(errs, fmt.Sprintf("applying recovery for %s: %v", work.ops[i].ID, err))
		}
	}

	if activeOp != nil && generationAllowed {
		// Generation establishment already installed the recoverable owner.
		// Re-read only to clear locks that became terminal during this pass;
		// never clear a different owner that appeared concurrently.
		if current := r.store.GetActiveOp(work.name); current != nil &&
			current.OperationID == activeOp.OperationID &&
			current.FencingToken == activeOp.FencingToken {
			op := r.operation(work, current.OperationID)
			if op == nil || op.Status.IsTerminal() {
				if err := r.clearActiveLock(work.name, current); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
	}

	r.recordRecovery(ctx, work, activeOp, generation, decisions, errs)
	return decisions, errs
}

func (r *OperationRecovery) shouldClearActive(work *recoveryClusterWork, active *ActiveOp, decision *RecoveryDecision) bool {
	if active == nil {
		return false
	}
	op := r.operation(work, active.OperationID)
	if op == nil || op.Status.IsTerminal() {
		return true
	}
	if decision == nil {
		return true
	}
	return decision.Action != RecoveryResume && decision.Action != RecoveryNoop
}

func (r *OperationRecovery) decisionFor(active *ActiveOp, decisions []RecoveryDecision) *RecoveryDecision {
	if active == nil {
		return nil
	}
	for i := range decisions {
		if decisions[i].OperationID == active.OperationID {
			return &decisions[i]
		}
	}
	return nil
}

func (r *OperationRecovery) generationOwner(
	work *recoveryClusterWork,
	active *ActiveOp,
	decisions []RecoveryDecision,
) string {
	if active != nil {
		op := r.operation(work, active.OperationID)
		if op != nil && !op.Status.IsTerminal() {
			return op.ID
		}
	}
	for i := len(decisions) - 1; i >= 0; i-- {
		if decisions[i].Action == RecoveryResume {
			return decisions[i].OperationID
		}
	}
	return ""
}

func (r *OperationRecovery) establishGeneration(
	ctx context.Context,
	clusterName string,
	owner string,
	expected *ActiveOp,
	expectNoActive bool,
	errs *[]string,
) (RecoveryGeneration, bool) {
	generation := RecoveryGeneration{
		ClusterName:  clusterName,
		FencingToken: r.store.CurrentFencingToken(clusterName),
	}
	if guarded, ok := r.writer.(GuardedRecoveryGenerationWriter); ok {
		established, err := guarded.EstablishRecoveryGenerationGuarded(ctx, clusterName, owner, expected, expectNoActive)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("establishing recovery generation for %s: %v", clusterName, err))
			return generation, false
		}
		return established, true
	}
	if writer, ok := r.writer.(RecoveryGenerationWriter); ok {
		established, err := writer.EstablishRecoveryGeneration(ctx, clusterName, owner)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("establishing recovery generation for %s: %v", clusterName, err))
			return generation, false
		}
		return established, true
	}
	return generation, true
}

func (r *OperationRecovery) clearActiveLock(clusterName string, active *ActiveOp) error {
	if active == nil {
		return nil
	}
	if err := r.writer.ClearActiveOp(clusterName, active.OperationID, active.FencingToken); err != nil {
		return fmt.Errorf("clearing active lock for %s/%s/%d: %w", clusterName, active.OperationID, active.FencingToken, err)
	}
	return nil
}

func (r *OperationRecovery) recordRecovery(
	ctx context.Context,
	work *recoveryClusterWork,
	active *ActiveOp,
	generation RecoveryGeneration,
	decisions []RecoveryDecision,
	errs []string,
) {
	recorder, ok := r.writer.(RecoveryRecordWriter)
	if !ok {
		return
	}
	record := model.RecoveryRecord{
		ClusterName:   work.name,
		NewGeneration: generation.FencingToken,
		Errors:        append([]string(nil), errs...),
		Timestamp:     r.now().UTC(),
	}
	if active != nil {
		record.PreviousOperationID = active.OperationID
		record.PreviousFencingToken = active.FencingToken
	}
	if generation.PreviousOperationID != "" {
		record.PreviousOperationID = generation.PreviousOperationID
	}
	if generation.PreviousFencingToken != 0 {
		record.PreviousFencingToken = generation.PreviousFencingToken
	}
	for _, decision := range decisions {
		record.RecoveredOperations = append(record.RecoveredOperations, model.RecoveryOperationRecord{
			OperationID:  decision.OperationID,
			Action:       string(decision.Action),
			Status:       string(r.operationStatus(work, decision.OperationID)),
			Reason:       decision.Reason,
			FencingToken: generation.FencingToken,
		})
	}
	if err := recorder.RecordRecovery(ctx, record); err != nil {
		log.Printf("recovery: recording recovery for %s: %v", work.name, err)
	}
}

func (r *OperationRecovery) operation(work *recoveryClusterWork, operationID string) *model.Operation {
	for i := range work.ops {
		if work.ops[i].ID == operationID {
			return &work.ops[i]
		}
	}
	if getter, ok := r.store.(OperationGetter); ok {
		return getter.GetOperation(operationID)
	}
	return nil
}

// operationStatus reads the durable post-transition status first so recovery
// history reflects the operation as stored after this pass, not the snapshot
// captured before decisions were applied. The work copy is the fallback for
// stores that do not implement OperationGetter.
func (r *OperationRecovery) operationStatus(work *recoveryClusterWork, operationID string) model.OpStatus {
	if getter, ok := r.store.(OperationGetter); ok {
		if op := getter.GetOperation(operationID); op != nil {
			return op.Status
		}
	}
	for i := range work.ops {
		if work.ops[i].ID == operationID {
			return work.ops[i].Status
		}
	}
	return ""
}

func latestOperation(ops []model.Operation) *model.Operation {
	if len(ops) == 0 {
		return nil
	}
	latest := &ops[0]
	for i := 1; i < len(ops); i++ {
		if ops[i].CreatedAt.After(latest.CreatedAt) {
			latest = &ops[i]
		}
	}
	return latest
}

func (r *OperationRecovery) recoverOperation(
	ctx context.Context,
	clusterName string,
	op *model.Operation,
	latest *model.Operation,
) RecoveryDecision {
	decision := RecoveryDecision{OperationID: op.ID, ClusterName: clusterName}

	switch op.Status {
	case model.OpPending, model.OpAccepted:
		decision.Action = RecoverySupersede
		if latest != nil && latest.ID != op.ID {
			decision.Reason = "newer operation exists"
		} else {
			decision.Reason = "operation never started executing"
		}
	case model.OpInterrupted:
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
	case model.OpRunning:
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
	case model.OpFailed:
		if latest != nil && latest.ID != op.ID {
			decision.Action = RecoverySupersede
			decision.Reason = "newer operation supersedes failed one"
			return decision
		}
		decision.Action = RecoveryResume
		decision.Reason = "failed operation can be retried"
	default:
		decision.Action = RecoveryNoop
		decision.Reason = "no recovery action needed"
	}
	return decision
}

func (r *OperationRecovery) checkAndDecideResume(ctx context.Context, clusterName string, op *model.Operation) RecoveryAction {
	if r.observer == nil || r.stateLoader == nil {
		return RecoveryResume
	}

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

func (r *OperationRecovery) applyDecision(op *model.Operation, decision RecoveryDecision) error {
	switch decision.Action {
	case RecoverySupersede:
		return r.updateToTerminal(op, model.OpSuperseded, decision.Reason)
	case RecoveryIntervene:
		return r.updateToTerminal(op, model.OpNeedsIntervention, decision.Reason)
	case RecoveryResume, RecoveryNoop:
		// Resume is intentionally not executed here; HELIOS-256 owns that path.
		return nil
	}
	return nil
}

func (r *OperationRecovery) updateToTerminal(op *model.Operation, target model.OpStatus, reason string) error {
	if op.Status == target {
		return nil
	}
	path := model.OpTransitionPath(op.Status, target)
	if len(path) == 0 {
		return fmt.Errorf("no valid recovery transition from %s to %s", op.Status, target)
	}
	for _, next := range path {
		if err := r.writer.UpdateOperationStatus(op.ID, next, reason); err != nil {
			return err
		}
		op.Status = next
	}
	return nil
}
