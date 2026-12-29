package leader

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

type buildCoordinatorFake struct {
	mu           sync.Mutex
	operation    *model.Operation
	dispatches   []infra.WorkerDispatchRequest
	results      []infra.WorkerTaskResult
	observations []infra.WorkerResultObservation
}

func (f *buildCoordinatorFake) Submit(context.Context, *model.Operation) (*infra.SubmittedOperation, error) {
	return nil, errors.New("not implemented")
}
func (f *buildCoordinatorFake) Acquire(context.Context, string, string) (*infra.OperationLease, error) {
	return nil, errors.New("not implemented")
}
func (f *buildCoordinatorFake) Start(context.Context, infra.OperationLease) error { return nil }
func (f *buildCoordinatorFake) Validate(context.Context, infra.OperationLease) error {
	return nil
}
func (f *buildCoordinatorFake) UpdateTask(context.Context, infra.OperationLease, string, model.TaskStatus, string, string) error {
	return nil
}
func (f *buildCoordinatorFake) Complete(context.Context, infra.OperationLease, model.OpStatus, string) error {
	return nil
}
func (f *buildCoordinatorFake) Clear(context.Context, infra.OperationLease) error { return nil }
func (f *buildCoordinatorFake) DispatchWorkerTask(_ context.Context, req infra.WorkerDispatchRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dispatches = append(f.dispatches, req)
	return nil
}
func (f *buildCoordinatorFake) ApplyWorkerTaskResult(_ context.Context, result infra.WorkerTaskResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results = append(f.results, result)
	return nil
}
func (f *buildCoordinatorFake) RecordWorkerObservation(_ context.Context, observation infra.WorkerResultObservation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.observations = append(f.observations, observation)
	return nil
}
func (f *buildCoordinatorFake) CurrentFencingToken(string) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operation == nil {
		return 0
	}
	return f.operation.FencingToken
}
func (f *buildCoordinatorFake) GetOperation(id string) *model.Operation {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operation == nil || f.operation.ID != id {
		return nil
	}
	return f.operation.Clone()
}

func waitForWorkerCondition(t *testing.T, timeout time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(message)
}

func newLifecycleLeader(t *testing.T, leader *atomic.Bool, generation *atomic.Uint64) (*LeaderService, *dispatcherFixture) {
	t.Helper()
	fixture := newDispatcherFixture(t)
	fixture.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := fixture.establishResponse()
			resp.Fence.Generation = req.Fence.Generation
			resp.Fence.EstablishmentSequence = req.Fence.EstablishmentSequence
			resp.Fence.HeartbeatSequence = req.Fence.HeartbeatSequence
			resp.Fence.WorkerInstance = fixture.identity.WorkerInstance
			auth := infra.WorkerAuthMessage{
				ProtocolVersion:       infra.WorkerProtocolVersion,
				MessageKind:           "establish",
				ClusterName:           fixture.identity.ClusterName,
				CoordinatorID:         fixture.identity.CoordinatorID,
				CoordinatorInstance:   fixture.identity.CoordinatorInstance,
				WorkerID:              fixture.identity.WorkerID,
				WorkerInstance:        fixture.identity.WorkerInstance,
				KeyID:                 fixture.key.ID(),
				Generation:            req.Fence.Generation,
				EstablishmentSequence: req.Fence.EstablishmentSequence,
				HeartbeatSequence:     req.Fence.HeartbeatSequence,
			}
			proof, err := infra.SignWorkerMessage(fixture.key, auth)
			if err != nil {
				return nil, err
			}
			resp.Fence.KeyId = fixture.key.ID()
			resp.Fence.Proof = proof
			return resp, nil
		case *pb.CoordinatorHeartbeatRequest:
			return &pb.CoordinatorHeartbeatResponse{Fence: &pb.WorkerFence{
				Generation:        req.Fence.Generation,
				HeartbeatSequence: req.Fence.HeartbeatSequence,
			}}, nil
		default:
			return nil, errors.New("unexpected request")
		}
	}
	service := &LeaderService{
		ctx:                  context.Background(),
		conf:                 &model.LeaderConfig{Name: "leader-a", NodeID: "leader-a", ClusterName: "cluster-a"},
		workerDispatcher:     fixture.dispatcher,
		workerKeyring:        infra.WorkerKeyring{Current: fixture.key},
		workerLeaderCheck:    leader.Load,
		workerGenerationFn:   generation.Load,
		workerLeadershipPoll: time.Millisecond,
		workerGenerationPoll: time.Millisecond,
	}
	t.Cleanup(func() {
		service.stopWorkerLifecycleMonitor()
		service.stopWorkerCoordination()
	})
	return service, fixture
}

