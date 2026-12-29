package leader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/controller/consul"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	vaultCtrl "github.com/KyloRilo/helios/pkg/controller/vault"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/KyloRilo/helios/pkg/service/core"
	protoActor "github.com/asynkron/protoactor-go/actor"
	"github.com/asynkron/protoactor-go/cluster"
	"github.com/hashicorp/raft"
)

var ErrNotLeader = fmt.Errorf("this node is not the raft leader")

// bootstrapStopError reports whether bootstrap work must stop because the
// caller cancelled it or the bootstrap lease was lost.
func bootstrapStopError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return fmt.Errorf("bootstrap stopped: %w", cause)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("bootstrap stopped: %w", err)
	}
	return nil
}

// persistBootstrapState writes state only while the bootstrap lease is still
// owned. The destination must be fenced by the lease session: Consul checks
// that session and applies each state-key mutation atomically.
func persistBootstrapState(ctx context.Context, clusterName string, state *model.ClusterState, src model.StateStore, dst model.ContextStateStore) error {
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}

	// Persist the complete in-memory state to the local file first so the
	// migration cannot copy a stale infra-only snapshot to Consul.
	if err := src.Save(state); err != nil {
		return fmt.Errorf("bootstrap: save final state: %w", err)
	}
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}

	if err := model.MigrateStateContext(ctx, clusterName, src, dst); err != nil {
		if stopErr := bootstrapStopError(ctx); stopErr != nil {
			return stopErr
		}
		return fmt.Errorf("bootstrap: state migration: %w", err)
	}
	log.Printf("bootstrap: state migrated to consul KV")

	return bootstrapStopError(ctx)
}

type LeaderService struct {
	model.ActorService
	mtx              sync.RWMutex
	ctx              context.Context
	conf             *model.LeaderConfig
	core             *core.CoreService
	consulCtrl       *consul.ConsulController
	desiredStore     model.DesiredStateStore
	vault            *vaultCtrl.VaultController
	clusterCtrl      *actor.ActorSysController
	telemetry        *actor.TelemetryConfig
	raft             *heliosRaft.RaftService
	healthMonitor    *core.HealthMonitor
	workerDispatcher *WorkerDispatcher
	workerKeyring    infra.WorkerKeyring
	workerNodeID     string
	workerInstance   string

	workerMu             sync.Mutex
	workerCoordMu        sync.Mutex
	workerStop           chan struct{}
	workerDone           chan struct{}
	workerLifecycleStop  chan struct{}
	workerLifecycleDone  chan struct{}
	workerLeaderCheck    func() bool
	workerGenerationFn   func() uint64
	workerLeadershipPoll time.Duration
	workerGenerationPoll time.Duration
	recoveryRunner       func(context.Context) error
	recoveryOnce         sync.Once
	recoveryErr          error
}

func (l *LeaderService) IsLeader() bool {
	if l.raft == nil {
		return false
	}
	return l.raft.IsLeader()
}

func (l *LeaderService) requireLeader() error {
	if !l.IsLeader() {
		return ErrNotLeader
	}
	return nil
}

// Ready reports whether the normal leader has successfully hydrated durable
// state. Stub/bootstrap leaders with an explicitly supplied config remain
// usable for tests and bootstrap flows.
func (l *LeaderService) Ready() bool {
	ready, _, _ := l.Readiness()
	return ready
}

func (l *LeaderService) Readiness() (bool, string, string) {
	l.mtx.RLock()
	defer l.mtx.RUnlock()
	return l.readinessLocked()
}

func (l *LeaderService) readinessLocked() (bool, string, string) {
	if l.core == nil {
		return false, "not hydrated", "leader core is not initialized"
	}
	if l.core.HydrationRequired() {
		if l.core.Hydrated() {
			return true, "ready", "leader state hydrated"
		}
		if err := l.core.HydrationError(); err != nil {
			reason := "not ready"
			message := err.Error()
			var hydrationErr *core.HydrationError
			if errors.As(err, &hydrationErr) {
				if hydrationErr.Reason != "" {
					reason = hydrationErr.Reason
				}
				if hydrationErr.Message != "" {
					message = hydrationErr.Message
				}
			}
			return false, reason, message
		}
		return false, "not hydrated", "leader state has not been hydrated"
	}
	if l.core.GetConfig() != nil {
		return true, "ready", "leader config initialized"
	}
	return false, "not hydrated", "leader state has not been hydrated"
}

func (l *LeaderService) requireReady() error {
	if ready, reason, message := l.Readiness(); !ready {
		if reason == "" {
			reason = "not ready"
		}
		if message == "" {
			message = reason
		}
		return fmt.Errorf("leader not ready (%s): %s", reason, message)
	}
	return nil
}

// Hydrate loads durable desired, resource, and effective config state before
// the leader serves planning or mutating requests. Status reads stay available
// while hydration is blocked and report not-ready until it completes.
func (l *LeaderService) Hydrate(ctx context.Context) error {
	clusterName := "helios"
	if l.conf != nil && l.conf.ClusterName != "" {
		clusterName = l.conf.ClusterName
	}
	if l.core == nil {
		return fmt.Errorf("leader core is not initialized")
	}
	if err := l.core.Hydrate(ctx, clusterName); err != nil {
		return err
	}
	l.core.RegisterActiveNodes()
	return nil
}

func (l *LeaderService) SpinUp() {
	if l.clusterCtrl != nil {
		l.clusterCtrl.Start()
	}
	l.startWorkerCoordination()

	opts := []core.HealthMonitorOption{
		core.WithLeaderCheck(l),
		core.WithGraphMutex(&l.mtx),
	}
	if l.consulCtrl != nil {
		// Re-wire the same Consul-backed stores after actor startup. Hydration
		// has already used these stores; do not replace hydrated Core state.
		l.core.SetStateStore(l.consulCtrl.StateStore())
		opts = append(opts, core.WithStatePersister(
			&consulNodePersister{ctrl: l.consulCtrl, clusterName: l.clusterName()},
		))
	}

	l.healthMonitor = core.NewHealthMonitor(l.core, 30*time.Second, opts...)
	// The monitor may run in degraded mode, but it must not mutate state until
	// hydration succeeds.
	l.healthMonitor.Start(l.ctx)
}

func (l *LeaderService) clusterName() string {
	if conf := l.core.GetConfig(); conf != nil {
		return conf.Name
	}
	if l.conf != nil && l.conf.ClusterName != "" {
		return l.conf.ClusterName
	}
	return "helios"
}

// bootstrapLockCluster returns the coordination identity shared by ephemeral
// bootstrap leaders and the normal leaders that wait for them. It is always
// the configured leader cluster name, not the manifest cluster name.
func (l *LeaderService) bootstrapLockCluster() string {
	if l.conf != nil && l.conf.ClusterName != "" {
		return l.conf.ClusterName
	}
	return "helios"
}

// bootstrapLockWaitDecision distinguishes an acquirable/released lock from a
// live lock and from malformed legacy ownership.
func bootstrapLockWaitDecision(state consul.BootstrapLockState) (bool, error) {
	switch state.Status {
	case consul.BootstrapLockFree, consul.BootstrapLockExpired:
		return true, nil
	case consul.BootstrapLockHeld:
		return false, nil
	case consul.BootstrapLockMalformed:
		return false, fmt.Errorf("bootstrap lock has malformed ownership (owner=%q, session=%q)", state.Owner, state.Session)
	default:
		return false, fmt.Errorf("unknown bootstrap lock state %d", state.Status)
	}
}

type consulNodePersister struct {
	ctrl        *consul.ConsulController
	clusterName string
}

func (p *consulNodePersister) PersistNodeState(nodeName, nodeID string, status compute.Status) error {
	return p.ctrl.StateStore().SaveNodeState(p.clusterName, &consul.NodeState{
		Name:   nodeName,
		Id:     nodeID,
		Status: string(status),
	})
}

// ensureIntentions sets up Consul Connect intentions so that helios
// services can reach external services but not the other way around.
func ensureIntentions(consulCtrl *consul.ConsulController, clusterName string) {
	intentions := []struct {
		src, dst, action string
	}{
		{"*", "*", "deny"},
		{clusterName, "*", "allow"},
		{"*", clusterName, "deny"},
	}

	for _, ixn := range intentions {
		if err := consulCtrl.EnsureIntention(ixn.src, ixn.dst, ixn.action); err != nil {
			log.Printf("bootstrap: intention %s->%s (%s) failed: %v", ixn.src, ixn.dst, ixn.action, err)
		}
	}
}

func (l *LeaderService) SpinDown() {
	l.stopWorkerLifecycleMonitor()
	l.stopWorkerCoordination()
	if l.healthMonitor != nil {
		l.healthMonitor.Stop()
	}
	if l.clusterCtrl != nil {
		l.clusterCtrl.Shutdown()
	}
}

// installVaultController wires a Vault controller into both the leader and the
// Core execution path. The same controller continues to serve the Consul
// management token, while env/build-arg references resolve only at execution.
func (l *LeaderService) installVaultController(vc *vaultCtrl.VaultController) {
	l.vault = vc
	if vc == nil {
		l.core.SetSecretResolver(nil)
		return
	}
	l.core.SetSecretResolver(vaultCtrl.NewResolver(vc))
}

func (l *LeaderService) vaultError(action string, err error) error {
	redactor := secret.NewRedactor()
	if l.conf != nil {
		redactor.Add(l.conf.VaultToken)
	}
	if l.vault != nil {
		for _, value := range l.vault.Redactor().Values() {
			redactor.Add(value)
		}
	}
	return secret.NewSafeError(fmt.Errorf("%s: %w", action, err), redactor)
}

