package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/asynkron/protoactor-go/actor"
	"github.com/google/uuid"
)

type ServiceRegistrar interface {
	RegisterService(reg ServiceRegistration) error
	DeregisterService(serviceID string) error
}

type HealthQuerier interface {
	ServiceHealth(serviceName string) ([]ServiceHealthEntry, error)
}

type ServiceRegistration struct {
	ID           string
	Name         string
	Address      string
	Port         int
	Tags         []string
	Meta         map[string]string
	Healthchecks []ServiceHealthcheck
	Connect      *ConnectConfig
}

type ConnectConfig struct {
	Upstreams []Upstream
}

type Upstream struct {
	DestinationName string
	LocalBindPort   int
}

type ServiceHealthcheck struct {
	Name     string
	Interval string
	Timeout  string

	HTTP   string
	Method string
	TCP    string
	UDP    string
	GRPC   string
	Args   []string

	DockerContainerID string
	Shell             string

	TLSSkipVerify          bool
	GRPCUseTLS             bool
	SuccessBeforePassing   int
	FailuresBeforeCritical int
	DeregisterAfter        string
}

type HealthStatus string

const (
	HealthPassing  HealthStatus = "passing"
	HealthWarning  HealthStatus = "warning"
	HealthCritical HealthStatus = "critical"
)

func (hs HealthStatus) IsHealthy() bool {
	return hs == HealthPassing
}

type ServiceHealthEntry struct {
	ServiceID   string
	ServiceName string
	Status      HealthStatus
}

type CoreService struct {
	model.ActorService
	conf          *model.HCluster
	stateMgrRef   *actor.PID
	registrar     ServiceRegistrar
	healthQuerier HealthQuerier

	// Infra pipeline components
	registry   *infra.Registry
	controller *infra.ResourceController
	reconciler *infra.Reconciler
	planner    *infra.InfraPlanner
	executor   *infra.PlanExecutor
	opExecutor *infra.OperationExecutor
	observer   *infra.ClusterObserver
	expanders  *infra.ExpanderRegistry

	operationCoordinator        infra.OperationCoordinator
	requireOperationCoordinator bool

	// Runtime state. The mutex is held by pointer so CoreService can continue
	// to be returned and passed by value by existing callers; go vet would
	// otherwise reject those copies after first use. Zero-value CoreService
	// instances use a package-level fallback lock instead of dereferencing nil.
	mu                *sync.RWMutex
	desired           *model.DesiredState
	desiredSnapshot   *model.DesiredState
	state             *model.ClusterResourceState
	hydrationRequired bool
	hydrated          bool
	hydrationErr      error

	desiredStore      model.DesiredStateStore
	resourceStore     model.ResourceStateStore
	leaderConfigStore model.LeaderConfigStore
	desiredRetention  *DesiredStateRetentionManager
	retentionGuard    func() error
}

var zeroValueCoreMu sync.RWMutex

// mutex returns the instance lock, or a shared fallback for zero-value
// CoreService values. It never returns nil and never writes through cs, so
// concurrent zero-value reads cannot race on lock initialization.
func (cs *CoreService) mutex() *sync.RWMutex {
	if cs.mu != nil {
		return cs.mu
	}
	return &zeroValueCoreMu
}

func (cs *CoreService) SetRegistrar(r ServiceRegistrar) {
	cs.registrar = r
}

func (cs *CoreService) SetHealthQuerier(q HealthQuerier) {
	cs.healthQuerier = q
}

func (cs *CoreService) SetConfig(conf *model.HCluster) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.conf = conf
}

func (cs *CoreService) GetConfig() *model.HCluster {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.conf
}

func (cs *CoreService) DesiredState() *model.DesiredState {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.desired
}

func (cs *CoreService) DesiredStateSnapshot() *model.DesiredState {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.desiredSnapshot
}

func (cs *CoreService) ResourceState() *model.ClusterResourceState {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.state
}

func (cs *CoreService) SetResourceState(state *model.ClusterResourceState) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.state = state
}

func (cs *CoreService) SetDesiredStateStore(store model.DesiredStateStore) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.desiredStore = store
}

func (cs *CoreService) SetResourceStateStore(store model.ResourceStateStore) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.resourceStore = store
}

func (cs *CoreService) DesiredStateRetentionPolicy() model.DesiredStateRetentionPolicy {
	if cs == nil || cs.desiredRetention == nil {
		return model.DefaultDesiredStateRetentionPolicy()
	}
	return cs.desiredRetention.Policy()
}

func (cs *CoreService) SetDesiredStateRetentionPolicy(policy model.DesiredStateRetentionPolicy) {
	if cs.desiredRetention == nil {
		cs.desiredRetention = NewDesiredStateRetentionManager(policy, nil, nil)
		return
	}
	cs.desiredRetention = NewDesiredStateRetentionManager(policy, cs.desiredRetention.protector, cs.desiredRetention.metrics)
}

func (cs *CoreService) SetRevisionProtector(protector model.RevisionProtector) {
	if cs.desiredRetention == nil {
		cs.desiredRetention = NewDesiredStateRetentionManager(model.DefaultDesiredStateRetentionPolicy(), protector, nil)
		return
	}
	cs.desiredRetention.SetProtector(protector)
}

func (cs *CoreService) SetRetentionMetrics(metrics *infra.RetentionMetrics) {
	if cs.desiredRetention == nil {
		cs.desiredRetention = NewDesiredStateRetentionManager(model.DefaultDesiredStateRetentionPolicy(), nil, metrics)
		return
	}
	cs.desiredRetention.SetMetrics(metrics)
}

// SetRetentionGuard installs a best-effort leadership guard invoked immediately
// before pruning. It cannot fence a leadership change during the prune; durable
// session fencing remains a follow-up.
func (cs *CoreService) SetRetentionGuard(guard func() error) {
	cs.retentionGuard = guard
}

// SetSecretResolver installs the execution-boundary resolver used for
// vault: references in env and build-arg maps.
func (cs *CoreService) SetSecretResolver(resolver secret.Resolver) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	if cs.executor != nil {
		cs.executor.SetSecretResolver(resolver)
	}
}

// SecretResolver returns the currently configured execution-boundary resolver.
func (cs *CoreService) SecretResolver() secret.Resolver {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	if cs.executor == nil {
		return nil
	}
	return cs.executor.SecretResolver()
}

// SetStateStore wires the production stores used for desired-state snapshots
// and resource state.
func (cs *CoreService) SetStateStore(store interface {
	model.DesiredStateStore
	model.ResourceStateStore
}) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.desiredStore = store
	cs.resourceStore = store
	if configStore, ok := store.(model.LeaderConfigStore); ok {
		cs.leaderConfigStore = configStore
	} else {
		cs.leaderConfigStore = nil
	}
}