func TestWorkerCoordination_StartsStopsAndResumesAcrossLeadershipChanges(t *testing.T) {
	var leader atomic.Bool
	generation := atomic.Uint64{}
	generation.Store(3)
	service, fixture := newLifecycleLeader(t, &leader, &generation)

	service.startWorkerCoordination()
	waitForWorkerCondition(t, time.Second, func() bool {
		service.workerMu.Lock()
		defer service.workerMu.Unlock()
		return service.workerLifecycleDone != nil
	}, "leadership monitor did not start")
	if got := fixture.client.count("establish"); got != 0 {
		t.Fatalf("follower established worker generation %d times", got)
	}

	leader.Store(true)
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") == 1
	}, "promoted leader did not establish worker generation")
	waitForWorkerCondition(t, time.Second, func() bool {
		service.workerMu.Lock()
		defer service.workerMu.Unlock()
		return service.workerStop != nil
	}, "promoted leader did not start coordination loop")

	leader.Store(false)
	waitForWorkerCondition(t, time.Second, func() bool {
		service.workerMu.Lock()
		defer service.workerMu.Unlock()
		return service.workerStop == nil
	}, "leader loss did not stop coordination loop")
	waitForWorkerCondition(t, time.Second, func() bool {
		fixture.dispatcher.mu.Lock()
		defer fixture.dispatcher.mu.Unlock()
		return fixture.dispatcher.stopHeartbeat == nil
	}, "leader loss did not stop heartbeats")

	generation.Store(4)
	leader.Store(true)
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") == 2
	}, "reacquired leader did not re-establish worker coordination")
}

func TestWorkerCoordination_EstablishmentRetryRefreshesGeneration(t *testing.T) {
	var leader atomic.Bool
	leader.Store(true)
	generation := atomic.Uint64{}
	generation.Store(1)
	service, fixture := newLifecycleLeader(t, &leader, &generation)

	var calls atomic.Int32
	generations := make(chan uint64, 4)
	fixture.client.respond = func(msg interface{}) (interface{}, error) {
		req, ok := msg.(*pb.CoordinatorEstablishRequest)
		if !ok {
			return nil, errors.New("unexpected request")
		}
		generations <- req.Fence.Generation
		if calls.Add(1) == 1 {
			generation.Store(2)
			return nil, errors.New("worker unavailable")
		}
		resp := fixture.establishResponse()
		resp.Fence.Generation = req.Fence.Generation
		resp.Fence.EstablishmentSequence = req.Fence.EstablishmentSequence
		resp.Fence.HeartbeatSequence = req.Fence.HeartbeatSequence
		auth := infra.WorkerAuthMessage{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			MessageKind:           "establish",
			ClusterName:           fixture.identity.ClusterName,
			CoordinatorID:         fixture.identity.CoordinatorID,
			CoordinatorInstance:   fixture.identity.CoordinatorInstance,
			WorkerID:              fixture.identity.WorkerID,
			WorkerInstance:        fixture.identity.WorkerInstance,
			KeyID:                 fixture.key.ID(),
			Generation:            req.Fence.Generation,
			EstablishmentSequence: req.Fence.EstablishmentSequence,
			HeartbeatSequence:     req.Fence.HeartbeatSequence,
		}
		proof, err := infra.SignWorkerMessage(fixture.key, auth)
		if err != nil {
			return nil, err
		}
		resp.Fence.KeyId = fixture.key.ID()
		resp.Fence.Proof = proof
		return resp, nil
	}

	service.startWorkerCoordination()
	if got := <-generations; got != 1 {
		t.Fatalf("first establishment generation = %d, want 1", got)
	}
	if got := <-generations; got != 2 {
		t.Fatalf("retry establishment generation = %d, want refreshed generation 2", got)
	}
}

func TestWorkerCoordination_ReestablishesWhenGenerationAdvances(t *testing.T) {
	var leader atomic.Bool
	leader.Store(true)
	generation := atomic.Uint64{}
	generation.Store(5)
	service, fixture := newLifecycleLeader(t, &leader, &generation)

	service.startWorkerCoordination()
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") == 1
	}, "initial establishment did not complete")

	generation.Store(6)
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") >= 2
	}, "generation advance did not trigger re-establishment")
}

func TestWorkerCoordination_StopIsIdempotent(t *testing.T) {
	var leader atomic.Bool
	leader.Store(true)
	generation := atomic.Uint64{}
	generation.Store(1)
	service, fixture := newLifecycleLeader(t, &leader, &generation)
	service.startWorkerCoordination()
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") == 1
	}, "initial establishment did not complete")
	service.stopWorkerCoordination()
	service.stopWorkerCoordination()
}

func TestWorkerCoordination_ReacquiresSameGeneration(t *testing.T) {
	var leader atomic.Bool
	leader.Store(true)
	generation := atomic.Uint64{}
	generation.Store(3)
	service, fixture := newLifecycleLeader(t, &leader, &generation)

	service.startWorkerCoordination()
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") == 1
	}, "initial establishment did not complete")

	leader.Store(false)
	waitForWorkerCondition(t, time.Second, func() bool {
		service.workerMu.Lock()
		defer service.workerMu.Unlock()
		return service.workerStop == nil
	}, "leader loss did not stop coordination loop")

	leader.Store(true)
	waitForWorkerCondition(t, time.Second, func() bool {
		return fixture.client.count("establish") >= 2
	}, "reacquired leader did not re-establish the same generation")
}
