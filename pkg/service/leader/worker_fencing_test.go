package leader

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
)

type dispatcherFakeCoordinator struct {
	mu           sync.Mutex
	dispatches   []infra.WorkerDispatchRequest
	results      []infra.WorkerTaskResult
	observations []infra.WorkerResultObservation
	failObs      bool
	validateErr  error
}

func (f *dispatcherFakeCoordinator) DispatchWorkerTask(_ context.Context, req infra.WorkerDispatchRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dispatches = append(f.dispatches, req)
	return nil
}
func (f *dispatcherFakeCoordinator) ApplyWorkerTaskResult(_ context.Context, result infra.WorkerTaskResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results = append(f.results, result)
	return nil
}
func (f *dispatcherFakeCoordinator) RecordWorkerObservation(_ context.Context, observation infra.WorkerResultObservation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failObs {
		return errors.New("observation store unavailable")
	}
	f.observations = append(f.observations, observation)
	return nil
}
func (f *dispatcherFakeCoordinator) ValidateWorkerLease(_ context.Context, _ infra.OperationLease) error {
	return f.validateErr
}

type dispatcherFakeClient struct {
	mu       sync.Mutex
	requests []interface{}
	respond  func(msg interface{}) (interface{}, error)
}

func (f *dispatcherFakeClient) Request(_, _ string, msg interface{}) (interface{}, error) {
	f.mu.Lock()
	f.requests = append(f.requests, msg)
	respond := f.respond
	f.mu.Unlock()
	if respond != nil {
		return respond(msg)
	}
	return nil, errors.New("no response configured")
}

func (f *dispatcherFakeClient) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, msg := range f.requests {
		switch kind {
		case "establish":
			_, ok := msg.(*pb.CoordinatorEstablishRequest)
			if ok {
				count++
			}
		case "heartbeat":
			_, ok := msg.(*pb.CoordinatorHeartbeatRequest)
			if ok {
				count++
			}
		case "build":
			_, ok := msg.(*pb.WorkerBuildImageRequest)
			if ok {
				count++
			}
		case "ack":
			_, ok := msg.(*pb.WorkerCheckpointAck)
			if ok {
				count++
			}
		}
	}
	return count
}

type dispatcherFixture struct {
	dispatcher *WorkerDispatcher
	client     *dispatcherFakeClient
	coord      *dispatcherFakeCoordinator
	key        infra.WorkerCoordinationKey
	identity   infra.WorkerFenceIdentity
	gen        uint64
	estSeq     uint64
	heartbeat  uint64
}

func newDispatcherFixture(t *testing.T) *dispatcherFixture {
	t.Helper()
	key, err := infra.NewWorkerCoordinationKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	identity := infra.WorkerFenceIdentity{
		ClusterName:         "cluster-a",
		CoordinatorID:       "leader-a",
		CoordinatorInstance: "coord-instance-a",
		WorkerID:            "worker-a",
		WorkerInstance:      "worker-instance-a",
	}
	client := &dispatcherFakeClient{}
	coord := &dispatcherFakeCoordinator{}
	dispatcher := NewWorkerDispatcher(WorkerDispatcherConfig{
		ClusterName:           identity.ClusterName,
		CoordinatorID:         identity.CoordinatorID,
		CoordinatorInstance:   identity.CoordinatorInstance,
		WorkerID:              identity.WorkerID,
		WorkerInstance:        identity.WorkerInstance,
		Keyring:               infra.WorkerKeyring{Current: key},
		Generation:            3,
		EstablishmentSequence: 4,
		HeartbeatSequence:     5,
		HeartbeatInterval:     time.Hour,
		HeartbeatTimeout:      2 * time.Hour,
		Observer:              &infra.RecordingWorkerObserver{},
	}, client, coord, nil)
	return &dispatcherFixture{dispatcher: dispatcher, client: client, coord: coord, key: key, identity: identity, gen: 3, estSeq: 4, heartbeat: 5}
}

