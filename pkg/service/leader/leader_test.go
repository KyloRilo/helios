package leader

import (
	"encoding/json"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/service/core"
	"github.com/hashicorp/raft"
)

func stubLeader(t *testing.T, conf *model.HCluster) *LeaderService {
	t.Helper()
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub: true,
		CoreArgs: core.CoreArgs{
			Conf: conf,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	return l
}

func applyTestCommand(t *testing.T, rs *heliosRaft.RaftService, cmdType heliosRaft.CmdType, payload interface{}) {
	t.Helper()
	cmd, err := heliosRaft.MakeCommand(cmdType, payload)
	if err != nil {
		t.Fatalf("MakeCommand: %v", err)
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("marshal command: %v", err)
	}
	if resp := rs.FSM().Apply(&raft.Log{Data: data}); resp != nil {
		if err, ok := resp.(error); ok {
			t.Fatalf("apply command: %v", err)
		}
	}
}

func TestParseLeaderConfig(t *testing.T) {
	conf, err := model.ParseLeaderConfig(`
		name = "test-leader"
		host = "127.0.0.1"
		port = 6330
	`)
	if err != nil {
		t.Fatalf("expected no error but got %v", err)
	}

	if conf.Name != "test-leader" {
		t.Errorf("expected name 'test-leader' but got '%s'", conf.Name)
	}

	if conf.Host != "127.0.0.1" {
		t.Errorf("expected host '127.0.0.1' but got '%s'", conf.Host)
	}

	if conf.Port != 6330 {
		t.Errorf("expected port 6330 but got %d", conf.Port)
	}
}

func TestParseLeaderConfigWithRaft(t *testing.T) {
	conf, err := model.ParseLeaderConfig(`
		name      = "test-leader"
		host      = "127.0.0.1"
		port      = 6330
		node_id   = "node-1"
		raft_dir  = "/tmp/raft/node-1"
		raft_bind = "127.0.0.1:6330"
	`)
	if err != nil {
		t.Fatalf("expected no error but got %v", err)
	}

	if conf.NodeID != "node-1" {
		t.Errorf("expected node_id 'node-1' but got '%s'", conf.NodeID)
	}

	if conf.RaftDir != "/tmp/raft/node-1" {
		t.Errorf("expected raft_dir '/tmp/raft/node-1' but got '%s'", conf.RaftDir)
	}

	if conf.RaftBind != "127.0.0.1:6330" {
		t.Errorf("expected raft_bind '127.0.0.1:6330' but got '%s'", conf.RaftBind)
	}
}

func TestParseLeaderConfigMissingHost(t *testing.T) {
	_, err := model.ParseLeaderConfig(`
		name = "test-leader"
		port = 6330
	`)
	if err == nil {
		t.Error("expected error for missing host but got nil")
	}
}

func TestParseLeaderConfigMissingPort(t *testing.T) {
	_, err := model.ParseLeaderConfig(`
		name = "test-leader"
		host = "127.0.0.1"
	`)
	if err == nil {
		t.Error("expected error for missing port but got nil")
	}
}

func TestLeaderArgsCarriesRetentionPolicy(t *testing.T) {
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub:     true,
		Conf:     &model.LeaderConfig{DesiredStateRetention: 3},
		CoreArgs: core.CoreArgs{Conf: genClusterConfig()},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	if got := l.core.DesiredStateRetentionPolicy().Keep; got != 3 {
		t.Fatalf("core retention = %d, want 3", got)
	}
}

func TestLeaderArgsDefaultsToSafeRetention(t *testing.T) {
	l, err := NewLeader(t.Context(), LeaderArgs{Stub: true, CoreArgs: core.CoreArgs{Conf: genClusterConfig()}})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	if got := l.core.DesiredStateRetentionPolicy().Keep; got != model.DefaultDesiredStateRetention {
		t.Fatalf("core retention = %d, want default %d", got, model.DefaultDesiredStateRetention)
	}
}

func TestLeaderNotLeaderByDefault(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	if l.IsLeader() {
		t.Error("expected IsLeader() false when raft is nil")
	}
}

func TestLeaderRejectsOperationsWhenNotLeader(t *testing.T) {
	l := stubLeader(t, genClusterConfig())

	if err := l.CreateCluster(t.Context()); err != ErrNotLeader {
		t.Errorf("CreateCluster: expected ErrNotLeader, got %v", err)
	}

	if err := l.StartCluster(t.Context()); err != ErrNotLeader {
		t.Errorf("StartCluster: expected ErrNotLeader, got %v", err)
	}

	if err := l.StopCluster(t.Context()); err != ErrNotLeader {
		t.Errorf("StopCluster: expected ErrNotLeader, got %v", err)
	}

	if err := l.TeardownCluster(t.Context()); err != ErrNotLeader {
		t.Errorf("TeardownCluster: expected ErrNotLeader, got %v", err)
	}

	if _, err := l.PlanUpdate(model.NewDesiredState(model.HCluster{})); err != ErrNotLeader {
		t.Errorf("PlanUpdate: expected ErrNotLeader, got %v", err)
	}
}

func TestLeaderBootstrapRaftNilReturnsError(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	err := l.BootstrapRaft(nil)
	if err == nil {
		t.Error("expected error bootstrapping nil raft")
	}
}

func TestLeaderStubInit(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	if l.core == nil {
		t.Error("expected core service to be initialized")
	}
	if l.GetServiceName() != "Leader" {
		t.Errorf("expected service name 'Leader', got '%s'", l.GetServiceName())
	}
}

func TestHandleListOperations_NilRaft(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	resp := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test"})
	if len(resp.Operations) != 0 {
		t.Errorf("expected empty operations with nil raft, got %d", len(resp.Operations))
	}
}

func TestHandleGetOperation_NilRaft(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	resp := l.handleGetOperation(&pb.GetOperationRequest{OperationId: "op-1"})
	if resp.Error == "" {
		t.Error("expected error with nil raft")
	}
}

func TestHandleListOperations_WithRaft(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	rs := heliosRaft.NewRaftServiceForTest()
	l.raft = rs

	op := model.NewOperation("test-cluster", model.OpTypeApply, "rev1")
	task := model.NewTask(op.ID, "api", "create")
	task.Transition(model.TaskDispatched)
	task.Transition(model.TaskRunning)
	task.Transition(model.TaskSucceeded)
	op.AddTasks(task)
	applyTestCommand(t, rs, heliosRaft.CmdCreateOperation, heliosRaft.CreateOperationPayload{Operation: *op})

	resp := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"})
	if len(resp.Operations) != 1 {
		t.Fatalf("expected 1 operation, got %d", len(resp.Operations))
	}

	summary := resp.Operations[0]
	if summary.Id != op.ID {
		t.Errorf("id: got %s", summary.Id)
	}
	if summary.Type != string(model.OpTypeApply) {
		t.Errorf("type: got %s", summary.Type)
	}
	if summary.TotalTasks != 1 {
		t.Errorf("total tasks: got %d", summary.TotalTasks)
	}
	if summary.SucceededTasks != 1 {
		t.Errorf("succeeded tasks: got %d", summary.SucceededTasks)
	}
}

func TestHandleGetOperation_Found(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	rs := heliosRaft.NewRaftServiceForTest()
	l.raft = rs

	op := model.NewOperation("test-cluster", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	task := model.NewTask(op.ID, "db", "create")
	task.Transition(model.TaskDispatched)
	task.Transition(model.TaskRunning)
	task.Transition(model.TaskFailed)
	task.SetError("image pull failed")
	op.AddTasks(task)
	applyTestCommand(t, rs, heliosRaft.CmdCreateOperation, heliosRaft.CreateOperationPayload{Operation: *op})

	resp := l.handleGetOperation(&pb.GetOperationRequest{OperationId: op.ID})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}

	detail := resp.Operation
	if detail.Id != op.ID {
		t.Errorf("id: got %s", detail.Id)
	}
	if detail.Status != string(model.OpRunning) {
		t.Errorf("status: got %s", detail.Status)
	}
	if len(detail.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(detail.Tasks))
	}
	if detail.Tasks[0].Error != "image pull failed" {
		t.Errorf("task error: got %s", detail.Tasks[0].Error)
	}
	if detail.Tasks[0].Status != string(model.TaskFailed) {
		t.Errorf("task status: got %s", detail.Tasks[0].Status)
	}
}

