package core

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

var dockerPath = flag.String("docker-path", ".", "Path to dockerfile")
var dockerFile = flag.String("docker-file", "Dockerfile", "Name of the dockerfile")

// testProvider wraps FakeProvider with network and waiter support for core tests.
type testProvider struct {
	*infra.FakeProvider
	networkCreated map[string]bool
	waitExitCode   int64
	waitErr        error
	createErr      error
	removeErr      error
	removeNetErr   error
	removeCalls    int
}

func newTestProvider() *testProvider {
	return &testProvider{
		FakeProvider:   infra.NewFakeProvider("docker"),
		networkCreated: make(map[string]bool),
	}
}

func (tp *testProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	if tp.createErr != nil {
		return "", tp.createErr
	}
	return tp.FakeProvider.Create(ctx, node)
}

func (tp *testProvider) Remove(ctx context.Context, node *compute.Node) error {
	tp.removeCalls++
	if tp.removeErr != nil {
		return tp.removeErr
	}
	return tp.FakeProvider.Remove(ctx, node)
}

func (tp *testProvider) CreateNetwork(_ context.Context, name string) error {
	tp.networkCreated[name] = true
	return nil
}

func (tp *testProvider) RemoveNetwork(_ context.Context, name string) error {
	if tp.removeNetErr != nil {
		return tp.removeNetErr
	}
	delete(tp.networkCreated, name)
	return nil
}

func (tp *testProvider) ConnectNetwork(_ context.Context, _, _ string) error {
	return nil
}

func (tp *testProvider) WaitForExit(_ context.Context, _ *compute.Node) (int64, error) {
	return tp.waitExitCode, tp.waitErr
}

func buildRegistry(tp *testProvider) *infra.Registry {
	reg := infra.NewRegistry()
	_ = reg.Register(tp)
	return reg
}

type createStartedProvider struct {
	*infra.FakeProvider
	resourceType compute.ResourceType
	startCalls   int
}

func (p *createStartedProvider) Name() string { return "aws" }
func (p *createStartedProvider) SupportedTypes() []compute.ResourceType {
	return []compute.ResourceType{p.resourceType}
}
func (p *createStartedProvider) Supports(rt compute.ResourceType) bool {
	return rt == p.resourceType
}
func (p *createStartedProvider) StartsOnCreate(rt compute.ResourceType) bool {
	return rt == p.resourceType
}
func (p *createStartedProvider) Start(ctx context.Context, node *compute.Node) error {
	p.startCalls++
	return p.FakeProvider.Start(ctx, node)
}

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

func initCluster(ctx context.Context, tp *testProvider) CoreService {
	reg := buildRegistry(tp)
	svc := NewCoreService(ctx, CoreArgs{
		Conf:     genClusterConfig(),
		Registry: reg,
	})
	return svc
}

func initCreatedCluster(t *testing.T, tp *testProvider) CoreService {
	t.Helper()
	svc := initCluster(t.Context(), tp)
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	return svc
}

func TestMain(m *testing.M) {
	flag.Parse()
	exitCode := m.Run()
	os.Exit(exitCode)
}

func TestCreateClusterPasses(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	state := svc.ResourceState()
	if state == nil {
		t.Fatal("expected resource state to be set after CreateCluster")
	}
	if len(state.Resources) != 2 {
		t.Errorf("expected 2 resources, got %d", len(state.Resources))
	}

	// Verify resources were created
	for _, rs := range state.Resources {
		if rs.ProviderID == "" {
			t.Errorf("expected resource %s to have a provider ID", rs.ID.Name)
		}
	}

	// Verify network was created
	if !tp.networkCreated["helios-test-cluster"] {
		t.Error("expected network helios-test-cluster to be created")
	}
}

func TestCreateClusterCreateFails(t *testing.T) {
	tp := newTestProvider()
	tp.AddResource(&infra.FakeResource{
		Name:      "db",
		CreateErr: fmt.Errorf("failed to create container"),
	})

	svc := initCluster(t.Context(), tp)
	err := svc.CreateCluster(t.Context())
	if err == nil {
		t.Error("expected error but got nil")
	}
}

func TestStopClusterFails(t *testing.T) {
	tp := newTestProvider()
	tp.AddResource(&infra.FakeResource{
		Name:    "api",
		StopErr: fmt.Errorf("failed to stop container"),
	})

	svc := initCreatedCluster(t, tp)
	err := svc.StopCluster(t.Context())
	if err == nil {
		t.Error("expected error but got nil")
	}
}

