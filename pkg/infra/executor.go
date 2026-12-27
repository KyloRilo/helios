package infra

import (
	"context"
	"fmt"
	"hash/fnv"
	"log"
	"sync"
	"sync/atomic"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/KyloRilo/helios/pkg/secret"
)

// ActionResult captures the outcome of executing a single plan action.
type ActionResult struct {
	ResourceName string  `json:"resource_name"`
	Op           InfraOp `json:"op"`
	ProviderID   string  `json:"provider_id,omitempty"`
	Success      bool    `json:"success"`
	Error        string  `json:"error,omitempty"`
	FencingError bool    `json:"fencing_error,omitempty"`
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

// WithSecretResolver installs the execution-boundary resolver used for
// vault: references in env and build-arg maps.
func WithSecretResolver(resolver secret.Resolver) ExecutorOption {
	return func(e *PlanExecutor) {
		e.secretResolver = resolver
	}
}

// SetSecretResolver updates the execution-boundary resolver.
func (e *PlanExecutor) SetSecretResolver(resolver secret.Resolver) {
	e.secretResolver = resolver
}

// SecretResolver returns the configured execution-boundary resolver.
func (e *PlanExecutor) SecretResolver() secret.Resolver {
	return e.secretResolver
}

// WithSecretRedactor seeds per-execution redaction with exact sensitive values.
func WithSecretRedactor(values ...string) ExecutorOption {
	return func(e *PlanExecutor) {
		e.secretValues = append(e.secretValues, values...)
	}
}

// PlanExecutor executes an InfraPlan through the ResourceController,
// respecting dependency ordering and updating ClusterResourceState as
// operations complete.
type PlanExecutor struct {
	controller     *ResourceController
	concurrency    int
	secretResolver secret.Resolver
	secretValues   []string
}

type operationContext struct {
	id                  string
	opType              model.OpType
	revision            string
	lease               *OperationLease
	coordinator         OperationCoordinator
	coordinatorID       string
	coordinatorInstance string
	workerID            string
	fencingRejected     atomic.Bool
	redactor            *secret.Redactor

	persistResult func(ActionResult) error
	persistMu     sync.Mutex
	persistErr    error
	persisted     map[string]bool
}

func (c *operationContext) persist(ar ActionResult) error {
	if c == nil || c.persistResult == nil || ar.FencingError {
		return nil
	}
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	if c.persistErr != nil {
		return c.persistErr
	}
	if c.persisted != nil && c.persisted[ar.ResourceName] {
		return nil
	}
	if err := c.persistResult(ar); err != nil {
		c.persistErr = err
		return err
	}
	if c.persisted == nil {
		c.persisted = make(map[string]bool)
	}
	c.persisted[ar.ResourceName] = true
	return nil
}

func (c *operationContext) persistenceFailed() error {
	if c == nil {
		return nil
	}
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	return c.persistErr
}

const stateLockStripes = 64

var stateLocks [stateLockStripes]sync.Mutex

func stateMutex(state *model.ClusterResourceState) *sync.Mutex {
	if state == nil {
		return &stateLocks[0]
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(state.ClusterID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(state.ClusterName))
	idx := h.Sum32() % stateLockStripes
	return &stateLocks[idx]
}

type resourceLockEntry struct {
	mu   sync.Mutex
	refs int
}

var resourceLockRegistry = struct {
	sync.Mutex
	locks map[string]*resourceLockEntry
}{locks: make(map[string]*resourceLockEntry)}

// acquireResourceLock serializes lifecycle operations for one resource while
// leaving independent resources free to execute concurrently. Entries are
// removed once no goroutine holds or waits for them.
func acquireResourceLock(state *model.ClusterResourceState, name string) func() {
	key := name
	if state != nil {
		key = state.ClusterID + "\x00" + state.ClusterName + "\x00" + name
	}

	resourceLockRegistry.Lock()
	entry := resourceLockRegistry.locks[key]
	if entry == nil {
		entry = &resourceLockEntry{}
		resourceLockRegistry.locks[key] = entry
	}
	entry.refs++
	resourceLockRegistry.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			resourceLockRegistry.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(resourceLockRegistry.locks, key)
			}
			resourceLockRegistry.Unlock()
		})
	}
}