func (cs *CoreService) SetLeaderConfigStore(store model.LeaderConfigStore) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.leaderConfigStore = store
}

// SetOperationCoordinator installs the durable coordinator used by apply,
// teardown, and reconciliation mutations, and propagates it to the
// reconciler.
func (cs *CoreService) SetOperationCoordinator(coordinator infra.OperationCoordinator) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.operationCoordinator = coordinator
	if cs.reconciler != nil {
		cs.reconciler.SetOperationCoordinator(coordinator)
	}
}

// OperationCoordinator returns the currently configured durable coordinator.
func (cs *CoreService) OperationCoordinator() infra.OperationCoordinator {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.operationCoordinator
}

func (cs *CoreService) durableCoordinator() (infra.OperationCoordinator, error) {
	cs.mutex().RLock()
	coordinator := cs.operationCoordinator
	required := cs.requireOperationCoordinator
	cs.mutex().RUnlock()
	if coordinator == nil && required {
		return nil, fmt.Errorf("operation coordinator is not configured")
	}
	return coordinator, nil
}

// executeDurable runs a mutation through the durable coordinator when one is
// configured or required. Normal leaders set RequireOperationCoordinator so a
// missing coordinator fails before provider mutation; legacy/unit-test Core
// constructions retain the in-memory path.
func (cs *CoreService) executeDurable(
	ctx context.Context,
	plan *infra.InfraPlan,
	state *model.ClusterResourceState,
	opType model.OpType,
) (*infra.ExecutionResult, *model.Operation, error) {
	coordinator, err := cs.durableCoordinator()
	if err != nil {
		return &infra.ExecutionResult{ClusterName: plan.ClusterName}, nil, err
	}
	if coordinator == nil {
		result, op := cs.opExecutor.ExecuteWithOperation(ctx, plan, state, opType)
		return result, op, nil
	}
	result, op, err := cs.opExecutor.ExecuteDurable(ctx, coordinator, plan, state, opType)
	if err != nil {
		return result, op, err
	}
	// A duplicate submission returns the original operation. It must not be
	// treated as a fresh success when that original operation did not complete
	// successfully; otherwise callers could delete state for unfinished work.
	if op != nil {
		switch op.Status {
		case model.OpSucceeded:
			return result, op, nil
		case model.OpAccepted, model.OpRunning, model.OpPending:
			return result, op, fmt.Errorf("durable operation %s already exists with status %s", op.ID, op.Status)
		default:
			return result, op, fmt.Errorf("durable operation %s already exists with status %s", op.ID, op.Status)
		}
	}
	return result, op, nil
}

// Hydrated reports whether Core has completed a successful hydration.
func (cs *CoreService) Hydrated() bool {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.hydrated
}

// HydrationRequired reports whether this Core must complete Hydrate before
// serving plans or mutations. Normal leaders set it; legacy/stub cores with an
// explicit config do not.
func (cs *CoreService) HydrationRequired() bool {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.hydrationRequired
}

// RequireHydration permanently marks this Core as requiring a successful
// Hydrate, even if an older config is still present in memory.
func (cs *CoreService) RequireHydration() {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.hydrationRequired = true
}

func (cs *CoreService) HydrationError() error {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.hydrationErr
}

// HydrationReadiness exposes Core's hydration gate to callers that need to
// distinguish "hydrating" from "not started". Legacy/stub cores with an
// explicit config remain ready without hydration.
func (cs *CoreService) HydrationReadiness() (bool, string, error) {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	if cs.hydrated {
		return true, "ready", nil
	}
	if !cs.hydrationRequired && cs.conf != nil {
		return true, "ready", nil
	}
	if cs.hydrationErr != nil {
		return false, "not ready", cs.hydrationErr
	}
	return false, "not hydrated", ErrNotHydrated
}

func (cs *CoreService) setHydrationError(err error) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.setHydrationErrorLocked(err)
}

func (cs *CoreService) setHydrationErrorLocked(err error) {
	cs.conf = nil
	cs.desired = nil
	cs.desiredSnapshot = nil
	cs.state = nil
	cs.hydrated = false
	cs.hydrationRequired = true
	cs.hydrationErr = err
}

func (cs *CoreService) markHydrated() {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.markHydratedLocked()
}

func (cs *CoreService) markHydratedLocked() {
	cs.hydrated = true
	cs.hydrationErr = nil
}

// requireHydrated fails closed for normal leaders until Hydrate succeeds. A
// legacy/stub Core with an explicit config remains usable without hydration;
// once hydration is required, a stale config must never satisfy this gate.
func (cs *CoreService) requireHydrated() error {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	if cs.hydrated {
		return nil
	}
	if cs.hydrationRequired {
		if cs.hydrationErr != nil {
			return cs.hydrationErr
		}
		return ErrNotHydrated
	}
	if cs.conf != nil {
		return nil
	}
	if cs.hydrationErr != nil {
		return cs.hydrationErr
	}
	return ErrNotHydrated
}

func (cs *CoreService) ensureHydrated() error {
	return cs.requireHydrated()
}

func (cs *CoreService) persistDesiredState() error {
	if cs.desiredStore == nil {
		return nil
	}
	desired := cs.desiredSnapshot
	if desired == nil {
		desired = cs.desired
	}
	if desired == nil {
		return nil
	}
	if err := cs.desiredStore.SaveDesiredState(desired); err != nil {
		return fmt.Errorf("saving desired state: %w", err)
	}
	return nil
}

func (cs *CoreService) persistResourceState() error {
	if cs.resourceStore == nil || cs.state == nil {
		return nil
	}
	if err := cs.resourceStore.SaveResourceState(cs.state); err != nil {
		return fmt.Errorf("saving resource state: %w", err)
	}
	return nil
}

// PersistLeaderConfigSnapshotForDesired updates the effective service-level
// config to the accepted desired state and persists it at the same revision.
// Callers that also advance the desired revision should use
// PersistLeaderConfigHandoff so the two artifacts cannot be left mismatched.
func (cs *CoreService) PersistLeaderConfigSnapshotForDesired(desired *model.DesiredState) error {
	if desired == nil {
		return nil
	}
	cs.mutex().Lock()
	cluster := cloneClusterSecretMetadata(desired.ToHCluster(), desired)
	cs.conf = &cluster
	cs.desiredSnapshot = cloneDesiredState(desired)
	cs.mutex().Unlock()

	if err := cs.persistLeaderConfigSnapshot(); err != nil {
		cs.setHydrationError(err)
		return err
	}
	return nil
}