func (l *LeaderService) GetCore() *core.CoreService {
	return l.core
}

func (l *LeaderService) GetRaft() *heliosRaft.RaftService {
	return l.raft
}

func (l *LeaderService) CreateCluster(ctx context.Context) error {
	if err := l.requireLeader(); err != nil {
		return err
	}
	if err := l.requireReady(); err != nil {
		return err
	}
	l.mtx.Lock()
	defer l.mtx.Unlock()
	return l.core.CreateCluster(ctx)
}

func (l *LeaderService) StartCluster(ctx context.Context) error {
	if err := l.requireLeader(); err != nil {
		return err
	}
	if err := l.requireReady(); err != nil {
		return err
	}
	l.mtx.Lock()
	defer l.mtx.Unlock()
	return l.core.StartCluster(ctx)
}

func (l *LeaderService) StopCluster(ctx context.Context) error {
	if err := l.requireLeader(); err != nil {
		return err
	}
	if err := l.requireReady(); err != nil {
		return err
	}
	l.mtx.Lock()
	defer l.mtx.Unlock()
	return l.core.StopCluster(ctx)
}

func (l *LeaderService) TeardownCluster(ctx context.Context) error {
	if err := l.requireLeader(); err != nil {
		return err
	}
	if err := l.requireReady(); err != nil {
		return err
	}
	l.mtx.Lock()
	defer l.mtx.Unlock()
	return l.core.TeardownCluster(ctx)
}

func (l *LeaderService) PlanUpdate(desired *model.DesiredState) (*infra.InfraPlan, error) {
	if err := l.requireLeader(); err != nil {
		return nil, err
	}
	if err := l.requireReady(); err != nil {
		return nil, err
	}
	l.mtx.RLock()
	defer l.mtx.RUnlock()
	return l.core.PlanUpdate(desired)
}

func (l *LeaderService) ApplyPlan(ctx context.Context, plan *infra.InfraPlan, desired *model.DesiredState) error {
	if err := l.requireLeader(); err != nil {
		return err
	}
	if err := l.requireReady(); err != nil {
		return err
	}
	l.mtx.Lock()
	defer l.mtx.Unlock()
	return l.core.ApplyPlan(ctx, plan, desired)
}

func (l *LeaderService) desiredStateStore() model.DesiredStateStore {
	if l.desiredStore != nil {
		return l.desiredStore
	}
	if l.consulCtrl == nil {
		return nil
	}
	return l.consulCtrl.StateStore()
}

func (l *LeaderService) persistDesiredState(desired *model.DesiredState) error {
	store := l.desiredStateStore()
	if store == nil {
		return nil
	}
	return store.SaveDesiredState(desired)
}

// persistDesiredStateWithRetention saves through the leader's selected store
// and applies retention exactly once for a leader-only logical write.
func (l *LeaderService) persistDesiredStateWithRetention(desired *model.DesiredState) error {
	store := l.desiredStateStore()
	if store == nil {
		return nil
	}
	return l.persistDesiredStateToStoreWithRetention(store, desired)
}

// persistDesiredStateToStoreWithRetention is the leader-only save+prune
// sequence used by bootstrap and no-change apply.
func (l *LeaderService) persistDesiredStateToStoreWithRetention(store model.DesiredStateStore, desired *model.DesiredState) error {
	if store == nil {
		return nil
	}
	if err := store.SaveDesiredState(desired); err != nil {
		return err
	}
	return l.core.PruneDesiredState(store, desired)
}

func (l *LeaderService) BootstrapRaft(peers []raft.Server) error {
	if l.raft == nil {
		return fmt.Errorf("raft not initialized")
	}
	return l.raft.BootstrapCluster(peers)
}

func (l *LeaderService) Receive(actx protoActor.Context) {
	switch msg := actx.Message().(type) {
	case *protoActor.Started:
		log.Printf("Leader actor started: %s", l.GetServiceName())
	case *protoActor.Stopping:
		log.Printf("Leader actor stopping: %s", l.GetServiceName())
	case *protoActor.Stopped:
		log.Printf("Leader actor stopped: %s", l.GetServiceName())

	case *pb.ClusterStatusRequest:
		actx.Respond(l.handleClusterStatus())
	case *pb.StopClusterRequest:
		actx.Respond(l.handleStopCluster())
	case *pb.StartClusterRequest:
		actx.Respond(l.handleStartCluster())
	case *pb.TeardownClusterRequest:
		actx.Respond(l.handleTeardownCluster())
	case *pb.PlanUpdateRequest:
		actx.Respond(l.handlePlanUpdate(msg))
	case *pb.ApplyPlanRequest:
		actx.Respond(l.handleApplyPlan(msg))
	case *pb.HealthCheckRequest:
		actx.Respond(&pb.HealthCheckResponse{CheckVal: msg.CheckVal})
	case *pb.ListOperationsRequest:
		actx.Respond(l.handleListOperations(msg))
	case *pb.GetOperationRequest:
		actx.Respond(l.handleGetOperation(msg))
	case *pb.ConvergenceRequest:
		actx.Respond(l.handleConvergence(msg))

	default:
		log.Printf("Leader actor: unhandled message type %T", msg)
	}
}

func (l *LeaderService) handleClusterStatus() *pb.ClusterStatusResponse {
	l.mtx.RLock()
	defer l.mtx.RUnlock()

	resp := &pb.ClusterStatusResponse{}
	resp.Ready, resp.ReadinessReason, resp.ReadinessMessage = l.readinessLocked()
	conf := l.core.GetConfig()
	if conf != nil {
		resp.ClusterName = conf.Name
		resp.Network = "helios-" + conf.Name
	} else {
		resp.ClusterName = l.clusterName()
	}
	nodes := l.core.GetNodes()
	for _, n := range nodes {
		resp.Nodes = append(resp.Nodes, &pb.NodeStatus{
			Name:      n.Name,
			Id:        n.Id,
			Status:    string(n.Status),
			DependsOn: n.DependsOn,
		})
	}

	status := l.core.RetentionStatusFor(l.desiredStateStore(), l.clusterName())
	resp.DesiredRetention = &pb.DesiredStateRetentionStatus{
		RetainedRevisions:    int32(status.RetainedRevisions),
		ConfiguredRetention:  int32(status.ConfiguredRetention),
		LastDeletedCount:     int32(status.LastPrunedRevisions),
		PruneRunsTotal:       status.PruneRuns,
		PruneFailuresTotal:   status.PruneFailures,
		PrunedRevisionsTotal: status.PrunedRevisions,
		LastPruneError:       status.LastPruneError,
		StatusError:          status.StatusError,
	}
	if !status.LastPruneTime.IsZero() {
		resp.DesiredRetention.LastPrunedUnix = status.LastPruneTime.Unix()
	}
	return resp
}

func (l *LeaderService) handleStopCluster() *pb.OperationResponse {
	if err := l.StopCluster(l.ctx); err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}
	return &pb.OperationResponse{Success: true}
}

func (l *LeaderService) handleStartCluster() *pb.OperationResponse {
	if err := l.StartCluster(l.ctx); err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}
	return &pb.OperationResponse{Success: true}
}

func (l *LeaderService) handleTeardownCluster() *pb.OperationResponse {
	if err := l.TeardownCluster(l.ctx); err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}
	return &pb.OperationResponse{Success: true}
}

const maxDesiredStateSnapshotBytes = 4 << 20

func verifySnapshotDigest(data []byte, expected string) error {
	if expected == "" {
		return nil
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if actual != strings.ToLower(expected) {
		return fmt.Errorf("desired state snapshot digest mismatch: request expects %s but snapshot is %s", expected, actual)
	}
	return nil
}

func validateDesiredSnapshot(desired *model.DesiredState) error {
	if desired == nil {
		return fmt.Errorf("desired state is nil")
	}
	if desired.ClusterName == "" {
		return fmt.Errorf("desired state snapshot has no cluster name")
	}
	if desired.Revision == "" {
		return fmt.Errorf("desired state snapshot has no revision")
	}
	if len(desired.Resources) == 0 {
		return fmt.Errorf("desired state snapshot contains no resources")
	}
	if desired.Expanded {
		return fmt.Errorf("desired state snapshot must be service-level, not expanded")
	}
	seen := make(map[string]struct{}, len(desired.Resources))
	for _, resource := range desired.Resources {
		if resource.ID.Name == "" {
			return fmt.Errorf("desired state snapshot contains a resource with no name")
		}
		if resource.ID.Cluster != "" && resource.ID.Cluster != desired.ClusterName {
			return fmt.Errorf("resource %s belongs to cluster %q, expected %q", resource.ID.Key(), resource.ID.Cluster, desired.ClusterName)
		}
		key := resource.ID.Key()
		if _, exists := seen[key]; exists {
			return fmt.Errorf("desired state snapshot contains duplicate resource %q", key)
		}
		seen[key] = struct{}{}
		if resource.Provider == "" {
			return fmt.Errorf("resource %s has no provider", key)
		}
	}
	for _, resource := range desired.Resources {
		for _, dep := range resource.DependsOn {
			depKey := model.ResolveDependencyKey(resource.ID, dep)
			if _, ok := seen[depKey]; !ok {
				return fmt.Errorf("resource %s depends on missing resource %q", resource.ID.Key(), depKey)
			}
		}
	}
	if strings.HasPrefix(desired.Revision, "sha256:") {
		canonical := model.NewDesiredState(model.HCluster{
			Name:     desired.ClusterName,
			Services: desired.ToHServices(),
		})
		if canonical.Revision != desired.Revision {
			return fmt.Errorf("desired state revision mismatch: contents hash to %q, not %q", canonical.Revision, desired.Revision)
		}
	}
	return nil
}

func decodeDesiredSnapshot(data []byte, expectedRevision, expectedDigest string) (*model.DesiredState, error) {
	if len(data) > maxDesiredStateSnapshotBytes {
		return nil, fmt.Errorf("desired state snapshot is %d bytes, limit is %d", len(data), maxDesiredStateSnapshotBytes)
	}
	if err := verifySnapshotDigest(data, expectedDigest); err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("desired state snapshot is not valid JSON")
	}
	desired, err := model.UnmarshalDesiredState(data)
	if err != nil {
		return nil, fmt.Errorf("decoding desired state snapshot: %w", err)
	}
	if err := validateDesiredSnapshot(desired); err != nil {
		return nil, err
	}
	if expectedRevision != "" && desired.Revision != expectedRevision {
		return nil, fmt.Errorf("desired revision mismatch: request expects %q but snapshot has %q", expectedRevision, desired.Revision)
	}
	return desired, nil
}

func snapshotDigestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func snapshotDigestForResponse(snapshot []byte) string {
	if len(snapshot) == 0 {
		return ""
	}
	return snapshotDigestBytes(snapshot)
}

func (l *LeaderService) validateDesiredClusterIdentity(desired *model.DesiredState) error {
	expectedName := l.clusterName()
	expectedID := model.ClusterID(expectedName)
	if desired.ClusterName != expectedName {
		return fmt.Errorf("desired state snapshot cluster identity mismatch: snapshot is for %q, leader is configured for %q", desired.ClusterName, expectedName)
	}
	if desired.ClusterID == "" {
		return fmt.Errorf("desired state snapshot for cluster %q has no cluster ID", desired.ClusterName)
	}
	if desired.ClusterID != expectedID {
		return fmt.Errorf("desired state snapshot cluster identity mismatch: snapshot is for %q (%s), leader is configured for %q (%s)", desired.ClusterName, desired.ClusterID, expectedName, expectedID)
	}
	return nil
}

func (l *LeaderService) desiredForRequest(manifestPath string, snapshot []byte, expectedRevision, expectedDigest string) (*model.DesiredState, error) {
	var desired *model.DesiredState
	if len(snapshot) > 0 {
		// A caller-provided snapshot is authoritative. Re-reading the manifest
		// would drop CLI variable overrides and could apply a different revision
		// than the one the caller planned.
		decoded, err := decodeDesiredSnapshot(snapshot, expectedRevision, expectedDigest)
		if err != nil {
			return nil, err
		}
		desired = decoded
	} else {
		if manifestPath == "" {
			return nil, fmt.Errorf("no manifest path or desired state snapshot provided")
		}

		manifest, err := model.ReadManifestFile(manifestPath)
		if err != nil {
			return nil, fmt.Errorf("reading manifest: %w", err)
		}
		if ok, err := manifest.IsValid(); !ok {
			return nil, fmt.Errorf("invalid manifest: %w", err)
		}
		if len(manifest.Clusters) == 0 {
			return nil, fmt.Errorf("manifest contains no clusters")
		}
		if ok, err := manifest.Clusters[0].IsValid(); !ok {
			return nil, fmt.Errorf("invalid cluster: %w", err)
		}
		desired = model.NewDesiredState(manifest.Clusters[0])
		if expectedRevision != "" && desired.Revision != expectedRevision {
			return nil, fmt.Errorf("desired revision mismatch: request expects %q but manifest has %q", expectedRevision, desired.Revision)
		}
	}

	if err := l.validateDesiredClusterIdentity(desired); err != nil {
		return nil, err
	}
	return desired, nil
}

func planPreviewLevels(plan *infra.InfraPlan) [][]infra.InfraAction {
	levels := plan.ExecutionLevels()
	var nonExecuting []infra.InfraAction
	for _, action := range plan.Actions {
		if !action.Op.IsMutating() {
			nonExecuting = append(nonExecuting, action)
		}
	}
	if len(nonExecuting) == 0 {
		return levels
	}
	// The executor skips noop/unknown actions. Keep them visible in previews
	// without letting them create dependency levels for mutating actions.
	if len(levels) == 0 {
		return [][]infra.InfraAction{nonExecuting}
	}
	levels[0] = append(levels[0], nonExecuting...)
	return levels
}

func (l *LeaderService) handlePlanUpdate(msg *pb.PlanUpdateRequest) *pb.PlanUpdateResponse {
	if err := l.requireLeader(); err != nil {
		return &pb.PlanUpdateResponse{Error: err.Error()}
	}
	if err := l.requireReady(); err != nil {
		return &pb.PlanUpdateResponse{Error: err.Error()}
	}
	desired, err := l.desiredForRequest(msg.ManifestPath, msg.DesiredState, msg.DesiredRevision, msg.SnapshotSha256)
	if err != nil {
		return &pb.PlanUpdateResponse{Error: err.Error()}
	}

	plan, err := l.PlanUpdate(desired)
	if err != nil {
		return &pb.PlanUpdateResponse{Error: fmt.Sprintf("computing plan: %v", err)}
	}

	resp := &pb.PlanUpdateResponse{
		HasChanges:      plan.HasChanges(),
		Summary:         plan.Summary(),
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigestForResponse(msg.DesiredState),
	}
	for i, level := range planPreviewLevels(plan) {
		for _, action := range level {
			resp.Actions = append(resp.Actions, &pb.PlanAction{
				Name:   action.ResourceName,
				Op:     string(action.Op),
				Reason: action.Reason,
				Level:  int32(i),
			})
		}
	}
	return resp
}

func (l *LeaderService) handleApplyPlan(msg *pb.ApplyPlanRequest) *pb.OperationResponse {
	if err := l.requireLeader(); err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}
	if err := l.requireReady(); err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}
	desired, err := l.desiredForRequest(msg.ManifestPath, msg.DesiredState, msg.DesiredRevision, msg.SnapshotSha256)
	if err != nil {
		return &pb.OperationResponse{Success: false, Error: err.Error()}
	}

	// Validate and plan before persisting anything. A rejected snapshot must
	// not leave desired state behind in Consul.
	plan, err := l.PlanUpdate(desired)
	if err != nil {
		return &pb.OperationResponse{Success: false, Error: fmt.Sprintf("computing plan: %v", err)}
	}

	appliedRevision := desired.Revision
	appliedDigest := snapshotDigestForResponse(msg.DesiredState)
	if !plan.HasChanges() {
		if err := l.core.PersistLeaderConfigHandoff(desired, l.desiredStateStore()); err != nil {
			return &pb.OperationResponse{Success: false, Error: err.Error()}
		}
		return &pb.OperationResponse{
			Success:         true,
			DesiredRevision: appliedRevision,
			SnapshotSha256:  appliedDigest,
		}
	}

	if err := l.ApplyPlan(l.ctx, plan, desired); err != nil {
		return &pb.OperationResponse{Success: false, Error: fmt.Sprintf("applying plan: %v", err)}
	}

	return &pb.OperationResponse{
		Success:         true,
		DesiredRevision: appliedRevision,
		SnapshotSha256:  appliedDigest,
	}
}

func (l *LeaderService) handleListOperations(msg *pb.ListOperationsRequest) *pb.ListOperationsResponse {
	if l.raft == nil {
		return &pb.ListOperationsResponse{}
	}
	ops := l.raft.FSM().ListOperations(msg.ClusterName)
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].CreatedAt.Equal(ops[j].CreatedAt) {
			return ops[i].ID < ops[j].ID
		}
		return ops[i].CreatedAt.After(ops[j].CreatedAt)
	})
	resp := &pb.ListOperationsResponse{
		Operations: make([]*pb.OperationSummary, len(ops)),
	}
	for i, op := range ops {
		succeeded, failed := 0, 0
		for _, t := range op.Tasks {
			switch t.Status {
			case model.TaskSucceeded:
				succeeded++
			case model.TaskFailed:
				failed++
			}
		}
		summary := &pb.OperationSummary{
			Id:             op.ID,
			ClusterName:    op.ClusterName,
			Type:           string(op.Type),
			Status:         string(op.Status),
			Revision:       op.Revision,
			CreatedAt:      op.CreatedAt.Format(time.RFC3339),
			TotalTasks:     int32(len(op.Tasks)),
			SucceededTasks: int32(succeeded),
			FailedTasks:    int32(failed),
		}
		if op.Recovery != nil {
			summary.Recovery = &pb.RecoverySummary{
				Action:      op.Recovery.Action,
				Generation:  op.Recovery.Generation,
				RecoveredAt: op.Recovery.RecoveredAt.Format(time.RFC3339),
			}
		}
		resp.Operations[i] = summary
	}
	return resp
}