func TestTeardownCluster(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)
	err := svc.TeardownCluster(t.Context())
	if err != nil {
		t.Errorf("expected no error but got %v", err)
	}
}

func TestTeardownClusterRemoveFails(t *testing.T) {
	tp := newTestProvider()
	tp.AddResource(&infra.FakeResource{
		Name:      "db",
		RemoveErr: fmt.Errorf("failed to remove container"),
	})

	svc := initCreatedCluster(t, tp)
	err := svc.TeardownCluster(t.Context())
	if err == nil {
		t.Error("expected error but got nil")
	}
}

func TestCoreTeardownDestroyFailurePreservesDurableStateForRetry(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	tp.AddResource(&infra.FakeResource{Name: "api", RemoveErr: errors.New("remove failed")})
	store.deletedDesired = nil
	store.deletedResource = nil

	err := svc.TeardownCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "remove failed") {
		t.Fatalf("expected destroy failure, got %v", err)
	}
	if len(store.deletedResource) != 0 || len(store.deletedDesired) != 0 {
		t.Fatalf("durable state deleted after failed destroy: resource=%v desired=%v", store.deletedResource, store.deletedDesired)
	}

	tp.AddResource(&infra.FakeResource{Name: "api"})
	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster retry: %v", err)
	}
	if len(store.deletedResource) != 1 || len(store.deletedDesired) != 1 {
		t.Fatalf("retry did not clean durable state: resource=%v desired=%v", store.deletedResource, store.deletedDesired)
	}
}

func desiredFromCluster(c *model.HCluster) *model.DesiredState {
	return model.NewDesiredState(*c)
}

func TestPlanUpdateNewService(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	if !plan.HasChanges() {
		t.Error("expected plan to have changes")
	}

	var foundCreate bool
	for _, a := range plan.Actions {
		if a.ResourceName == "web" && a.Op == infra.InfraOpCreate {
			foundCreate = true
		}
	}
	if !foundCreate {
		t.Error("expected create action for web service")
	}
}

func TestPlanUpdateNoState(t *testing.T) {
	tp := newTestProvider()
	svc := initCluster(t.Context(), tp)

	_, err := svc.PlanUpdate(desiredFromCluster(genClusterConfig()))
	if err == nil {
		t.Error("expected error when no current state exists")
	}
}

func TestApplyPlanNoChanges(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	ds := desiredFromCluster(genClusterConfig())
	plan, err := svc.PlanUpdate(ds)
	if err != nil {
		t.Fatal(err)
	}

	err = svc.ApplyPlan(t.Context(), plan, ds)
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}
}

func TestApplyPlanNilPlan(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)
	err := svc.ApplyPlan(t.Context(), nil, desiredFromCluster(genClusterConfig()))
	if err != nil {
		t.Errorf("expected no error for nil plan, got %v", err)
	}
}

func TestApplyPlanCreateNewService(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})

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

	webRS := svc.ResourceState().ResourceByName("web")
	if webRS == nil {
		t.Fatal("expected web resource in state after apply")
	}
}

func TestApplyPlanDestroyService(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
		},
	})

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	var foundDelete bool
	for _, a := range plan.Actions {
		if a.ResourceName == "api" && a.Op == infra.InfraOpDelete {
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Fatal("expected delete action for api")
	}

	err = svc.ApplyPlan(t.Context(), plan, desired)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
}

func TestActiveResourcesNilState(t *testing.T) {
	tp := newTestProvider()
	svc := initCluster(t.Context(), tp)
	if svc.ActiveResources() != nil {
		t.Error("expected nil active resources when no state")
	}
}

// --- Health monitor tests ---

type healthQuerierStub struct {
	unhealthy map[string]bool
}

func (h *healthQuerierStub) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	status := HealthPassing
	if h.unhealthy[serviceName] {
		status = HealthCritical
	}
	return []ServiceHealthEntry{
		{ServiceID: "fake-" + serviceName, ServiceName: serviceName, Status: status},
	}, nil
}

type warningQuerierStub struct{}

func (w *warningQuerierStub) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	status := HealthPassing
	if serviceName == "api" {
		status = HealthWarning
	}
	return []ServiceHealthEntry{
		{ServiceID: "fake-" + serviceName, ServiceName: serviceName, Status: status},
	}, nil
}