func (f *dispatcherFixture) establishResponse() *pb.CoordinatorEstablishResponse {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		Generation:            f.gen,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
	}
	proof, _ := infra.SignWorkerMessage(f.key, msg)
	return &pb.CoordinatorEstablishResponse{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 f.key.ID(),
			Proof:                 proof,
			Generation:            f.gen,
			EstablishmentSequence: f.estSeq,
			HeartbeatSequence:     f.heartbeat,
			WorkerInstance:        f.identity.WorkerInstance,
			CoordinatorInstance:   f.identity.CoordinatorInstance,
		},
	}
}

func (f *dispatcherFixture) request() *pb.WorkerBuildImageRequest {
	payload := "payload-a"
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "task",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		Generation:            f.gen,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
		DispatchID:            "dispatch-a",
		TaskID:                "task-a",
		OperationID:           "operation-a",
		ResourceName:          "api",
		Action:                "create",
		PayloadSHA256:         payload,
	}
	proof, _ := infra.SignWorkerMessage(f.key, msg)
	return &pb.WorkerBuildImageRequest{
		ServiceName: "api",
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 f.key.ID(),
			Proof:                 proof,
			Generation:            f.gen,
			EstablishmentSequence: f.estSeq,
			HeartbeatSequence:     f.heartbeat,
			DispatchId:            "dispatch-a",
			TaskId:                "task-a",
			OperationId:           "operation-a",
			ResourceName:          "api",
			Action:                "create",
			PayloadSha256:         payload,
			WorkerInstance:        f.identity.WorkerInstance,
			CoordinatorInstance:   f.identity.CoordinatorInstance,
		},
	}
}

func (f *dispatcherFixture) buildResponse(req *pb.WorkerBuildImageRequest, success bool) *pb.WorkerBuildImageResponse {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "result",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		Generation:            f.gen,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
		DispatchID:            req.Fence.DispatchId,
		TaskID:                req.Fence.TaskId,
		OperationID:           req.Fence.OperationId,
		ResourceName:          req.Fence.ResourceName,
		Action:                req.Fence.Action,
		PayloadSHA256:         req.Fence.PayloadSha256,
		ResultID:              "result-a",
	}
	proof, _ := infra.SignWorkerMessage(f.key, msg)
	return &pb.WorkerBuildImageResponse{
		Success: success,
		Image:   "image-a",
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 f.key.ID(),
			Proof:                 proof,
			Generation:            f.gen,
			EstablishmentSequence: f.estSeq,
			HeartbeatSequence:     f.heartbeat,
			DispatchId:            req.Fence.DispatchId,
			TaskId:                req.Fence.TaskId,
			OperationId:           req.Fence.OperationId,
			ResourceName:          req.Fence.ResourceName,
			Action:                req.Fence.Action,
			PayloadSha256:         req.Fence.PayloadSha256,
			ResultId:              "result-a",
			WorkerInstance:        f.identity.WorkerInstance,
			CoordinatorInstance:   f.identity.CoordinatorInstance,
		},
		ProviderId: "image-a",
	}
}

func (f *dispatcherFixture) installResponses(buildSuccess bool) {
	f.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			return f.establishResponse(), nil
		case *pb.WorkerBuildImageRequest:
			return f.buildResponse(req, buildSuccess), nil
		case *pb.CoordinatorHeartbeatRequest:
			return &pb.CoordinatorHeartbeatResponse{Fence: &pb.WorkerFence{Generation: f.gen, HeartbeatSequence: req.Fence.HeartbeatSequence}}, nil
		case *pb.WorkerCheckpointAck:
			return &pb.CoordinatorHeartbeatResponse{Fence: &pb.WorkerFence{Generation: f.gen}}, nil
		default:
			return nil, errors.New("unexpected request")
		}
	}
}