func (l *LeaderService) handleGetOperation(msg *pb.GetOperationRequest) *pb.GetOperationResponse {
	if l.raft == nil {
		return &pb.GetOperationResponse{Error: "raft not initialized"}
	}
	op := l.raft.FSM().GetOperation(msg.OperationId)
	if op == nil {
		return &pb.GetOperationResponse{Error: fmt.Sprintf("operation %q not found", msg.OperationId)}
	}

	detail := &pb.OperationDetail{
		Id:           op.ID,
		ClusterName:  op.ClusterName,
		Type:         string(op.Type),
		Status:       string(op.Status),
		Revision:     op.Revision,
		CreatedAt:    op.CreatedAt.Format(time.RFC3339),
		FencingToken: fmt.Sprintf("%d", op.FencingToken),
		Tasks:        make([]*pb.TaskDetail, len(op.Tasks)),
	}
	if op.StartedAt != nil {
		detail.StartedAt = op.StartedAt.Format(time.RFC3339)
	}
	if op.EndedAt != nil {
		detail.CompletedAt = op.EndedAt.Format(time.RFC3339)
	}
	if op.Recovery != nil {
		detail.Recovery = &pb.RecoveryDetail{
			Action:               op.Recovery.Action,
			Reason:               op.Recovery.Reason,
			Error:                op.Recovery.Error,
			Generation:           op.Recovery.Generation,
			PreviousOperationId:  op.Recovery.PreviousOperationID,
			PreviousFencingToken: op.Recovery.PreviousFencingToken,
			RecoveredAt:          op.Recovery.RecoveredAt.Format(time.RFC3339),
		}
	}

	for _, observation := range op.Observations {
		detail.WorkerObservations = append(detail.WorkerObservations, &pb.WorkerResultObservationDetail{
			ObservationId: observation.ObservationID,
			ResultId:      observation.ResultID,
			BatchId:       observation.BatchID,
			Coordinator: &pb.CoordinatorIdentity{
				ClusterName:         observation.ClusterName,
				CoordinatorId:       observation.CoordinatorID,
				CoordinatorInstance: observation.CoordinatorInstance,
			},
			Worker: &pb.WorkerIdentity{
				ClusterName:    observation.ClusterName,
				WorkerId:       observation.WorkerID,
				WorkerInstance: observation.WorkerInstance,
			},
			Generation:   observation.Generation,
			DispatchId:   observation.DispatchID,
			TaskId:       observation.TaskID,
			OperationId:  observation.OperationID,
			ResourceName: observation.ResourceName,
			Action:       observation.Action,
			Outcome:      observation.Outcome,
			ProviderId:   observation.ProviderID,
			Error:        observation.Error,
			ObservedAt:   observation.ObservedAt.Format(time.RFC3339Nano),
		})
	}

	for i, t := range op.Tasks {
		td := &pb.TaskDetail{
			Id:           t.ID,
			ResourceName: t.ResourceName,
			Action:       t.Action,
			Status:       string(t.Status),
			Error:        t.Error,
			ProviderId:   t.ProviderID,
			Attempts:     int32(t.Attempts),
		}
		if t.StartedAt != nil {
			td.StartedAt = t.StartedAt.Format(time.RFC3339)
		}
		if t.EndedAt != nil {
			td.CompletedAt = t.EndedAt.Format(time.RFC3339)
		}
		detail.Tasks[i] = td
	}

	return &pb.GetOperationResponse{Operation: detail}
}

func (l *LeaderService) handleConvergence(msg *pb.ConvergenceRequest) *pb.ConvergenceResponse {
	if err := l.requireReady(); err != nil {
		return &pb.ConvergenceResponse{Error: err.Error()}
	}
	clusterName := msg.ClusterName
	if clusterName == "" {
		clusterName = l.clusterName()
	}

	if l.consulCtrl == nil {
		return &pb.ConvergenceResponse{Error: "consul not available"}
	}

	desired := l.core.DesiredState()
	resources := l.core.ResourceState()
	if desired == nil || resources == nil {
		return &pb.ConvergenceResponse{Error: "leader state is not hydrated"}
	}

	report := model.ComputeConvergence(clusterName, desired, resources, time.Now())

	resp := &pb.ConvergenceResponse{
		ClusterName:     report.ClusterName,
		DesiredRevision: report.DesiredRevision,
		Status:          string(report.Status),
		Summary: &pb.ConvergenceSummary{
			Total:     int32(report.Summary.Total),
			Converged: int32(report.Summary.Converged),
			Missing:   int32(report.Summary.Missing),
			Changed:   int32(report.Summary.Changed),
			Unhealthy: int32(report.Summary.Unhealthy),
			Orphaned:  int32(report.Summary.Orphaned),
			Unknown:   int32(report.Summary.Unknown),
			Stale:     int32(report.Summary.Stale),
		},
		Resources: make([]*pb.ResourceConvergenceDetail, len(report.Resources)),
	}
	if !report.ObservationTime.IsZero() {
		resp.ObservationTime = report.ObservationTime.Format(time.RFC3339)
	}
	if report.ObservationError != "" {
		resp.ObservationError = report.ObservationError
	}

	for i, r := range report.Resources {
		detail := &pb.ResourceConvergenceDetail{
			Name:       r.Name,
			Provider:   r.Provider,
			Status:     string(r.Status),
			ProviderId: r.ProviderID,
			Health:     string(r.Health),
			Error:      r.Error,
			Stale:      r.Stale,
		}
		if !r.ObservedAt.IsZero() {
			detail.ObservedAt = r.ObservedAt.Format(time.RFC3339)
		}
		resp.Resources[i] = detail
	}

	return resp
}

func GenServiceMap(l *LeaderService) func() []model.ActorService {
	return func() []model.ActorService {
		return []model.ActorService{l}
	}
}

type LeaderArgs struct {
	Conf      *model.LeaderConfig
	CoreArgs  core.CoreArgs
	RaftCfg   *heliosRaft.RaftConfig
	Stub      bool
	Telemetry *actor.TelemetryConfig
	Retention model.DesiredStateRetentionPolicy
	WorkerID  string
}

type consulRegistrarAdapter struct {
	ctrl *consul.ConsulController
}

func (a *consulRegistrarAdapter) RegisterService(reg core.ServiceRegistration) error {
	cr := consul.ServiceRegistration{
		ID:      reg.ID,
		Name:    reg.Name,
		Address: reg.Address,
		Port:    reg.Port,
		Tags:    reg.Tags,
		Meta:    reg.Meta,
	}
	for _, hc := range reg.Healthchecks {
		cr.Healthchecks = append(cr.Healthchecks, consul.ServiceHealthcheck{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			GRPCUseTLS:             hc.GRPCUseTLS,
			Args:                   hc.Args,
			DockerContainerID:      hc.DockerContainerID,
			Shell:                  hc.Shell,
			TLSSkipVerify:          hc.TLSSkipVerify,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		})
	}
	if reg.Connect != nil {
		cc := &consul.ConnectConfig{}
		for _, u := range reg.Connect.Upstreams {
			cc.Upstreams = append(cc.Upstreams, consul.Upstream{
				DestinationName: u.DestinationName,
				LocalBindPort:   u.LocalBindPort,
			})
		}
		cr.Connect = cc
	}
	return a.ctrl.RegisterService(cr)
}

func (a *consulRegistrarAdapter) DeregisterService(serviceID string) error {
	return a.ctrl.DeregisterService(serviceID)
}

type consulHealthAdapter struct {
	ctrl *consul.ConsulController
}

func (a *consulHealthAdapter) ServiceHealth(serviceName string) ([]core.ServiceHealthEntry, error) {
	entries, err := a.ctrl.ServiceHealth(serviceName)
	if err != nil {
		return nil, err
	}
	result := make([]core.ServiceHealthEntry, len(entries))
	for i, e := range entries {
		result[i] = core.ServiceHealthEntry{
			ServiceID:   e.ServiceID,
			ServiceName: e.ServiceName,
			Status:      core.HealthStatus(e.Status),
		}
	}
	return result, nil
}

func NewLeader(ctx context.Context, args LeaderArgs) (*LeaderService, error) {
	policy := args.Retention
	if args.Conf != nil {
		configured, err := args.Conf.DesiredStateRetentionPolicy()
		if err != nil {
			return nil, fmt.Errorf("leader: retention config: %w", err)
		}
		if args.Conf.DesiredStateRetention != 0 {
			policy = configured
		}
	}
	if policy.Keep == 0 {
		policy = model.DefaultDesiredStateRetentionPolicy()
	}
	coreArgs := args.CoreArgs
	if coreArgs.DesiredStateRetention.Keep == 0 {
		coreArgs.DesiredStateRetention = policy
	}
	// Normal leaders must hydrate before they can serve. Stub and ephemeral
	// bootstrap leaders use their explicitly supplied Core config directly.
	normalLeader := !args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""
	if normalLeader {
		coreArgs.HydrationRequired = true
		coreArgs.RequireOperationCoordinator = true
	}
	cs := core.NewCoreService(ctx, coreArgs)

	l := &LeaderService{
		ActorService: model.NewBaseActorService("Leader"),
		ctx:          ctx,
		conf:         args.Conf,
		core:         &cs,
		telemetry:    args.Telemetry,
	}
	keyring, _, keyErr := infra.ParseWorkerKeyringFromEnv()
	if keyErr != nil {
		return nil, fmt.Errorf("leader: worker coordination key: %w", keyErr)
	}
	l.workerKeyring = keyring
	l.workerNodeID = args.WorkerID

	if args.Stub {
		return l, nil
	}

	// Bootstrap mode: defer consul/vault/raft/actor init to Bootstrap().
	// Only the compute controller (via CoreService) is needed upfront.
	if args.Conf.ManifestPath != "" {
		return l, nil
	}

	consulCtrl, err := consul.NewConsulController()
	if err != nil {
		return nil, fmt.Errorf("leader: consul init: %w", err)
	}
	l.consulCtrl = consulCtrl

	if args.Conf.VaultAddr != "" {
		vc, err := vaultCtrl.NewVaultController(args.Conf.VaultAddr, args.Conf.VaultToken)
		if err != nil {
			log.Printf("leader: vault init failed (non-fatal): %v", l.vaultError("vault init", err))
		} else if vc.IsAvailable() {
			l.installVaultController(vc)
			data, err := vc.ReadSecret("secret/data/helios/consul")
			if err != nil {
				log.Printf("leader: reading consul token from vault: %v", l.vaultError("reading consul token", err))
			} else if data != nil {
				if token, ok := data["management_token"].(string); ok && token != "" {
					consulCtrl.SetToken(token)
					log.Printf("leader: consul token loaded from vault")
				}
			}
		} else {
			log.Printf("leader: vault at %s not available", args.Conf.VaultAddr)
		}
	}

	l.core.SetRegistrar(&consulRegistrarAdapter{ctrl: consulCtrl})
	l.core.SetHealthQuerier(&consulHealthAdapter{ctrl: consulCtrl})
	l.core.SetRetentionGuard(l.requireLeader)

	if args.RaftCfg != nil {
		raftSvc, err := heliosRaft.InitRaftService(*args.RaftCfg)
		if err != nil {
			return nil, fmt.Errorf("leader: raft init: %w", err)
		}
		l.raft = raftSvc
		l.core.SetOperationCoordinator(heliosRaft.NewOperationCoordinator(raftSvc))
	}

	// Normal (non-bootstrap) leaders use Consul for durable desired/resource
	// state unless a store was explicitly supplied. Hydration happens after
	// bootstrap handoff/Raft organization and before SpinUp so the readiness
	// gate exists before requests are served.
	if coreArgs.StateStore == nil && coreArgs.DesiredStateStore == nil && coreArgs.ResourceStateStore == nil && coreArgs.LeaderConfigStore == nil {
		l.core.SetStateStore(consulCtrl.StateStore())
	}

	clusterName := args.Conf.ClusterName
	if clusterName == "" {
		clusterName = "helios"
	}

	clusterCtrl, err := actor.NewActorSysController(&actor.ClusterConfig{
		Consul:       consulCtrl,
		Name:         clusterName,
		Host:         args.Conf.Host,
		Port:         args.Conf.Port,
		OTLPEndpoint: args.Conf.OTLPEndpoint,
		Telemetry:    args.Telemetry,
		SrvcGens:     GenServiceMap(l),
	})
	if err != nil {
		return nil, fmt.Errorf("leader: actor cluster init: %w", err)
	}
	l.clusterCtrl = clusterCtrl
	if coordinator, ok := l.core.OperationCoordinator().(*heliosRaft.OperationCoordinator); ok {
		coordinator.ConfigureWorkerContext(l.coordinatorID(), l.workerID(), clusterCtrl.InstanceID())
	}
	l.core.SetRetentionMetrics(infra.NewRetentionMetrics(clusterCtrl.MeterProvider()))

	return l, nil
}

