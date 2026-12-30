package infra

import (
	"context"
	"testing"
	"time"
)

type guardFixture struct {
	guard      *WorkerGuard
	key        WorkerCoordinationKey
	ring       WorkerKeyring
	identity   WorkerFenceIdentity
	generation uint64
	estSeq     uint64
	heartbeat  uint64
}

func newGuardFixture(t *testing.T) *guardFixture {
	t.Helper()
	key, err := NewWorkerCoordinationKey(testWorkerKey(40))
	if err != nil {
		t.Fatal(err)
	}
	identity := WorkerFenceIdentity{
		ClusterName:         "cluster-a",
		CoordinatorID:       "leader-a",
		CoordinatorInstance: "coord-instance-a",
		WorkerID:            "worker-a",
		WorkerInstance:      "worker-instance-a",
	}
	guard := NewWorkerGuard(
		WithWorkerIdentity(identity.ClusterName, identity.WorkerID, identity.WorkerInstance),
		WithAllowedCoordinators(identity.CoordinatorID),
		WithWorkerKeyring(WorkerKeyring{Current: key}),
		WithHeartbeatTimeout(30*time.Second),
	)
	return &guardFixture{
		guard:      guard,
		key:        key,
		ring:       WorkerKeyring{Current: key},
		identity:   identity,
		generation: 1,
		estSeq:     1,
		heartbeat:  1,
	}
}

func (f *guardFixture) establishRequest(seq uint64) WorkerEstablishRequest {
	return WorkerEstablishRequest{
		WorkerFenceIdentity:   f.identity,
		KeyID:                 f.key.ID(),
		Generation:            f.generation,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
	}
}

func signEstablish(t *testing.T, f *guardFixture, req *WorkerEstablishRequest) {
	t.Helper()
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
	proof, err := SignWorkerMessage(f.key, msg)
	if err != nil {
		t.Fatal(err)
	}
	req.Proof = proof
}

func (f *guardFixture) establish(t *testing.T) *WorkerEstablishResponse {
	t.Helper()
	req := f.establishRequest(f.estSeq)
	signEstablish(t, f, &req)
	resp, err := f.guard.Establish(req)
	if err != nil {
		t.Fatalf("establish: %v", err)
	}
	return resp
}

func (f *guardFixture) task(dispatch, taskID string) TaskRequest {
	req := TaskRequest{
		TaskID:                taskID,
		OperationID:           "operation-a",
		ResourceName:          "api",
		Action:                "create",
		FencingToken:          f.generation,
		DispatchID:            dispatch,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
		PayloadSHA256:         "payload-a",
	}
	req.Proof = f.sign("task", req.DispatchID, req.TaskID, req.OperationID, req.ResourceName, req.Action, req.PayloadSHA256, "")
	return req
}

func (f *guardFixture) result(req TaskRequest, resultID string) TaskResult {
	result := TaskResult{
		TaskID:                req.TaskID,
		OperationID:           req.OperationID,
		ResourceName:          req.ResourceName,
		Action:                req.Action,
		FencingToken:          req.FencingToken,
		DispatchID:            req.DispatchID,
		ResultID:              resultID,
		CoordinatorID:         req.CoordinatorID,
		CoordinatorInstance:   req.CoordinatorInstance,
		WorkerID:              req.WorkerID,
		WorkerInstance:        req.WorkerInstance,
		KeyID:                 req.KeyID,
		PayloadSHA256:         req.PayloadSHA256,
		EstablishmentSequence: req.EstablishmentSequence,
		HeartbeatSequence:     req.HeartbeatSequence,
		Success:               true,
		ProviderID:            "provider-a",
	}
	result.Proof = f.signResult(result)
	return result
}

func (f *guardFixture) sign(kind, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) string {
	return f.signWith(kind, f.generation, f.estSeq, f.heartbeat, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID)
}

func (f *guardFixture) signWith(kind string, generation, establishmentSeq, heartbeatSeq uint64, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) string {
	msg := WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           kind,
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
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
	proof, _ := SignWorkerMessage(f.key, msg)
	return proof
}

