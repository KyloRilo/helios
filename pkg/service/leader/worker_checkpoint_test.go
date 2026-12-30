package leader

import (
	"context"
	"testing"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
)

func TestLeaderDispatch_NoAckBeforeObservationForResultlessCheckpoints(t *testing.T) {
	for _, outcome := range []string{infra.WorkerCheckpointCanceled, infra.WorkerCheckpointUnknown} {
		t.Run(outcome, func(t *testing.T) {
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
				ResourceName: "api", Action: "create", Outcome: outcome,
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
			if f.client.count("ack") != 0 {
				t.Fatalf("%s checkpoint with empty result ID acked before observation", outcome)
			}
			f.coord.mu.Lock()
			observations := len(f.coord.observations)
			f.coord.mu.Unlock()
			if observations != 0 {
				t.Fatalf("%s checkpoint with empty result ID produced observation before a result exists", outcome)
			}

			checkpoint.ResultId = "result-late"
			if _, err := f.dispatcher.Establish(context.Background()); err != nil {
				t.Fatalf("Establish with late result: %v", err)
			}
			if f.client.count("ack") != 1 {
				t.Fatalf("ack count = %d, want 1 after durable observation", f.client.count("ack"))
			}
			f.coord.mu.Lock()
			defer f.coord.mu.Unlock()
			if len(f.coord.observations) != 1 || f.coord.observations[0].ResultID != "result-late" {
				t.Fatalf("observations = %#v", f.coord.observations)
			}
		})
	}
}