// Bootstrap performs ephemeral leader-driven cluster initialization. The
// bootstrap leader creates all infrastructure, delegates image builds to
// the worker, creates all real leaders, migrates state to Consul KV, then
// releases the bootstrap lock and returns so the process can exit.
func (l *LeaderService) Bootstrap(ctx context.Context) error {
	log.Printf("bootstrap: starting ephemeral bootstrap")

	// Change to the host-mounted project directory so object temp files
	// are written to a location accessible via the host bind mount.
	// resolveVolumePaths then translates the relative paths to host-absolute.
	if projectDir := "/helios/project"; dirExists(projectDir) {
		if err := os.Chdir(projectDir); err != nil {
			log.Printf("bootstrap: chdir to %s: %v", projectDir, err)
		}
	}

	manifest, err := model.ReadManifestFile(l.conf.ManifestPath)
	if err != nil {
		return fmt.Errorf("bootstrap: reading manifest: %w", err)
	}
	if ok, err := manifest.IsValid(); !ok {
		return fmt.Errorf("bootstrap: invalid manifest: %w", err)
	}
	clstr := manifest.Clusters[0]
	l.core.SetConfig(&clstr)

	infraServices, workers, leaders := classifyServices(clstr.Services)
	if len(leaders) == 0 {
		return fmt.Errorf("bootstrap: no leader services found in manifest")
	}
	log.Printf("bootstrap: infra=%d, workers=%d, leaders=%d",
		len(infraServices), len(workers), len(leaders))

	networkName := "helios-" + clstr.Name
	if err := l.core.CreateNetwork(ctx, networkName); err != nil {
		return fmt.Errorf("bootstrap: create network: %w", err)
	}

	hostname, _ := os.Hostname()
	if hostname != "" {
		if err := l.core.ConnectNetwork(ctx, hostname, networkName); err != nil {
			log.Printf("bootstrap: connect self to network: %v", err)
		}
	}
	log.Printf("bootstrap: network %s created, self attached", networkName)

	stateStore := model.NewFileStateStoreWithDir("/helios/state")
	state := &model.ClusterState{
		Cluster:  clstr.Name,
		Network:  networkName,
		Manifest: l.conf.ManifestPath,
	}

	hostDir := os.Getenv("HELIOS_HOST_DIR")

	var createdNodes []*compute.Node

	// Phase 1: Create infra services (image-based — consul, vault, otel).
	infraFiltered := filterDeps(infraServices)
	if len(infraFiltered) > 0 {
		cg, err := buildServiceGraph(infraFiltered)
		if err != nil {
			return fmt.Errorf("bootstrap: infra graph: %w", err)
		}
		levels, err := cg.Levels()
		if err != nil {
			return fmt.Errorf("bootstrap: infra levels: %w", err)
		}
		for _, level := range levels {
			for _, node := range level {
				svc := findServiceByName(infraFiltered, node.Name)
				if svc == nil {
					continue
				}
				resolved := *svc
				resolveVolumePaths(&resolved, hostDir)
				created, err := l.core.CreateAndStartNode(ctx, resolved, networkName)
				if err != nil {
					return fmt.Errorf("bootstrap: infra %s: %w", node.Name, err)
				}
				createdNodes = append(createdNodes, created)
				log.Printf("bootstrap: started %s", node.Name)
			}
			state.UpdateNodes(createdNodes)
			if err := stateStore.Save(state); err != nil {
				return fmt.Errorf("bootstrap: save state: %w", err)
			}
		}
	}

	// Phase 2: Wait for consul, init consul controller, acquire bootstrap lock.
	consulAddr := l.findConsulAddr(infraServices)
	if consulAddr == "" {
		return fmt.Errorf("bootstrap: no consul service found in manifest")
	}

	log.Printf("bootstrap: waiting for consul at %s", consulAddr)
	if err := waitForConsul(ctx, consulAddr, 120*time.Second); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	log.Printf("bootstrap: consul is healthy")

	consulCtrl, err := consul.NewConsulControllerWithAddr("http://" + consulAddr)
	if err != nil {
		return fmt.Errorf("bootstrap: consul controller: %w", err)
	}

	consulToken := os.Getenv("CONSUL_HTTP_TOKEN")
	if consulToken != "" {
		consulCtrl.SetToken(consulToken)
	}

	if l.conf.VaultAddr != "" {
		vc, err := vaultCtrl.NewVaultController(l.conf.VaultAddr, l.conf.VaultToken)
		if err == nil && vc.IsAvailable() {
			l.installVaultController(vc)
			if consulToken != "" {
				if err := vc.WriteSecret("secret/data/helios/consul", map[string]interface{}{
					"management_token": consulToken,
				}); err != nil {
					log.Printf("bootstrap: writing consul token to vault: %v", l.vaultError("writing consul token", err))
				}
			}
			data, err := vc.ReadSecret("secret/data/helios/consul")
			if err != nil {
				log.Printf("bootstrap: reading consul token from vault: %v", l.vaultError("reading consul token", err))
			} else if data != nil {
				if token, ok := data["management_token"].(string); ok && token != "" {
					consulCtrl.SetToken(token)
				}
			}
		} else {
			if err != nil {
				log.Printf("bootstrap: vault init failed: %v", l.vaultError("vault init", err))
			}
			log.Printf("bootstrap: vault not available, continuing without it")
		}
	}
	l.consulCtrl = consulCtrl
	l.core.SetStateStore(consulCtrl.StateStore())
	registrar := &consulRegistrarAdapter{ctrl: consulCtrl}
	l.core.SetRegistrar(registrar)

	for _, node := range createdNodes {
		svc := findServiceByName(infraServices, node.Name)
		if svc == nil {
			continue
		}
		reg := core.RegistrationFromService(*svc, node, clstr.Name)
		if err := registrar.RegisterService(reg); err != nil {
			log.Printf("bootstrap: register infra %s: %v", node.Name, err)
		}
	}
	log.Printf("bootstrap: infra services registered with consul")

	lockCluster := l.bootstrapLockCluster()
	owner := fmt.Sprintf("%s/%d", hostname, os.Getpid())
	lockLease, err := consulCtrl.AcquireBootstrapLock(ctx, lockCluster, owner)
	if err != nil {
		return fmt.Errorf("bootstrap: acquiring lock: %w", err)
	}
	log.Printf("bootstrap: lock acquired for %s by %s", lockCluster, owner)

	// Stop bootstrap work if Consul reports that the session-backed lock was
	// lost, so another owner cannot begin while this process keeps mutating.
	lockCtx, cancelBootstrap := context.WithCancelCause(ctx)
	lockWatchDone := make(chan struct{})
	var lockWatchStop sync.Once
	stopLockWatch := func() {
		lockWatchStop.Do(func() {
			close(lockWatchDone)
		})
	}
	go func() {
		select {
		case <-lockLease.Lost():
			log.Printf("bootstrap: lock ownership lost; cancelling bootstrap")
			cancelBootstrap(consul.ErrBootstrapLockLost)
		case <-lockWatchDone:
		}
	}()
	defer func() {
		stopLockWatch()
		cancelBootstrap(context.Canceled)
		if err := lockLease.Release(); err != nil {
			log.Printf("bootstrap: releasing lock: %v", err)
		}
	}()
	ctx = lockCtx

	clusterName := lockCluster

	if err := bootstrapStopError(ctx); err != nil {
		return err
	}
	ensureIntentions(consulCtrl, clusterName)
	log.Printf("bootstrap: intentions configured")

	// Phase 3: Init Proto.Actor so we can delegate builds to the worker.
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}
	clusterCtrl, err := actor.NewActorSysController(&actor.ClusterConfig{
		Consul:       consulCtrl,
		Name:         clusterName,
		Host:         l.conf.Host,
		Port:         l.conf.Port,
		OTLPEndpoint: l.conf.OTLPEndpoint,
		Telemetry:    l.telemetry,
		SrvcGens:     GenServiceMap(l),
	})
	if err != nil {
		return fmt.Errorf("bootstrap: actor cluster: %w", err)
	}
	l.clusterCtrl = clusterCtrl
	l.core.SetRetentionMetrics(infra.NewRetentionMetrics(clusterCtrl.MeterProvider()))
	// Start the actor member only if we still own the bootstrap lease. Once
	// running, it cannot be started retroactively by a stale owner.
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}
	l.clusterCtrl.Start()
	log.Printf("bootstrap: proto.actor cluster started")

	// Phase 4: Create worker from leader image (no build needed), wait for join.
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}
	const heliosImage = "helios:local"

	if len(workers) > 0 {
		for i := range workers {
			created, err := l.createBootstrapWorker(ctx, workers[i], networkName, hostDir, heliosImage)
			if err != nil {
				return fmt.Errorf("bootstrap: worker %s: %w", workers[i].Name, err)
			}
			createdNodes = append(createdNodes, created)
			log.Printf("bootstrap: started worker %s", workers[i].Name)
		}

		log.Printf("bootstrap: waiting for worker to join actor cluster")
		if err := l.waitForWorker(ctx, clusterName, 60*time.Second); err != nil {
			if stopErr := bootstrapStopError(ctx); stopErr != nil {
				return stopErr
			}
			log.Printf("bootstrap: worker did not join in time: %v — builds will be local", err)
		} else {
			log.Printf("bootstrap: worker joined actor cluster")
		}
	}

	// Phase 5: Create all leaders using the shared helios image.
	for i := range leaders {
		leader := leaders[i]
		leaders[i].DependsOn = nil
		leaders[i].Build = nil
		leaders[i].Image = heliosImage
		resolveVolumePaths(&leaders[i], hostDir)
		if err := bootstrapStopError(ctx); err != nil {
			return err
		}
		created, err := l.core.CreateAndStartNode(ctx, leaders[i], networkName)
		if err != nil {
			return fmt.Errorf("bootstrap: leader %s: %w", leaders[i].Name, err)
		}
		created.DependsOn = append([]string(nil), leader.DependsOn...)
		createdNodes = append(createdNodes, created)
		log.Printf("bootstrap: started %s", leaders[i].Name)
	}

	// Phase 7: Migrate state to consul KV, release bootstrap lock.
	if err := bootstrapStopError(ctx); err != nil {
		return err
	}
	state.UpdateNodes(createdNodes)
	consulStateStore, err := consulCtrl.StateStoreForBootstrapLease(lockCluster, lockLease)
	if err != nil {
		return fmt.Errorf("bootstrap: fenced state store: %w", err)
	}
	if err := persistBootstrapState(ctx, clstr.Name, state, stateStore, consulStateStore); err != nil {
		return err
	}

	desired := model.NewDesiredState(clstr)
	resourceState := l.core.ResourceState()
	if resourceState == nil {
		resourceState = bootstrapResourceState(clstr, desired, createdNodes)
		l.core.SetResourceState(resourceState)
	}
	// Persist the complete handoff through the lease-fenced store, then release
	// the owned lease. The lease is keyed by the coordination cluster name and
	// is not registered in the controller's compatibility lock map.
	if err := l.persistBootstrapHandoff(consulStateStore, clstr, desired, resourceState, func() error {
		return lockLease.Release()
	}); err != nil {
		return err
	}
	log.Printf("bootstrap: lock released")

	l.clusterCtrl.Shutdown()
	log.Printf("bootstrap: complete — cluster %s is running, ephemeral leader exiting", clstr.Name)
	return nil
}

