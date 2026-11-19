package core

import (
	"context"
	"flag"
	"fmt"
	"os"
	"testing"
	"time"

	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/google/uuid"
)

type CompStub struct{ compCtrl.ComputeController }

func (c CompStub) CreateNetwork(_ context.Context, _ string) error { return nil }
func (c CompStub) RemoveNetwork(_ context.Context, _ string) error { return nil }
func (c CompStub) CreateNode(_ context.Context, _ *compute.Node) (string, error) {
	return "", nil
}

func (c CompStub) StartNode(_ context.Context, _ *compute.Node) error {
	return nil
}

func (c CompStub) StopNode(_ context.Context, _ *compute.Node) error {
	return nil
}

func (c CompStub) RemoveNode(_ context.Context, _ *compute.Node) error {
	return nil
}
func (c CompStub) WaitForExit(_ context.Context, _ *compute.Node) (int64, error) {
	return 0, nil
}

var dockerPath = flag.String("docker-path", ".", "Path to dockerfile")
var dockerFile = flag.String("docker-file", "Dockerfile", "Name of the dockerfile")

func genClusterConfig() *model.HCluster {
	return &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{
				Name: "db",
				Build: &model.Build{
					Context:    *dockerPath,
					Dockerfile: *dockerFile,
				},
			},
			{
				Name:      "api",
				Image:     "myapp:latest",
				DependsOn: []string{"db"},
			},
		},
	}
}

func setGraph(svc *CoreService) {
	cg, err := svc.GenGraph(svc.GetConfig().Services)
	if err != nil {
		panic(fmt.Sprintf("setGraph failed: %v", err))
	}
	for _, n := range cg.Nodes() {
		n.Id = uuid.New().String()
	}
	svc.SetGraph(cg)
}

func initCluster(ctx context.Context, stub compCtrl.ComputeController) CoreService {
	svc := NewCoreService(ctx, CoreArgs{
		Stub: &stub,
		Conf: genClusterConfig(),
	})

	setGraph(&svc)
	return svc
}

func TestMain(m *testing.M) {
	flag.Parse()
	exitCode := m.Run()
	os.Exit(exitCode)
}

func TestInitCluster(t *testing.T) {
	svc := initCluster(t.Context(), CompStub{})
	nodes := svc.GetNodes()
	if len(nodes) != 2 {
		t.Errorf("expected 2 nodes but got %d", len(nodes))
	}
}

func TestGetGraph(t *testing.T) {
	svc := initCluster(t.Context(), CompStub{})
	g := svc.GetGraph()
	if g == nil {
		t.Fatal("expected graph but got nil")
	}
	if g.NodeCount() != 2 {
		t.Errorf("expected 2 nodes in graph but got %d", g.NodeCount())
	}
}

func TestGraphLevels(t *testing.T) {
	svc := initCluster(t.Context(), CompStub{})
	levels, err := svc.GetGraph().Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 2 {
		t.Fatalf("expected 2 levels but got %d", len(levels))
	}
	if levels[0][0].Name != "db" {
		t.Errorf("expected db in level 0 but got %s", levels[0][0].Name)
	}
	if levels[1][0].Name != "api" {
		t.Errorf("expected api in level 1 but got %s", levels[1][0].Name)
	}
}

func TestGetNodesNilGraph(t *testing.T) {
	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: func() *compCtrl.ComputeController {
			var s compCtrl.ComputeController = CompStub{}
			return &s
		}(),
		Conf: genClusterConfig(),
	})
	if svc.GetNodes() != nil {
		t.Error("expected nil nodes when graph is nil")
	}
}

type CreatePasses struct{ CompStub }

func (c CreatePasses) CreateNode(_ context.Context, n *compute.Node) (string, error) {
	return "some-id", nil
}

func TestCreateClusterPasses(t *testing.T) {
	svc := initCluster(t.Context(), CreatePasses{})
	err := svc.CreateCluster(t.Context())
	if err != nil {
		t.Errorf("expected no error but got %v", err)
	}
	if svc.GetGraph() == nil {
		t.Error("expected graph to be set after CreateCluster")
	}
}

type CreateFailed struct{ CompStub }

func (c CreateFailed) CreateNode(_ context.Context, _ *compute.Node) (string, error) {
	return "", fmt.Errorf("failed to create container")
}

func TestCreateClusterCreateFails(t *testing.T) {
	svc := initCluster(t.Context(), CreateFailed{})
	err := svc.CreateCluster(t.Context())
	if err == nil {
		t.Errorf("expected error but got nil")
	}
}