type leaderCheckStub struct{ isLeader bool }

func (l *leaderCheckStub) IsLeader() bool { return l.isLeader }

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

func initRunningCluster(t *testing.T) (*CoreService, *testProvider) {
	t.Helper()
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	// Set restart policy on services
	for i := range svc.conf.Services {
		svc.conf.Services[i].Restart = "always"
	}

	return &svc, tp
}

func TestHealthMonitorRestartsUnhealthyNode(t *testing.T) {
	svc, _ := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	hm := NewHealthMonitor(svc, 50*time.Millisecond)
	hm.check(t.Context())

	apiRS := svc.ResourceState().ResourceByName("api")
	if apiRS == nil {
		t.Fatal("expected api resource in state")
	}
	// After restart, provider ID should change
	if apiRS.ProviderID == "" {
		t.Error("expected api to have a provider ID after restart")
	}
}

func TestHealthMonitorFallsBackToProviderInspect(t *testing.T) {
	svc, _ := initRunningCluster(t)
	// No health querier set — should fall back to provider inspect

	hm := NewHealthMonitor(svc, 50*time.Millisecond)
	hm.check(t.Context())

	// All resources should still be active (healthy via inspect)
	for _, rs := range svc.ResourceState().Resources {
		if rs.Status != model.ResStatusActive {
			t.Errorf("expected resource %s to remain active, got %s", rs.ID.Name, rs.Status)
		}
	}
}

func TestHealthMonitorSkipsWhenNotLeader(t *testing.T) {
	svc, _ := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	origID := svc.ResourceState().ResourceByName("api").ProviderID

	hm := NewHealthMonitor(svc, 50*time.Millisecond, WithLeaderCheck(&leaderCheckStub{isLeader: false}))
	hm.check(t.Context())

	apiRS := svc.ResourceState().ResourceByName("api")
	if apiRS.ProviderID != origID {
		t.Error("expected no restart when not leader")
	}
}

func TestHealthMonitorRestartsWhenLeader(t *testing.T) {
	svc, _ := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	hm := NewHealthMonitor(svc, 50*time.Millisecond, WithLeaderCheck(&leaderCheckStub{isLeader: true}))
	hm.check(t.Context())

	apiRS := svc.ResourceState().ResourceByName("api")
	if apiRS.ProviderID == "" {
		t.Error("expected api to be restarted when leader")
	}
}

func TestHealthMonitorCircuitBreaker(t *testing.T) {
	svc, _ := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	hm := NewHealthMonitor(svc, 50*time.Millisecond)

	for i := 0; i < maxRestarts+2; i++ {
		hm.check(t.Context())
	}

	// Record the current provider ID
	apiRS := svc.ResourceState().ResourceByName("api")
	currentID := apiRS.ProviderID

	hm.check(t.Context())

	// Should not restart again after circuit breaker opens
	apiRS = svc.ResourceState().ResourceByName("api")
	if apiRS.ProviderID != currentID {
		t.Error("expected circuit breaker to prevent restart after max restarts")
	}
}

func TestHealthMonitorResetRestarts(t *testing.T) {
	svc, tp := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	hm := NewHealthMonitor(svc, 50*time.Millisecond)

	for i := 0; i < maxRestarts+1; i++ {
		hm.check(t.Context())
	}

	generationBeforeReset := tp.Generation("api")

	hm.ResetRestarts("api")
	hm.check(t.Context())

	if tp.Generation("api") <= generationBeforeReset {
		t.Error("expected restart to succeed after ResetRestarts")
	}
}

func TestHealthMonitorPersistsStateAfterRestart(t *testing.T) {
	svc, _ := initRunningCluster(t)
	svc.SetHealthQuerier(&healthQuerierStub{
		unhealthy: map[string]bool{"api": true},
	})

	ps := &persisterStub{}
	hm := NewHealthMonitor(svc, 50*time.Millisecond, WithStatePersister(ps))
	hm.check(t.Context())

	if ps.persisted["api"] == "" {
		t.Error("expected state persisted for api after restart")
	}
}

func TestHealthMonitorWarningStatusTriggersRestart(t *testing.T) {
	svc, tp := initRunningCluster(t)
	svc.SetHealthQuerier(&warningQuerierStub{})

	generationBefore := tp.Generation("api")

	hm := NewHealthMonitor(svc, 50*time.Millisecond)
	hm.check(t.Context())

	if tp.Generation("api") <= generationBefore {
		t.Error("expected warning status to trigger restart")
	}
}