type bootstrapStateStore interface {
	model.DesiredStateStore
	model.ResourceStateStore
	model.LeaderConfigStore
}

// persistBootstrapState writes the complete handoff artifact set. The config
// snapshot is persisted before the bootstrap lock is released so a normal
// leader never has to guess effective config from normalized desired state.
func (l *LeaderService) persistBootstrapState(store bootstrapStateStore, cluster model.HCluster, desired *model.DesiredState, resources *model.ClusterResourceState) error {
	if store == nil {
		return fmt.Errorf("bootstrap: state store is not configured")
	}
	if desired == nil {
		return fmt.Errorf("bootstrap: desired state is nil")
	}
	if resources == nil {
		return fmt.Errorf("bootstrap: resource state is nil")
	}
	if err := l.persistDesiredStateToStoreWithRetention(store, desired); err != nil {
		return fmt.Errorf("bootstrap: save desired state: %w", err)
	}
	if err := store.SaveResourceState(resources); err != nil {
		return fmt.Errorf("bootstrap: save resource state: %w", err)
	}
	config := model.NewLeaderConfigSnapshot(cluster, desired.Revision)
	if err := store.SaveLeaderConfigSnapshot(config); err != nil {
		return fmt.Errorf("bootstrap: save leader config: %w", err)
	}
	return nil
}

// persistBootstrapHandoff persists all state required by a normal leader and
// only then releases the bootstrap lock. This keeps a normal leader from
// observing a partial handoff if any write fails.
func (l *LeaderService) persistBootstrapHandoff(store bootstrapStateStore, cluster model.HCluster, desired *model.DesiredState, resources *model.ClusterResourceState, release func() error) error {
	if release == nil {
		return fmt.Errorf("bootstrap: release function is nil")
	}
	if err := l.persistBootstrapState(store, cluster, desired, resources); err != nil {
		return err
	}
	if err := release(); err != nil {
		return fmt.Errorf("bootstrap: releasing lock: %w", err)
	}
	return nil
}

// createBootstrapWorker starts a worker with dependency edges cleared for
// bootstrap ordering, then restores the original dependencies on the node
// persisted for subsequent lifecycle operations.
func (l *LeaderService) createBootstrapWorker(ctx context.Context, worker model.HService, networkName, hostDir, image string) (*compute.Node, error) {
	dependsOn := append([]string(nil), worker.DependsOn...)
	worker.DependsOn = nil
	worker.Build = nil
	worker.Image = image
	resolveVolumePaths(&worker, hostDir)
	if hostDir != "" {
		if worker.Volumes == nil {
			worker.Volumes = make(map[string]string)
		}
		worker.Volumes[hostDir] = "/helios/project"
	}

	created, err := l.core.CreateAndStartNode(ctx, worker, networkName)
	if err != nil {
		return nil, err
	}
	created.DependsOn = dependsOn
	return created, nil
}

// bootstrapResourceState builds the initial resource snapshot from the nodes
// actually created during bootstrap, including workers.
func bootstrapResourceState(clstr model.HCluster, desired *model.DesiredState, createdNodes []*compute.Node) *model.ClusterResourceState {
	resourceState := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(clstr.Name),
		ClusterName: clstr.Name,
		UpdatedAt:   time.Now().UTC(),
	}
	for _, node := range createdNodes {
		rs := model.NewResourceState(
			model.ResourceID{Cluster: clstr.Name, Name: node.Name},
			"docker",
			node.EffectiveType(),
			desired.Revision,
		)
		rs.ProviderID = node.Id
		rs.Status = model.ResourceStatusFromNodeStatus(node.Status)
		rs.DependsOn = append([]string(nil), node.DependsOn...)
		resourceState.Resources = append(resourceState.Resources, *rs)
	}
	return resourceState
}

// waitForWorker polls the actor cluster until a Worker grain responds to a
// health check, confirming it has joined the cluster.
func (l *LeaderService) waitForWorker(ctx context.Context, clusterName string, timeout time.Duration) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("worker did not join within %s", timeout)
		case <-ticker.C:
			resp, err := l.clusterCtrl.Request(clusterName, "Worker",
				&pb.HealthCheckRequest{CheckVal: "ping"},
				cluster.WithTimeout(5*time.Second))
			if err != nil {
				continue
			}
			if hc, ok := resp.(*pb.HealthCheckResponse); ok && hc.CheckVal == "ping" {
				return nil
			}
		}
	}
}

// workerID resolves the non-secret worker identity used for delegation.
func (l *LeaderService) workerID() string {
	if l.conf != nil && l.conf.WorkerID != "" {
		return l.conf.WorkerID
	}
	if l.workerNodeID != "" {
		return l.workerNodeID
	}
	return "helios-worker-1"
}

func (l *LeaderService) coordinatorID() string {
	if l.conf == nil {
		return ""
	}
	if l.conf.NodeID != "" {
		return l.conf.NodeID
	}
	return l.conf.Name
}

func (l *LeaderService) initWorkerDispatcher() {
	if l.clusterCtrl == nil || l.workerDispatcher != nil {
		return
	}
	coordinatorID := l.coordinatorID()
	workerID := l.workerID()
	instance := l.clusterCtrl.InstanceID()
	observer := infra.WorkerObserver(infra.WorkerObserverFunc(func(string, string, string) {}))
	if provider := l.clusterCtrl.MeterProvider(); provider != nil {
		observer = infra.NewWorkerFencingMetrics(provider)
	}
	d := NewWorkerDispatcher(WorkerDispatcherConfig{
		ClusterName:         l.clusterName(),
		CoordinatorID:       coordinatorID,
		CoordinatorInstance: instance,
		WorkerID:            workerID,
		Keyring:             l.workerKeyring,
		HeartbeatInterval:   defaultWorkerHeartbeatInterval,
		HeartbeatTimeout:    defaultWorkerHeartbeatTimeout,
		Observer:            observer,
	}, workerDispatchClientFunc(func(identity, kind string, msg interface{}) (interface{}, error) {
		return l.clusterCtrl.Request(identity, kind, msg)
	}), l.workerResultCoordinator(), observer)
	d.now = l.workerNow
	l.workerDispatcher = d
	if coordinator := l.workerResultCoordinator(); coordinator != nil {
		d.SetCoordinator(coordinator)
	}
}

