package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

type coreRecordingCoordinator struct {
	mu sync.Mutex

	submitErr   error
	updateErr   error
	completeErr error
	existing    *model.Operation

	submitCalls   int
	startCalls    int
	updateCalls   int
	completeCalls int
	clearCalls    int
	lastStatus    model.OpStatus
	submitted     *model.Operation
	operation     *model.Operation
}

func (c *coreRecordingCoordinator) Submit(ctx context.Context, op *model.Operation) (*infra.SubmittedOperation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.submitCalls++
	if c.submitErr != nil {
		return nil, c.submitErr
	}
	if c.existing != nil {
		existing := c.existing.Clone()
		return &infra.SubmittedOperation{
			Operation: *existing,
			Lease: infra.OperationLease{
				ClusterName:  existing.ClusterName,
				OperationID:  existing.ID,
				FencingToken: existing.FencingToken,
			},
			Existing: true,
		}, nil
	}
	clone := op.Clone()
	clone.FencingToken = 1
	_ = clone.Transition(model.OpAccepted)
	c.submitted = clone.Clone()
	c.operation = clone.Clone()
	return &infra.SubmittedOperation{
		Operation: *clone,
		Lease: infra.OperationLease{
			ClusterName:  clone.ClusterName,
			OperationID:  clone.ID,
			FencingToken: clone.FencingToken,
		},
	}, nil
}

func (c *coreRecordingCoordinator) Acquire(ctx context.Context, clusterName, operationID string) (*infra.OperationLease, error) {
	return nil, errors.New("not implemented")
}

func (c *coreRecordingCoordinator) Start(ctx context.Context, lease infra.OperationLease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.startCalls++
	if c.operation != nil {
		c.operation.Status = model.OpRunning
		now := time.Now().UTC()
		c.operation.StartedAt = &now
	}
	return nil
}

func (c *coreRecordingCoordinator) Validate(ctx context.Context, lease infra.OperationLease) error {
	return nil
}

func (c *coreRecordingCoordinator) UpdateTask(ctx context.Context, lease infra.OperationLease, taskID string, status model.TaskStatus, providerID, errMsg string) error {
	c.mu.Lock()
	c.updateCalls++
	op := c.operation
	c.mu.Unlock()
	if c.updateErr != nil {
		return c.updateErr
	}
	if op == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	task := op.TaskByID(taskID)
	if task == nil {
		return nil
	}
	switch status {
	case model.TaskDispatched, model.TaskRunning:
		_ = task.Transition(status)
	case model.TaskSucceeded:
		task.ProviderID = providerID
		_ = task.Transition(status)
	case model.TaskFailed:
		task.SetError(errMsg)
		_ = task.Transition(status)
	}
	return nil
}

func (c *coreRecordingCoordinator) Complete(ctx context.Context, lease infra.OperationLease, status model.OpStatus, errMsg string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.completeCalls++
	c.lastStatus = status
	if c.completeErr != nil {
		return c.completeErr
	}
	if c.operation != nil {
		_ = c.operation.Transition(status)
		c.operation.SetError(errMsg)
	}
	return nil
}

func (c *coreRecordingCoordinator) Clear(ctx context.Context, lease infra.OperationLease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearCalls++
	return nil
}

func (c *coreRecordingCoordinator) snapshot() (int, int, int, int, *model.Operation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var op *model.Operation
	if c.operation != nil {
		op = c.operation.Clone()
	}
	return c.submitCalls, c.startCalls, c.updateCalls, c.completeCalls, op
}

func durableCoreForTest(tp *testProvider, coord *coreRecordingCoordinator) CoreService {
	return NewCoreService(context.Background(), CoreArgs{
		Conf:                        genClusterConfig(),
		Registry:                    buildRegistry(tp),
		OperationCoordinator:        coord,
		RequireOperationCoordinator: true,
	})
}

func newDesiredWithWeb() *model.DesiredState {
	return desiredFromCluster(&model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres"},
			{Name: "api", Image: "myapp:latest", DependsOn: []string{"db"}},
			{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
		},
	})
}