func TestApplyPlanReplanIsNoop(t *testing.T) {
	tp := newTestProvider()
	svc := initCreatedCluster(t, tp)

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})

	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyPlan(t.Context(), plan, desired); err != nil {
		t.Fatalf("apply: %v", err)
	}

	webRS := svc.ResourceState().ResourceByName("web")
	if webRS == nil {
		t.Fatal("expected web resource state")
	}
	if webRS.Status != model.ResStatusActive {
		t.Fatalf("web status = %s", webRS.Status)
	}
	if webRS.ProviderID == "" {
		t.Fatal("expected web provider ID")
	}
	expanded, err := svc.expandDesired(desired)
	if err != nil {
		t.Fatalf("expand desired: %v", err)
	}
	webDesired := expanded.Lookup("web")
	if webDesired == nil {
		t.Fatal("web desired resource missing")
	}
	wantRev := model.ResourceRevisionForDesired(*webDesired)
	if webRS.DesiredRev != wantRev {
		t.Fatalf("desired revision = %q, want %q", webRS.DesiredRev, wantRev)
	}
	if webRS.LastOperation == nil || webRS.LastOperation.OperationID == "" {
		t.Fatalf("last operation not recorded: %#v", webRS.LastOperation)
	}

	replan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	if replan.HasChanges() {
		t.Fatalf("expected no-op replan, got %#v", replan.Actions)
	}
}

func TestCreateCluster_PreservesServiceConfig(t *testing.T) {
	tp := newTestProvider()
	svc := initCluster(t.Context(), tp)
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	conf := svc.GetConfig()
	if conf == nil {
		t.Fatal("config should be preserved")
	}
	if len(conf.Services) != 2 {
		t.Fatalf("expected 2 services, got %d", len(conf.Services))
	}
	if conf.Services[0].Name != "db" || conf.Services[0].Build == nil {
		t.Fatalf("service-level build config was not preserved: %#v", conf.Services[0])
	}
	if svc.DesiredState() == nil || !svc.DesiredState().Expanded {
		t.Fatal("runtime desired state should be expanded")
	}
	if err := svc.StartCluster(t.Context()); err != nil {
		t.Fatalf("start after expansion: %v", err)
	}
}

