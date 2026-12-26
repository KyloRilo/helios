package leader

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/actor"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
	"github.com/hashicorp/raft"
)

func newDurableHistoryLeader(t *testing.T, cluster *model.HCluster, provider *recordingProvider) *LeaderService {
	t.Helper()
	return newDurableHistoryLeaderWithTelemetry(t, cluster, provider, &actor.TelemetryConfig{Mode: actor.TelemetryNoop})
}

func newDurableHistoryLeaderWithTelemetry(t *testing.T, cluster *model.HCluster, provider *recordingProvider, telemetry *actor.TelemetryConfig) *LeaderService {
	t.Helper()
	reg := infra.NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	store := &leaderHydrationStore{}
	l, err := NewLeader(t.Context(), LeaderArgs{
		Conf: &model.LeaderConfig{
			Name:        "leader-1",
			ClusterName: cluster.Name,
			Host:        "127.0.0.1",
			Port:        16330,
		},
		Telemetry: telemetry,
		CoreArgs: core.CoreArgs{
			Registry: reg,
			// Supplying stores prevents NewLeader from constructing the
			// real Consul controller, while normalLeader semantics still
			// exercise the production coordinator wiring below.
			StateStore:         store,
			ResourceStateStore: store,
			LeaderConfigStore:  store,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	desired := model.NewDesiredState(*cluster)
	resources := &model.ClusterResourceState{ClusterID: model.ClusterID(cluster.Name), ClusterName: cluster.Name}
	store.desired = desired
	store.resources = resources
	store.config = model.NewLeaderConfigSnapshot(*cluster, desired.Revision)
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	electTestLeader(t, l)
	l.core.SetConfig(cluster)
	// NewLeader installs this automatically when a RaftConfig is supplied.
	// This test uses an in-memory elected Raft service, so install the same
	// production adapter explicitly after election.
	l.core.SetOperationCoordinator(heliosRaft.NewOperationCoordinator(l.raft))
	return l
}

func operationByType(ops []*pb.OperationSummary, opType model.OpType) *pb.OperationSummary {
	for _, op := range ops {
		if op.Type == string(opType) {
			return op
		}
	}
	return nil
}

func TestLeaderApplyProducesDurableOperationHistory(t *testing.T) {
	provider := newRecordingProvider("docker")
	cluster := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newDurableHistoryLeader(t, cluster, provider)
	if err := l.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}},
		},
	})
	plan, err := l.PlanUpdate(desired)
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if !plan.HasChanges() {
		t.Fatal("expected apply plan changes")
	}
	if err := l.ApplyPlan(t.Context(), plan, desired); err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}

	ops := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	apply := operationByType(ops, model.OpTypeApply)
	if apply == nil {
		t.Fatalf("apply operation missing from history: %#v", ops)
	}
	if apply.TotalTasks < 2 || apply.SucceededTasks < 2 || apply.Revision == "" || apply.CreatedAt == "" {
		t.Fatalf("apply summary = %#v", apply)
	}

	detail := l.handleGetOperation(&pb.GetOperationRequest{OperationId: apply.Id})
	if detail.Error != "" {
		t.Fatalf("GetOperation: %s", detail.Error)
	}
	var web *pb.TaskDetail
	for _, task := range detail.Operation.Tasks {
		if task.ResourceName == "web" {
			web = task
		}
	}
	if web == nil {
		t.Fatalf("web task missing: %#v", detail.Operation.Tasks)
	}
	if web.Status != string(model.TaskSucceeded) || web.Attempts != 1 || web.ProviderId != "fake-web" {
		t.Fatalf("web task detail = %#v", web)
	}
	if web.StartedAt == "" || web.CompletedAt == "" {
		t.Fatalf("web task timestamps missing: %#v", web)
	}
}

func TestLeaderTeardownProducesDurableOperationHistory(t *testing.T) {
	provider := newRecordingProvider("docker")
	cluster := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newDurableHistoryLeader(t, cluster, provider)
	if err := l.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := l.TeardownCluster(t.Context()); err != nil {
		t.Fatalf("TeardownCluster: %v", err)
	}

	ops := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	destroy := operationByType(ops, model.OpTypeDestroy)
	if destroy == nil {
		t.Fatalf("destroy operation missing from history: %#v", ops)
	}
	if destroy.Revision != "" {
		t.Fatalf("teardown revision = %q, want existing empty DestroyPlan revision", destroy.Revision)
	}
	if destroy.TotalTasks != 1 || destroy.SucceededTasks != 1 {
		t.Fatalf("destroy summary = %#v", destroy)
	}

	detail := l.handleGetOperation(&pb.GetOperationRequest{OperationId: destroy.Id})
	if detail.Error != "" || len(detail.Operation.Tasks) != 1 {
		t.Fatalf("destroy detail = %#v", detail)
	}
	task := detail.Operation.Tasks[0]
	if task.Action != "delete" || task.Status != string(model.TaskSucceeded) || task.Attempts != 1 {
		t.Fatalf("destroy task = %#v", task)
	}
}