func (l *LeaderService) workerResultCoordinator() infra.WorkerResultCoordinator {
	if l.core == nil {
		return nil
	}
	if coordinator, ok := l.core.OperationCoordinator().(infra.WorkerResultCoordinator); ok {
		return coordinator
	}
	return nil
}

func (l *LeaderService) workerNow() time.Time { return time.Now().UTC() }

func (l *LeaderService) isLeader() bool {
	if l.workerLeaderCheck != nil {
		return l.workerLeaderCheck()
	}
	return l.IsLeader()
}

func (l *LeaderService) currentWorkerGeneration() uint64 {
	if l.workerGenerationFn != nil {
		return l.workerGenerationFn()
	}
	return l.workerGeneration()
}

func (l *LeaderService) leadershipPollInterval() time.Duration {
	if l.workerLeadershipPoll > 0 {
		return l.workerLeadershipPoll
	}
	return time.Second
}

func (l *LeaderService) generationPollInterval() time.Duration {
	if l.workerGenerationPoll > 0 {
		return l.workerGenerationPoll
	}
	if l.workerDispatcher != nil {
		return l.workerDispatcher.Config().HeartbeatInterval
	}
	return defaultWorkerHeartbeatInterval
}

// startWorkerCoordination reconciles worker coordination against leadership.
// It is safe to call at startup and again whenever leadership may have changed
// (including from a follower's periodic reconciliation). A follower stops any
// prior coordination and waits; promotion starts it.
func (l *LeaderService) startWorkerCoordination() {
	l.initWorkerDispatcher()
	l.startWorkerLifecycleMonitor()
	l.reconcileWorkerCoordination()
}

func (l *LeaderService) startWorkerLifecycleMonitor() {
	l.workerMu.Lock()
	if l.workerLifecycleStop != nil {
		l.workerMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	l.workerLifecycleStop = stop
	l.workerLifecycleDone = done
	l.workerMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(l.leadershipPollInterval())
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				l.reconcileWorkerCoordination()
			case <-stop:
				return
			}
		}
	}()
}

func (l *LeaderService) stopWorkerLifecycleMonitor() {
	l.workerMu.Lock()
	stop := l.workerLifecycleStop
	done := l.workerLifecycleDone
	l.workerLifecycleStop = nil
	l.workerLifecycleDone = nil
	l.workerMu.Unlock()
	if stop != nil {
		close(stop)
	}
	if done != nil {
		<-done
	}
}

func (l *LeaderService) reconcileWorkerCoordination() {
	if !l.isLeader() {
		l.stopWorkerCoordination()
		return
	}
	if l.workerDispatcher == nil {
		return
	}
	l.workerCoordMu.Lock()
	defer l.workerCoordMu.Unlock()
	if !l.isLeader() {
		l.stopWorkerCoordinationLocked()
		return
	}

	l.workerMu.Lock()
	alreadyRunning := l.workerStop != nil
	l.workerMu.Unlock()
	if alreadyRunning {
		return
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	l.workerMu.Lock()
	l.workerStop = stop
	l.workerDone = done
	l.workerMu.Unlock()
	go l.runWorkerCoordination(stop, done, l.currentWorkerGeneration())
}

func (l *LeaderService) runWorkerCoordination(stop <-chan struct{}, done chan<- struct{}, initialGeneration uint64) {
	defer close(done)
	generation := initialGeneration
	establishment := uint64(1)
	heartbeat := uint64(1)
	for {
		if !l.isLeader() {
			return
		}
		current := l.currentWorkerGeneration()
		if current != 0 && current != generation {
			generation = current
			establishment++
			heartbeat = 1
		}
		if generation == 0 {
			generation = 1
		}
		if err := l.workerDispatcher.EstablishGeneration(context.Background(), generation, establishment, heartbeat); err == nil {
			l.workerDispatcher.StartHeartbeat(context.Background(), l.isLeader)
			if !l.waitForGenerationChange(stop, generation) {
				return
			}
			continue
		}
		select {
		case <-time.After(l.generationPollInterval()):
		case <-stop:
			return
		}
	}
}

func (l *LeaderService) waitForGenerationChange(stop <-chan struct{}, generation uint64) bool {
	ticker := time.NewTicker(l.generationPollInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if !l.isLeader() {
				return false
			}
			if current := l.currentWorkerGeneration(); current != 0 && current != generation {
				return true
			}
		case <-stop:
			return false
		}
	}
}

func (l *LeaderService) workerGeneration() uint64 {
	if l.core != nil {
		if coordinator, ok := l.core.OperationCoordinator().(interface {
			CurrentFencingToken(string) uint64
		}); ok {
			if token := coordinator.CurrentFencingToken(l.clusterName()); token > 0 {
				return token
			}
		}
	}
	return 1
}

func (l *LeaderService) stopWorkerCoordination() {
	l.workerCoordMu.Lock()
	defer l.workerCoordMu.Unlock()
	l.stopWorkerCoordinationLocked()
}

func (l *LeaderService) stopWorkerCoordinationLocked() {
	l.workerMu.Lock()
	stop := l.workerStop
	done := l.workerDone
	l.workerStop = nil
	l.workerDone = nil
	l.workerMu.Unlock()
	if stop != nil {
		close(stop)
	}
	if done != nil {
		<-done
	}
	if l.workerDispatcher != nil {
		l.workerDispatcher.StopHeartbeat()
		l.workerDispatcher.ResetEstablishment()
	}
}

// delegateBuild sends a fenced build to the worker and returns the built image
// only after the dispatcher verifies the exact result binding.
func (l *LeaderService) delegateBuild(clusterName string, svc model.HService) (string, error) {
	if svc.Build == nil {
		return "", fmt.Errorf("service %s has no build block", svc.Name)
	}
	if l.workerDispatcher == nil {
		return "", ErrWorkerNotEstablished
	}
	if l.core == nil {
		return "", ErrWorkerNotEstablished
	}
	coordinator, ok := l.core.OperationCoordinator().(infra.OperationCoordinator)
	if !ok {
		return "", ErrWorkerNotEstablished
	}

	contextPath := svc.Build.Context
	if !filepath.IsAbs(contextPath) {
		contextPath = filepath.Join("/helios/project", contextPath)
	}
	payload := workerBuildPayloadSHA256(svc.Name, svc.Build.Dockerfile, contextPath, svc.Build.Target, svc.Build.Args)
	dispatchID := l.workerDispatcher.NextDispatchID()
	op := model.NewOperationWithKey(clusterName, model.OpTypeApply, payload, "worker-build:"+dispatchID)
	op.AddTasks(model.NewTask(op.ID, svc.Name, "build"))
	op.CoordinatorID = l.coordinatorID()
	op.CoordinatorInstance = l.workerDispatcher.Config().CoordinatorInstance
	submitted, err := coordinator.Submit(l.ctx, op)
	if err != nil {
		return "", fmt.Errorf("submit worker build: %w", err)
	}
	lease := submitted.Lease
	op = &submitted.Operation
	if len(op.Tasks) != 1 {
		_ = coordinator.Clear(l.ctx, lease)
		return "", fmt.Errorf("worker build operation has %d tasks, want 1", len(op.Tasks))
	}
	task := op.Tasks[0]
	if err := coordinator.Start(l.ctx, lease); err != nil {
		_ = coordinator.Clear(l.ctx, lease)
		return "", fmt.Errorf("start worker build: %w", err)
	}
	generation := lease.FencingToken
	if err := l.workerDispatcher.EnsureGeneration(l.ctx, generation); err != nil {
		_ = coordinator.Complete(l.ctx, lease, model.OpFailed, err.Error())
		return "", err
	}
	config := l.workerDispatcher.Config()
	if config.Generation != generation {
		err := fmt.Errorf("%w: worker generation %d does not match operation generation %d", infra.ErrStaleFencingToken, config.Generation, generation)
		_ = coordinator.Complete(l.ctx, lease, model.OpFailed, err.Error())
		return "", err
	}
	fence := &pb.WorkerFence{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		KeyId:                 l.workerKeyring.Current.ID(),
		Generation:            generation,
		EstablishmentSequence: config.EstablishmentSequence,
		HeartbeatSequence:     config.HeartbeatSequence,
		DispatchId:            dispatchID,
		TaskId:                task.ID,
		OperationId:           op.ID,
		ResourceName:          svc.Name,
		Action:                "build",
		PayloadSha256:         payload,
		WorkerInstance:        config.WorkerInstance,
		CoordinatorInstance:   config.CoordinatorInstance,
	}
	coordinatorID := l.coordinatorID()
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "task",
		ClusterName:           config.ClusterName,
		CoordinatorID:         coordinatorID,
		CoordinatorInstance:   config.CoordinatorInstance,
		WorkerID:              config.WorkerID,
		WorkerInstance:        config.WorkerInstance,
		KeyID:                 l.workerKeyring.Current.ID(),
		Generation:            fence.Generation,
		EstablishmentSequence: fence.EstablishmentSequence,
		HeartbeatSequence:     fence.HeartbeatSequence,
		DispatchID:            fence.DispatchId,
		TaskID:                fence.TaskId,
		OperationID:           fence.OperationId,
		ResourceName:          fence.ResourceName,
		Action:                fence.Action,
		PayloadSHA256:         fence.PayloadSha256,
	}
	proof, err := infra.SignWorkerMessage(l.workerKeyring.Current, msg)
	if err != nil {
		return "", err
	}
	fence.Proof = proof
	req := &pb.WorkerBuildImageRequest{
		ServiceName: svc.Name,
		Dockerfile:  svc.Build.Dockerfile,
		ContextPath: contextPath,
		BuildArgs:   svc.Build.Args,
		Target:      svc.Build.Target,
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName:         config.ClusterName,
			CoordinatorId:       coordinatorID,
			CoordinatorInstance: config.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName:    config.ClusterName,
			WorkerId:       config.WorkerID,
			WorkerInstance: config.WorkerInstance,
		},
		Fence: fence,
	}
	result, err := l.workerDispatcher.Build(l.ctx, lease, req)
	if err != nil {
		_ = coordinator.Complete(l.ctx, lease, model.OpFailed, err.Error())
		return "", err
	}
	if !result.Success {
		_ = coordinator.Complete(l.ctx, lease, model.OpFailed, result.Error)
		return "", fmt.Errorf("build failed: %s", result.Error)
	}
	if err := coordinator.Complete(l.ctx, lease, model.OpSucceeded, ""); err != nil {
		return "", fmt.Errorf("complete worker build: %w", err)
	}
	return result.Image, nil
}

