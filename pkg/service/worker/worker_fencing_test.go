package worker

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type countingCompute struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	release chan struct{}
	image   string
	err     error
}

func (c *countingCompute) GetProvider() compCtrl.Provider                       { return compCtrl.ProviderTest }
func (c *countingCompute) CreateNetwork(context.Context, string) error          { return nil }
func (c *countingCompute) RemoveNetwork(context.Context, string) error          { return nil }
func (c *countingCompute) ConnectNetwork(context.Context, string, string) error { return nil }
func (c *countingCompute) BuildImage(ctx context.Context, _ *compute.Node) (string, error) {
	c.mu.Lock()
	c.calls++
	started := c.started
	release := c.release
	c.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return c.image, c.err
}
func (c *countingCompute) CreateNode(context.Context, *compute.Node) (string, error) {
	return "", nil
}
func (c *countingCompute) StartNode(context.Context, *compute.Node) error { return nil }
func (c *countingCompute) ListNodes(context.Context) ([]*compute.Node, error) {
	return nil, nil
}
func (c *countingCompute) StopNode(context.Context, *compute.Node) error   { return nil }
func (c *countingCompute) RemoveNode(context.Context, *compute.Node) error { return nil }
func (c *countingCompute) NodeStatus(context.Context, *compute.Node) (compute.Status, error) {
	return compute.Ready, nil
}
func (c *countingCompute) InspectNode(context.Context, *compute.Node) (*compute.Node, error) {
	return nil, nil
}
func (c *countingCompute) WaitForExit(context.Context, *compute.Node) (int64, error) {
	return 0, nil
}

func (c *countingCompute) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type workerActorFixture struct {
	worker   *WorkerService
	compute  *countingCompute
	keyring  infra.WorkerKeyring
	key      infra.WorkerCoordinationKey
	identity infra.WorkerFenceIdentity
	gen      uint64
	estSeq   uint64
	heartSeq uint64
}

func newWorkerActorFixture(t *testing.T) *workerActorFixture {
	t.Helper()
	key, err := infra.NewWorkerCoordinationKey(bytesOf(50, 32))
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
	compute := &countingCompute{image: "image-a"}
	ctrl := compCtrl.ComputeController(compute)
	worker, err := NewWorker(context.Background(), WorkerArgs{
		Conf:                  &model.WorkerConfig{Name: identity.WorkerID, ClusterName: identity.ClusterName},
		Stub:                  &ctrl,
		Keyring:               infra.WorkerKeyring{Current: key},
		AllowedCoordinatorIDs: []string{identity.CoordinatorID},
		WorkerInstanceID:      identity.WorkerInstance,
		HeartbeatTimeout:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &workerActorFixture{worker: worker, compute: compute, keyring: infra.WorkerKeyring{Current: key}, key: key, identity: identity, gen: 1, estSeq: 1, heartSeq: 1}
}

func bytesOf(seed byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = seed + byte(i)
	}
	return out
}

func (f *workerActorFixture) fence(kind, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) *pb.WorkerFence {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           kind,
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		Generation:            f.gen,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartSeq,
		DispatchID:            dispatchID,
		TaskID:                taskID,
		OperationID:           operationID,
		ResourceName:          resourceName,
		Action:                action,
		PayloadSHA256:         payloadSHA,
		ResultID:              resultID,
	}
	proof, _ := infra.SignWorkerMessage(f.key, msg)
	return &pb.WorkerFence{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		KeyId:                 f.key.ID(),
		Proof:                 proof,
		Generation:            f.gen,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartSeq,
		DispatchId:            dispatchID,
		TaskId:                taskID,
		OperationId:           operationID,
		ResourceName:          resourceName,
		Action:                action,
		PayloadSha256:         payloadSHA,
		ResultId:              resultID,
		WorkerInstance:        f.identity.WorkerInstance,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
	}
}

func (f *workerActorFixture) establish() *pb.CoordinatorEstablishResponse {
	resp, _ := f.worker.HandleMessage(&pb.CoordinatorEstablishRequest{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: f.fence("establish", "", "", "", "", "", "", ""),
	}).(*pb.CoordinatorEstablishResponse)
	return resp
}

func (f *workerActorFixture) buildRequest() *pb.WorkerBuildImageRequest {
	payload := buildPayloadSHA256("api", "Dockerfile", "/workspace", "prod", map[string]string{"B": "2", "A": "1"})
	return &pb.WorkerBuildImageRequest{
		ServiceName: "api",
		Dockerfile:  "Dockerfile",
		ContextPath: "/workspace",
		Target:      "prod",
		BuildArgs:   map[string]string{"B": "2", "A": "1"},
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: f.fence("task", "dispatch-a", "task-a", "operation-a", "api", "create", payload, ""),
	}
}