func TestApplyPlanUsesDurableOperationCoordinator(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	coord.mu.Lock()
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.submitted, coord.operation = nil, nil
	coord.mu.Unlock()

	desired := newDesiredWithWeb()
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyPlan(context.Background(), plan, desired); err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}

	submits, starts, updates, completes, op := coord.snapshot()
	if submits != 1 || starts != 1 || completes != 1 || updates == 0 {
		t.Fatalf("coordinator calls submit=%d start=%d update=%d complete=%d", submits, starts, updates, completes)
	}
	if op == nil || op.Type != model.OpTypeApply || op.Status != model.OpSucceeded {
		t.Fatalf("operation = %#v", op)
	}
	task := op.TaskByResource("web")
	if task == nil {
		t.Fatal("web task missing")
	}
	if task.Status != model.TaskSucceeded || task.Attempts != 1 || task.ProviderID != "fake-web" {
		t.Fatalf("web task = %#v", task)
	}
}

func TestApplyPlanSubmitFailureStopsProviderAndReturnsError(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	coord.mu.Lock()
	coord.submitErr = errors.New("injected submit failure")
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.mu.Unlock()

	desired := newDesiredWithWeb()
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.ApplyPlan(context.Background(), plan, desired)
	if err == nil || !strings.Contains(err.Error(), "injected submit failure") {
		t.Fatalf("error = %v", err)
	}
	if got := tp.Generation("web"); got != 0 {
		t.Fatalf("provider created web after submit failure: generation %d", got)
	}
	submits, starts, updates, completes, _ := coord.snapshot()
	if submits != 1 || starts != 0 || updates != 0 || completes != 0 {
		t.Fatalf("calls after submit failure = %d/%d/%d/%d", submits, starts, updates, completes)
	}
}

func TestApplyPlanTaskPersistenceFailureIsReturned(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	coord.mu.Lock()
	coord.updateErr = errors.New("injected update failure")
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.mu.Unlock()

	desired := newDesiredWithWeb()
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.ApplyPlan(context.Background(), plan, desired)
	if err == nil || !strings.Contains(err.Error(), "injected update failure") {
		t.Fatalf("error = %v", err)
	}
	if _, _, _, completes, _ := coord.snapshot(); completes != 0 {
		t.Fatalf("Complete called %d times after progress failure", completes)
	}
}

func TestApplyPlanCompletionFailureIsReturned(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	coord.mu.Lock()
	coord.completeErr = errors.New("injected complete failure")
	coord.mu.Unlock()

	desired := newDesiredWithWeb()
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.ApplyPlan(context.Background(), plan, desired)
	if err == nil || !strings.Contains(err.Error(), "injected complete failure") {
		t.Fatalf("error = %v", err)
	}
}

func TestTeardownClusterUsesDurableOperationCoordinator(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	coord.mu.Lock()
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.submitted, coord.operation = nil, nil
	coord.lastStatus = ""
	coord.mu.Unlock()

	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster: %v", err)
	}
	_, _, _, _, op := coord.snapshot()
	if op == nil || op.Type != model.OpTypeDestroy || op.Status != model.OpSucceeded {
		t.Fatalf("operation = %#v", op)
	}
	if len(op.Tasks) != 2 {
		t.Fatalf("destroy tasks = %#v", op.Tasks)
	}
	for _, task := range op.Tasks {
		if task.Action != string(infra.InfraOpDelete) || task.Status != model.TaskSucceeded {
			t.Fatalf("destroy task = %#v", task)
		}
	}
}

func TestTeardownSubmitFailureStopsMutation(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	coord := &coreRecordingCoordinator{}
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                        genClusterConfig(),
		Registry:                    buildRegistry(tp),
		StateStore:                  store,
		OperationCoordinator:        coord,
		RequireOperationCoordinator: true,
	})
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.deletedDesired = nil
	store.deletedResource = nil
	coord.mu.Lock()
	coord.submitErr = errors.New("injected submit failure")
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.mu.Unlock()
	beforeDB, beforeAPI := tp.Generation("db"), tp.Generation("api")

	err := svc.TeardownCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "injected submit failure") {
		t.Fatalf("error = %v", err)
	}
	if got := tp.Generation("db"); got != beforeDB {
		t.Fatalf("provider db generation = %d, want unchanged %d", got, beforeDB)
	}
	if got := tp.Generation("api"); got != beforeAPI {
		t.Fatalf("provider api generation = %d, want unchanged %d", got, beforeAPI)
	}
	if len(store.deletedResource) != 0 || len(store.deletedDesired) != 0 {
		t.Fatalf("durable state deleted after submit failure: %v/%v", store.deletedResource, store.deletedDesired)
	}
	if _, _, updates, completes, _ := coord.snapshot(); updates != 0 || completes != 0 {
		t.Fatalf("progress/complete after submit failure = %d/%d", updates, completes)
	}
}

