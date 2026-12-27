package infra

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	// ErrStaleToken means a message is not for the exact established generation.
	ErrStaleToken = errors.New("stale fencing token")
	// ErrCoordinatorLost indicates the worker has lost contact with its coordinator.
	ErrCoordinatorLost = errors.New("coordinator lost")
	// ErrNoCoordinator indicates no coordinator generation has been established.
	ErrNoCoordinator = errors.New("no coordinator established")
	// ErrUnknownCoordinator indicates an authenticated message from an identity
	// that is not the exact established coordinator/worker tuple.
	ErrUnknownCoordinator = errors.New("unknown coordinator")
	// ErrReplay indicates a reused sequence or dispatch with different content.
	ErrReplay = errors.New("worker message replay")
	// ErrTaskConflict indicates a dispatch/task identity collision.
	ErrTaskConflict = errors.New("worker task conflict")
	// ErrObservationPending indicates a result belongs to a lost generation and
	// must be handed to HELIOS-256 observation rather than accepted.
	ErrObservationPending = errors.New("worker observation pending")
	// ErrAuthenticationRequired indicates the legacy unauthenticated coordinator
	// mutation path may not be used.
	ErrAuthenticationRequired = errors.New("authenticated coordinator establishment required")
)

const (
	workerStateUnestablished = "unestablished"
	workerStateEstablished   = "established"
	workerStateLost          = "lost"
)

// WorkerFenceIdentity is the complete process-scoped identity tuple bound into
// every authenticated worker message.
type WorkerFenceIdentity struct {
	ClusterName         string `json:"cluster_name"`
	CoordinatorID       string `json:"coordinator_id"`
	CoordinatorInstance string `json:"coordinator_instance"`
	WorkerID            string `json:"worker_id"`
	WorkerInstance      string `json:"worker_instance"`
}

type WorkerEstablishRequest struct {
	WorkerFenceIdentity
	KeyID                 string `json:"key_id"`
	Proof                 string `json:"proof"`
	Generation            uint64 `json:"generation"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
}

type WorkerEstablishResponse struct {
	WorkerFenceIdentity
	KeyID                 string                  `json:"key_id"`
	Generation            uint64                  `json:"generation"`
	EstablishmentSequence uint64                  `json:"establishment_sequence"`
	HeartbeatSequence     uint64                  `json:"heartbeat_sequence"`
	Checkpoints           []WorkerCheckpointBatch `json:"checkpoints,omitempty"`
}

type WorkerHeartbeatRequest struct {
	WorkerFenceIdentity
	KeyID                 string `json:"key_id"`
	Proof                 string `json:"proof"`
	Generation            uint64 `json:"generation"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
}

type WorkerHeartbeatResponse struct {
	WorkerFenceIdentity
	Generation        uint64 `json:"generation"`
	HeartbeatSequence uint64 `json:"heartbeat_sequence"`
}

type WorkerCheckpointAck struct {
	WorkerFenceIdentity
	KeyID                 string `json:"key_id"`
	Proof                 string `json:"proof"`
	Generation            uint64 `json:"generation"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
	BatchID               string `json:"batch_id"`
}

type WorkerHealthResult struct {
	Healthy     bool
	Lost        bool
	Generation  uint64
	Checkpoints []WorkerCheckpointBatch
}

// TaskRequest represents an incoming task from the coordinator. The worker
// validates the exact fencing tuple before accepting execution.
type TaskRequest struct {
	TaskID                string `json:"task_id"`
	OperationID           string `json:"operation_id"`
	ClusterName           string `json:"cluster_name,omitempty"`
	ResourceName          string `json:"resource_name"`
	Action                string `json:"action"`
	FencingToken          uint64 `json:"fencing_token"`
	DispatchID            string `json:"dispatch_id"`
	CoordinatorID         string `json:"coordinator_id"`
	CoordinatorInstance   string `json:"coordinator_instance"`
	WorkerID              string `json:"worker_id"`
	WorkerInstance        string `json:"worker_instance"`
	KeyID                 string `json:"key_id"`
	Proof                 string `json:"proof"`
	PayloadSHA256         string `json:"payload_sha256"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
}

// TaskResult represents the outcome of a task execution. Results must retain
// the exact identity, generation, dispatch, and payload binding of the task.
type TaskResult struct {
	TaskID                string `json:"task_id"`
	OperationID           string `json:"operation_id"`
	ClusterName           string `json:"cluster_name,omitempty"`
	ResourceName          string `json:"resource_name"`
	Action                string `json:"action"`
	FencingToken          uint64 `json:"fencing_token"`
	DispatchID            string `json:"dispatch_id"`
	ResultID              string `json:"result_id"`
	CoordinatorID         string `json:"coordinator_id"`
	CoordinatorInstance   string `json:"coordinator_instance"`
	WorkerID              string `json:"worker_id"`
	WorkerInstance        string `json:"worker_instance"`
	KeyID                 string `json:"key_id"`
	Proof                 string `json:"proof"`
	PayloadSHA256         string `json:"payload_sha256"`
	EstablishmentSequence uint64 `json:"establishment_sequence"`
	HeartbeatSequence     uint64 `json:"heartbeat_sequence"`
	Success               bool   `json:"success"`
	ProviderID            string `json:"provider_id,omitempty"`
	Error                 string `json:"error,omitempty"`
}