func resourceByName(state *model.ClusterResourceState, name string) *model.ResourceState {
	if state == nil {
		return nil
	}
	return state.ResourceByName(name)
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
	return e.execute(ctx, plan, clusterState, nil)
}

func (e *PlanExecutor) execute(
	ctx context.Context,
	plan *InfraPlan,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
) *ExecutionResult {
	result := &ExecutionResult{ClusterName: plan.ClusterName}
	if opCtx == nil {
		opCtx = &operationContext{}
	}
	if opCtx.redactor == nil {
		opCtx.redactor = e.redactorForPlan(plan)
	}
	redactor := opCtx.redactor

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
		if opCtx != nil && opCtx.fencingRejected.Load() {
			break
		}
		if err := opCtx.persistenceFailed(); err != nil {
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

		levelResults := e.executeLevel(ctx, runnable, clusterState, opCtx, plan.Outputs)
		result.Results = append(result.Results, levelResults...)

		for _, lr := range levelResults {
			if !lr.Success {
				failed[lr.ResourceName] = true
			}
		}
	}

	for i := range result.Results {
		result.Results[i].Error = redactor.Redact(result.Results[i].Error)
		result.Results[i].ProviderID = redactor.Redact(result.Results[i].ProviderID)
	}

	return result
}

func (e *PlanExecutor) redactorForPlan(plan *InfraPlan) *secret.Redactor {
	redactor := secret.NewRedactor(e.secretValues...)
	if plan == nil {
		return redactor
	}
	for _, action := range plan.Actions {
		if action.Desired == nil {
			continue
		}
		collectSensitiveValues(redactor, action.Desired.Service.Environment)
		if action.Desired.Service.Build != nil {
			collectSensitiveValues(redactor, action.Desired.Service.Build.Args)
		}
		if action.Desired.Properties != nil {
			collectPropertyValues(redactor, action.Desired.Properties)
		}
	}
	return redactor
}

func collectSensitiveValues(redactor *secret.Redactor, values map[string]string) {
	for key, value := range values {
		if value == "" || !secret.IsSensitiveKey(key) || secret.IsVaultReference(value) {
			continue
		}
		redactor.Add(value)
	}
}

func collectPropertyValues(redactor *secret.Redactor, values map[string]any) {
	for key, value := range values {
		collectPropertyValue(redactor, key, value)
	}
}

func collectPropertyValue(redactor *secret.Redactor, key string, value any) {
	sensitive := secret.IsSensitiveKey(key)
	nestedKey := func(child string) string {
		if sensitive {
			return key
		}
		return child
	}
	switch typed := value.(type) {
	case string:
		if sensitive {
			redactor.Add(typed)
		}
	case map[string]string:
		for child, item := range typed {
			collectPropertyValue(redactor, nestedKey(child), item)
		}
	case map[string][]string:
		for child, items := range typed {
			collectPropertyValue(redactor, nestedKey(child), items)
		}
	case map[string]map[string]string:
		for child, items := range typed {
			collectPropertyValue(redactor, nestedKey(child), items)
		}
	case map[string]any:
		for child, item := range typed {
			collectPropertyValue(redactor, nestedKey(child), item)
		}
	case []map[string]any:
		for _, item := range typed {
			collectPropertyValue(redactor, key, item)
		}
	case []any:
		for _, item := range typed {
			collectPropertyValue(redactor, key, item)
		}
	case []string:
		for _, item := range typed {
			collectPropertyValue(redactor, key, item)
		}
	}
}

func (e *PlanExecutor) buildLevels(plan *InfraPlan) [][]InfraAction {
	return plan.ExecutionLevels()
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
	opCtx *operationContext,
	outputs map[string]model.PublicOutput,
) []ActionResult {
	if len(level) == 1 {
		ar := e.executeAction(ctx, level[0], clusterState, opCtx, outputs)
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
			results[idx] = e.executeAction(ctx, a, clusterState, opCtx, outputs)
		}(i, action)
	}

	wg.Wait()
	return results
}