func (f *guardFixture) signResult(result TaskResult) string {
	return f.signWith("result", result.FencingToken, result.EstablishmentSequence, result.HeartbeatSequence,
		result.DispatchID, result.TaskID, result.OperationID, result.ResourceName, result.Action,
		result.PayloadSHA256, result.ResultID)
}

func TestWorkerGuard_RejectsFutureGenerationTaskAndResult(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-future", "task-future")
	req.FencingToken = f.generation + 1
	req.Proof = f.signWith("task", req.FencingToken, req.EstablishmentSequence, req.HeartbeatSequence,
		req.DispatchID, req.TaskID, req.OperationID, req.ResourceName, req.Action, req.PayloadSHA256, "")
	if err := f.guard.ValidateRequest(&req); err != ErrStaleToken {
		t.Fatalf("future task: expected ErrStaleToken, got %v", err)
	}
	result := f.result(req, "result-future")
	if err := f.guard.ValidateResult(&result); err != ErrStaleToken {
		t.Fatalf("future result: expected ErrStaleToken, got %v", err)
	}
}

func TestWorkerGuard_RejectsStaleGenerationTaskAndResult(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-stale", "task-stale")
	req.FencingToken = f.generation - 1
	if err := f.guard.ValidateRequest(&req); err != ErrStaleToken {
		t.Fatalf("stale task: expected ErrStaleToken, got %v", err)
	}
	result := f.result(req, "result-stale")
	if err := f.guard.ValidateResult(&result); err != ErrStaleToken {
		t.Fatalf("stale result: expected ErrStaleToken, got %v", err)
	}
}

func TestWorkerGuard_RejectsUnknownCoordinator(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-unknown", "task-unknown")
	req.CoordinatorID = "leader-b"
	req.Proof = f.sign("task", req.DispatchID, req.TaskID, req.OperationID, req.ResourceName, req.Action, req.PayloadSHA256, "")
	if err := f.guard.ValidateRequest(&req); err != ErrUnknownCoordinator {
		t.Fatalf("expected ErrUnknownCoordinator, got %v", err)
	}
}

func TestWorkerGuard_RejectsSameGenerationDifferentCoordinatorInstance(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-instance", "task-instance")
	req.CoordinatorInstance = "coord-instance-b"
	req.Proof = f.sign("task", req.DispatchID, req.TaskID, req.OperationID, req.ResourceName, req.Action, req.PayloadSHA256, "")
	if err := f.guard.ValidateRequest(&req); err != ErrUnknownCoordinator {
		t.Fatalf("expected ErrUnknownCoordinator, got %v", err)
	}

	est := f.establishRequest(2)
	est.CoordinatorInstance = "coord-instance-b"
	signEstablish(t, f, &est)
	if _, err := f.guard.Establish(est); err != ErrUnknownCoordinator {
		t.Fatalf("same generation different coordinator instance: expected ErrUnknownCoordinator, got %v", err)
	}
}

func TestWorkerGuard_AuthenticatedEstablishmentRequiresFutureGeneration(t *testing.T) {
	f := newGuardFixture(t)
	f.generation = 2
	f.establish(t)
	f.estSeq = 2
	req := f.establishRequest(2)
	req.Generation = 1
	signEstablish(t, f, &req)
	if _, err := f.guard.Establish(req); err != ErrStaleToken {
		t.Fatalf("expected ErrStaleToken, got %v", err)
	}
	id, generation := f.guard.CurrentGeneration()
	if id != f.identity.CoordinatorID || generation != f.generation {
		t.Fatalf("generation changed on rejected establishment: %s/%d", id, generation)
	}
}