type workerTask struct {
	req         TaskRequest
	fingerprint string
	cancel      context.CancelFunc
	started     bool
	completed   bool
	result      *TaskResult
}

type WorkerGuard struct {
	mtx               sync.RWMutex
	state             string
	currentToken      uint64
	coordinatorID     string
	coordinatorInst   string
	clusterName       string
	workerID          string
	workerInstance    string
	establishmentSeq  uint64
	heartbeatSeq      uint64
	lastHeartbeat     time.Time
	heartbeatTimeout  time.Duration
	heartbeatPeriod   time.Duration
	clock             func() time.Time
	keyring           WorkerKeyring
	allowed           map[string]bool
	activeTasks       map[string]context.CancelFunc
	tasks             map[string]*workerTask
	completed         map[string]*TaskResult
	establishmentFP   string
	establishmentResp *WorkerEstablishResponse
	checkpointBatches map[string]*WorkerCheckpointBatch
	checkpointOrder   []string
	checkpointIndex   map[string]string
	lossBatchSeq      uint64
	observer          WorkerObserver
}

type WorkerGuardOption func(*WorkerGuard)

func WithHeartbeatTimeout(d time.Duration) WorkerGuardOption {
	return func(g *WorkerGuard) { g.heartbeatTimeout = d }
}

func WithHeartbeatInterval(d time.Duration) WorkerGuardOption {
	return func(g *WorkerGuard) { g.heartbeatPeriod = d }
}

func WithWorkerClock(clock func() time.Time) WorkerGuardOption {
	return func(g *WorkerGuard) {
		if clock != nil {
			g.clock = clock
		}
	}
}

func WithWorkerIdentity(clusterName, workerID, workerInstance string) WorkerGuardOption {
	return func(g *WorkerGuard) {
		g.clusterName = clusterName
		g.workerID = workerID
		g.workerInstance = workerInstance
	}
}

func WithAllowedCoordinators(ids ...string) WorkerGuardOption {
	return func(g *WorkerGuard) {
		g.allowed = make(map[string]bool, len(ids))
		for _, id := range ids {
			if id != "" {
				g.allowed[id] = true
			}
		}
	}
}

func WithWorkerKeyring(ring WorkerKeyring) WorkerGuardOption {
	return func(g *WorkerGuard) { g.keyring = ring }
}

func WithWorkerObserver(observer WorkerObserver) WorkerGuardOption {
	return func(g *WorkerGuard) {
		if observer != nil {
			g.observer = observer
		}
	}
}

func NewWorkerGuard(opts ...WorkerGuardOption) *WorkerGuard {
	g := &WorkerGuard{
		state:             workerStateUnestablished,
		heartbeatTimeout:  30 * time.Second,
		heartbeatPeriod:   10 * time.Second,
		clock:             func() time.Time { return time.Now().UTC() },
		allowed:           make(map[string]bool),
		activeTasks:       make(map[string]context.CancelFunc),
		tasks:             make(map[string]*workerTask),
		completed:         make(map[string]*TaskResult),
		checkpointBatches: make(map[string]*WorkerCheckpointBatch),
		checkpointIndex:   make(map[string]string),
		observer:          noopWorkerObserver{},
	}
	for _, opt := range opts {
		opt(g)
	}
	return g
}

func (g *WorkerGuard) now() time.Time { return g.clock().UTC() }

// SetWorkerInstance binds the process-scoped worker instance before any
// authenticated establishment. It cannot change after establishment starts.
func (g *WorkerGuard) SetWorkerInstance(instance string) error {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	if g.state != workerStateUnestablished {
		return ErrUnknownCoordinator
	}
	g.workerInstance = instance
	return nil
}

func (g *WorkerGuard) record(event, reason, outcome string) {
	if g.observer != nil {
		g.observer.RecordWorkerEvent(event, reason, outcome)
	}
}

func identityValid(id WorkerFenceIdentity) bool {
	return id.ClusterName != "" && id.CoordinatorID != "" && id.CoordinatorInstance != "" &&
		id.WorkerID != "" && id.WorkerInstance != ""
}

func (g *WorkerGuard) identityLocked(id WorkerFenceIdentity) bool {
	return id.ClusterName == g.clusterName && id.CoordinatorID == g.coordinatorID &&
		id.CoordinatorInstance == g.coordinatorInst && id.WorkerID == g.workerID &&
		id.WorkerInstance == g.workerInstance
}

func (g *WorkerGuard) authMessage(kind string, id WorkerFenceIdentity, keyID string, generation, establishmentSeq, heartbeatSeq uint64, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) WorkerAuthMessage {
	return WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           kind,
		ClusterName:           id.ClusterName,
		CoordinatorID:         id.CoordinatorID,
		CoordinatorInstance:   id.CoordinatorInstance,
		WorkerID:              id.WorkerID,
		WorkerInstance:        id.WorkerInstance,
		KeyID:                 keyID,
		Generation:            generation,
		EstablishmentSequence: establishmentSeq,
		HeartbeatSequence:     heartbeatSeq,
		DispatchID:            dispatchID,
		TaskID:                taskID,
		OperationID:           operationID,
		ResourceName:          resourceName,
		Action:                action,
		PayloadSHA256:         payloadSHA,
		ResultID:              resultID,
	}
}