func TestTeardownProgressFailurePreservesRetryState(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	coord := &coreRecordingCoordinator{}
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                        genClusterConfig(),
		Registry:                    buildRegistry(tp),
		StateStore:                  store,
		OperationCoordinator:        coord,
		RequireOperationCoordinator: true,
	})
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.deletedDesired = nil
	store.deletedResource = nil
	coord.mu.Lock()
	coord.updateErr = errors.New("injected update failure")
	coord.mu.Unlock()

	err := svc.TeardownCluster(context.Background())
	if err == nil || !strings.Contains(err.Error(), "injected update failure") {
		t.Fatalf("error = %v", err)
	}
	if len(store.deletedResource) != 0 || len(store.deletedDesired) != 0 {
		t.Fatalf("durable state deleted after progress failure: %v/%v", store.deletedResource, store.deletedDesired)
	}
}

func TestCreateClusterUsesDurableReconciler(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)

	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	submits, starts, _, completes, op := coord.snapshot()
	if submits != 1 || starts != 1 || completes != 1 {
		t.Fatalf("calls = %d/%d/%d", submits, starts, completes)
	}
	if op == nil || op.Type != model.OpTypeApply || op.Status != model.OpSucceeded {
		t.Fatalf("operation = %#v", op)
	}
	if len(op.Tasks) != 2 {
		t.Fatalf("tasks = %#v", op.Tasks)
	}
}

func TestTeardownRevisionAndIdempotencyStayCompatible(t *testing.T) {
	tp := newTestProvider()
	coord := &coreRecordingCoordinator{}
	svc := durableCoreForTest(tp, coord)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	before := *svc.ResourceState()
	coord.mu.Lock()
	coord.submitCalls, coord.startCalls, coord.updateCalls, coord.completeCalls = 0, 0, 0, 0
	coord.submitted, coord.operation = nil, nil
	coord.mu.Unlock()

	plan := svc.planner.DestroyPlan(svc.ResourceState())
	if plan.DesiredRev != "" {
		t.Fatalf("DestroyPlan revision = %q, want empty for teardown", plan.DesiredRev)
	}
	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("TeardownCluster: %v", err)
	}
	_, _, _, _, first := coord.snapshot()
	if first == nil {
		t.Fatal("missing first destroy operation")
	}
	if first.Revision != "" {
		t.Fatalf("destroy revision = %q, want existing empty revision", first.Revision)
	}
	if first.IdempotencyKey == "" {
		t.Fatal("destroy idempotency key is empty")
	}

	// A retry with the same cluster incarnation reuses the original operation;
	// a later create/teardown cycle gets a fresh incarnation and key.
	retryPlan := svc.planner.DestroyPlan(&before)
	if retryPlan.DesiredRev != "" {
		t.Fatalf("retry DestroyPlan revision = %q, want empty", retryPlan.DesiredRev)
	}
	retryOp := model.NewOperationWithKey(retryPlan.ClusterName, model.OpTypeDestroy, retryPlan.DesiredRev, retryPlan.IdempotencyKey)
	for _, action := range retryPlan.Actions {
		retryOp.AddTasks(model.NewTask(retryOp.ID, action.ResourceName, string(action.Op)))
	}
	if retryOp.IdempotencyKey != first.IdempotencyKey {
		t.Fatalf("retry key = %q, first key = %q", retryOp.IdempotencyKey, first.IdempotencyKey)
	}

	next := before
	next.Incarnation = "next-incarnation"
	nextPlan := svc.planner.DestroyPlan(&next)
	nextOp := model.NewOperationWithKey(nextPlan.ClusterName, model.OpTypeDestroy, nextPlan.DesiredRev, nextPlan.IdempotencyKey)
	if nextOp.IdempotencyKey == first.IdempotencyKey {
		t.Fatalf("new incarnation reused destroy key %q", first.IdempotencyKey)
	}
	retryOp.Tasks = append([]model.Task(nil), first.Tasks...)
	if retryOp.PayloadFingerprint() != first.PayloadFingerprint() {
		t.Fatalf("retry payload changed: %s != %s", retryOp.PayloadFingerprint(), first.PayloadFingerprint())
	}
}