// PersistLeaderConfigHandoff persists a no-change apply's accepted desired
// state and matching leader config snapshot. Stores that support an atomic
// handoff commit both artifacts (including the desired current pointer and
// immutable revision) in one transaction. Other stores use config-first
// ordering: if the config write fails, desired state is left untouched; if the
// desired write fails, the previous config is restored.
func (cs *CoreService) PersistLeaderConfigHandoff(desired *model.DesiredState, desiredStore model.DesiredStateStore) error {
	if desired == nil {
		return nil
	}
	cs.mutex().RLock()
	if desiredStore == nil {
		desiredStore = cs.desiredStore
	}
	configStore := cs.configStoreLocked()
	cs.mutex().RUnlock()

	if desiredStore == nil {
		if configStore == nil {
			cs.setLeaderConfigForDesired(desired)
			return nil
		}
		cs.setLeaderConfigForDesired(desired)
		if err := cs.persistLeaderConfigSnapshot(); err != nil {
			cs.setHydrationError(err)
			return err
		}
		return nil
	}

	snapshot := model.NewLeaderConfigSnapshot(desired.ToHCluster(), desired.Revision)

	if handoff, ok := desiredStore.(model.LeaderConfigHandoffStore); ok {
		if err := handoff.SaveDesiredStateWithLeaderConfig(desired, snapshot); err != nil {
			wrapped := fmt.Errorf("persisting leader config snapshot: %w", err)
			cs.setHydrationError(wrapped)
			return wrapped
		}
		cs.setLeaderConfigForDesired(desired)
		if err := cs.PruneDesiredState(desiredStore, desired); err != nil {
			return fmt.Errorf("persisting desired state: %w", err)
		}
		return nil
	}

	if configStore == nil {
		if err := desiredStore.SaveDesiredState(desired); err != nil {
			wrapped := fmt.Errorf("persisting desired state: %w", err)
			cs.setHydrationError(wrapped)
			return wrapped
		}
		cs.setLeaderConfigForDesired(desired)
		if err := cs.PruneDesiredState(desiredStore, desired); err != nil {
			return fmt.Errorf("persisting desired state: %w", err)
		}
		return nil
	}

	if err := cs.persistLeaderConfigHandoffSequential(desired, desiredStore, configStore, snapshot); err != nil {
		cs.setHydrationError(err)
		return err
	}
	return nil
}

func (cs *CoreService) persistLeaderConfigHandoffSequential(desired *model.DesiredState, desiredStore model.DesiredStateStore, configStore model.LeaderConfigStore, snapshot *model.LeaderConfigSnapshot) error {
	oldConfig, err := configStore.LoadLeaderConfigSnapshot(desired.ClusterName)
	if err != nil {
		if !isLeaderConfigNotFound(err) {
			return fmt.Errorf("persisting leader config snapshot: loading previous snapshot: %w", err)
		}
		oldConfig = nil
	}

	configErr := configStore.SaveLeaderConfigSnapshot(snapshot)
	if configErr != nil {
		// A store can persist a write and still return an error. If the new
		// config is durable, restore the old pair; only roll desired forward
		// when the old config is not durable again.
		current, loadErr := configStore.LoadLeaderConfigSnapshot(desired.ClusterName)
		if loadErr != nil || current == nil || current.Revision != desired.Revision {
			return fmt.Errorf("persisting leader config snapshot: %w", configErr)
		}
		restored, restoreErr := restoreLeaderConfigAfterFailedHandoff(configStore, desired.ClusterName, oldConfig)
		if restored {
			return errors.Join(
				fmt.Errorf("persisting leader config snapshot: %w", configErr),
				restoreErr,
			)
		}
		rollForwardErr := desiredStore.SaveDesiredState(desired)
		if rollForwardErr == nil {
			cs.setLeaderConfigForDesired(desired)
			return errors.Join(
				fmt.Errorf("persisting leader config snapshot: %w", configErr),
				restoreErr,
				fmt.Errorf("desired revision rolled forward to keep config and desired state consistent"),
			)
		}
		return errors.Join(
			fmt.Errorf("persisting leader config snapshot: %w", configErr),
			restoreErr,
			fmt.Errorf("rolling desired revision forward: %w", rollForwardErr),
		)
	}

	if err := desiredStore.SaveDesiredState(desired); err != nil {
		// If the desired write reached durable storage despite its error,
		// both artifacts are already at the new revision; leave them intact.
		current, loadErr := desiredStore.LoadDesiredState(desired.ClusterName)
		if loadErr == nil && current != nil && current.Revision == desired.Revision {
			cs.setLeaderConfigForDesired(desired)
			return fmt.Errorf("persisting desired state: %w", err)
		}

		// Desired state did not advance. Restore the old config so the
		// durable pair remains old/old instead of old desired/new config.
		restored, restoreErr := restoreLeaderConfigAfterFailedHandoff(configStore, desired.ClusterName, oldConfig)
		if restored {
			return errors.Join(
				fmt.Errorf("persisting desired state: %w", err),
				restoreErr,
			)
		}

		// The old config is not durable. Roll desired forward to the
		// already-written config revision so a restart sees a matching pair.
		rollForwardErr := desiredStore.SaveDesiredState(desired)
		if rollForwardErr == nil {
			cs.setLeaderConfigForDesired(desired)
			return errors.Join(
				fmt.Errorf("persisting desired state: %w", err),
				restoreErr,
				fmt.Errorf("desired revision rolled forward to keep config and desired state consistent"),
			)
		}
		return errors.Join(
			fmt.Errorf("persisting desired state: %w", err),
			restoreErr,
			fmt.Errorf("rolling desired revision forward: %w", rollForwardErr),
		)
	}

	cs.setLeaderConfigForDesired(desired)
	if err := cs.PruneDesiredState(desiredStore, desired); err != nil {
		return fmt.Errorf("persisting desired state: %w", err)
	}
	return nil
}

func (cs *CoreService) setLeaderConfigForDesired(desired *model.DesiredState) {
	cs.mutex().Lock()
	cluster := desired.ToHCluster()
	cs.conf = &cluster
	cs.desiredSnapshot = cloneDesiredState(desired)
	cs.mutex().Unlock()
}

func cloneClusterSecretMetadata(cluster model.HCluster, desired *model.DesiredState) model.HCluster {
	cluster.Secrets = cloneSecretDeclarationsCore(desired.Secrets)
	// ToHCluster derives per-service aggregate refs from resources. Respect
	// an explicitly empty desired.SecretRefs rather than replacing derived
	// refs with an empty map.
	if len(desired.SecretRefs) == 0 {
		cluster.SecretRefs = cloneServiceSecretRefsMapCore(cluster.SecretRefs)
	} else {
		cluster.SecretRefs = cloneServiceSecretRefsMapCore(desired.SecretRefs)
	}
	return cluster
}