func (g *WorkerGuard) verify(kind string, id WorkerFenceIdentity, keyID, proof string, generation, establishmentSeq, heartbeatSeq uint64, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) error {
	msg := g.authMessage(kind, id, keyID, generation, establishmentSeq, heartbeatSeq, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID)
	if err := VerifyWorkerMessage(g.keyring, msg, proof); err != nil {
		return err
	}
	return nil
}

func establishmentFingerprint(req WorkerEstablishRequest) string {
	msg := WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           req.ClusterName,
		CoordinatorID:         req.CoordinatorID,
		CoordinatorInstance:   req.CoordinatorInstance,
		WorkerID:              req.WorkerID,
		WorkerInstance:        req.WorkerInstance,
		KeyID:                 req.KeyID,
		Generation:            req.Generation,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
	}
	sum := sha256.Sum256(CanonicalWorkerAuthBytes(msg))
	return hex.EncodeToString(sum[:])
}

func taskFingerprint(req TaskRequest) string {
	clusterName := req.ClusterName
	if clusterName == "" {
		clusterName = req.WorkerID
	}
	msg := WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           "task",
		ClusterName:           clusterName,
		CoordinatorID:         req.CoordinatorID,
		CoordinatorInstance:   req.CoordinatorInstance,
		WorkerID:              req.WorkerID,
		WorkerInstance:        req.WorkerInstance,
		KeyID:                 req.KeyID,
		Generation:            req.FencingToken,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
		DispatchID:            req.DispatchID,
		TaskID:                req.TaskID,
		OperationID:           req.OperationID,
		ResourceName:          req.ResourceName,
		Action:                req.Action,
		PayloadSHA256:         req.PayloadSHA256,
	}
	sum := sha256.Sum256(CanonicalWorkerAuthBytes(msg))
	return hex.EncodeToString(sum[:])
}

func resultFingerprint(result TaskResult) string {
	clusterName := result.ClusterName
	if clusterName == "" {
		clusterName = result.WorkerID
	}
	msg := WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           "result",
		ClusterName:           clusterName,
		CoordinatorID:         result.CoordinatorID,
		CoordinatorInstance:   result.CoordinatorInstance,
		WorkerID:              result.WorkerID,
		WorkerInstance:        result.WorkerInstance,
		KeyID:                 result.KeyID,
		Generation:            result.FencingToken,
		EstablishmentSequence: result.EstablishmentSequence,
		HeartbeatSequence:     result.HeartbeatSequence,
		DispatchID:            result.DispatchID,
		TaskID:                result.TaskID,
		OperationID:           result.OperationID,
		ResourceName:          result.ResourceName,
		Action:                result.Action,
		PayloadSHA256:         result.PayloadSHA256,
		ResultID:              result.ResultID,
	}
	sum := sha256.Sum256(CanonicalWorkerAuthBytes(msg))
	return hex.EncodeToString(sum[:])
}

func validateEstablishShape(req WorkerEstablishRequest) error {
	if !identityValid(req.WorkerFenceIdentity) {
		if !(req.WorkerInstance == "" && req.ClusterName != "" && req.CoordinatorID != "" &&
			req.CoordinatorInstance != "" && req.WorkerID != "") {
			return ErrUnknownCoordinator
		}
	}
	if req.KeyID == "" || req.Proof == "" {
		return ErrUnknownWorkerKey
	}
	if req.Generation == 0 || req.EstablishmentSequence == 0 || req.HeartbeatSequence == 0 {
		return ErrReplay
	}
	return nil
}