func TestWorker_RejectsBareBuildImageRequest(t *testing.T) {
	f := newWorkerActorFixture(t)
	resp := f.worker.HandleMessage(&pb.BuildImageRequest{ServiceName: "api"}).(*pb.BuildImageResponse)
	if resp.Success || !strings.Contains(resp.Error, fencedRequestRequired) {
		t.Fatalf("bare build response = %#v", resp)
	}
	if f.compute.Calls() != 0 {
		t.Fatal("bare build reached compute controller")
	}
}

func TestWorker_RejectsFencedBuildFromUnknownCoordinator(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	req := f.buildRequest()
	req.Coordinator.CoordinatorId = "leader-b"
	resp := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if resp.Success || resp.Error == "" {
		t.Fatalf("unknown coordinator accepted: %#v", resp)
	}
	if f.compute.Calls() != 0 {
		t.Fatal("unknown coordinator reached compute controller")
	}
}

func TestWorker_RejectsFencedBuildWithFutureGeneration(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	req := f.buildRequest()
	f.gen = 2
	req.Fence = f.fence("task", req.Fence.DispatchId, req.Fence.TaskId, req.Fence.OperationId,
		req.Fence.ResourceName, req.Fence.Action, req.Fence.PayloadSha256, "")
	f.gen = 1
	resp := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if resp.Success || !strings.Contains(resp.Error, infra.ErrStaleToken.Error()) {
		t.Fatalf("future generation accepted: %#v", resp)
	}
	if f.compute.Calls() != 0 {
		t.Fatal("future generation reached compute controller")
	}
}

func TestWorker_AcceptsBuildOnlyAfterAuthenticatedEstablishment(t *testing.T) {
	f := newWorkerActorFixture(t)
	req := f.buildRequest()
	before := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if before.Success {
		t.Fatal("unestablished build accepted")
	}
	if f.compute.Calls() != 0 {
		t.Fatal("unestablished build reached compute controller")
	}
	est := f.establish()
	if est.Fence == nil || est.Fence.Generation != 1 {
		t.Fatalf("establishment response = %#v", est)
	}
	after := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if !after.Success || after.Image != "image-a" {
		t.Fatalf("established build failed: %#v", after)
	}
	if f.compute.Calls() != 1 {
		t.Fatalf("compute calls = %d, want 1", f.compute.Calls())
	}
}

