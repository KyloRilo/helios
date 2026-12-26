package leader

import (
	"bytes"
	"io"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/actor"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
)

func TestRecoveryHistoryVisibleAfterRestart(t *testing.T) {
	cluster := genClusterConfig()
	store := &leaderHydrationStore{}
	reg := infra.NewRegistry()
	if err := reg.Register(newRecordingProvider("docker")); err != nil {
		t.Fatal(err)
	}
	leader, err := NewLeader(t.Context(), LeaderArgs{
		Conf:      &model.LeaderConfig{Name: "leader-1", ClusterName: cluster.Name, Host: "127.0.0.1", Port: 16331},
		Telemetry: &actor.TelemetryConfig{Mode: actor.TelemetryNoop},
		CoreArgs: core.CoreArgs{
			Registry:           reg,
			StateStore:         store,
			ResourceStateStore: store,
			LeaderConfigStore:  store,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	desired := model.NewDesiredState(*cluster)
	store.desired = desired
	store.resources = &model.ClusterResourceState{ClusterID: model.ClusterID(cluster.Name), ClusterName: cluster.Name}
	store.config = model.NewLeaderConfigSnapshot(*cluster, desired.Revision)
	if err := leader.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	electTestLeader(t, leader)

	coordinator := heliosRaft.NewOperationCoordinator(leader.raft)
	op := model.NewOperation(cluster.Name, model.OpTypeApply, "rev1")
	submitted, err := coordinator.Submit(t.Context(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	firstGeneration, err := coordinator.EstablishRecoveryGeneration(t.Context(), cluster.Name, submitted.Operation.ID)
	if err != nil {
		t.Fatalf("EstablishRecoveryGeneration: %v", err)
	}
	if err := coordinator.RecordRecovery(t.Context(), model.RecoveryRecord{
		ClusterName:          cluster.Name,
		PreviousOperationID:  submitted.Operation.ID,
		PreviousFencingToken: submitted.Lease.FencingToken,
		NewGeneration:        firstGeneration.FencingToken,
		RecoveredOperations: []model.RecoveryOperationRecord{{
			OperationID:  submitted.Operation.ID,
			Action:       string(infra.RecoveryResume),
			Status:       string(model.OpAccepted),
			FencingToken: firstGeneration.FencingToken,
		}},
	}); err != nil {
		t.Fatalf("RecordRecovery: %v", err)
	}

	snapshot, err := leader.raft.FSM().Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	sink := &bufferSnapshotSink{}
	if err := snapshot.Persist(sink); err != nil {
		t.Fatalf("Persist: %v", err)
	}

	fresh := newDurableHistoryLeader(t, cluster, newRecordingProvider("docker"))
	if err := fresh.raft.FSM().Restore(io.NopCloser(bytes.NewReader(sink.Bytes()))); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	summaries := fresh.handleListOperations(&pb.ListOperationsRequest{ClusterName: cluster.Name}).Operations
	if len(summaries) != 1 {
		t.Fatalf("history after restart = %#v", summaries)
	}
	recoverySummary := summaries[0].Recovery
	if recoverySummary == nil {
		t.Fatal("recovery summary missing after restart")
	}
	if recoverySummary.Generation != firstGeneration.FencingToken {
		t.Fatalf("summary generation = %d, want %d", recoverySummary.Generation, firstGeneration.FencingToken)
	}

	detail := fresh.handleGetOperation(&pb.GetOperationRequest{OperationId: submitted.Operation.ID})
	if detail.Error != "" {
		t.Fatalf("GetOperation: %s", detail.Error)
	}
	if detail.Operation.Recovery == nil {
		t.Fatal("recovery detail missing after restart")
	}
	if detail.Operation.Recovery.Generation != firstGeneration.FencingToken {
		t.Fatalf("detail generation = %d, want %d", detail.Operation.Recovery.Generation, firstGeneration.FencingToken)
	}
	if detail.Operation.Recovery.PreviousFencingToken != submitted.Lease.FencingToken {
		t.Fatalf("previous generation = %d, want %d", detail.Operation.Recovery.PreviousFencingToken, submitted.Lease.FencingToken)
	}

	freshCoordinator := heliosRaft.NewOperationCoordinator(fresh.raft)
	next, err := freshCoordinator.EstablishRecoveryGeneration(t.Context(), cluster.Name, "")
	if err != nil {
		t.Fatalf("post-restore EstablishRecoveryGeneration: %v", err)
	}
	if next.FencingToken <= firstGeneration.FencingToken {
		t.Fatalf("post-restore generation = %d, want > %d", next.FencingToken, firstGeneration.FencingToken)
	}
}