// Establish authenticates and installs a coordinator generation. It is the
// only method that may change generation or coordinator instance identity.
func (g *WorkerGuard) Establish(req WorkerEstablishRequest) (*WorkerEstablishResponse, error) {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if err := validateEstablishShape(req); err != nil {
		g.record("establish", "invalid_identity", "rejected")
		return nil, err
	}
	if len(g.allowed) == 0 || !g.allowed[req.CoordinatorID] {
		g.record("establish", "unknown_coordinator", "rejected")
		return nil, ErrUnknownCoordinator
	}
	if req.ClusterName != g.clusterName || req.WorkerID != g.workerID {
		g.record("establish", "invalid_identity", "rejected")
		return nil, ErrUnknownCoordinator
	}
	requestedWorkerInstance := req.WorkerInstance
	if requestedWorkerInstance != "" && requestedWorkerInstance != g.workerInstance {
		g.record("establish", "invalid_identity", "rejected")
		return nil, ErrUnknownCoordinator
	}
	// Establishment may omit worker instance so the coordinator can learn the
	// process-scoped value from the authenticated response. All later messages
	// carry the exact instance.
	proofIdentity := req.WorkerFenceIdentity
	if requestedWorkerInstance == "" {
		proofIdentity.WorkerInstance = ""
	}
	if err := g.verify("establish", proofIdentity, req.KeyID, req.Proof, req.Generation,
		req.EstablishmentSequence, req.HeartbeatSequence, "", "", "", "", "", "", ""); err != nil {
		g.record("establish", "invalid_proof", "rejected")
		return nil, err
	}
	fingerprint := establishmentFingerprint(WorkerEstablishRequest{
		WorkerFenceIdentity:   proofIdentity,
		KeyID:                 req.KeyID,
		Proof:                 req.Proof,
		Generation:            req.Generation,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
	})
	if g.workerInstance == "" {
		g.record("establish", "invalid_identity", "rejected")
		return nil, ErrUnknownCoordinator
	}
	req.WorkerInstance = g.workerInstance
	if g.state == workerStateEstablished || g.state == workerStateLost {
		switch {
		case req.Generation < g.currentToken:
			g.record("establish", "stale_generation", "rejected")
			return nil, ErrStaleToken
		case req.Generation == g.currentToken:
			if req.CoordinatorInstance != g.coordinatorInst {
				g.record("establish", "unknown_coordinator", "rejected")
				return nil, ErrUnknownCoordinator
			}
			if fingerprint == g.establishmentFP && req.EstablishmentSequence == g.establishmentSeq {
				clone := cloneEstablishResponse(g.establishmentResp)
				g.record("establish", "", "replayed")
				return clone, nil
			}
			g.record("establish", "fingerprint_conflict", "rejected")
			return nil, ErrReplay
		default:
			if req.CoordinatorInstance == g.coordinatorInst && req.EstablishmentSequence <= g.establishmentSeq {
				g.record("establish", "fingerprint_conflict", "rejected")
				return nil, ErrReplay
			}
		}
	}

	wasLost := g.state == workerStateLost
	g.cancelAllLocked()
	g.state = workerStateEstablished
	g.currentToken = req.Generation
	g.coordinatorID = req.CoordinatorID
	g.coordinatorInst = req.CoordinatorInstance
	g.clusterName = req.ClusterName
	g.workerID = req.WorkerID
	g.workerInstance = req.WorkerInstance
	g.establishmentSeq = req.EstablishmentSequence
	g.heartbeatSeq = req.HeartbeatSequence
	g.lastHeartbeat = g.now()
	g.establishmentFP = fingerprint
	if !wasLost {
		g.tasks = make(map[string]*workerTask)
		g.completed = make(map[string]*TaskResult)
	}
	resp := &WorkerEstablishResponse{
		WorkerFenceIdentity:   req.WorkerFenceIdentity,
		KeyID:                 req.KeyID,
		Generation:            req.Generation,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
	}
	if wasLost {
		resp.Checkpoints = g.drainCheckpointsLocked()
	}
	g.establishmentResp = cloneEstablishResponse(resp)
	g.record("establish", "", "accepted")
	return cloneEstablishResponse(resp), nil
}

func cloneEstablishResponse(resp *WorkerEstablishResponse) *WorkerEstablishResponse {
	if resp == nil {
		return nil
	}
	clone := *resp
	clone.Checkpoints = cloneCheckpointBatches(resp.Checkpoints)
	return &clone
}

// SetCoordinator is retained for compatibility but cannot bypass authenticated
// establishment.
func (g *WorkerGuard) SetCoordinator(string, uint64) error {
	return ErrAuthenticationRequired
}

func (g *WorkerGuard) RecordHeartbeat() {}

// Heartbeat validates an authenticated heartbeat for the exact generation and
// requires a strictly increasing heartbeat sequence. It never clears loss.
func (g *WorkerGuard) Heartbeat(req WorkerHeartbeatRequest) (*WorkerHeartbeatResponse, error) {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if g.state == workerStateLost {
		g.record("heartbeat", "lost", "rejected")
		return nil, ErrCoordinatorLost
	}
	if g.state != workerStateEstablished || g.currentToken == 0 {
		return nil, ErrNoCoordinator
	}
	if !g.identityLocked(req.WorkerFenceIdentity) || req.Generation != g.currentToken ||
		req.EstablishmentSequence != g.establishmentSeq {
		g.record("heartbeat", "stale_generation", "rejected")
		return nil, ErrStaleToken
	}
	if req.HeartbeatSequence <= g.heartbeatSeq {
		g.record("heartbeat", "invalid_sequence", "rejected")
		return nil, ErrReplay
	}
	if err := g.verify("heartbeat", req.WorkerFenceIdentity, req.KeyID, req.Proof, req.Generation,
		req.EstablishmentSequence, req.HeartbeatSequence, "", "", "", "", "", "", ""); err != nil {
		g.record("heartbeat", "invalid_proof", "rejected")
		return nil, err
	}
	g.heartbeatSeq = req.HeartbeatSequence
	g.lastHeartbeat = g.now()
	g.record("heartbeat", "", "accepted")
	return &WorkerHeartbeatResponse{
		WorkerFenceIdentity: req.WorkerFenceIdentity,
		Generation:          req.Generation,
		HeartbeatSequence:   req.HeartbeatSequence,
	}, nil
}