func TestLeaderReconciliationProducesDurableOperationHistory(t *testing.T) {
	provider := newRecordingProvider("docker")
	cluster := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newDurableHistoryLeader(t, cluster, provider)

	if err := l.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	ops := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	if len(ops) != 1 || ops[0].Type != string(model.OpTypeApply) {
		t.Fatalf("create reconciliation history = %#v", ops)
	}
	if ops[0].TotalTasks != 1 || ops[0].SucceededTasks != 1 {
		t.Fatalf("create reconciliation summary = %#v", ops[0])
	}

	desired := model.NewDesiredState(model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:17"}},
	})
	result := l.core.Reconciler().Reconcile(t.Context(), desired, l.core.ResourceState())
	if result.Status != "corrected" {
		t.Fatalf("reconcile status = %s, error = %s", result.Status, result.Error)
	}
	ops = l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	if len(ops) != 2 {
		t.Fatalf("operations after reconciliation = %d, want 2", len(ops))
	}
	if ops[0].CreatedAt < ops[1].CreatedAt {
		t.Fatalf("operations not sorted newest first: %#v", ops)
	}
	if operationByType(ops, model.OpTypeApply) == nil {
		t.Fatalf("apply operations missing: %#v", ops)
	}
}

type bufferSnapshotSink struct {
	bytes.Buffer
	cancelled bool
}

func (s *bufferSnapshotSink) ID() string { return "history-restart-snapshot" }
func (s *bufferSnapshotSink) Cancel() error {
	s.cancelled = true
	return nil
}
func (s *bufferSnapshotSink) Close() error { return nil }

func TestOperationHistorySurvivesLeaderRestart(t *testing.T) {
	provider := newRecordingProvider("docker")
	cluster := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newDurableHistoryLeader(t, cluster, provider)
	if err := l.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	before := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	if len(before) != 1 {
		t.Fatalf("operations before restart = %#v", before)
	}
	opID := before[0].Id

	snapshot, err := l.raft.FSM().Snapshot()
	if err != nil {
		t.Fatalf("FSM snapshot: %v", err)
	}
	sink := &bufferSnapshotSink{}
	if err := snapshot.Persist(sink); err != nil {
		t.Fatalf("persist FSM snapshot: %v", err)
	}
	snapshot.Release()
	if sink.cancelled {
		t.Fatal("snapshot sink cancelled")
	}
	snapshotPath := filepath.Join(t.TempDir(), "raft-snapshot.bin")
	if err := os.WriteFile(snapshotPath, sink.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	persisted, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}

	// A fresh leader and FSM restore the on-disk Raft snapshot, matching the
	// persistence boundary used by a leader process restart.
	fresh := newPlanTestLeader(t, cluster, newRecordingProvider("docker"))
	fresh.raft = heliosRaft.NewRaftServiceForTest()
	if err := fresh.raft.FSM().Restore(io.NopCloser(bytes.NewReader(persisted))); err != nil {
		t.Fatalf("restore FSM snapshot: %v", err)
	}

	after := fresh.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	if len(after) != 1 || after[0].Id != opID {
		t.Fatalf("operations after restart = %#v, want %s", after, opID)
	}
	detail := fresh.handleGetOperation(&pb.GetOperationRequest{OperationId: opID})
	if detail.Error != "" {
		t.Fatalf("GetOperation after restart: %s", detail.Error)
	}
	if detail.Operation.Status != string(model.OpSucceeded) || len(detail.Operation.Tasks) != 1 {
		t.Fatalf("operation after restart = %#v", detail.Operation)
	}
	task := detail.Operation.Tasks[0]
	if task.Status != string(model.TaskSucceeded) || task.Attempts != 1 || task.ProviderId != "fake-db" {
		t.Fatalf("task after restart = %#v", task)
	}
}

func TestHandleListOperationsSortsNewestFirst(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	rs := heliosRaft.NewRaftServiceForTest()
	l.raft = rs

	first := model.NewOperation("test-cluster", model.OpTypeApply, "rev1")
	first.CreatedAt = first.CreatedAt.Add(-1_000_000_000)
	second := model.NewOperation("test-cluster", model.OpTypeApply, "rev2")
	for _, op := range []*model.Operation{first, second} {
		applyTestCommand(t, rs, heliosRaft.CmdCreateOperation, heliosRaft.CreateOperationPayload{Operation: *op})
	}

	ops := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	if len(ops) != 2 || ops[0].Id != second.ID || ops[1].Id != first.ID {
		t.Fatalf("operation order = %#v", ops)
	}
}

var _ raft.SnapshotSink = (*bufferSnapshotSink)(nil)