type StartFailed struct{ CompStub }

func (c StartFailed) StartNode(_ context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to start container")
}

func TestStartClusterFails(t *testing.T) {
	svc := initCluster(t.Context(), StartFailed{})
	err := svc.StartCluster(t.Context())
	if err == nil {
		t.Errorf("expected error but got nil")
	}
}

type StopFailed struct{ CompStub }

func (c StopFailed) StopNode(_ context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to stop container")
}

func TestStopClusterFails(t *testing.T) {
	svc := initCluster(t.Context(), StopFailed{})
	err := svc.StopCluster(t.Context())
	if err == nil {
		t.Errorf("expected error but got nil")
	}
}

type TeardownPasses struct{ CompStub }

func (t TeardownPasses) RemoveNode(_ context.Context, _ *compute.Node) error {
	return nil
}

func TestTeardownCluster(t *testing.T) {
	svc := initCluster(t.Context(), TeardownPasses{})
	err := svc.TeardownCluster(t.Context())
	if err != nil {
		t.Errorf("expected no error but got %v", err)
	}
}

type RemoveFailed struct{ CompStub }

func (c RemoveFailed) RemoveNode(ctx context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to remove container")
}

func TestTeardownClusterRemoveFails(t *testing.T) {
	svc := initCluster(t.Context(), RemoveFailed{})
	err := svc.TeardownCluster(t.Context())
	if err == nil {
		t.Errorf("expected error but got nil")
	}
}

func TestPlanUpdateNewService(t *testing.T) {
	svc := initCluster(t.Context(), CompStub{})

	desired := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	}

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	if !plan.HasChanges() {
		t.Error("expected plan to have changes")
	}

	var foundCreate bool
	for _, a := range plan.Actions {
		if a.Name == "web" && a.Op == graph.OpCreate {
			foundCreate = true
		}
	}
	if !foundCreate {
		t.Error("expected OpCreate for web service")
	}
}

func TestPlanUpdateImageChange(t *testing.T) {
	svc := initCluster(t.Context(), CompStub{})

	desired := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:15"},
			{Name: "api", Image: "myapp:v2", DependsOn: []string{"db"}},
		},
	}

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	if !plan.HasChanges() {
		t.Error("expected plan to have changes")
	}

	var foundUpdate bool
	for _, a := range plan.Actions {
		if a.Name == "api" && a.Op == graph.OpUpdate {
			foundUpdate = true
		}
	}
	if !foundUpdate {
		t.Error("expected OpUpdate for api service")
	}
}

func TestPlanUpdateNoGraph(t *testing.T) {
	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: func() *compCtrl.ComputeController {
			var s compCtrl.ComputeController = CompStub{}
			return &s
		}(),
		Conf: genClusterConfig(),
	})

	_, err := svc.PlanUpdate(genClusterConfig())
	if err == nil {
		t.Error("expected error when no current graph exists")
	}
}

type LifecycleStub struct{ CompStub }

func (l LifecycleStub) CreateNode(_ context.Context, n *compute.Node) (string, error) {
	n.Status = compute.Created
	n.Id = "stub-" + n.Name
	return n.Id, nil
}

func (l LifecycleStub) StartNode(_ context.Context, n *compute.Node) error {
	n.Status = compute.Up
	return nil
}

func (l LifecycleStub) StopNode(_ context.Context, n *compute.Node) error {
	n.Status = compute.Down
	return nil
}

func (l LifecycleStub) RemoveNode(_ context.Context, n *compute.Node) error {
	n.Status = compute.Destroyed
	return nil
}

func (l LifecycleStub) NodeStatus(_ context.Context, n *compute.Node) (compute.Status, error) {
	return n.Status, nil
}

type unhealthyStub struct {
	LifecycleStub
	restarted map[string]bool
}

func (u *unhealthyStub) CreateNode(_ context.Context, n *compute.Node) (string, error) {
	n.Status = compute.Created
	n.Id = "restarted-" + n.Name
	if u.restarted == nil {
		u.restarted = make(map[string]bool)
	}
	u.restarted[n.Name] = true
	return n.Id, nil
}

func (u *unhealthyStub) StartNode(_ context.Context, n *compute.Node) error {
	n.Status = compute.Up
	return nil
}

type healthQuerierStub struct {
	unhealthy map[string]bool
}