func (g *WorkerGuard) IsCoordinatorAlive() bool {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	if g.state != workerStateEstablished || g.currentToken == 0 {
		return false
	}
	return g.now().Sub(g.lastHeartbeat) < g.heartbeatTimeout
}

func (g *WorkerGuard) validateTaskLocked(req TaskRequest) error {
	if g.state == workerStateLost {
		return ErrCoordinatorLost
	}
	if g.state != workerStateEstablished || g.currentToken == 0 {
		return ErrNoCoordinator
	}
	if req.FencingToken != g.currentToken {
		return ErrStaleToken
	}
	id := WorkerFenceIdentity{
		ClusterName:         g.clusterName,
		CoordinatorID:       req.CoordinatorID,
		CoordinatorInstance: req.CoordinatorInstance,
		WorkerID:            req.WorkerID,
		WorkerInstance:      req.WorkerInstance,
	}
	if !identityValid(id) || !g.identityLocked(id) {
		return ErrUnknownCoordinator
	}
	if req.ClusterName != "" && req.ClusterName != g.clusterName {
		return ErrUnknownCoordinator
	}
	if req.DispatchID == "" || req.TaskID == "" || req.OperationID == "" || req.ResourceName == "" ||
		req.Action == "" || req.PayloadSHA256 == "" || req.KeyID == "" || req.Proof == "" ||
		req.EstablishmentSequence == 0 || req.HeartbeatSequence == 0 {
		return ErrTaskConflict
	}
	if req.EstablishmentSequence != g.establishmentSeq || req.HeartbeatSequence > g.heartbeatSeq {
		return ErrStaleToken
	}
	proofCluster := id.ClusterName
	if req.ClusterName == "" {
		proofCluster = g.clusterName
	}
	id.ClusterName = proofCluster
	return g.verify("task", id, req.KeyID, req.Proof, req.FencingToken,
		req.EstablishmentSequence, req.HeartbeatSequence, req.DispatchID, req.TaskID,
		req.OperationID, req.ResourceName, req.Action, req.PayloadSHA256, "")
}

// VerifyWorkerFence exposes proof verification for the actor protocol layer.
// It performs no state mutation.
func (g *WorkerGuard) VerifyWorkerFence(kind string, id WorkerFenceIdentity, keyID, proof string, generation, establishmentSeq, heartbeatSeq uint64, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.verify(kind, id, keyID, proof, generation, establishmentSeq, heartbeatSeq, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID)
}

// ValidateRequest checks the full identity and exact generation of a task.
func (g *WorkerGuard) ValidateRequest(req *TaskRequest) error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	if req == nil {
		return ErrTaskConflict
	}
	return g.validateTaskLocked(*req)
}

// ValidateResult checks the full identity and exact generation of a result.
func (g *WorkerGuard) ValidateResult(result *TaskResult) error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.validateResultLocked(result)
}

func (g *WorkerGuard) validateResultLocked(result *TaskResult) error {
	if result == nil {
		return ErrTaskConflict
	}
	if g.state == workerStateLost {
		return ErrCoordinatorLost
	}
	if g.state != workerStateEstablished || g.currentToken == 0 {
		return ErrNoCoordinator
	}
	if result.FencingToken != g.currentToken {
		return ErrStaleToken
	}
	id := WorkerFenceIdentity{
		ClusterName:         g.clusterName,
		CoordinatorID:       result.CoordinatorID,
		CoordinatorInstance: result.CoordinatorInstance,
		WorkerID:            result.WorkerID,
		WorkerInstance:      result.WorkerInstance,
	}
	if !identityValid(id) || !g.identityLocked(id) {
		return ErrUnknownCoordinator
	}
	if result.ClusterName != "" && result.ClusterName != g.clusterName {
		return ErrUnknownCoordinator
	}
	if result.DispatchID == "" || result.TaskID == "" || result.OperationID == "" ||
		result.ResourceName == "" || result.Action == "" || result.ResultID == "" ||
		result.PayloadSHA256 == "" || result.EstablishmentSequence == 0 || result.HeartbeatSequence == 0 {
		return ErrTaskConflict
	}
	if result.EstablishmentSequence != g.establishmentSeq || result.HeartbeatSequence > g.heartbeatSeq {
		return ErrStaleToken
	}
	if result.ClusterName == "" {
		id.ClusterName = g.clusterName
	}
	return g.verify("result", id, result.KeyID, result.Proof, result.FencingToken,
		result.EstablishmentSequence, result.HeartbeatSequence, result.DispatchID,
		result.TaskID, result.OperationID, result.ResourceName, result.Action,
		result.PayloadSHA256, result.ResultID)
}