func cloneSecretRefMapCore(in map[string]model.SecretRef) map[string]model.SecretRef {
	if in == nil {
		return nil
	}
	out := make(map[string]model.SecretRef, len(in))
	for key, ref := range in {
		out[key] = ref
	}
	return out
}

func cloneSecretDeclarationsCore(in []model.SecretDeclaration) []model.SecretDeclaration {
	if in == nil {
		return nil
	}
	out := make([]model.SecretDeclaration, len(in))
	for i, decl := range in {
		out[i] = decl
		out[i].Fields = append([]string(nil), decl.Fields...)
		out[i].References = append([]model.SecretRef(nil), decl.References...)
	}
	return out
}

func cloneServiceSecretRefsMapCore(in map[string]model.ServiceSecretRefs) map[string]model.ServiceSecretRefs {
	if in == nil {
		return nil
	}
	out := make(map[string]model.ServiceSecretRefs, len(in))
	for name, refs := range in {
		out[name] = model.ServiceSecretRefs{
			Environment: cloneSecretRefMapCore(refs.Environment),
			BuildArgs:   cloneSecretRefMapCore(refs.BuildArgs),
		}
	}
	return out
}

func isLeaderConfigNotFound(err error) bool {
	type notFound interface{ KeyNotFound() bool }
	var target notFound
	if errors.As(err, &target) {
		return true
	}
	type keyed interface{ NotFoundKey() string }
	var keyedTarget keyed
	if errors.As(err, &keyedTarget) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "key not found")
}

func restoreLeaderConfig(store model.LeaderConfigStore, clusterName string, previous *model.LeaderConfigSnapshot) error {
	if previous != nil {
		if err := store.SaveLeaderConfigSnapshot(previous); err != nil {
			return fmt.Errorf("restoring previous leader config snapshot: %w", err)
		}
		return nil
	}
	if deleter, ok := store.(model.LeaderConfigDeleter); ok {
		if err := deleter.DeleteLeaderConfigSnapshot(clusterName); err != nil {
			return fmt.Errorf("removing new leader config snapshot: %w", err)
		}
		return nil
	}
	return fmt.Errorf("restoring previous leader config snapshot: previous snapshot is unavailable")
}

// restoreLeaderConfigAfterFailedHandoff restores the old config and verifies
// the durable result. A store may persist a restore and still return an error,
// so only an observed old snapshot confirms the restore succeeded.
func restoreLeaderConfigAfterFailedHandoff(store model.LeaderConfigStore, clusterName string, previous *model.LeaderConfigSnapshot) (bool, error) {
	restoreErr := restoreLeaderConfig(store, clusterName, previous)
	current, loadErr := store.LoadLeaderConfigSnapshot(clusterName)
	if loadErr == nil && current != nil {
		if previous == nil || current.Revision == previous.Revision {
			return true, restoreErr
		}
		if previous != nil && current.Revision != previous.Revision {
			return false, restoreErr
		}
	}
	if loadErr == nil && current == nil && previous == nil {
		return true, restoreErr
	}
	return false, errors.Join(restoreErr, fmt.Errorf("verifying restored leader config snapshot: %w", loadErr))
}

// persistLeaderConfigSnapshot keeps the effective config artifact on the same
// revision as desired state. A failure is fail-closed: later mutations must not
// run with an in-memory config that a restarted leader cannot reproduce.
func (cs *CoreService) persistLeaderConfigSnapshot() error {
	cs.mutex().RLock()
	store := cs.configStoreLocked()
	if store == nil || cs.conf == nil {
		cs.mutex().RUnlock()
		return nil
	}
	cluster := *cs.conf
	desired := cs.desiredSnapshot
	if desired == nil {
		desired = cs.desired
	}
	if desired == nil {
		cs.mutex().RUnlock()
		return nil
	}
	snapshot := model.NewLeaderConfigSnapshot(cluster, desired.Revision)
	cs.mutex().RUnlock()

	if err := store.SaveLeaderConfigSnapshot(snapshot); err != nil {
		return fmt.Errorf("saving leader config snapshot: %w", err)
	}
	return nil
}

func (cs *CoreService) persistState() error {
	return errors.Join(cs.persistDesiredState(), cs.persistResourceState())
}

// persistDesiredStateWithRetention saves the desired snapshot and then applies
// retention exactly once for that logical write. Pruning failures are returned
// to the caller after the desired state is durable; there is no provider
// rollback. The just-written revision is always protected.
func (cs *CoreService) persistDesiredStateWithRetention() error {
	if err := cs.persistDesiredState(); err != nil {
		return err
	}
	desired := cs.desiredSnapshot
	if desired == nil {
		desired = cs.desired
	}
	return cs.PruneDesiredState(cs.desiredStore, desired)
}

// PruneDesiredState applies retention for an already-durable desired snapshot.
// It is the single prune entry point used by Core and Leader write paths.
func (cs *CoreService) PruneDesiredState(store model.DesiredStateStore, desired *model.DesiredState) error {
	if desired == nil {
		return nil
	}
	if err := cs.checkRetentionGuard(); err != nil {
		return err
	}
	if cs.desiredRetention == nil || store == nil {
		return nil
	}
	deleted, err := cs.desiredRetention.Prune(store, desired.ClusterName, desired.Revision)
	if err != nil {
		return fmt.Errorf("pruning desired state revisions after deleting %d revision(s): %w", deleted, err)
	}
	return nil
}

func (cs *CoreService) checkRetentionGuard() error {
	if cs.retentionGuard == nil {
		return nil
	}
	if err := cs.retentionGuard(); err != nil {
		return fmt.Errorf("pruning desired state revisions: %w", err)
	}
	return nil
}

func (cs *CoreService) pruneDesiredState() error {
	desired := cs.desiredSnapshot
	if desired == nil {
		desired = cs.desired
	}
	return cs.PruneDesiredState(cs.desiredStore, desired)
}

// GetNodes reconstructs node views from the current resource state.
func (cs *CoreService) GetNodes() []*compute.Node {
	if cs.state == nil {
		return nil
	}

	nodes := make([]*compute.Node, 0, len(cs.state.Resources))
	for _, rs := range cs.state.Resources {
		var node *compute.Node
		if svc := cs.findService(rs.ID.Key()); svc != nil {
			node = NodeFromService(*svc)
		} else {
			node = compute.NewNode(
				compute.WithName(rs.ID.Name),
				compute.WithDependsOn(rs.DependsOn),
			)
		}
		node.Id = rs.ProviderID
		node.ResourceType = rs.ResourceType
		node.Status = nodeStatusForResource(rs.Status)
		nodes = append(nodes, node)
	}
	return nodes
}