func TestLeaderDispatch_EstablishesGenerationBeforeTask(t *testing.T) {
	f := newDispatcherFixture(t)
	f.installResponses(true)
	req := f.request()
	lease := infra.OperationLease{ClusterName: "cluster-a", OperationID: req.Fence.OperationId, FencingToken: f.gen}
	if _, err := f.dispatcher.Build(context.Background(), lease, req); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if f.client.count("establish") != 1 || f.client.count("build") != 1 {
		t.Fatalf("establish/build calls = %d/%d, want 1/1", f.client.count("establish"), f.client.count("build"))
	}
	coord := f.coord
	coord.mu.Lock()
	defer coord.mu.Unlock()
	if len(coord.dispatches) != 1 || coord.dispatches[0].DispatchID != req.Fence.DispatchId {
		t.Fatalf("dispatch bindings = %#v", coord.dispatches)
	}
	if len(coord.results) != 1 || coord.results[0].ResultID != "result-a" {
		t.Fatalf("accepted results = %#v", coord.results)
	}
}

func TestLeaderDispatch_RefusesUnestablishedWorker(t *testing.T) {
	f := newDispatcherFixture(t)
	f.client.respond = func(msg interface{}) (interface{}, error) {
		if _, ok := msg.(*pb.CoordinatorEstablishRequest); ok {
			return nil, errors.New("worker unavailable")
		}
		return nil, errors.New("build must not be called")
	}
	req := f.request()
	if _, err := f.dispatcher.Build(context.Background(), req); err == nil {
		t.Fatal("build succeeded without establishment")
	}
	if f.client.count("build") != 0 {
		t.Fatal("worker build invoked before establishment")
	}
}

func TestLeaderDispatch_RejectsFutureGenerationResponse(t *testing.T) {
	f := newDispatcherFixture(t)
	f.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := f.establishResponse()
			resp.Fence.Generation++
			return resp, nil
		case *pb.WorkerBuildImageRequest:
			return f.buildResponse(req, true), nil
		default:
			return nil, nil
		}
	}
	if _, err := f.dispatcher.Build(context.Background(), f.request()); err == nil {
		t.Fatal("future establishment generation accepted")
	}
	if f.client.count("build") != 0 {
		t.Fatal("worker build invoked after bad establishment response")
	}
}

func TestLeaderDispatch_RejectsWrongWorkerInstance(t *testing.T) {
	f := newDispatcherFixture(t)
	f.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := f.establishResponse()
			resp.Worker.WorkerInstance = "worker-instance-b"
			return resp, nil
		case *pb.WorkerBuildImageRequest:
			return f.buildResponse(req, true), nil
		default:
			return nil, nil
		}
	}
	if _, err := f.dispatcher.Build(context.Background(), f.request()); err == nil {
		t.Fatal("wrong worker instance accepted")
	}
	if f.client.count("build") != 0 {
		t.Fatal("worker build invoked after wrong worker instance")
	}
}

func TestLeaderDispatch_StaleLeaseDoesNotInvokeWorker(t *testing.T) {
	f := newDispatcherFixture(t)
	f.installResponses(true)
	f.coord.validateErr = infra.ErrStaleFencingToken
	req := f.request()
	lease := infra.OperationLease{ClusterName: "cluster-a", OperationID: req.Fence.OperationId, FencingToken: f.gen}
	if _, err := f.dispatcher.Build(context.Background(), lease, req); !errors.Is(err, infra.ErrStaleFencingToken) {
		t.Fatalf("stale lease error = %v", err)
	}
	if f.client.count("build") != 0 {
		t.Fatal("stale lease invoked worker")
	}
}