// AcquireTask registers a task as in-flight and returns a cancellable context.
// A same-fingerprint dispatch replay returns the existing context; conflicting
// reuse fails before any provider call.
func (g *WorkerGuard) AcquireTask(parent context.Context, req *TaskRequest) (context.Context, error) {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if req == nil {
		return nil, ErrTaskConflict
	}
	if err := g.validateTaskLocked(*req); err != nil {
		g.record("dispatch", "invalid_identity", "rejected")
		return nil, err
	}
	if g.now().Sub(g.lastHeartbeat) >= g.heartbeatTimeout {
		g.latchLossLocked()
		g.record("dispatch", "lost", "rejected")
		return nil, ErrCoordinatorLost
	}
	fingerprint := taskFingerprint(*req)
	if existing := g.tasks[req.DispatchID]; existing != nil {
		if existing.fingerprint != fingerprint {
			g.record("dispatch", "fingerprint_conflict", "rejected")
			return nil, ErrReplay
		}
		if !existing.completed {
			g.record("dispatch", "task_conflict", "rejected")
			return nil, ErrReplay
		}
		g.record("dispatch", "", "replayed")
		return context.Background(), nil
	}
	for _, existing := range g.tasks {
		if existing.req.FencingToken == req.FencingToken && existing.req.TaskID == req.TaskID {
			g.record("dispatch", "task_conflict", "rejected")
			return nil, ErrTaskConflict
		}
	}

	ctx, cancel := context.WithCancel(parent)
	task := &workerTask{req: *req, fingerprint: fingerprint, cancel: cancel}
	g.tasks[req.DispatchID] = task
	g.activeTasks[req.DispatchID] = cancel
	g.record("dispatch", "", "accepted")
	return ctx, nil
}

// MarkTaskStarted records that the provider boundary has been crossed. Loss
// after this point yields unknown/completed-unreported checkpoints, never a
// synthetic success.
func (g *WorkerGuard) MarkTaskStarted(dispatchID string) error {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	if g.state == workerStateLost {
		return ErrCoordinatorLost
	}
	task := g.tasks[dispatchID]
	if task == nil {
		return ErrTaskConflict
	}
	if task.started {
		return nil
	}
	task.started = true
	return nil
}

// CompleteTask validates and records a result. A result for a lost generation
// becomes a checkpoint observation and is rejected for normal acceptance.
func (g *WorkerGuard) CompleteTask(result *TaskResult) (*TaskResult, WorkerResultDisposition, error) {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if result == nil {
		return nil, WorkerResultRejected, ErrTaskConflict
	}
	if g.state == workerStateLost {
		if g.currentToken == 0 || result.FencingToken != g.currentToken {
			return nil, WorkerResultRejected, ErrStaleToken
		}
		if result.CoordinatorID != g.coordinatorID || result.CoordinatorInstance != g.coordinatorInst ||
			result.WorkerID != g.workerID || result.WorkerInstance != g.workerInstance {
			g.record("result", "invalid_identity", "rejected")
			return nil, WorkerResultRejected, ErrUnknownCoordinator
		}
		if result.ClusterName != "" && result.ClusterName != g.clusterName {
			g.record("result", "invalid_identity", "rejected")
			return nil, WorkerResultRejected, ErrUnknownCoordinator
		}
		if result.EstablishmentSequence != g.establishmentSeq || result.HeartbeatSequence > g.heartbeatSeq {
			g.record("result", "stale_generation", "rejected")
			return nil, WorkerResultRejected, ErrStaleToken
		}
		proofCluster := result.ClusterName
		if proofCluster == "" {
			proofCluster = g.clusterName
		}
		if err := g.verify("result", WorkerFenceIdentity{
			ClusterName:         proofCluster,
			CoordinatorID:       result.CoordinatorID,
			CoordinatorInstance: result.CoordinatorInstance,
			WorkerID:            result.WorkerID,
			WorkerInstance:      result.WorkerInstance,
		}, result.KeyID, result.Proof, result.FencingToken, result.EstablishmentSequence,
			result.HeartbeatSequence, result.DispatchID, result.TaskID, result.OperationID,
			result.ResourceName, result.Action, result.PayloadSHA256, result.ResultID); err != nil {
			g.record("result", "invalid_proof", "rejected")
			return nil, WorkerResultRejected, err
		}
		task := g.tasks[result.DispatchID]
		if task == nil || task.req.TaskID != result.TaskID || task.req.OperationID != result.OperationID ||
			task.req.ResourceName != result.ResourceName || task.req.Action != result.Action ||
			task.req.PayloadSHA256 != result.PayloadSHA256 {
			g.record("result", "task_conflict", "rejected")
			return nil, WorkerResultRejected, ErrTaskConflict
		}
		if task.completed && task.result != nil {
			if resultFingerprint(*task.result) == resultFingerprint(*result) {
				return cloneTaskResult(task.result), WorkerResultReplayed, ErrObservationPending
			}
			g.record("result", "conflicting_result", "rejected")
			return nil, WorkerResultRejected, ErrReplay
		}
		clone := *result
		task.completed = true
		task.result = &clone
		g.completed[result.DispatchID] = &clone
		g.updateCheckpointForLateResultLocked(task, &clone)
		g.record("result", "lost", "observed")
		return &clone, WorkerResultCheckpoints, ErrObservationPending
	}
	if err := g.validateResultLocked(result); err != nil {
		g.record("result", "invalid_identity", "rejected")
		return nil, WorkerResultRejected, err
	}
	task := g.tasks[result.DispatchID]
	if task == nil {
		g.record("result", "task_conflict", "rejected")
		return nil, WorkerResultRejected, ErrTaskConflict
	}
	fingerprint := resultFingerprint(*result)
	if task.completed && task.result != nil {
		if resultFingerprint(*task.result) == fingerprint {
			g.record("result", "", "replayed")
			return cloneTaskResult(task.result), WorkerResultReplayed, nil
		}
		g.record("result", "conflicting_result", "rejected")
		return nil, WorkerResultRejected, ErrReplay
	}
	if task.req.TaskID != result.TaskID || task.req.OperationID != result.OperationID ||
		task.req.ResourceName != result.ResourceName || task.req.Action != result.Action ||
		task.req.PayloadSHA256 != result.PayloadSHA256 {
		g.record("result", "task_conflict", "rejected")
		return nil, WorkerResultRejected, ErrTaskConflict
	}
	clone := *result
	task.completed = true
	task.result = &clone
	g.completed[result.DispatchID] = &clone
	delete(g.activeTasks, result.DispatchID)
	g.record("result", "", "accepted")
	return &clone, WorkerResultAccepted, nil
}

