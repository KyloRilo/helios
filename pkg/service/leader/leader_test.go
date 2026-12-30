package leader

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/consul"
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

func TestBootstrapLockWaitDecision(t *testing.T) {
	tests := []struct {
		name    string
		state   consul.BootstrapLockState
		ready   bool
		wantErr bool
	}{
		{name: "free", state: consul.BootstrapLockState{Status: consul.BootstrapLockFree}, ready: true},
		{name: "expired", state: consul.BootstrapLockState{Status: consul.BootstrapLockExpired}, ready: true},
		{name: "held", state: consul.BootstrapLockState{Status: consul.BootstrapLockHeld}},
		{name: "malformed", state: consul.BootstrapLockState{Status: consul.BootstrapLockMalformed, Owner: "legacy"}, wantErr: true},
		{name: "unknown", state: consul.BootstrapLockState{Status: consul.BootstrapLockStatus(99)}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ready, err := bootstrapLockWaitDecision(tc.state)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ready != tc.ready {
				t.Fatalf("ready = %v, want %v", ready, tc.ready)
			}
		})
	}
}

func TestBootstrapLockMalformedErrorIncludesOwner(t *testing.T) {
	_, err := bootstrapLockWaitDecision(consul.BootstrapLockState{
		Status: consul.BootstrapLockMalformed,
		Owner:  "legacy",
	})
	if err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Fatalf("expected actionable malformed ownership error, got %v", err)
	}
}

func TestBootstrapLockClusterIsConsistent(t *testing.T) {
	l := &LeaderService{conf: &model.LeaderConfig{ClusterName: "prod"}}
	if got := l.bootstrapLockCluster(); got != "prod" {
		t.Fatalf("configured cluster = %q", got)
	}

	l = &LeaderService{conf: &model.LeaderConfig{}}
	if got := l.bootstrapLockCluster(); got != "helios" {
		t.Fatalf("default cluster = %q", got)
	}

	l = &LeaderService{}
	if got := l.bootstrapLockCluster(); got != "helios" {
		t.Fatalf("nil config cluster = %q", got)
	}
}

func TestStateClusterCanDifferFromCoordinationCluster(t *testing.T) {
	l := &LeaderService{conf: &model.LeaderConfig{
		ClusterName:  "helios",
		StateCluster: "local-dev",
	}}

	if got := l.bootstrapLockCluster(); got != "helios" {
		t.Fatalf("coordination cluster = %q, want helios", got)
	}
	if got := l.stateCluster(); got != "local-dev" {
		t.Fatalf("state cluster = %q, want local-dev", got)
	}
	if got := l.clusterName(); got != "local-dev" {
		t.Fatalf("grain cluster = %q, want local-dev", got)
	}
}

type recordStateStore struct {
	state       *model.ClusterState
	saveCalls   int
	removeCalls int
	onSave      func()
}

func (s *recordStateStore) Save(state *model.ClusterState) error {
	s.saveCalls++
	s.state = state
	if s.onSave != nil {
		s.onSave()
	}
	return nil
}

func (s *recordStateStore) Load(string) (*model.ClusterState, error) {
	return s.state, nil
}

func (s *recordStateStore) Remove(string) error {
	s.removeCalls++
	return nil
}

func (s *recordStateStore) Exists(string) (bool, error) {
	return s.state != nil, nil
}

type recordContextStateStore struct {
	recordStateStore
	saveContextCalls   int
	removeContextCalls int
	onSaveContext      func()
}

func (s *recordContextStateStore) SaveContext(context.Context, *model.ClusterState) error {
	s.saveContextCalls++
	if s.onSaveContext != nil {
		s.onSaveContext()
	}
	return nil
}

func (s *recordContextStateStore) RemoveContext(context.Context, string) error {
	s.removeContextCalls++
	return nil
}

func TestBootstrapStopError(t *testing.T) {
	if err := bootstrapStopError(context.Background()); err != nil {
		t.Fatalf("active context = %v, want nil", err)
	}

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(consul.ErrBootstrapLockLost)
	if err := bootstrapStopError(ctx); !errors.Is(err, consul.ErrBootstrapLockLost) {
		t.Fatalf("lost lease error = %v", err)
	}
}

func TestPersistBootstrapStateStopsWhenLeaseLostBeforeWrites(t *testing.T) {
	src := &recordContextStateStore{}
	dst := &recordContextStateStore{}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(consul.ErrBootstrapLockLost)

	err := persistBootstrapState(ctx, "prod", &model.ClusterState{Cluster: "prod"}, src, dst)

	if !errors.Is(err, consul.ErrBootstrapLockLost) {
		t.Fatalf("expected lease-lost error, got %v", err)
	}
	if dst.saveCalls != 0 || dst.saveContextCalls != 0 {
		t.Fatalf("destination writes = %d/%d, want none", dst.saveCalls, dst.saveContextCalls)
	}
	if src.removeCalls != 0 || src.removeContextCalls != 0 {
		t.Fatalf("source removals = %d/%d, want none", src.removeCalls, src.removeContextCalls)
	}
}

func TestPersistBootstrapStateStopsAfterMigrationWhenLeaseLost(t *testing.T) {
	src := &recordContextStateStore{
		recordStateStore: recordStateStore{state: &model.ClusterState{Cluster: "prod"}},
	}
	dst := &recordContextStateStore{}
	ctx, cancel := context.WithCancelCause(context.Background())
	dst.onSaveContext = func() { cancel(consul.ErrBootstrapLockLost) }

	err := persistBootstrapState(ctx, "prod", &model.ClusterState{Cluster: "prod"}, src, dst)

	if !errors.Is(err, consul.ErrBootstrapLockLost) {
		t.Fatalf("expected lease-lost error, got %v", err)
	}
	if dst.saveContextCalls != 1 {
		t.Fatalf("destination writes = %d, want migration only", dst.saveContextCalls)
	}
	if src.removeCalls != 0 || src.removeContextCalls != 0 {
		t.Fatalf("source removals = %d/%d, want none", src.removeCalls, src.removeContextCalls)
	}
}

func TestPersistBootstrapStateWritesWhileLeaseHeld(t *testing.T) {
	src := &recordContextStateStore{
		recordStateStore: recordStateStore{state: &model.ClusterState{Cluster: "prod"}},
	}
	dst := &recordContextStateStore{}

	if err := persistBootstrapState(context.Background(), "prod", &model.ClusterState{Cluster: "prod"}, src, dst); err != nil {
		t.Fatalf("persistBootstrapState: %v", err)
	}
	if dst.saveCalls != 0 || dst.saveContextCalls != 1 {
		t.Fatalf("destination writes = %d/%d, want migration only", dst.saveCalls, dst.saveContextCalls)
	}
	if src.saveCalls != 1 {
		t.Fatalf("local state saves = %d, want 1", src.saveCalls)
	}
	if src.removeContextCalls != 1 {
		t.Fatalf("source removals = %d, want 1", src.removeContextCalls)
	}
}