func nodeStatusForResource(status model.ResourceStatus) compute.Status {
	switch status {
	case model.ResStatusPending:
		return compute.Ready
	case model.ResStatusCreating:
		return compute.Ready
	case model.ResStatusActive, model.ResStatusUpdating, model.ResStatusDrifted:
		return compute.Up
	case model.ResStatusFailed:
		return compute.Error
	case model.ResStatusDestroying:
		return compute.Down
	case model.ResStatusDestroyed:
		return compute.Destroyed
	default:
		return compute.Init
	}
}

func (cs *CoreService) Reconciler() *infra.Reconciler {
	return cs.reconciler
}

func (cs *CoreService) Registry() *infra.Registry {
	return cs.registry
}

func (cs *CoreService) Controller() *infra.ResourceController {
	return cs.controller
}

func (cs *CoreService) Observer() *infra.ClusterObserver {
	return cs.observer
}

func (cs *CoreService) ResourceStateStore() model.ResourceStateStore {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.resourceStore
}

// ActiveResources returns the non-terminal resources in the cluster state.
func (cs *CoreService) ActiveResources() []*model.ResourceState {
	if cs.state == nil {
		return nil
	}
	return cs.state.ActiveResources()
}

func (cs *CoreService) WaitForNodeExit(ctx context.Context, name string) (int64, error) {
	if cs.state == nil {
		return -1, fmt.Errorf("no cluster state")
	}
	rs := cs.state.ResourceByName(name)
	if rs == nil {
		return -1, fmt.Errorf("resource %s not found", name)
	}
	node := &compute.Node{
		Name: name,
		Id:   rs.ProviderID,
	}
	exitCode, err := cs.controller.WaitForExit(ctx, node)
	if err != nil {
		return exitCode, err
	}
	rs.Transition(model.ResStatusDestroying)
	rs.Transition(model.ResStatusDestroyed)
	return exitCode, cs.persistResourceState()
}

// resolveNodeSecrets is the single execution-boundary path for any
// provider-bound node created outside PlanExecutor. The returned redactor holds
// every value resolved onto the node so callers can protect later provider
// errors from exposing them.
func (cs *CoreService) resolveNodeSecrets(ctx context.Context, node *compute.Node) (*secret.Redactor, error) {
	redactor := secret.NewRedactor()
	if err := infra.ResolveNodeSecrets(ctx, cs.SecretResolver(), node, redactor); err != nil {
		return redactor, secret.NewSafeError(err, redactor)
	}
	return redactor, nil
}

func (cs *CoreService) CreateAndStartNode(ctx context.Context, svc model.HService, networkName string) (*compute.Node, error) {
	node := NodeFromService(svc)
	node.Networks = append(node.Networks, networkName)

	redactor, err := cs.resolveNodeSecrets(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", svc.Name, err)
	}

	id, err := cs.controller.Create(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", svc.Name, secret.NewSafeError(err, redactor))
	}
	node.Id = id

	if err := cs.controller.Start(ctx, node); err != nil {
		return node, fmt.Errorf("start %s: %w", svc.Name, secret.NewSafeError(err, redactor))
	}

	cs.registerNode(node)
	return node, nil
}

func (cs *CoreService) ValidateCluster() error {
	if cs.conf == nil {
		return fmt.Errorf("No cluster config provided")
	}

	valid, err := cs.conf.IsValid()
	if err != nil {
		return fmt.Errorf("Error validating cluster config: %s", err)
	}

	if !valid {
		return fmt.Errorf("Cluster config is invalid")
	}

	return nil
}

func NodeFromService(svc model.HService) *compute.Node {
	opts := []compute.NodeOption{
		compute.WithName(svc.Name),
		compute.WithCmd(svc.Command),
		compute.WithEntrypoint(svc.Entrypoint),
		compute.WithPorts(svc.Ports),
		compute.WithExpose(svc.Expose),
		compute.WithVolumes(svc.Volumes),
		compute.WithEnv(svc.Environment),
		compute.WithEnvFile(svc.EnvFile),
		compute.WithHostname(svc.Hostname),
		compute.WithWorkingDir(svc.WorkingDir),
		compute.WithUser(svc.User),
		compute.WithLabels(svc.Labels),
		compute.WithDependsOn(svc.DependsOn),
		compute.WithRestart(compute.RestartPolicy(svc.Restart)),
		compute.WithReplicas(svc.Replicas),
		compute.WithNetworks(svc.Networks),
		func() compute.NodeOption {
			switch {
			case svc.Build != nil:
				return compute.WithContext(&compute.Context{
					Path:   svc.Build.Context,
					File:   svc.Build.Dockerfile,
					Args:   svc.Build.Args,
					Target: svc.Build.Target,
				})
			default:
				return compute.WithImage(svc.Image)
			}
		}(),
	}

	if len(svc.Healthchecks) > 0 {
		opts = append(opts, compute.WithHealthchecks(model.HealthchecksToCompute(svc.Healthchecks)))
	}

	if svc.Resources != nil {
		opts = append(opts, compute.WithResources(&compute.Resources{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}))
	}

	return compute.NewNode(opts...)
}

// initResourceState builds the initial ClusterResourceState from the DesiredState.
func initResourceState(desired *model.DesiredState) *model.ClusterResourceState {
	crs := &model.ClusterResourceState{
		ClusterID:   desired.ClusterID,
		ClusterName: desired.ClusterName,
		Incarnation: uuid.New().String(),
		UpdatedAt:   time.Now().UTC(),
	}
	for _, dr := range desired.Resources {
		rs := model.NewResourceState(dr.ID, dr.Provider, dr.EffectiveType(), model.ResourceRevisionForDesired(dr))
		rs.DependsOn = append([]string(nil), dr.DependsOn...)
		crs.Resources = append(crs.Resources, *rs)
	}
	return crs
}

func (cs *CoreService) expandDesired(desired *model.DesiredState) (*model.DesiredState, error) {
	prepared := cloneDesiredState(desired)
	networkName := "helios-" + prepared.ClusterName
	for i := range prepared.Resources {
		prepared.Resources[i].Service.Networks = appendUnique(
			prepared.Resources[i].Service.Networks, networkName,
		)
	}

	if cs.expanders == nil {
		return prepared, nil
	}
	return infra.ExpandServices(prepared, cs.expanders)
}