func cloneTaskResult(result *TaskResult) *TaskResult {
	if result == nil {
		return nil
	}
	clone := *result
	return &clone
}

// CachedResult returns a completed same-dispatch result for replay handling.
func (g *WorkerGuard) CachedResult(dispatchID string) (*TaskResult, bool) {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	result := g.completed[dispatchID]
	if result == nil {
		return nil, false
	}
	return cloneTaskResult(result), true
}

// ReleaseTask removes a task from the in-flight cancellation set. It is
// idempotent and retains the completed-result replay record.
func (g *WorkerGuard) ReleaseTask(dispatchID string) {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	delete(g.activeTasks, dispatchID)
}

func (g *WorkerGuard) cancelAllLocked() {
	for id, cancel := range g.activeTasks {
		cancel()
		delete(g.activeTasks, id)
	}
}

// CancelAll cancels in-flight tasks without changing generation.
func (g *WorkerGuard) CancelAll() {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	g.cancelAllLocked()
}

func (g *WorkerGuard) ActiveTaskCount() int {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return len(g.activeTasks)
}

func (g *WorkerGuard) CurrentGeneration() (string, uint64) {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.coordinatorID, g.currentToken
}

func (g *WorkerGuard) HeartbeatSequences() (uint64, uint64) {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.establishmentSeq, g.heartbeatSeq
}

// CheckCoordinatorHealth preserves the legacy boolean health API while using
// the guard's injected clock.
func (g *WorkerGuard) CheckCoordinatorHealth() bool {
	return g.CheckCoordinatorHealthAt(g.now()).Healthy
}

// CheckCoordinatorHealthAt latches coordinator loss at the configured timeout,
// cancels all active tasks, and creates at most one checkpoint per task.
func (g *WorkerGuard) CheckCoordinatorHealthAt(now time.Time) WorkerHealthResult {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if g.state == workerStateLost {
		return WorkerHealthResult{Healthy: false, Lost: true, Generation: g.currentToken}
	}
	if g.state != workerStateEstablished || g.currentToken == 0 {
		return WorkerHealthResult{Healthy: false}
	}
	if now.Sub(g.lastHeartbeat) < g.heartbeatTimeout {
		return WorkerHealthResult{Healthy: true, Generation: g.currentToken}
	}
	checkpoints := g.latchLossLocked()
	return WorkerHealthResult{Healthy: false, Lost: true, Generation: g.currentToken, Checkpoints: checkpoints}
}

func (g *WorkerGuard) latchLossLocked() []WorkerCheckpointBatch {
	if g.state == workerStateLost {
		return nil
	}
	g.state = workerStateLost
	var checkpoints []WorkerCheckpoint
	dispatchIDs := make([]string, 0, len(g.tasks))
	for dispatchID := range g.tasks {
		dispatchIDs = append(dispatchIDs, dispatchID)
	}
	sort.Strings(dispatchIDs)
	for _, dispatchID := range dispatchIDs {
		task := g.tasks[dispatchID]
		if task.completed || task.req.FencingToken != g.currentToken {
			continue
		}
		outcome := WorkerCheckpointCanceled
		if task.started {
			outcome = WorkerCheckpointUnknown
		}
		checkpoints = append(checkpoints, g.checkpointForTaskLocked(task, outcome))
	}
	g.cancelAllLocked()
	g.lossBatchSeq++
	if len(checkpoints) == 0 {
		g.record("loss", "", "accepted")
		return nil
	}
	batch := &WorkerCheckpointBatch{
		BatchID:     fmt.Sprintf("worker-loss-%d-%d", g.currentToken, g.lossBatchSeq),
		Generation:  g.currentToken,
		Checkpoints: checkpoints,
	}
	g.checkpointBatches[batch.BatchID] = batch
	g.checkpointOrder = append(g.checkpointOrder, batch.BatchID)
	for _, checkpoint := range checkpoints {
		g.checkpointIndex[checkpoint.DispatchID] = batch.BatchID
	}
	g.record("loss", "", "accepted")
	return cloneCheckpointBatches([]WorkerCheckpointBatch{*batch})
}