func TestStartCluster_MissingProviderIsNotSkipped(t *testing.T) {
	svc := NewCoreService(t.Context(), CoreArgs{
		Conf:     genClusterConfig(),
		Registry: infra.NewRegistry(),
	})
	rs := model.NewResourceState(model.ResourceID{Cluster: "test-cluster", Name: "api"}, "missing", compute.ResInstance, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "i-123"
	svc.SetResourceState(&model.ClusterResourceState{
		ClusterName: "test-cluster",
		Resources:   []model.ResourceState{*rs},
	})

	if err := svc.StartCluster(t.Context()); err == nil {
		t.Fatal("expected missing provider to fail StartCluster")
	}
}

func TestStartCluster_SkipsCreateStartedResources(t *testing.T) {
	tp := &createStartedProvider{
		FakeProvider: infra.NewFakeProvider("aws"),
		resourceType: compute.ResInstance,
	}
	reg := infra.NewRegistry()
	if err := reg.Register(tp); err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(t.Context(), CoreArgs{
		Conf: &model.HCluster{
			Name:     "aws-cluster",
			Services: []model.HService{{Name: "web", Image: "ami-123"}},
		},
		Registry: reg,
	})
	rs := model.NewResourceState(model.ResourceID{Cluster: "aws-cluster", Name: "web"}, "aws", compute.ResInstance, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "i-123"
	svc.SetResourceState(&model.ClusterResourceState{
		ClusterName: "aws-cluster",
		Resources:   []model.ResourceState{*rs},
	})

	if err := svc.StartCluster(t.Context()); err != nil {
		t.Fatalf("StartCluster: %v", err)
	}
	if tp.startCalls != 0 {
		t.Fatalf("create-started instance should not be started again, got %d calls", tp.startCalls)
	}
}

func TestNewCoreService_ConfiguresReconcilerExpanders(t *testing.T) {
	tp := newTestProvider()
	reg := buildRegistry(tp)
	expanders := infra.NewDefaultExpanderRegistry()
	svc := NewCoreService(t.Context(), CoreArgs{
		Conf:      genClusterConfig(),
		Registry:  reg,
		Expanders: expanders,
	})

	// The reconciler observes then plans. Expansion must be configured there so
	// direct reconciliation paths behave like PlanUpdate.
	if svc.reconciler == nil {
		t.Fatal("expected reconciler")
	}
	desired := model.NewDesiredState(*genClusterConfig())
	result := svc.reconciler.Reconcile(t.Context(), desired, initResourceState(desired))
	if result.Status == infra.ReconcileFailed {
		t.Fatalf("reconciler expansion failed: %s", result.Error)
	}
	if len(result.Plan.Actions) == 0 {
		t.Fatal("expected expanded plan actions")
	}
}

type retentionCall struct {
	Cluster   string
	Keep      int
	Protected []string
}

type recordingStateStore struct {
	desired          []*model.DesiredState
	resources        []*model.ClusterResourceState
	deletedDesired   []string
	deletedResource  []string
	deletedConfig    []string
	config           *model.LeaderConfigSnapshot
	retentionCalls   []retentionCall
	desiredErr       error
	resourceErr      error
	deleteErr        error
	retentionErr     error
	retentionDeleted int
	revisions        []string
	listErr          error
	onSaveDesired    func()
}

func (s *recordingStateStore) SaveDesiredState(state *model.DesiredState) error {
	if s.desiredErr != nil {
		return s.desiredErr
	}
	if s.onSaveDesired != nil {
		s.onSaveDesired()
	}
	clone := *state
	clone.Resources = append([]model.DesiredResource(nil), state.Resources...)
	s.desired = append(s.desired, &clone)
	return nil
}

func (s *recordingStateStore) LoadDesiredState(string) (*model.DesiredState, error) {
	return nil, errors.New("not implemented")
}

func (s *recordingStateStore) LoadDesiredStateByRevision(string, string) (*model.DesiredState, error) {
	return nil, errors.New("not implemented")
}

func (s *recordingStateStore) ListDesiredStateRevisions(string) ([]string, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.revisions == nil {
		return nil, errors.New("not implemented")
	}
	return append([]string(nil), s.revisions...), nil
}

func (s *recordingStateStore) PruneDesiredStateRevisions(string, int) (int, error) {
	return 0, nil
}

func (s *recordingStateStore) PruneDesiredStateRevisionsWithPolicy(cluster string, policy model.DesiredStateRetentionPolicy, protected []string) (int, error) {
	s.retentionCalls = append(s.retentionCalls, retentionCall{
		Cluster:   cluster,
		Keep:      policy.Keep,
		Protected: append([]string(nil), protected...),
	})
	if s.retentionErr != nil {
		return s.retentionDeleted, s.retentionErr
	}
	return s.retentionDeleted, nil
}

func (s *recordingStateStore) DeleteDesiredState(clusterName string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedDesired = append(s.deletedDesired, clusterName)
	return nil
}

func (s *recordingStateStore) SaveResourceState(state *model.ClusterResourceState) error {
	if s.resourceErr != nil {
		return s.resourceErr
	}
	clone := *state
	clone.Resources = append([]model.ResourceState(nil), state.Resources...)
	s.resources = append(s.resources, &clone)
	return nil
}

func (s *recordingStateStore) LoadResourceState(string) (*model.ClusterResourceState, error) {
	return nil, errors.New("not implemented")
}

func (s *recordingStateStore) SaveSingleResourceState(string, *model.ResourceState) error {
	return nil
}

func (s *recordingStateStore) DeleteResourceState(clusterName string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedResource = append(s.deletedResource, clusterName)
	return nil
}

func (s *recordingStateStore) SaveLeaderConfigSnapshot(config *model.LeaderConfigSnapshot) error {
	if s.resourceErr != nil {
		return s.resourceErr
	}
	s.config = config
	return nil
}

func (s *recordingStateStore) LoadLeaderConfigSnapshot(string) (*model.LeaderConfigSnapshot, error) {
	if s.config == nil {
		return nil, &consul.KeyNotFoundError{Key: "config"}
	}
	return s.config, nil
}

func (s *recordingStateStore) DeleteLeaderConfigSnapshot(clusterName string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedConfig = append(s.deletedConfig, clusterName)
	return nil
}

func clusterWithStore(tp *testProvider, store *recordingStateStore) CoreService {
	return NewCoreService(context.Background(), CoreArgs{
		Conf:       genClusterConfig(),
		Registry:   buildRegistry(tp),
		StateStore: store,
	})
}

func TestCoreCreatePersistsDesiredAndResourceState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)

	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if len(store.desired) == 0 {
		t.Fatal("expected desired state to be saved")
	}
	if len(store.resources) == 0 {
		t.Fatal("expected resource state to be saved")
	}
	latest := store.resources[len(store.resources)-1]
	if len(latest.Resources) != 2 {
		t.Fatalf("saved %d resources, want 2", len(latest.Resources))
	}
	for _, rs := range latest.Resources {
		if rs.ProviderID == "" {
			t.Errorf("resource %s has no provider ID in persisted state", rs.ID)
		}
	}
}