func cloneDesiredState(desired *model.DesiredState) *model.DesiredState {
	if desired == nil {
		return nil
	}
	clone := *desired
	clone.Secrets = cloneSecretDeclarationsCore(desired.Secrets)
	clone.SecretRefs = cloneServiceSecretRefsMapCore(desired.SecretRefs)
	if desired.Outputs != nil {
		clone.Outputs = make(map[string]model.PublicOutput, len(desired.Outputs))
		for key, output := range desired.Outputs {
			clone.Outputs[key] = output
		}
	}
	clone.Resources = make([]model.DesiredResource, len(desired.Resources))
	for i := range desired.Resources {
		clone.Resources[i] = desired.Resources[i].Clone()
	}
	return &clone
}

// expandAndPrepare updates runtime desired/config from the provided desired
// state and returns the expanded form used by the planner/executor.
func (cs *CoreService) expandAndPrepare(desired *model.DesiredState) (*model.DesiredState, error) {
	expanded, err := cs.expandDesired(desired)
	if err != nil {
		return nil, err
	}
	cs.desired = expanded
	cs.desiredSnapshot = cloneDesiredState(desired)
	return expanded, nil
}

// CreateCluster builds desired state from the config, then runs the reconciler
// to create all resources in dependency order.
func (cs *CoreService) CreateCluster(ctx context.Context) error {
	if err := cs.ensureHydrated(); err != nil {
		return err
	}
	if _, err := cs.durableCoordinator(); err != nil {
		return err
	}
	if err := cs.ValidateCluster(); err != nil {
		return err
	}

	// Build desired state, expand it into provider resources, and initialize
	// tracking against the same expanded view used by planning/execution.
	desired, err := cs.expandAndPrepare(model.NewDesiredState(*cs.conf))
	if err != nil {
		return fmt.Errorf("expanding desired state: %w", err)
	}
	cs.state = initResourceState(desired)

	// Persist desired intent before any provider mutation, then apply retention
	// once for this logical write. A save failure must stop before providers are
	// touched; a prune failure is surfaced but does not roll back desired state.
	desiredPersistErr := cs.persistDesiredState()
	if desiredPersistErr != nil {
		return errors.Join(fmt.Errorf("persisting desired state before create: %w", desiredPersistErr), desiredPersistErr)
	}
	if err := cs.persistLeaderConfigSnapshot(); err != nil {
		cs.setHydrationError(err)
		return err
	}
	pruneErr := cs.pruneDesiredState()

	// Create the cluster network via the provider
	networkName := "helios-" + cs.conf.Name
	if nm, ok := cs.networkManager(); ok {
		if err := nm.CreateNetwork(ctx, networkName); err != nil {
			return errors.Join(fmt.Errorf("failed to create network: %w", err), pruneErr)
		}
	}

	// Run reconciliation — creates all resources. Persist the resulting resource
	// state even on failure so provider IDs and failed-resource state survive.
	result := cs.reconciler.Reconcile(ctx, desired, cs.state)
	persistErr := cs.persistResourceState()
	if pruneErr != nil {
		persistErr = errors.Join(persistErr, pruneErr)
	}

	if result.Status == infra.ReconcileFailed {
		return errors.Join(fmt.Errorf("cluster creation failed: %s", result.Error), persistErr)
	}

	// Register successfully created resources with service discovery
	cs.registerAllActiveNodes()

	return persistErr
}

// StartCluster starts all created resources in dependency order.
func (cs *CoreService) StartCluster(ctx context.Context) error {
	if err := cs.ensureHydrated(); err != nil {
		return err
	}
	if err := cs.ValidateCluster(); err != nil {
		return err
	}
	if cs.state == nil {
		return fmt.Errorf("no cluster state")
	}

	failed := make(map[string]string)
	for _, rs := range cs.state.ActiveResources() {
		if rs.ProviderID == "" || !rs.ResourceType.IsStartable() {
			continue
		}
		node := &compute.Node{
			Name:         rs.ID.Name,
			Id:           rs.ProviderID,
			ResourceType: rs.ResourceType,
			Status:       compute.Created,
		}
		shouldStart, err := infra.RequiresStartAfterCreate(cs.registry, rs.ResourceType)
		if err != nil {
			failed[rs.ID.Name] = err.Error()
			continue
		}
		if !shouldStart {
			node.Status = compute.Up
			transitionResource(rs, model.ResStatusActive)
			cs.registerNode(node)
			continue
		}
		if err := cs.controller.Start(ctx, node); err != nil {
			failed[rs.ID.Name] = err.Error()
			continue
		}
		transitionResource(rs, model.ResStatusActive)
		cs.registerNode(node)
	}

	persistErr := cs.persistResourceState()
	if len(failed) != 0 {
		return errors.Join(fmt.Errorf("the following nodes failed to start => %s", failed), persistErr)
	}
	return persistErr
}

// StopCluster stops all resources in reverse dependency order.
func (cs *CoreService) StopCluster(ctx context.Context) error {
	if err := cs.ensureHydrated(); err != nil {
		return err
	}
	if err := cs.ValidateCluster(); err != nil {
		return err
	}
	if cs.state == nil {
		return fmt.Errorf("no cluster state")
	}

	failed := make(map[string]string)
	active := cs.state.ActiveResources()

	for _, rs := range active {
		if rs.ProviderID == "" {
			continue
		}
		node := &compute.Node{
			Name:   rs.ID.Name,
			Id:     rs.ProviderID,
			Status: compute.Up,
		}
		if err := cs.controller.Stop(ctx, node); err != nil {
			failed[rs.ID.Name] = err.Error()
			continue
		}
		transitionResource(rs, model.ResStatusActive)
	}

	persistErr := cs.persistResourceState()
	if len(failed) != 0 {
		return errors.Join(fmt.Errorf("the following nodes failed to stop => %s", failed), persistErr)
	}
	return persistErr
}

// transitionResource moves a resource through valid intermediate lifecycle
// states, preserving the same status semantics as the executor. Invalid
// transitions are left to the caller's persistence/reconciliation path.
func transitionResource(rs *model.ResourceState, target model.ResourceStatus) {
	if rs == nil || rs.Status == target {
		return
	}
	queue := [][]model.ResourceStatus{{rs.Status}}
	seen := map[model.ResourceStatus]bool{rs.Status: true}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		current := path[len(path)-1]
		for _, next := range model.ValidTransitionsFrom(current) {
			if seen[next] {
				continue
			}
			nextPath := append(append([]model.ResourceStatus(nil), path...), next)
			if next == target {
				for _, status := range nextPath[1:] {
					_ = rs.Transition(status)
				}
				return
			}
			seen[next] = true
			queue = append(queue, nextPath)
		}
	}
}