func (e *PlanExecutor) executeAction(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
	outputs map[string]model.PublicOutput,
) ActionResult {
	ar := ActionResult{
		ResourceName: action.ResourceName,
		Op:           action.Op,
	}

	if opCtx != nil && opCtx.coordinator != nil {
		if opCtx.fencingRejected.Load() {
			ar.Error = ErrStaleFencingToken.Error()
			ar.FencingError = true
			return ar
		}
		if opCtx.lease == nil {
			ar.Error = ErrInvalidOperationLease.Error()
			ar.FencingError = true
			return ar
		}
		if err := opCtx.coordinator.Validate(ctx, *opCtx.lease); err != nil {
			ar.Error = err.Error()
			ar.FencingError = true
			opCtx.fencingRejected.Store(true)
			return ar
		}
	}

	// Serialize lifecycle operations for this resource only. Provider calls
	// run outside the cluster-state lock so independent resources can execute
	// concurrently up to the configured level concurrency.
	releaseResource := acquireResourceLock(clusterState, action.ResourceName)
	defer releaseResource()

	redactor := opCtx.redactor

	var node *compute.Node
	var err error
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if rs != nil {
			rs.SetSecretRedactor(redactor)
		}
		node, err = e.nodeForAction(action, rs, clusterState, outputs)
	})
	if err != nil {
		ar.Error = redactor.Redact(err.Error())
		return ar
	}

	if action.Op == InfraOpCreate || action.Op == InfraOpUpdate || action.Op == InfraOpReplace {
		if err := e.resolveNodeSecrets(ctx, node, redactor); err != nil {
			ar.Error = redactor.Redact(err.Error())
			return ar
		}
	}

	switch action.Op {
	case InfraOpCreate:
		ar = e.executeCreate(ctx, action, clusterState, opCtx, node)
	case InfraOpUpdate:
		ar = e.executeUpdate(ctx, action, clusterState, opCtx, node)
	case InfraOpReplace:
		ar = e.executeReplace(ctx, action, clusterState, opCtx, node)
	case InfraOpDelete:
		ar = e.executeDelete(ctx, action, clusterState, opCtx, node)
	case InfraOpNoop, InfraOpUnknown:
		ar.Success = true
	}

	return persistActionResult(opCtx, ar)
}

func persistActionResult(opCtx *operationContext, ar ActionResult) ActionResult {
	if opCtx == nil {
		return ar
	}
	if err := opCtx.persist(ar); err != nil {
		ar.Success = false
		ar.Error = err.Error()
		return ar
	}
	return ar
}

func (e *PlanExecutor) resolveNodeSecrets(ctx context.Context, node *compute.Node, redactor *secret.Redactor) error {
	return ResolveNodeSecrets(ctx, e.secretResolver, node, redactor)
}

// ResolveNodeSecrets resolves vault references and rejects literal sensitive
// env/build-arg values on a provider-bound node. It copies the node's secret
// maps before resolving so callers' service/plan state is never mutated.
func ResolveNodeSecrets(ctx context.Context, resolver secret.Resolver, node *compute.Node, redactor *secret.Redactor) error {
	if node == nil {
		return nil
	}
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	node.Env = cloneSecretMap(node.Env)
	if node.Context != nil {
		nodeContext := *node.Context
		nodeContext.Args = cloneSecretMap(node.Context.Args)
		node.Context = &nodeContext
	}
	if err := resolveSecretMap(ctx, resolver, "environment", node.Env, redactor); err != nil {
		return err
	}
	if node.Context != nil {
		if err := resolveSecretMap(ctx, resolver, "build arg", node.Context.Args, redactor); err != nil {
			return err
		}
	}
	return nil
}

func cloneSecretMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func resolveSecretMap(ctx context.Context, resolver secret.Resolver, kind string, values map[string]string, redactor *secret.Redactor) error {
	for key, value := range values {
		if secret.IsVaultReference(value) {
			if resolver == nil {
				return fmt.Errorf("resolving %s key %q: no secret resolver configured", kind, key)
			}
			ref, _ := secret.ParseVaultReference(value)
			resolved, err := resolver.Resolve(ctx, ref)
			if err != nil {
				return fmt.Errorf("resolving %s key %q: %w", kind, key, err)
			}
			if resolved == "" {
				return fmt.Errorf("resolving %s key %q: resolver returned an empty value", kind, key)
			}
			redactor.Add(resolved)
			values[key] = resolved
			continue
		}
		if secret.IsSensitiveKey(key) && value != "" {
			return fmt.Errorf("resolving %s key %q: literal sensitive values are not executable", kind, key)
		}
	}
	return nil
}

func (e *PlanExecutor) executeCreate(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
	node *compute.Node,
) ActionResult {
	ar := ActionResult{ResourceName: action.ResourceName, Op: action.Op}

	duplicate := false
	ok := true
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		// Duplicate/concurrent submissions may observe an already-created
		// resource. Treat that as success instead of issuing a second create
		// or forcing an invalid state transition.
		if rs != nil && rs.ProviderID != "" &&
			(rs.Status == model.ResStatusActive || rs.Status == model.ResStatusCreating) {
			ar.ProviderID = rs.ProviderID
			e.recordSuccess(rs, action, opCtx, node)
			ar.Success = true
			duplicate = true
			return
		}
		if rs != nil && rs.Status == model.ResStatusDestroyed {
			rs.Status = model.ResStatusPending
		}
		ok = e.transition(rs, model.ResStatusCreating, &ar)
	})
	if duplicate || !ok {
		return ar
	}

	id, err := e.controller.Create(ctx, node)
	if err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	ar.ProviderID = id
	withStateLock(clusterState, func() {
		if rs := resourceByName(clusterState, action.ResourceName); rs != nil {
			rs.SetProviderID(id)
		}
	})

	if err := e.startIfNeeded(ctx, node, action); err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if e.transition(rs, model.ResStatusActive, &ar) {
			if err := e.recordSuccessFenced(rs, action, opCtx, node); err != nil {
				ar.Error = err.Error()
				ar.FencingError = true
				return
			}
			ar.Success = true
		}
	})
	return ar
}

func (e *PlanExecutor) executeUpdate(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
	node *compute.Node,
) ActionResult {
	ar := ActionResult{ResourceName: action.ResourceName, Op: action.Op}

	ok := true
	updating := false
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		ok = e.transition(rs, model.ResStatusUpdating, &ar)
		updating = rs != nil && rs.Status == model.ResStatusUpdating
	})
	if !ok {
		return ar
	}

	if err := e.removeForUpdate(ctx, node, updating); err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	id, err := e.controller.Create(ctx, node)
	if err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, fmt.Errorf("recreate for update: %w", err))
	}
	ar.ProviderID = id
	withStateLock(clusterState, func() {
		if rs := resourceByName(clusterState, action.ResourceName); rs != nil {
			rs.SetProviderID(id)
		}
	})

	if err := e.startIfNeeded(ctx, node, action); err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if e.transition(rs, model.ResStatusActive, &ar) {
			if err := e.recordSuccessFenced(rs, action, opCtx, node); err != nil {
				ar.Error = err.Error()
				ar.FencingError = true
				return
			}
			ar.Success = true
		}
	})
	return ar
}