func (h *healthQuerierStub) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	status := HealthPassing
	if h.unhealthy[serviceName] {
		status = HealthCritical
	}
	return []ServiceHealthEntry{
		{ServiceID: "restarted-" + serviceName, ServiceName: serviceName, Status: status},
	}, nil
}

func initRunningCluster(t *testing.T) CoreService {
	t.Helper()
	svc := initCluster(t.Context(), LifecycleStub{})

	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
	}

	return svc
}

func TestApplyPlanNoChanges(t *testing.T) {
	svc := initRunningCluster(t)

	plan, err := svc.PlanUpdate(genClusterConfig())
	if err != nil {
		t.Fatal(err)
	}

	if plan.HasChanges() {
		t.Fatal("expected no changes")
	}

	err = svc.ApplyPlan(t.Context(), plan, genClusterConfig())
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}
}

func TestApplyPlanNilPlan(t *testing.T) {
	svc := initRunningCluster(t)
	err := svc.ApplyPlan(t.Context(), nil, genClusterConfig())
	if err != nil {
		t.Errorf("expected no error for nil plan, got %v", err)
	}
}

func TestApplyPlanCreateNewService(t *testing.T) {
	svc := initRunningCluster(t)

	desired := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	}

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	if !plan.HasChanges() {
		t.Fatal("expected changes")
	}

	err = svc.ApplyPlan(t.Context(), plan, desired)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	web := svc.GetGraph().Get("web")
	if web == nil {
		t.Fatal("expected web node in graph after apply")
	}
	if web.Id != "stub-web" {
		t.Errorf("expected web node to have id stub-web, got %s", web.Id)
	}
}

func TestApplyPlanUpdateService(t *testing.T) {
	svc := initRunningCluster(t)

	desired := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:v2", DependsOn: []string{"db"}},
		},
	}

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	var foundUpdate bool
	for _, a := range plan.Actions {
		if a.Name == "api" && a.Op == graph.OpUpdate {
			foundUpdate = true
		}
	}
	if !foundUpdate {
		t.Fatal("expected update action for api")
	}

	err = svc.ApplyPlan(t.Context(), plan, desired)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	if svc.GetConfig().Services[1].Image != "myapp:v2" {
		t.Errorf("expected config updated to myapp:v2")
	}
}

func TestApplyPlanDestroyService(t *testing.T) {
	svc := initRunningCluster(t)

	desired := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
		},
	}

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	var foundDestroy bool
	for _, a := range plan.Actions {
		if a.Name == "api" && a.Op == graph.OpDestroy {
			foundDestroy = true
		}
	}
	if !foundDestroy {
		t.Fatal("expected destroy action for api")
	}

	err = svc.ApplyPlan(t.Context(), plan, desired)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}

	if svc.GetGraph().Get("api") != nil {
		t.Error("expected api node removed from graph after apply")
	}
	if svc.GetGraph().NodeCount() != 1 {
		t.Errorf("expected 1 node in graph, got %d", svc.GetGraph().NodeCount())
	}
}

func TestHealthMonitorRestartsUnhealthyNode(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	stub.restarted = make(map[string]bool)

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	hm.check(t.Context())

	if !stub.restarted["api"] {
		t.Error("expected unhealthy api node to be restarted")
	}
	if stub.restarted["db"] {
		t.Error("expected healthy db node to NOT be restarted")
	}
}

func TestHealthMonitorFallsBackToNodeStatus(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	stub.restarted = make(map[string]bool)

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	hm.check(t.Context())

	if stub.restarted["api"] {
		t.Error("expected api NOT restarted when all nodes report Up via NodeStatus")
	}
}

type leaderCheckStub struct{ isLeader bool }

func (l *leaderCheckStub) IsLeader() bool { return l.isLeader }

func TestHealthMonitorSkipsWhenNotLeader(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	stub.restarted = make(map[string]bool)

	hm := NewHealthMonitor(&svc, 50*time.Millisecond, WithLeaderCheck(&leaderCheckStub{isLeader: false}))
	hm.check(t.Context())

	if stub.restarted["api"] {
		t.Error("expected no restarts when not leader")
	}
}

func TestHealthMonitorRestartsWhenLeader(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	stub.restarted = make(map[string]bool)

	hm := NewHealthMonitor(&svc, 50*time.Millisecond, WithLeaderCheck(&leaderCheckStub{isLeader: true}))
	hm.check(t.Context())

	if !stub.restarted["api"] {
		t.Error("expected api restarted when leader")
	}
}