func workerBuildPayloadSHA256(serviceName, dockerfile, contextPath, target string, buildArgs map[string]string) string {
	keys := make([]string, 0, len(buildArgs))
	for key := range buildArgs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	type payload struct {
		ServiceName string            `json:"service_name"`
		Dockerfile  string            `json:"dockerfile"`
		ContextPath string            `json:"context_path"`
		Target      string            `json:"target"`
		BuildArgs   map[string]string `json:"build_args"`
	}
	data, _ := json.Marshal(payload{ServiceName: serviceName, Dockerfile: dockerfile, ContextPath: contextPath, Target: target, BuildArgs: buildArgs})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WaitAndOrganize blocks until the ephemeral bootstrap leader releases its
// Consul KV lock, then coordinates Raft cluster formation. Exactly one leader
// wins the CAS race and calls BootstrapCluster; the others wait to be contacted.
func (l *LeaderService) WaitAndOrganize(ctx context.Context) error {
	clusterName := l.bootstrapLockCluster()

	state, err := l.consulCtrl.InspectBootstrapLock(clusterName)
	if err != nil {
		return fmt.Errorf("checking bootstrap lock: %w", err)
	}
	ready, err := bootstrapLockWaitDecision(state)
	if err != nil {
		return fmt.Errorf("checking bootstrap lock: %w", err)
	}
	if !ready {
		log.Printf("leader: bootstrap lock held, waiting for release...")
		if err := l.waitForBootstrapRelease(ctx, clusterName, 300*time.Second); err != nil {
			return fmt.Errorf("waiting for bootstrap: %w", err)
		}
		log.Printf("leader: bootstrap lock released, proceeding")
	}

	nodeID := l.conf.NodeID
	if nodeID == "" {
		nodeID = l.conf.Name
	}

	servers := []raft.Server{
		{Suffrage: raft.Voter, ID: raft.ServerID(nodeID), Address: raft.ServerAddress(l.conf.RaftBind)},
	}
	for peerID, peerAddr := range l.conf.RaftPeers {
		if peerID == nodeID {
			continue
		}
		servers = append(servers, raft.Server{
			Suffrage: raft.Voter,
			ID:       raft.ServerID(peerID),
			Address:  raft.ServerAddress(peerAddr),
		})
	}

	casKey := fmt.Sprintf("helios/bootstrap/%s/raft-bootstrapped", clusterName)
	won, err := l.consulCtrl.CASKey(casKey, nodeID)
	if err != nil {
		return fmt.Errorf("raft bootstrap CAS: %w", err)
	}

	if won {
		log.Printf("leader: won raft bootstrap CAS, bootstrapping cluster with %d servers", len(servers))
		if err := l.BootstrapRaft(servers); err != nil {
			return fmt.Errorf("raft bootstrap: %w", err)
		}
	} else {
		log.Printf("leader: another node bootstrapped raft, joining as follower")
	}

	return nil
}

func (l *LeaderService) waitForBootstrapRelease(ctx context.Context, cluster string, timeout time.Duration) error {
	return waitForBootstrapRelease(ctx, l.consulCtrl.InspectBootstrapLock, cluster, timeout)
}

// WaitForBootstrapRelease waits until the bootstrap lock for cluster is free
// or its session has expired. It is shared with the normal-leader startup path
// and exposed so the real-Consul recovery suite exercises the same logic.
func WaitForBootstrapRelease(ctx context.Context, ctrl *consul.ConsulController, cluster string, timeout time.Duration) error {
	if ctrl == nil {
		return fmt.Errorf("consul controller is not initialized")
	}
	return waitForBootstrapRelease(ctx, ctrl.InspectBootstrapLock, cluster, timeout)
}

func waitForBootstrapRelease(ctx context.Context, inspect func(string) (consul.BootstrapLockState, error), cluster string, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("bootstrap lock: %w", lastErr)
			}
			return ctx.Err()
		case <-deadline.C:
			if lastErr != nil {
				return fmt.Errorf("bootstrap lock not released after %s: %w", timeout, lastErr)
			}
			return fmt.Errorf("bootstrap lock not released after %s", timeout)
		case <-ticker.C:
			state, err := inspect(cluster)
			if err != nil {
				lastErr = err
				log.Printf("leader: checking bootstrap lock: %v", err)
				continue
			}
			ready, err := bootstrapLockWaitDecision(state)
			if err != nil {
				return err
			}
			if ready {
				return nil
			}
			lastErr = fmt.Errorf("bootstrap lock still held by %q (session %s)", state.Owner, state.Session)
		}
	}
}

// classifyServices splits manifest services into infrastructure (image-based),
// workers (same Dockerfile as leaders + "worker" in name), and leaders (same
// Dockerfile as the first leader-named service with a build block).
func classifyServices(services []model.HService) (infra, workers, leaders []model.HService) {
	var refDockerfile string
	for _, svc := range services {
		if svc.Build != nil && strings.Contains(svc.Name, "leader") {
			refDockerfile = svc.Build.Dockerfile
			break
		}
	}
	if refDockerfile == "" {
		for _, svc := range services {
			if svc.Build != nil {
				refDockerfile = svc.Build.Dockerfile
				break
			}
		}
	}

	for _, svc := range services {
		sameBuild := refDockerfile != "" && svc.Build != nil &&
			svc.Build.Dockerfile == refDockerfile
		if sameBuild && strings.Contains(svc.Name, "worker") {
			workers = append(workers, svc)
		} else if sameBuild {
			leaders = append(leaders, svc)
		} else {
			infra = append(infra, svc)
		}
	}
	return
}

// filterDeps returns a copy of services with depends_on entries removed
// for any service not present in the slice.
func filterDeps(services []model.HService) []model.HService {
	names := make(map[string]bool, len(services))
	for _, svc := range services {
		names[svc.Name] = true
	}
	filtered := make([]model.HService, len(services))
	for i, svc := range services {
		filtered[i] = svc
		var deps []string
		for _, dep := range svc.DependsOn {
			if names[dep] {
				deps = append(deps, dep)
			}
		}
		filtered[i].DependsOn = deps
	}
	return filtered
}

func resolveBuildContext(svc *model.HService) {
	if svc.Build == nil || filepath.IsAbs(svc.Build.Context) {
		return
	}
	svc.Build.Context = filepath.Join("/helios/project", svc.Build.Context)
}

func resolveVolumePaths(svc *model.HService, hostDir string) {
	if hostDir == "" || len(svc.Volumes) == 0 {
		return
	}
	resolved := make(map[string]string, len(svc.Volumes))
	for src, dst := range svc.Volumes {
		if !filepath.IsAbs(src) {
			src = filepath.Join(hostDir, src)
		}
		resolved[src] = dst
	}
	svc.Volumes = resolved
}

func (l *LeaderService) findConsulAddr(services []model.HService) string {
	for _, svc := range services {
		if strings.Contains(svc.Name, "consul") && svc.Hostname != "" {
			return svc.Hostname + ":8500"
		}
	}
	return ""
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func buildServiceGraph(services []model.HService) (*graph.ClusterGraph, error) {
	nodes := make([]*compute.Node, 0, len(services))
	deps := make(map[string][]string, len(services))
	for _, svc := range services {
		nodes = append(nodes, core.NodeFromService(svc))
		deps[svc.Name] = svc.DependsOn
	}

	topo, err := graph.New(deps)
	if err != nil {
		return nil, fmt.Errorf("failed to build topology: %w", err)
	}
	return graph.NewClusterGraph(topo, nodes)
}

func findServiceByName(services []model.HService, name string) *model.HService {
	for i := range services {
		if services[i].Name == name {
			return &services[i]
		}
	}
	return nil
}

func waitForConsul(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	url := fmt.Sprintf("http://%s/v1/status/leader", addr)
	client := &http.Client{Timeout: 5 * time.Second}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("consul at %s not healthy after %s", addr, timeout)
		case <-ticker.C:
			resp, err := client.Get(url)
			if err != nil {
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			// Consul returns a quoted string like "10.0.0.1:8300" when a leader exists
			if resp.StatusCode == 200 && len(body) > 2 {
				return nil
			}
		}
	}
}