func (e *PlanExecutor) executeReplace(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
	node *compute.Node,
) ActionResult {
	ar := ActionResult{ResourceName: action.ResourceName, Op: action.Op}

	providerID := ""
	ok := true
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if rs != nil && rs.Status != model.ResStatusFailed {
			ar.Error = fmt.Sprintf("replace requires failed resource, got %s", rs.Status)
			ok = false
			return
		}
		if rs != nil {
			providerID = rs.ProviderID
		}
	})
	if !ok {
		return ar
	}

	// Remove any provider resource left behind by the failed attempt
	// before creating the replacement.
	if providerID != "" {
		node.Id = providerID
		node.Status = compute.Created
		if err := e.controller.Remove(ctx, node); err != nil {
			return e.failAction(clusterState, action.ResourceName, ar, fmt.Errorf("remove for replace: %w", err))
		}
		node.Id = ""
		withStateLock(clusterState, func() {
			if rs := resourceByName(clusterState, action.ResourceName); rs != nil {
				rs.ProviderID = ""
			}
		})
	}

	ok = true
	withStateLock(clusterState, func() {
		ok = e.transition(resourceByName(clusterState, action.ResourceName), model.ResStatusCreating, &ar)
	})
	if !ok {
		return ar
	}

	id, err := e.controller.Create(ctx, node)
	if err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	ar.ProviderID = id
	withStateLock(clusterState, func() {
		if rs := resourceByName(clusterState, action.ResourceName); rs != nil {
			rs.SetProviderID(id)
		}
	})

	if err := e.startIfNeeded(ctx, node, action); err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if e.transition(rs, model.ResStatusActive, &ar) {
			if err := e.recordSuccessFenced(rs, action, opCtx, node); err != nil {
				ar.Error = err.Error()
				ar.FencingError = true
				return
			}
			ar.Success = true
		}
	})
	return ar
}

func (e *PlanExecutor) executeDelete(
	ctx context.Context,
	action InfraAction,
	clusterState *model.ClusterResourceState,
	opCtx *operationContext,
	node *compute.Node,
) ActionResult {
	ar := ActionResult{ResourceName: action.ResourceName, Op: action.Op}

	ok := true
	existed := false
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		existed = rs != nil
		ok = e.transition(rs, model.ResStatusDestroying, &ar)
	})
	if !ok && existed {
		return ar
	}

	node.Status = compute.Created
	if err := e.controller.Remove(ctx, node); err != nil {
		return e.failAction(clusterState, action.ResourceName, ar, err)
	}

	ok = true
	withStateLock(clusterState, func() {
		rs := resourceByName(clusterState, action.ResourceName)
		if rs != nil && !e.transition(rs, model.ResStatusDestroyed, &ar) {
			ok = false
			return
		}
		if ok {
			if err := e.recordSuccessFenced(rs, action, opCtx, node); err != nil {
				ar.Error = err.Error()
				ar.FencingError = true
				return
			}
			ar.Success = true
		}
	})
	return ar
}

func withStateLock(state *model.ClusterResourceState, fn func()) {
	mu := stateMutex(state)
	mu.Lock()
	defer mu.Unlock()
	fn()
}

func (e *PlanExecutor) transition(rs *model.ResourceState, to model.ResourceStatus, ar *ActionResult) bool {
	if rs == nil {
		return true
	}
	if err := rs.Transition(to); err != nil {
		ar.Error = err.Error()
		return false
	}
	return true
}

func (e *PlanExecutor) failAction(state *model.ClusterResourceState, name string, ar ActionResult, err error) ActionResult {
	ar.Error = err.Error()
	withStateLock(state, func() {
		if rs := resourceByName(state, name); rs != nil {
			_ = rs.Transition(model.ResStatusFailed)
		}
	})
	return ar
}

func (e *PlanExecutor) startIfNeeded(ctx context.Context, node *compute.Node, action InfraAction) error {
	if e.controller == nil {
		return nil
	}
	shouldStart, err := RequiresStartAfterCreate(e.controller.Registry(), node.EffectiveType())
	if err != nil {
		return err
	}
	if !shouldStart {
		return nil
	}
	node.Status = compute.Created
	if err := e.controller.Start(ctx, node); err != nil {
		return fmt.Errorf("start %s: %w", action.ResourceName, err)
	}
	return nil
}

