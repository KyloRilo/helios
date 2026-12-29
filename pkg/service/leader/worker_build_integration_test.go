package leader

import (
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func TestDelegateBuild_RecordsDispatchAssignmentWithRealCoordinator(t *testing.T) {
	fixture := newDispatcherFixture(t)
	fixture.installResponses(true)
	fixture.client.respond = func(msg interface{}) (interface{}, error) {
		switch req := msg.(type) {
		case *pb.CoordinatorEstablishRequest:
			resp := fixture.establishResponse()
			resp.Fence.Generation = req.Fence.Generation
			resp.Fence.EstablishmentSequence = req.Fence.EstablishmentSequence
			resp.Fence.HeartbeatSequence = req.Fence.HeartbeatSequence
			msg := infra.WorkerAuthMessage{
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
			proof, _ := infra.SignWorkerMessage(fixture.key, msg)
			resp.Fence.KeyId = fixture.key.ID()
			resp.Fence.Proof = proof
			return resp, nil
		case *pb.WorkerBuildImageRequest:
			resp := fixture.buildResponse(req, true)
			resp.Fence.Generation = req.Fence.Generation
			resp.Fence.EstablishmentSequence = req.Fence.EstablishmentSequence
			resp.Fence.HeartbeatSequence = req.Fence.HeartbeatSequence
			msg := infra.WorkerAuthMessage{
				ProtocolVersion:       infra.WorkerProtocolVersion,
				MessageKind:           "result",
				ClusterName:           fixture.identity.ClusterName,
				CoordinatorID:         fixture.identity.CoordinatorID,
				CoordinatorInstance:   fixture.identity.CoordinatorInstance,
				WorkerID:              fixture.identity.WorkerID,
				WorkerInstance:        fixture.identity.WorkerInstance,
				KeyID:                 fixture.key.ID(),
				Generation:            req.Fence.Generation,
				EstablishmentSequence: req.Fence.EstablishmentSequence,
				HeartbeatSequence:     req.Fence.HeartbeatSequence,
				DispatchID:            req.Fence.DispatchId,
				TaskID:                req.Fence.TaskId,
				OperationID:           req.Fence.OperationId,
				ResourceName:          req.Fence.ResourceName,
				Action:                req.Fence.Action,
				PayloadSHA256:         req.Fence.PayloadSha256,
				ResultID:              resp.Fence.ResultId,
			}
			proof, _ := infra.SignWorkerMessage(fixture.key, msg)
			resp.Fence.Proof = proof
			return resp, nil
		default:
			return nil, nil
		}
	}

	raftSvc, cleanup, err := heliosRaft.NewLeaderRaftServiceForTest()
	if err != nil {
		t.Fatalf("NewLeaderRaftServiceForTest: %v", err)
	}
	t.Cleanup(cleanup)
	coordinator := heliosRaft.NewOperationCoordinator(raftSvc)
	coordinator.ConfigureWorkerContext(fixture.identity.CoordinatorID, fixture.identity.WorkerID, fixture.identity.CoordinatorInstance)

	leader := stubLeader(t, genClusterConfig())
	leader.conf = &model.LeaderConfig{
		Name:        "leader-a",
		NodeID:      fixture.identity.CoordinatorID,
		ClusterName: fixture.identity.ClusterName,
	}
	leader.core.SetOperationCoordinator(coordinator)
	leader.workerDispatcher = fixture.dispatcher
	leader.workerKeyring = infra.WorkerKeyring{Current: fixture.key}
	fixture.dispatcher.SetCoordinator(coordinator)
	fixture.dispatcher.mu.Lock()
	fixture.dispatcher.config.Generation = 1
	fixture.dispatcher.config.EstablishmentSequence = 1
	fixture.dispatcher.config.HeartbeatSequence = 1
	fixture.dispatcher.mu.Unlock()

	image, err := leader.delegateBuild(fixture.identity.ClusterName, model.HService{
		Name: "api",
		Build: &model.Build{
			Context:    ".",
			Dockerfile: "Dockerfile",
		},
	})
	if err != nil {
		t.Fatalf("delegateBuild: %v", err)
	}
	if image != "image-a" {
		t.Fatalf("image = %q, want image-a", image)
	}

	operations := raftSvc.FSM().ListOperations(fixture.identity.ClusterName)
	if len(operations) != 1 {
		t.Fatalf("operations = %d, want 1", len(operations))
	}
	op := operations[0]
	if op.Status != model.OpSucceeded {
		t.Fatalf("operation status = %s, want succeeded", op.Status)
	}
	if len(op.Tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(op.Tasks))
	}
	task := op.Tasks[0]
	if task.WorkerAssignment == nil {
		t.Fatal("real coordinator did not persist worker dispatch assignment")
	}
	if task.WorkerResult == nil {
		t.Fatal("real coordinator did not accept worker result")
	}
	if task.Status != model.TaskSucceeded {
		t.Fatalf("task status = %s, want succeeded", task.Status)
	}
	if task.WorkerAssignment.DispatchID != task.WorkerResult.DispatchID {
		t.Fatalf("assignment/result dispatch = %q/%q", task.WorkerAssignment.DispatchID, task.WorkerResult.DispatchID)
	}
	if task.WorkerAssignment.WorkerInstance != fixture.identity.WorkerInstance {
		t.Fatalf("worker instance = %q, want %q", task.WorkerAssignment.WorkerInstance, fixture.identity.WorkerInstance)
	}
}