func TestHandleGetOperation_NotFound(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	rs := heliosRaft.NewRaftServiceForTest()
	l.raft = rs

	resp := l.handleGetOperation(&pb.GetOperationRequest{OperationId: "nonexistent"})
	if resp.Error == "" {
		t.Error("expected not found error")
	}
}

func TestHandleConvergence_NilConsul(t *testing.T) {
	l := stubLeader(t, genClusterConfig())
	resp := l.handleConvergence(&pb.ConvergenceRequest{ClusterName: "test"})
	if resp.Error == "" {
		t.Error("expected error with nil consul")
	}
}

func TestCreateBootstrapWorkerPreservesDependencies(t *testing.T) {
	reg := infra.NewRegistry()
	if err := reg.Register(infra.NewFakeProvider("docker")); err != nil {
		t.Fatalf("register fake provider: %v", err)
	}
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub: true,
		CoreArgs: core.CoreArgs{
			Conf:     genClusterConfig(),
			Registry: reg,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	worker := model.HService{
		Name:      "helios-worker-1",
		Image:     "helios:local",
		DependsOn: []string{"helios-1", "consul-1"},
	}

	created, err := l.createBootstrapWorker(t.Context(), worker, "helios-test", t.TempDir(), "helios:local")
	if err != nil {
		t.Fatalf("createBootstrapWorker: %v", err)
	}

	want := []string{"helios-1", "consul-1"}
	if len(created.DependsOn) != len(want) {
		t.Fatalf("created worker dependencies = %v, want %v", created.DependsOn, want)
	}
	for i := range want {
		if created.DependsOn[i] != want[i] {
			t.Fatalf("created worker dependencies = %v, want %v", created.DependsOn, want)
		}
	}
}

func TestBootstrapResourceStateIncludesWorkers(t *testing.T) {
	clstr := model.HCluster{Name: "prod"}
	desired := model.NewDesiredState(clstr)
	created := []*compute.Node{
		{Name: "helios-worker-1", Id: "worker-id", Status: compute.Up},
		{Name: "helios-1", Id: "leader-id", Status: compute.Up},
	}

	state := bootstrapResourceState(clstr, desired, created)
	if len(state.Resources) != 2 {
		t.Fatalf("resources = %d, want 2", len(state.Resources))
	}
	worker := state.ResourceByName("helios-worker-1")
	if worker == nil {
		t.Fatal("worker missing from bootstrap resource snapshot")
	}
	if worker.ProviderID != "worker-id" {
		t.Fatalf("worker provider ID = %q, want worker-id", worker.ProviderID)
	}
	if worker.Status != model.ResStatusActive {
		t.Fatalf("worker status = %q, want active", worker.Status)
	}
	if leader := state.ResourceByName("helios-1"); leader == nil || leader.ProviderID != "leader-id" {
		t.Fatalf("leader missing from bootstrap resource snapshot: %#v", leader)
	}
}

func genClusterConfig() *model.HCluster {
	return &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:latest", DependsOn: []string{"db"}},
		},
	}
}