// TeardownCluster tears down all resources using the destroy plan + executor.
func (cs *CoreService) TeardownCluster(ctx context.Context) error {
	if err := cs.ensureHydrated(); err != nil {
		return err
	}
	if _, err := cs.durableCoordinator(); err != nil {
		return err
	}
	if err := cs.ValidateCluster(); err != nil {
		return err
	}
	if cs.state == nil {
		return fmt.Errorf("no cluster state")
	}
	if cs.state.Incarnation == "" {
		cs.state.Incarnation = uuid.New().String()
	}

	// Deregister all from service discovery first
	cs.deregisterAllNodes()

	var teardownErr error
	plan := cs.planner.DestroyPlan(cs.state)
	preProviderFailure := false
	if plan.HasChanges() {
		execResult, _, execErr := cs.executeDurable(ctx, plan, cs.state, model.OpTypeDestroy)
		preProviderFailure = execErr != nil && (execResult == nil || len(execResult.Results) == 0)
		teardownErr = cs.persistState()

		if execErr != nil {
			teardownErr = errors.Join(execErr, teardownErr)
		} else if execResult.HasFailures() {
			failed := make(map[string]string)
			for _, ar := range execResult.Results {
				if !ar.Success {
					failed[ar.ResourceName] = ar.Error
				}
			}
			teardownErr = errors.Join(fmt.Errorf("Failed to destroy the following nodes => %s", failed), teardownErr)
		}
	}

	var networkErr error
	networkName := "helios-" + cs.conf.Name
	if !preProviderFailure {
		if nm, ok := cs.networkManager(); ok {
			if err := nm.RemoveNetwork(ctx, networkName); err != nil {
				networkErr = fmt.Errorf("removing network %q: %w", networkName, err)
			}
		}
	}
	if cleanupErr := errors.Join(teardownErr, networkErr); cleanupErr != nil {
		// Preserve durable state so a later teardown can retry the failed
		// resource or network cleanup.
		return cleanupErr
	}

	// The cluster no longer exists: remove its durable state even when the
	// destroy plan was already a no-op (for example, retrying cleanup after a
	// previous teardown or when every resource is already terminal). Desired
	// deletion also removes immutable revision snapshots.
	var cleanupErr error
	if cs.resourceStore != nil {
		cleanupErr = errors.Join(cleanupErr, cs.resourceStore.DeleteResourceState(cs.state.ClusterName))
	}
	if cs.desiredStore != nil {
		cleanupErr = errors.Join(cleanupErr, cs.desiredStore.DeleteDesiredState(cs.state.ClusterName))
	}
	if configStore := cs.configStore(); configStore != nil {
		if deleter, ok := configStore.(model.LeaderConfigDeleter); ok {
			cleanupErr = errors.Join(cleanupErr, deleter.DeleteLeaderConfigSnapshot(cs.state.ClusterName))
		}
	}
	return cleanupErr
}

// PlanUpdate generates an infra plan by comparing the new desired state against
// the current cluster resource state.
func (cs *CoreService) PlanUpdate(desired *model.DesiredState) (*infra.InfraPlan, error) {
	if err := cs.ensureHydrated(); err != nil {
		return nil, err
	}
	if desired == nil {
		return nil, fmt.Errorf("desired state is nil")
	}
	if cs.state == nil {
		return nil, fmt.Errorf("no current state to diff against")
	}

	expanded, err := cs.expandDesired(desired)
	if err != nil {
		return nil, fmt.Errorf("expanding desired state: %w", err)
	}
	if err := cs.validateDesiredProviders(expanded); err != nil {
		return nil, err
	}
	return cs.planner.Plan(expanded, cs.state, nil), nil
}

// validateDesiredProviders gives planning the same fail-fast provider checks
// that execution would apply, so unsupported/invalid resources are reported
// before the CLI offers an apply.
func (cs *CoreService) validateDesiredProviders(desired *model.DesiredState) error {
	if cs.registry == nil || desired == nil {
		return nil
	}
	for _, resource := range desired.Resources {
		provider, err := cs.registry.ForType(resource.EffectiveType())
		if err != nil {
			return fmt.Errorf("validating resource %s: %w", resource.ID.Key(), err)
		}
		translator, ok := provider.(infra.Translator)
		if !ok {
			continue
		}
		if err := translator.ValidateResource(resource); err != nil {
			return fmt.Errorf("validating resource %s with provider %q: %w", resource.ID.Key(), provider.Name(), err)
		}
	}
	return nil
}

// ApplyPlan executes a previously generated plan and updates internal state.
func (cs *CoreService) ApplyPlan(ctx context.Context, plan *infra.InfraPlan, desired *model.DesiredState) error {
	if err := cs.ensureHydrated(); err != nil {
		return err
	}
	if plan == nil || !plan.HasChanges() {
		return nil
	}

	if _, err := cs.expandAndPrepare(desired); err != nil {
		return fmt.Errorf("expanding desired state: %w", err)
	}
	// Preserve the caller's service-level configuration and its non-secret
	// declaration/ref metadata; expanded infrastructure belongs only in
	// desired/runtime state.
	cluster := desired.ToHCluster()
	cs.conf = &cluster

	// Persist desired intent before any provider mutation so convergence sees
	// the requested revision and a leader crash cannot lose it.
	if err := cs.persistDesiredState(); err != nil {
		return err
	}
	if err := cs.persistLeaderConfigSnapshot(); err != nil {
		cs.setHydrationError(err)
		return err
	}

	// Ensure every desired resource is tracked before execution so the
	// executor can persist provider IDs and operation metadata. Durable
	// coordinator failures are returned and stop subsequent provider work where
	// the executor can observe them.
	execResult, _, execErr := cs.executeDurable(ctx, plan, cs.state, model.OpTypeApply)
	persistErr := cs.persistResourceState()
	pruneErr := cs.pruneDesiredState()

	// Register successfully created resources
	cs.registerAllActiveNodes()

	if execErr != nil {
		return errors.Join(execErr, persistErr, pruneErr)
	}
	if execResult.HasFailures() {
		failed := make(map[string]string)
		for _, ar := range execResult.Results {
			if !ar.Success {
				failed[ar.ResourceName] = ar.Error
			}
		}
		return errors.Join(fmt.Errorf("the following actions failed => %v", failed), persistErr, pruneErr)
	}

	return errors.Join(persistErr, pruneErr)
}

func RegistrationFromService(svc model.HService, node *compute.Node, clusterName string) ServiceRegistration {
	reg := ServiceRegistration{
		ID:      node.Id,
		Name:    svc.Name,
		Address: svc.Hostname,
		Tags:    []string{"helios"},
		Meta:    map[string]string{"cluster": clusterName},
	}

	for _, hc := range svc.Healthchecks {
		shc := ServiceHealthcheck{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			GRPCUseTLS:             hc.GRPCUseTLS,
			TLSSkipVerify:          hc.TLSSkipVerify,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		}
		if hc.Test != "" {
			shc.DockerContainerID = node.Id
			shc.Shell = "/bin/sh"
			shc.Args = []string{hc.Test}
		} else if len(hc.Args) > 0 {
			shc.Args = hc.Args
		}
		reg.Healthchecks = append(reg.Healthchecks, shc)
	}

	return reg
}