func (g *WorkerGuard) checkpointForTaskLocked(task *workerTask, outcome string) WorkerCheckpoint {
	req := task.req
	checkpoint := WorkerCheckpoint{
		ClusterName:         g.clusterName,
		CoordinatorID:       req.CoordinatorID,
		CoordinatorInstance: req.CoordinatorInstance,
		WorkerID:            req.WorkerID,
		WorkerInstance:      req.WorkerInstance,
		Generation:          req.FencingToken,
		DispatchID:          req.DispatchID,
		TaskID:              req.TaskID,
		OperationID:         req.OperationID,
		ResourceName:        req.ResourceName,
		Action:              req.Action,
		Outcome:             outcome,
		Timestamp:           g.now(),
	}
	if task.result != nil {
		checkpoint.ResultID = task.result.ResultID
		checkpoint.ProviderID = task.result.ProviderID
		checkpoint.Error = task.result.Error
	}
	return checkpoint
}

func (g *WorkerGuard) updateCheckpointForLateResultLocked(task *workerTask, result *TaskResult) {
	batchID := g.checkpointIndex[task.req.DispatchID]
	if batchID == "" {
		return
	}
	batch := g.checkpointBatches[batchID]
	if batch == nil {
		return
	}
	outcome := WorkerCheckpointUnknown
	if result.Success {
		outcome = WorkerCheckpointCompletedUnreported
	}
	for i := range batch.Checkpoints {
		if batch.Checkpoints[i].DispatchID == task.req.DispatchID {
			batch.Checkpoints[i].Outcome = outcome
			batch.Checkpoints[i].ResultID = result.ResultID
			batch.Checkpoints[i].ProviderID = result.ProviderID
			batch.Checkpoints[i].Error = result.Error
			batch.Checkpoints[i].Timestamp = g.now()
			return
		}
	}
}

func cloneCheckpointBatch(batch WorkerCheckpointBatch) WorkerCheckpointBatch {
	clone := batch
	clone.Checkpoints = append([]WorkerCheckpoint(nil), batch.Checkpoints...)
	return clone
}

func cloneCheckpointBatches(batches []WorkerCheckpointBatch) []WorkerCheckpointBatch {
	if batches == nil {
		return nil
	}
	out := make([]WorkerCheckpointBatch, len(batches))
	for i := range batches {
		out[i] = cloneCheckpointBatch(batches[i])
	}
	return out
}

func (g *WorkerGuard) drainCheckpointsLocked() []WorkerCheckpointBatch {
	out := make([]WorkerCheckpointBatch, 0, len(g.checkpointOrder))
	for _, id := range g.checkpointOrder {
		if batch := g.checkpointBatches[id]; batch != nil {
			out = append(out, cloneCheckpointBatch(*batch))
		}
	}
	return out
}

// DrainCheckpoints returns pending batches without deleting them.
func (g *WorkerGuard) DrainCheckpoints() []WorkerCheckpointBatch {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.drainCheckpointsLocked()
}

// AcknowledgeCheckpoints deletes only a durably recorded batch. Duplicate acks
// are idempotent; an ack never changes task/operation/resource state.
func (g *WorkerGuard) AcknowledgeCheckpoints(ack WorkerCheckpointAck) error {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if g.state != workerStateEstablished {
		return ErrCoordinatorLost
	}
	if !g.identityLocked(ack.WorkerFenceIdentity) || ack.Generation != g.currentToken ||
		ack.EstablishmentSequence != g.establishmentSeq || ack.BatchID == "" {
		return ErrUnknownCoordinator
	}
	if ack.HeartbeatSequence > g.heartbeatSeq {
		return ErrStaleToken
	}
	if err := g.verify("checkpoint_ack", ack.WorkerFenceIdentity, ack.KeyID, ack.Proof,
		ack.Generation, ack.EstablishmentSequence, ack.HeartbeatSequence,
		"", "", "", "", "", "", ack.BatchID); err != nil {
		g.record("checkpoint", "invalid_proof", "rejected")
		return err
	}
	if _, exists := g.checkpointBatches[ack.BatchID]; !exists {
		g.record("checkpoint", "", "replayed")
		return nil
	}
	delete(g.checkpointBatches, ack.BatchID)
	for i, id := range g.checkpointOrder {
		if id == ack.BatchID {
			g.checkpointOrder = append(g.checkpointOrder[:i], g.checkpointOrder[i+1:]...)
			break
		}
	}
	for dispatchID, batchID := range g.checkpointIndex {
		if batchID == ack.BatchID {
			delete(g.checkpointIndex, dispatchID)
		}
	}
	g.record("checkpoint", "", "acknowledged")
	return nil
}

// ValidateEstablished reports whether the guard currently has write authority.
func (g *WorkerGuard) ValidateEstablished() error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	switch g.state {
	case workerStateLost:
		return ErrCoordinatorLost
	case workerStateEstablished:
		return nil
	default:
		return ErrNoCoordinator
	}
}