func (e *PlanExecutor) removeForUpdate(ctx context.Context, node *compute.Node, updating bool) error {
	if updating {
		node.Status = compute.Created
	}
	if err := e.controller.Remove(ctx, node); err != nil {
		return fmt.Errorf("remove for update: %w", err)
	}
	node.Status = compute.Ready
	return nil
}

func (e *PlanExecutor) recordSuccess(rs *model.ResourceState, action InfraAction, opCtx *operationContext, node *compute.Node) {
	_ = e.recordSuccessFenced(rs, action, opCtx, node)
}

func (e *PlanExecutor) recordSuccessFenced(rs *model.ResourceState, action InfraAction, opCtx *operationContext, node *compute.Node) error {
	if rs == nil {
		return nil
	}
	if opCtx != nil && opCtx.lease != nil && opCtx.lease.FencingToken == 0 {
		return &model.FencingError{OperationID: opCtx.id, Generation: 0}
	}
	candidate := *rs
	if action.DesiredRev != "" {
		candidate.DesiredRev = action.DesiredRev
	}
	if node != nil && len(node.Outputs) > 0 {
		candidate.Outputs = make(map[string]string, len(node.Outputs))
		for key, value := range node.Outputs {
			candidate.Outputs[key] = value
		}
	}
	if opCtx != nil && opCtx.id != "" {
		if opCtx.coordinatorID == "" && opCtx.coordinatorInstance == "" {
			candidate.RecordOperation(opCtx.id, opCtx.opType, opCtx.revision)
			*rs = candidate
			return nil
		}
		ref := model.OperationRef{
			OperationID:         opCtx.id,
			Type:                opCtx.opType,
			Revision:            opCtx.revision,
			CoordinatorID:       opCtx.coordinatorID,
			CoordinatorInstance: opCtx.coordinatorInstance,
		}
		if opCtx.lease != nil {
			ref.FencingToken = opCtx.lease.FencingToken
		}
		if err := candidate.ValidateOperationFenced(ref); err != nil {
			opCtx.fencingRejected.Store(true)
			return err
		}
		candidate.ApplyOperationFenced(ref)
	}
	*rs = candidate
	return nil
}

func ensureResourceForAction(state *model.ClusterResourceState, action InfraAction, revision string) {
	if state == nil || action.Op == InfraOpNoop || action.Op == InfraOpUnknown {
		return
	}
	mu := stateMutex(state)
	mu.Lock()
	defer mu.Unlock()
	if state.ResourceByName(action.ResourceName) != nil {
		return
	}
	if action.DesiredRev != "" {
		revision = action.DesiredRev
	}
	rs := model.NewResourceState(action.ResourceID, action.Provider, action.ResourceType, revision)
	rs.DependsOn = append([]string(nil), action.DependsOn...)
	state.UpsertResource(*rs)
}

// mergeDesiredService fills provider-translated nodes with the complete
// service definition captured in desired state. Provider translators may
// intentionally omit service fields; this keeps the executor's provider input
// consistent with the plan and revision.
func mergeDesiredService(node *compute.Node, resource model.DesiredResource) {
	if node == nil {
		return
	}
	svc := resource.Service
	node.Name = resource.ID.Name
	node.Scope = resource.ID.Scope
	node.ResourceType = resource.EffectiveType()
	node.DependsOn = append([]string(nil), resource.DependsOn...)
	if svc.Image != "" {
		node.Image = svc.Image
	}
	if svc.Build != nil {
		node.Context = &compute.Context{
			Path:   svc.Build.Context,
			File:   svc.Build.Dockerfile,
			Args:   svc.Build.Args,
			Target: svc.Build.Target,
		}
	}
	node.Cmd = svc.Command
	node.Entrypoint = svc.Entrypoint
	node.WorkingDir = svc.WorkingDir
	node.User = svc.User
	node.Hostname = svc.Hostname
	node.Restart = compute.RestartPolicy(svc.Restart)
	node.Replicas = svc.Replicas
	node.EnvFile = svc.EnvFile
	node.Ports = svc.Ports
	node.Volumes = svc.Volumes
	node.Env = svc.Environment
	node.Labels = svc.Labels
	node.Expose = svc.Expose
	node.Networks = svc.Networks
	if len(svc.Healthchecks) > 0 {
		node.SetHealthchecks(model.HealthcheckSpecsToCompute(svc.Healthchecks))
	}
	if svc.Resources != nil {
		node.Resources = &compute.Resources{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}
	}
	if node.Properties == nil {
		node.Properties = make(map[string]any)
	}
	for key, value := range resource.Properties {
		node.Properties[key] = value
	}
}