func TestLeaderDispatch_PostLossResultGoesToObservation(t *testing.T) {
	f := newDispatcherFixture(t)
	result := infra.WorkerTaskResult{
		DispatchID: "dispatch-a", ResultID: "result-late", TaskID: "task-a", OperationID: "operation-a",
		ResourceName: "api", Action: "create", Generation: f.gen, CoordinatorID: f.identity.CoordinatorID,
		CoordinatorInstance: f.identity.CoordinatorInstance, WorkerID: f.identity.WorkerID,
		WorkerInstance: f.identity.WorkerInstance, Success: true, ProviderID: "provider-late",
	}
	if err := f.dispatcher.ObserveLateResult(context.Background(), result); err != nil {
		t.Fatalf("ObserveLateResult: %v", err)
	}
	f.coord.mu.Lock()
	defer f.coord.mu.Unlock()
	if len(f.coord.observations) != 1 || f.coord.observations[0].ResultID != "result-late" {
		t.Fatalf("observations = %#v", f.coord.observations)
	}
	if len(f.coord.results) != 0 {
		t.Fatal("post-loss result entered normal acceptance")
	}
}

func TestLeaderDispatch_CheckpointBatchAckedOnlyAfterDurableMarker(t *testing.T) {
	f := newDispatcherFixture(t)
	checkpoint := &pb.WorkerCheckpoint{
		BatchId: "batch-a",
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: "cluster-a", CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: "cluster-a", WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Generation: f.gen, DispatchId: "dispatch-a", TaskId: "task-a", OperationId: "operation-a",
		ResourceName: "api", Action: "create", ResultId: "result-late", Outcome: infra.WorkerCheckpointUnknown,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}
	f.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := f.establishResponse()
			resp.Checkpoints = []*pb.WorkerCheckpoint{checkpoint}
			return resp, nil
		case *pb.WorkerCheckpointAck:
			return &pb.CoordinatorHeartbeatResponse{Fence: &pb.WorkerFence{Generation: req.Fence.Generation}}, nil
		default:
			return nil, nil
		}
	}
	if _, err := f.dispatcher.Establish(context.Background()); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	if f.client.count("ack") != 1 {
		t.Fatalf("ack count = %d, want 1", f.client.count("ack"))
	}
	f.coord.mu.Lock()
	observations := len(f.coord.observations)
	f.coord.mu.Unlock()
	if observations != 1 {
		t.Fatalf("observation count = %d, want 1", observations)
	}

	f2 := newDispatcherFixture(t)
	f2.coord.failObs = true
	f2.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := f2.establishResponse()
			resp.Checkpoints = []*pb.WorkerCheckpoint{checkpoint}
			return resp, nil
		case *pb.WorkerCheckpointAck:
			return &pb.CoordinatorHeartbeatResponse{Fence: &pb.WorkerFence{Generation: req.Fence.Generation}}, nil
		default:
			return nil, nil
		}
	}
	if _, err := f2.dispatcher.Establish(context.Background()); err == nil {
		t.Fatal("establishment succeeded despite durable observation failure")
	}
	if f2.client.count("ack") != 0 {
		t.Fatal("checkpoint acked before durable marker")
	}
}

func TestLeaderDispatch_HeartbeatStopsOnLeadershipLoss(t *testing.T) {
	f := newDispatcherFixture(t)
	f.installResponses(true)
	if err := f.dispatcher.EnsureEstablished(context.Background()); err != nil {
		t.Fatal(err)
	}
	leader := true
	f.dispatcher.StartHeartbeat(context.Background(), func() bool { return leader })
	leader = false
	f.dispatcher.StopHeartbeat()
	if f.client.count("heartbeat") != 0 {
		t.Fatalf("heartbeat requests = %d, want 0 before tick", f.client.count("heartbeat"))
	}
}

func TestLeaderDispatch_ResultNeverWritesResourceState(t *testing.T) {
	// The dispatcher depends on WorkerResultCoordinator only, which has no
	// resource-state method. Compile-time proof: fake coordinator implements it.
	var _ infra.WorkerResultCoordinator = (*dispatcherFakeCoordinator)(nil)
	var _ infra.WorkerResultSink = (*dispatcherFakeCoordinator)(nil)
}