func TestCoreApplyPersistsResourceState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.resources = nil

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})
	store.onSaveDesired = func() {
		if tp.Generation("web") != 0 {
			t.Error("desired state was saved after provider creation began")
		}
	}
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyPlan(context.Background(), plan, desired); err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}

	if len(store.resources) == 0 {
		t.Fatal("expected resource state to be saved after apply")
	}
	latest := store.resources[len(store.resources)-1]
	if latest.ResourceByName("web") == nil || latest.ResourceByName("web").ProviderID == "" {
		t.Fatalf("web resource not persisted with provider ID: %#v", latest.Resources)
	}
	if len(store.desired) < 2 {
		t.Fatal("expected apply to persist the desired snapshot")
	}
	if got := store.desired[len(store.desired)-1].Revision; got != desired.Revision {
		t.Fatalf("persisted desired revision = %q, want %q", got, desired.Revision)
	}
}

func TestCoreApplyPersistFailurePreventsExecution(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.desiredErr = errors.New("consul unavailable")

	desired := desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}

	err = svc.ApplyPlan(context.Background(), plan, desired)
	if err == nil || !strings.Contains(err.Error(), "consul unavailable") {
		t.Fatalf("expected desired-state persistence error, got %v", err)
	}
	if got := tp.Generation("web"); got != 0 {
		t.Fatalf("provider created web after desired-state persistence failed: generation %d", got)
	}
}

func TestCoreCreateFailureStillPersistsState(t *testing.T) {
	tp := newTestProvider()
	tp.AddResource(&infra.FakeResource{Name: "db", CreateErr: fmt.Errorf("create failed")})
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)

	if err := svc.CreateCluster(context.Background()); err == nil {
		t.Fatal("expected create failure")
	}
	if len(store.resources) == 0 {
		t.Fatal("expected failed create to persist resource state")
	}
	latest := store.resources[len(store.resources)-1]
	if latest.ResourceByName("db") == nil {
		t.Fatal("failed resource missing from persisted state")
	}
}

func TestCoreStateStoreErrorsPropagate(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{resourceErr: errors.New("consul unavailable")}
	svc := clusterWithStore(tp, store)

	err := svc.CreateCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "consul unavailable") {
		t.Fatalf("expected state-store error to propagate, got %v", err)
	}
}

func TestCoreTeardownPersistsAndDeletesDurableState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.resources = nil

	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster: %v", err)
	}
	if len(store.resources) == 0 {
		t.Fatal("expected teardown to persist final resource state")
	}
	if len(store.deletedResource) != 1 || store.deletedResource[0] != "test-cluster" {
		t.Fatalf("deleted resource states = %v", store.deletedResource)
	}
	if len(store.deletedDesired) != 1 || store.deletedDesired[0] != "test-cluster" {
		t.Fatalf("deleted desired states = %v", store.deletedDesired)
	}
	if len(store.deletedConfig) != 1 || store.deletedConfig[0] != "test-cluster" {
		t.Fatalf("deleted leader config states = %v", store.deletedConfig)
	}
}

func TestCoreTeardownNoOpStillDeletesDurableState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)

	state := &model.ClusterResourceState{
		ClusterID:   "test-cluster",
		ClusterName: "test-cluster",
		Resources: []model.ResourceState{
			{
				ID:       model.ResourceID{Cluster: "test-cluster", Name: "api"},
				Provider: "docker",
				Status:   model.ResStatusDestroyed,
				Managed:  true,
			},
		},
	}
	svc.SetResourceState(state)
	store.resources = nil
	store.deletedDesired = nil
	store.deletedResource = nil

	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster with no-op plan: %v", err)
	}
	if len(store.resources) != 0 {
		t.Fatalf("no-op teardown persisted resource state: %d", len(store.resources))
	}
	if len(store.deletedResource) != 1 || store.deletedResource[0] != "test-cluster" {
		t.Fatalf("deleted resource states = %v", store.deletedResource)
	}
	if len(store.deletedDesired) != 1 || store.deletedDesired[0] != "test-cluster" {
		t.Fatalf("deleted desired states = %v", store.deletedDesired)
	}
}