func (cs *CoreService) registerNode(node *compute.Node) {
	if cs.registrar == nil || node.Id == "" {
		return
	}

	svc := cs.findService(node.Name)
	if svc == nil {
		return
	}

	reg := RegistrationFromService(*svc, node, cs.conf.Name)
	_ = cs.registrar.RegisterService(reg)
}

// RegisterActiveNodes publishes active hydrated resources to service
// discovery. It must only be called after hydration succeeds.
func (cs *CoreService) RegisterActiveNodes() {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	cs.registerAllActiveNodes()
}

func (cs *CoreService) registerAllActiveNodes() {
	if cs.registrar == nil || cs.state == nil || cs.conf == nil {
		return
	}
	for _, rs := range cs.state.Resources {
		if rs.Status != model.ResStatusActive || rs.ProviderID == "" {
			continue
		}
		svc := cs.findService(rs.ID.Key())
		if svc == nil {
			continue
		}
		node := &compute.Node{Name: rs.ID.Name, Id: rs.ProviderID}
		reg := RegistrationFromService(*svc, node, cs.conf.Name)
		_ = cs.registrar.RegisterService(reg)
	}
}

func (cs *CoreService) findService(name string) *model.HService {
	if cs.conf == nil {
		return nil
	}
	for i := range cs.conf.Services {
		if cs.conf.Services[i].Name == name {
			return &cs.conf.Services[i]
		}
	}
	var match *model.HService
	for i := range cs.conf.Services {
		svc := &cs.conf.Services[i]
		key := model.ResourceID{Cluster: cs.conf.Name, Name: svc.Name}.Key()
		if key != name {
			continue
		}
		if match != nil {
			return nil
		}
		match = svc
	}
	return match
}

func (cs *CoreService) deregisterNode(node *compute.Node) {
	if cs.registrar == nil || node.Id == "" {
		return
	}
	_ = cs.registrar.DeregisterService(node.Id)
}

func (cs *CoreService) deregisterAllNodes() {
	if cs.registrar == nil || cs.state == nil {
		return
	}
	for _, rs := range cs.state.Resources {
		if rs.ProviderID == "" {
			continue
		}
		_ = cs.registrar.DeregisterService(rs.ProviderID)
	}
}

func (cs *CoreService) CreateNetwork(ctx context.Context, name string) error {
	nm, ok := cs.networkManager()
	if !ok {
		return fmt.Errorf("no provider with network support registered")
	}
	return nm.CreateNetwork(ctx, name)
}

func (cs *CoreService) ConnectNetwork(ctx context.Context, resourceID, networkName string) error {
	nm, ok := cs.networkManager()
	if !ok {
		return fmt.Errorf("no provider with network support registered")
	}
	return nm.ConnectNetwork(ctx, resourceID, networkName)
}

func (cs *CoreService) networkManager() (infra.NetworkManager, bool) {
	providers := cs.registry.Providers()
	for _, p := range providers {
		if nm, ok := p.(infra.NetworkManager); ok {
			return nm, true
		}
	}
	return nil, false
}

func (cs *CoreService) Receive(actx actor.Context) {
	switch actx.Message().(type) {
	case *actor.Started:
		fmt.Println("Started Core ActorService")
	}
}

type CoreArgs struct {
	Conf               *model.HCluster
	HydrationRequired  bool
	Registry           *infra.Registry
	Registrar          ServiceRegistrar
	Expanders          *infra.ExpanderRegistry
	SecretResolver     secret.Resolver
	DesiredStateStore  model.DesiredStateStore
	ResourceStateStore model.ResourceStateStore
	LeaderConfigStore  model.LeaderConfigStore
	StateStore         interface {
		model.DesiredStateStore
		model.ResourceStateStore
	}
	OperationCoordinator        infra.OperationCoordinator
	RequireOperationCoordinator bool
	DesiredStateRetention       model.DesiredStateRetentionPolicy
	RevisionProtector           model.RevisionProtector
	RetentionMetrics            *infra.RetentionMetrics
}

func NewCoreService(ctx context.Context, args CoreArgs) CoreService {
	reg := args.Registry
	if reg == nil {
		reg = infra.NewRegistry()
	}

	controller := infra.NewResourceController(reg)
	observer := infra.NewClusterObserver(controller)
	planner := infra.NewInfraPlanner(infra.WithTranslator(controller))
	executor := infra.NewPlanExecutor(controller, infra.WithSecretResolver(args.SecretResolver))
	opExecutor := infra.NewOperationExecutor(executor)

	expanders := args.Expanders
	if expanders == nil {
		expanders = infra.NewDefaultExpanderRegistry()
	}
	reconciler := infra.NewReconciler(observer, planner, opExecutor,
		infra.WithReconcilePolicy(infra.PolicyAutoCorrect),
		infra.WithExpanders(expanders),
		infra.WithOperationCoordinator(args.OperationCoordinator),
	)

	desiredStore := args.DesiredStateStore
	resourceStore := args.ResourceStateStore
	leaderConfigStore := args.LeaderConfigStore
	if args.StateStore != nil {
		desiredStore = args.StateStore
		resourceStore = args.StateStore
		if store, ok := args.StateStore.(model.LeaderConfigStore); ok {
			leaderConfigStore = store
		}
	}

	policy := args.DesiredStateRetention
	if policy.Keep == 0 {
		policy = model.DefaultDesiredStateRetentionPolicy()
	}
	retention := NewDesiredStateRetentionManager(policy, args.RevisionProtector, args.RetentionMetrics)

	return CoreService{
		ActorService:                model.NewBaseActorService("Core"),
		mu:                          &sync.RWMutex{},
		conf:                        args.Conf,
		hydrationRequired:           args.HydrationRequired,
		registrar:                   args.Registrar,
		registry:                    reg,
		controller:                  controller,
		observer:                    observer,
		planner:                     planner,
		executor:                    executor,
		opExecutor:                  opExecutor,
		reconciler:                  reconciler,
		expanders:                   expanders,
		desiredStore:                desiredStore,
		resourceStore:               resourceStore,
		leaderConfigStore:           leaderConfigStore,
		desiredRetention:            retention,
		operationCoordinator:        args.OperationCoordinator,
		requireOperationCoordinator: args.RequireOperationCoordinator,
	}
}

func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}