func TestHealthMonitorCircuitBreaker(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)

	for i := 0; i < maxRestarts+2; i++ {
		stub.restarted = make(map[string]bool)
		hm.check(t.Context())
	}

	stub.restarted = make(map[string]bool)
	hm.check(t.Context())

	if stub.restarted["api"] {
		t.Error("expected circuit breaker to prevent restart after max restarts")
	}
}

func TestHealthMonitorResetRestarts(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)

	for i := 0; i < maxRestarts+1; i++ {
		hm.check(t.Context())
	}

	hm.ResetRestarts("api")

	stub.restarted = make(map[string]bool)
	hm.check(t.Context())

	if !stub.restarted["api"] {
		t.Error("expected restart to succeed after ResetRestarts")
	}
}

type persisterStub struct {
	persisted map[string]string
}

func (p *persisterStub) PersistNodeState(name, id string, status compute.Status) error {
	if p.persisted == nil {
		p.persisted = make(map[string]string)
	}
	p.persisted[name] = id
	return nil
}

func TestHealthMonitorPersistsStateAfterRestart(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	ps := &persisterStub{}
	hm := NewHealthMonitor(&svc, 50*time.Millisecond, WithStatePersister(ps))
	hm.check(t.Context())

	if ps.persisted["api"] != "restarted-api" {
		t.Errorf("expected state persisted for api with id restarted-api, got %q", ps.persisted["api"])
	}
}

func TestHealthMonitorWarningStatusTriggersRestart(t *testing.T) {
	stub := &unhealthyStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})

	svc.SetHealthQuerier(&warningQuerierStub{})

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	stub.restarted = make(map[string]bool)
	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	hm.check(t.Context())

	if !stub.restarted["api"] {
		t.Error("expected warning status to trigger restart")
	}
}

type idMatchingQuerierStub struct {
	nodes     []*compute.Node
	unhealthy map[string]bool
}

func (q *idMatchingQuerierStub) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	status := HealthPassing
	if q.unhealthy[serviceName] {
		status = HealthCritical
	}
	id := serviceName
	for _, n := range q.nodes {
		if n.Name == serviceName {
			id = n.Id
			break
		}
	}
	return []ServiceHealthEntry{
		{ServiceID: id, ServiceName: serviceName, Status: status},
	}, nil
}

type warningQuerierStub struct{}

func (w *warningQuerierStub) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	status := HealthPassing
	if serviceName == "api" {
		status = HealthWarning
	}
	return []ServiceHealthEntry{
		{ServiceID: "restarted-" + serviceName, ServiceName: serviceName, Status: status},
	}, nil
}

type createFailsOnceStub struct {
	LifecycleStub
	failEnabled bool
	calls       map[string]int
	restarted   map[string]bool
}

func (s *createFailsOnceStub) CreateNode(_ context.Context, n *compute.Node) (string, error) {
	if s.calls == nil {
		s.calls = make(map[string]int)
	}
	if s.restarted == nil {
		s.restarted = make(map[string]bool)
	}
	if s.failEnabled {
		s.calls[n.Name]++
		if s.calls[n.Name] == 1 {
			return "", fmt.Errorf("transient failure")
		}
	}
	n.Status = compute.Created
	n.Id = "retry-" + n.Name
	s.restarted[n.Name] = true
	return n.Id, nil
}

func (s *createFailsOnceStub) StartNode(_ context.Context, n *compute.Node) error {
	n.Status = compute.Up
	return nil
}

func TestHealthMonitorRetriesOnPartialFailure(t *testing.T) {
	stub := &createFailsOnceStub{}
	ctrl := compCtrl.ComputeController(stub)

	svc := NewCoreService(t.Context(), CoreArgs{
		Stub: &ctrl,
		Conf: genClusterConfig(),
	})
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, n := range svc.GetNodes() {
		n.Status = compute.Up
		n.Restart = compute.RestartAlways
	}

	// Use a querier that matches node IDs assigned during CreateCluster.
	svc.SetHealthQuerier(&idMatchingQuerierStub{
		nodes:     svc.GetNodes(),
		unhealthy: map[string]bool{"api": true},
	})

	stub.failEnabled = true
	stub.calls = make(map[string]int)
	stub.restarted = make(map[string]bool)

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	hm.check(t.Context())

	if !stub.restarted["api"] {
		t.Error("expected api to be restarted on second attempt after transient failure")
	}
	if stub.calls["api"] < 2 {
		t.Errorf("expected at least 2 create attempts, got %d", stub.calls["api"])
	}
}