func TestWorkerGuard_EstablishmentReplayIsIdempotent(t *testing.T) {
	f := newGuardFixture(t)
	req := f.establishRequest(1)
	signEstablish(t, f, &req)
	first, err := f.guard.Establish(req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.guard.Establish(req)
	if err != nil {
		t.Fatalf("exact establishment replay rejected: %v", err)
	}
	if first.Generation != second.Generation || first.EstablishmentSequence != second.EstablishmentSequence {
		t.Fatalf("replay response differs: %+v vs %+v", first, second)
	}
}

func TestWorkerGuard_EstablishmentSequenceReuseConflict(t *testing.T) {
	f := newGuardFixture(t)
	req := f.establishRequest(1)
	signEstablish(t, f, &req)
	if _, err := f.guard.Establish(req); err != nil {
		t.Fatal(err)
	}
	conflict := req
	conflict.HeartbeatSequence++
	signEstablish(t, f, &conflict)
	if _, err := f.guard.Establish(conflict); err != ErrReplay {
		t.Fatalf("expected ErrReplay, got %v", err)
	}
}

func TestWorkerGuard_OldCoordinatorHeartbeatCannotRefresh(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	old := WorkerHeartbeatRequest{
		WorkerFenceIdentity:   f.identity,
		KeyID:                 f.key.ID(),
		Generation:            f.generation - 1,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat + 1,
	}
	old.Proof = f.sign("heartbeat", "", "", "", "", "", "", "")
	if _, err := f.guard.Heartbeat(old); err != ErrStaleToken {
		t.Fatalf("expected ErrStaleToken, got %v", err)
	}
	if !f.guard.IsCoordinatorAlive() {
		t.Fatal("old heartbeat should not refresh or alter current liveness")
	}
}

func TestWorkerGuard_TaskDispatchReplayReturnsCachedResult(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-replay", "task-replay")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	if err := f.guard.MarkTaskStarted(req.DispatchID); err != nil {
		t.Fatal(err)
	}
	result := f.result(req, "result-replay")
	if _, disposition, err := f.guard.CompleteTask(&result); err != nil || disposition != WorkerResultAccepted {
		t.Fatalf("complete: disposition=%s err=%v", disposition, err)
	}
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatalf("same-fingerprint replay should return cached result, got %v", err)
	}
}

func TestWorkerGuard_TaskDispatchFingerprintConflict(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-conflict", "task-conflict")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	conflict := req
	conflict.PayloadSHA256 = "different-payload"
	conflict.Proof = f.signWith("task", conflict.FencingToken, conflict.EstablishmentSequence, conflict.HeartbeatSequence,
		conflict.DispatchID, conflict.TaskID, conflict.OperationID, conflict.ResourceName, conflict.Action, conflict.PayloadSHA256, "")
	if _, err := f.guard.AcquireTask(context.Background(), &conflict); err != ErrReplay {
		t.Fatalf("expected ErrReplay, got %v", err)
	}
}

func TestWorkerGuard_ResultRequiresExactTaskIdentity(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-exact", "task-exact")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	result := f.result(req, "result-exact")
	result.TaskID = "other-task"
	result.Proof = f.signResult(result)
	if _, _, err := f.guard.CompleteTask(&result); err != ErrTaskConflict {
		t.Fatalf("expected ErrTaskConflict, got %v", err)
	}
}

func TestWorkerGuard_FailedEstablishmentLeavesStateUnchanged(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	beforeID, beforeGeneration := f.guard.CurrentGeneration()
	beforeEst, beforeHeartbeat := f.guard.HeartbeatSequences()
	req := f.establishRequest(9)
	req.Generation = 2
	req.CoordinatorInstance = "bad-instance"
	req.Proof = "00"
	if _, err := f.guard.Establish(req); err == nil {
		t.Fatal("failed establishment was accepted")
	}
	afterID, afterGeneration := f.guard.CurrentGeneration()
	afterEst, afterHeartbeat := f.guard.HeartbeatSequences()
	if beforeID != afterID || beforeGeneration != afterGeneration || beforeEst != afterEst || beforeHeartbeat != afterHeartbeat {
		t.Fatalf("failed establishment mutated state: before=%s/%d %d/%d after=%s/%d %d/%d",
			beforeID, beforeGeneration, beforeEst, beforeHeartbeat, afterID, afterGeneration, afterEst, afterHeartbeat)
	}
}

func TestWorkerGuard_OldSetCoordinatorCannotBypassAuth(t *testing.T) {
	f := newGuardFixture(t)
	if err := f.guard.SetCoordinator("leader-a", 100); err != ErrAuthenticationRequired {
		t.Fatalf("expected ErrAuthenticationRequired, got %v", err)
	}
	if _, generation := f.guard.CurrentGeneration(); generation != 0 {
		t.Fatalf("SetCoordinator changed generation to %d", generation)
	}
}