func TestWorker_CoordinatorLossCancelsBuildContext(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	f.compute.started = make(chan struct{})
	f.compute.release = make(chan struct{})
	req := f.buildRequest()
	done := make(chan *pb.WorkerBuildImageResponse, 1)
	go func() {
		done <- f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	}()
	<-f.compute.started
	f.worker.guard.CheckCoordinatorHealthAt(time.Now().Add(31 * time.Second))
	select {
	case resp := <-done:
		if resp.Success {
			t.Fatal("canceled build reported success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("build context was not canceled on coordinator loss")
	}
	checkpoints := f.worker.guard.DrainCheckpoints()
	if len(checkpoints) != 1 || len(checkpoints[0].Checkpoints) != 1 {
		t.Fatalf("checkpoints = %#v", checkpoints)
	}
	if checkpoints[0].Checkpoints[0].Outcome != infra.WorkerCheckpointUnknown {
		t.Fatalf("running task checkpoint = %s, want unknown", checkpoints[0].Checkpoints[0].Outcome)
	}
}

func TestWorker_BuildResultCarriesExactBinding(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	req := f.buildRequest()
	resp := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if !resp.Success || resp.Fence == nil {
		t.Fatalf("build response = %#v", resp)
	}
	checks := []struct {
		field string
		got   string
		want  string
	}{
		{"dispatch", resp.Fence.DispatchId, req.Fence.DispatchId},
		{"task", resp.Fence.TaskId, req.Fence.TaskId},
		{"operation", resp.Fence.OperationId, req.Fence.OperationId},
		{"resource", resp.Fence.ResourceName, req.Fence.ResourceName},
		{"action", resp.Fence.Action, req.Fence.Action},
		{"worker", resp.Fence.WorkerInstance, req.Fence.WorkerInstance},
		{"coord", resp.Fence.CoordinatorInstance, req.Fence.CoordinatorInstance},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Fatalf("%s binding = %q, want %q", check.field, check.got, check.want)
		}
	}
	if resp.Fence.ResultId == "" {
		t.Fatal("result ID must be non-empty")
	}
	if resp.Fence.Generation != req.Fence.Generation || resp.Fence.PayloadSha256 != req.Fence.PayloadSha256 {
		t.Fatalf("generation/payload binding mismatch: %#v", resp.Fence)
	}
	if err := f.worker.guard.ValidateResult(&infra.TaskResult{
		TaskID: resp.Fence.TaskId, OperationID: resp.Fence.OperationId, ResourceName: resp.Fence.ResourceName,
		Action: resp.Fence.Action, FencingToken: resp.Fence.Generation, DispatchID: resp.Fence.DispatchId,
		ResultID: resp.Fence.ResultId, CoordinatorID: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		WorkerID: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance, KeyID: resp.Fence.KeyId,
		Proof: resp.Fence.Proof, PayloadSHA256: resp.Fence.PayloadSha256,
		EstablishmentSequence: resp.Fence.EstablishmentSequence, HeartbeatSequence: resp.Fence.HeartbeatSequence,
		Success: true, ProviderID: "image-a",
	}); err != nil {
		t.Fatalf("result proof does not validate: %v", err)
	}
}

func TestWorker_PostLossResultNotAccepted(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	req := f.buildRequest()
	f.worker.guard.CheckCoordinatorHealthAt(time.Now().Add(31 * time.Second))
	resp := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if resp.Success {
		t.Fatal("post-loss build accepted")
	}
	if f.compute.Calls() != 0 {
		t.Fatal("post-loss build reached compute controller")
	}
}

func TestWorker_FencingFailuresDoNotInvokeComputeController(t *testing.T) {
	tests := map[string]func(*workerActorFixture, *pb.WorkerBuildImageRequest){
		"bare": func(f *workerActorFixture, _ *pb.WorkerBuildImageRequest) {
			f.worker.HandleMessage(&pb.BuildImageRequest{ServiceName: "api"})
		},
		"unestablished": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.worker.HandleMessage(req)
		},
		"unknown coordinator": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.establish()
			req.Coordinator.CoordinatorId = "leader-b"
			f.worker.HandleMessage(req)
		},
		"wrong worker instance": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.establish()
			req.Worker.WorkerInstance = "worker-instance-b"
			f.worker.HandleMessage(req)
		},
		"bad payload": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.establish()
			req.BuildArgs = map[string]string{"changed": "payload"}
			f.worker.HandleMessage(req)
		},
		"stale generation": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.establish()
			req.Fence.Generation--
			f.worker.HandleMessage(req)
		},
		"future generation": func(f *workerActorFixture, req *pb.WorkerBuildImageRequest) {
			f.establish()
			req.Fence.Generation++
			f.worker.HandleMessage(req)
		},
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			f := newWorkerActorFixture(t)
			run(f, f.buildRequest())
			if f.compute.Calls() != 0 {
				t.Fatalf("%s reached compute controller %d times", name, f.compute.Calls())
			}
		})
	}
}

func TestWorker_CheckpointDeliveredOnNextEstablishment(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	f.compute.started = make(chan struct{})
	f.compute.release = make(chan struct{})
	req := f.buildRequest()
	done := make(chan *pb.WorkerBuildImageResponse, 1)
	go func() {
		done <- f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	}()
	<-f.compute.started
	f.worker.guard.CheckCoordinatorHealthAt(time.Now().Add(31 * time.Second))
	<-done

	f.gen = 2
	f.estSeq = 2
	f.heartSeq = 2
	est := f.establish()
	if len(est.Checkpoints) != 1 {
		t.Fatalf("checkpoint batch not delivered on establishment: %#v", est.Checkpoints)
	}
	batchID := est.Checkpoints[0].BatchId
	ackFence := f.fence("checkpoint_ack", "", "", "", "", "", "", batchID)
	ack := &pb.WorkerCheckpointAck{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence:   ackFence,
		BatchId: batchID,
	}
	ackResp := f.worker.HandleMessage(ack).(*pb.CoordinatorHeartbeatResponse)
	if ackResp.Fence == nil {
		t.Fatalf("ack failed: %#v", ackResp)
	}
	if got := f.worker.guard.DrainCheckpoints(); len(got) != 0 {
		t.Fatalf("acked checkpoint remained pending: %#v", got)
	}
	if ackResp2 := f.worker.HandleMessage(ack).(*pb.CoordinatorHeartbeatResponse); ackResp2.Fence == nil {
		t.Fatal("duplicate ack should be idempotent")
	}
}