// nodeForAction builds the provider-facing node from the desired resource
// captured at planning time. For delete actions, desired state is often absent,
// so the recorded resource state is used. Provider translation is used when
// the provider implements Translator, preserving provider-specific properties
// and service fields instead of constructing a blank node.
func (e *PlanExecutor) nodeForAction(action InfraAction, rs *model.ResourceState, clusterState *model.ClusterResourceState, outputs map[string]model.PublicOutput) (*compute.Node, error) {
	var resource model.DesiredResource
	switch {
	case action.Desired != nil:
		resource = action.Desired.Clone()
	case rs != nil:
		resource = model.DesiredResource{
			ID:           rs.ID,
			Provider:     rs.Provider,
			ResourceType: rs.ResourceType,
			DependsOn:    rs.DependsOn,
		}
	default:
		resource = model.DesiredResource{
			ID:           action.ResourceID,
			Provider:     action.Provider,
			ResourceType: action.ResourceType,
			DependsOn:    action.DependsOn,
		}
	}

	if action.ResourceID.Name != "" {
		if resource.ID.Name == "" {
			resource.ID.Name = action.ResourceID.Name
		}
		if resource.ID.Scope == "" {
			resource.ID.Scope = action.ResourceID.Scope
		}
		if resource.ID.Cluster == "" {
			resource.ID.Cluster = action.ResourceID.Cluster
		}
	} else if resource.ID.Name == "" {
		resource.ID.Name = action.ResourceName
	}
	if resource.Provider == "" {
		resource.Provider = action.Provider
	}
	if resource.ResourceType == "" {
		resource.ResourceType = action.ResourceType
	}

	if clusterState != nil && resource.Properties != nil {
		resolvedProperties, err := ResolvePropertiesFromStateWithOutputs(resource.Properties, resource.ID, clusterState, outputs)
		if err != nil {
			return nil, fmt.Errorf("resolving references for %s: %w", action.ResourceName, err)
		}
		resource.Properties = resolvedProperties
	}

	var node *compute.Node
	if action.Desired != nil && e.controller != nil && e.controller.Registry() != nil {
		provider, err := e.controller.Registry().ForType(resource.EffectiveType())
		if err != nil {
			return nil, fmt.Errorf("resolving provider for %s: %w", action.ResourceName, err)
		}
		if translator, ok := provider.(Translator); ok {
			translation, err := translator.Translate(resource.Clone())
			if err != nil {
				return nil, fmt.Errorf("translating %s: %w", action.ResourceName, err)
			}
			if translation == nil || translation.Node == nil {
				return nil, fmt.Errorf("translating %s: provider returned empty node", action.ResourceName)
			}
			node = translation.Node
		}
	}

	if node == nil {
		node = &compute.Node{
			Name:         resource.ID.Name,
			ResourceType: resource.EffectiveType(),
			Scope:        resource.ID.Scope,
			DependsOn:    append([]string(nil), resource.DependsOn...),
			Properties:   resource.Properties,
		}
	}
	mergeDesiredService(node, resource)

	if node.Name == "" {
		node.Name = action.ResourceName
	}
	if node.ResourceType == "" {
		node.ResourceType = action.ResourceType
	}
	if node.Scope == "" {
		node.Scope = action.ResourceID.Scope
	}
	if node.DependsOn == nil {
		node.DependsOn = append([]string(nil), action.DependsOn...)
	}
	node.Status = compute.Ready
	if rs != nil && rs.ProviderID != "" {
		node.Id = rs.ProviderID
	}
	return node, nil
}
