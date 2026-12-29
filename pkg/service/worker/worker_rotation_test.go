package worker

import (
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
)

func TestWorker_EstablishmentResponseUsesReferencedRotationKey(t *testing.T) {
	f := newWorkerActorFixture(t)
	oldKey := f.key
	newKey, err := infra.NewWorkerCoordinationKey(bytesOf(70, 32))
	if err != nil {
		t.Fatal(err)
	}
	f.worker.keyring = infra.WorkerKeyring{Current: newKey, Previous: &oldKey}

	req := &pb.CoordinatorEstablishRequest{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName: f.identity.ClusterName, CoordinatorId: f.identity.CoordinatorID, CoordinatorInstance: f.identity.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName: f.identity.ClusterName, WorkerId: f.identity.WorkerID, WorkerInstance: f.identity.WorkerInstance,
		},
		Fence: f.fence("establish", "", "", "", "", "", "", ""),
	}
	resp := f.worker.HandleMessage(req).(*pb.CoordinatorEstablishResponse)
	if resp.Fence == nil {
		t.Fatal("previous-key establishment was rejected")
	}
	if resp.Fence.KeyId != oldKey.ID() {
		t.Fatalf("response key ID = %q, want referenced previous key %q", resp.Fence.KeyId, oldKey.ID())
	}
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 resp.Fence.KeyId,
		Generation:            resp.Fence.Generation,
		EstablishmentSequence: resp.Fence.EstablishmentSequence,
		HeartbeatSequence:     resp.Fence.HeartbeatSequence,
	}
	if err := infra.VerifyWorkerMessage(infra.WorkerKeyring{Current: oldKey}, msg, resp.Fence.Proof); err != nil {
		t.Fatalf("establishment response is not signed by referenced previous key: %v", err)
	}
}

func TestWorker_ResultUsesReferencedRotationKey(t *testing.T) {
	f := newWorkerActorFixture(t)
	f.establish()
	oldKey := f.key
	newKey, err := infra.NewWorkerCoordinationKey(bytesOf(71, 32))
	if err != nil {
		t.Fatal(err)
	}
	f.worker.keyring = infra.WorkerKeyring{Current: newKey, Previous: &oldKey}

	req := f.buildRequest()
	resp := f.worker.HandleMessage(req).(*pb.WorkerBuildImageResponse)
	if !resp.Success {
		t.Fatalf("build with previous-key task failed: %s", resp.Error)
	}
	if resp.Fence.KeyId != oldKey.ID() {
		t.Fatalf("result key ID = %q, want referenced previous key %q", resp.Fence.KeyId, oldKey.ID())
	}
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "result",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 resp.Fence.KeyId,
		Generation:            resp.Fence.Generation,
		EstablishmentSequence: resp.Fence.EstablishmentSequence,
		HeartbeatSequence:     resp.Fence.HeartbeatSequence,
		DispatchID:            resp.Fence.DispatchId,
		TaskID:                resp.Fence.TaskId,
		OperationID:           resp.Fence.OperationId,
		ResourceName:          resp.Fence.ResourceName,
		Action:                resp.Fence.Action,
		PayloadSHA256:         resp.Fence.PayloadSha256,
		ResultID:              resp.Fence.ResultId,
	}
	if err := infra.VerifyWorkerMessage(infra.WorkerKeyring{Current: oldKey}, msg, resp.Fence.Proof); err != nil {
		t.Fatalf("result is not signed by referenced previous key: %v", err)
	}
}