func TestCoreRequiresOperationCoordinatorWhenConfigured(t *testing.T) {
	tp := newTestProvider()
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                        genClusterConfig(),
		Registry:                    buildRegistry(tp),
		RequireOperationCoordinator: true,
	})

	if err := svc.CreateCluster(context.Background()); err == nil || !strings.Contains(err.Error(), "operation coordinator is not configured") {
		t.Fatalf("CreateCluster error = %v", err)
	}
	if tp.networkCreated["helios-test-cluster"] {
		t.Fatal("network mutated before coordinator availability was checked")
	}
	if got := tp.Generation("db"); got != 0 {
		t.Fatalf("provider generation = %d, want no mutation", got)
	}
}

func TestExecuteDurableDuplicateResultDoesNotReportNewSuccess(t *testing.T) {
	for _, status := range []model.OpStatus{
		model.OpAccepted,
		model.OpRunning,
		model.OpFailed,
		model.OpInterrupted,
	} {
		t.Run(string(status), func(t *testing.T) {
			tp := newTestProvider()
			existing := model.NewOperation("test-cluster", model.OpTypeDestroy, "")
			existing.Status = status
			coord := &coreRecordingCoordinator{existing: existing}
			svc := durableCoreForTest(tp, coord)
			plan := &infra.InfraPlan{
				ClusterName: "test-cluster",
				Actions: []infra.InfraAction{{
					ResourceName: "db",
					ResourceID:   model.ResourceID{Cluster: "test-cluster", Name: "db"},
					ResourceType: "container",
					Provider:     "docker",
					Op:           infra.InfraOpDelete,
				}},
			}
			state := &model.ClusterResourceState{
				ClusterName: "test-cluster",
				Resources: []model.ResourceState{{
					ID:         model.ResourceID{Cluster: "test-cluster", Name: "db"},
					Provider:   "docker",
					ProviderID: "fake-db",
					Status:     model.ResStatusActive,
					Managed:    true,
				}},
			}

			_, op, err := svc.executeDurable(context.Background(), plan, state, model.OpTypeDestroy)
			if err == nil || !strings.Contains(err.Error(), string(status)) {
				t.Fatalf("error = %v, want existing status %s", err, status)
			}
			if op == nil || op.Status != status {
				t.Fatalf("operation = %#v", op)
			}
			if tp.removeCalls != 0 {
				t.Fatalf("duplicate operation re-executed %d provider removals", tp.removeCalls)
			}
		})
	}
}

func TestExecuteDurableDuplicateSucceededReturnsExisting(t *testing.T) {
	tp := newTestProvider()
	existing := model.NewOperation("test-cluster", model.OpTypeDestroy, "")
	existing.Status = model.OpSucceeded
	coord := &coreRecordingCoordinator{existing: existing}
	svc := durableCoreForTest(tp, coord)
	plan := &infra.InfraPlan{
		ClusterName: "test-cluster",
		Actions: []infra.InfraAction{{
			ResourceName: "db",
			ResourceID:   model.ResourceID{Cluster: "test-cluster", Name: "db"},
			ResourceType: "container",
			Provider:     "docker",
			Op:           infra.InfraOpDelete,
		}},
	}

	result, op, err := svc.executeDurable(context.Background(), plan, &model.ClusterResourceState{ClusterName: "test-cluster"}, model.OpTypeDestroy)
	if err != nil {
		t.Fatalf("duplicate succeeded operation: %v", err)
	}
	if result == nil || op == nil || op.ID != existing.ID || op.Status != model.OpSucceeded {
		t.Fatalf("result/op = %#v / %#v", result, op)
	}
	if tp.removeCalls != 0 {
		t.Fatalf("duplicate succeeded operation re-executed %d removals", tp.removeCalls)
	}
}