func TestCoreTeardownRemovesNetworkWhenStatePersistenceFails(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.resourceErr = errors.New("consul unavailable")

	err := svc.TeardownCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "consul unavailable") {
		t.Fatalf("expected state persistence failure, got %v", err)
	}
	if tp.networkCreated["helios-test-cluster"] {
		t.Fatal("cluster network was not removed after teardown persistence failure")
	}
}

func TestCoreTeardownNetworkFailurePreservesDurableStateForRetry(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	tp.removeNetErr = errors.New("network still in use")
	store.deletedDesired = nil
	store.deletedResource = nil

	err := svc.TeardownCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "network still in use") {
		t.Fatalf("expected network removal failure, got %v", err)
	}
	if len(store.deletedResource) != 0 || len(store.deletedDesired) != 0 {
		t.Fatalf("durable state deleted after failed cleanup: resource=%v desired=%v", store.deletedResource, store.deletedDesired)
	}

	tp.removeNetErr = nil
	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster retry: %v", err)
	}
	if len(store.deletedResource) != 1 || len(store.deletedDesired) != 1 {
		t.Fatalf("retry did not clean durable state: resource=%v desired=%v", store.deletedResource, store.deletedDesired)
	}
}

func TestHealthMonitorPersistsCompleteResourceState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	for i := range svc.conf.Services {
		svc.conf.Services[i].Restart = "always"
	}
	svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"api": true}})
	store.resources = nil

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	if err := hm.check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	if len(store.resources) == 0 {
		t.Fatal("expected health recovery to persist resource state")
	}
	latest := store.resources[len(store.resources)-1]
	api := latest.ResourceByName("api")
	if api == nil || api.ProviderID == "" {
		t.Fatalf("api missing from persisted recovery state: %#v", latest.Resources)
	}
}

func TestHealthMonitorFailedRecoveryPersistsFailedStatus(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	for i := range svc.conf.Services {
		svc.conf.Services[i].Restart = "always"
	}
	svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"api": true}})
	tp.createErr = errors.New("create failed")
	store.resources = nil

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	if err := hm.check(context.Background()); err == nil {
		t.Fatal("expected health recovery to fail")
	}

	if len(store.resources) == 0 {
		t.Fatal("expected failed recovery to persist resource state")
	}
	latest := store.resources[len(store.resources)-1]
	api := latest.ResourceByName("api")
	if api == nil {
		t.Fatalf("api missing from persisted failed state: %#v", latest.Resources)
	}
	if api.Status != model.ResStatusFailed {
		t.Fatalf("api status = %q, want %q", api.Status, model.ResStatusFailed)
	}
	if api.ProviderID != "" {
		t.Fatalf("api provider ID = %q, want cleared", api.ProviderID)
	}
}

func TestHealthMonitorFailedRecoveryPreservesIDWhenRemovalFails(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	for i := range svc.conf.Services {
		svc.conf.Services[i].Restart = "always"
	}
	svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"api": true}})
	oldID := svc.ResourceState().ResourceByName("api").ProviderID
	tp.removeErr = errors.New("remove failed")
	tp.createErr = errors.New("create failed")
	store.resources = nil

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	if err := hm.check(context.Background()); err == nil {
		t.Fatal("expected health recovery to fail")
	}

	if len(store.resources) == 0 {
		t.Fatal("expected failed recovery to persist resource state")
	}
	latest := store.resources[len(store.resources)-1]
	api := latest.ResourceByName("api")
	if api == nil {
		t.Fatalf("api missing from persisted failed state: %#v", latest.Resources)
	}
	if api.Status != model.ResStatusFailed {
		t.Fatalf("api status = %q, want %q", api.Status, model.ResStatusFailed)
	}
	if api.ProviderID != oldID {
		t.Fatalf("api provider ID = %q, want preserved %q", api.ProviderID, oldID)
	}
}
