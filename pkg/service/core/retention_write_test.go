package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestCoreCreateAutomaticallyPrunesAfterDesiredSave(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                  genClusterConfig(),
		Registry:              buildRegistry(tp),
		StateStore:            store,
		DesiredStateRetention: policy,
	})

	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if len(store.retentionCalls) != 1 {
		t.Fatalf("retention calls = %d, want exactly 1", len(store.retentionCalls))
	}
	call := store.retentionCalls[0]
	if call.Cluster != "test-cluster" || call.Keep != 2 {
		t.Fatalf("retention call = %#v, want cluster test-cluster keep 2", call)
	}
	if len(store.desired) != 1 {
		t.Fatalf("desired saves = %d, want 1", len(store.desired))
	}
	if call.Protected[len(call.Protected)-1] != store.desired[0].Revision {
		t.Fatalf("protected = %v, want just-written revision %q", call.Protected, store.desired[0].Revision)
	}
}

func TestCoreApplyAutoPrunesOnceAndPreservesSaveBeforeMutation(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	policy, err := model.NewDesiredStateRetentionPolicy(3)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                  genClusterConfig(),
		Registry:              buildRegistry(tp),
		StateStore:            store,
		DesiredStateRetention: policy,
	})
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.retentionCalls = nil
	store.desired = nil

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
		if len(store.retentionCalls) != 0 {
			t.Error("retention ran before desired save")
		}
	}
	plan, err := svc.PlanUpdate(desired)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyPlan(context.Background(), plan, desired); err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}
	if len(store.retentionCalls) != 1 {
		t.Fatalf("retention calls = %d, want exactly 1", len(store.retentionCalls))
	}
	if store.retentionCalls[0].Keep != 3 {
		t.Fatalf("retention keep = %d, want 3", store.retentionCalls[0].Keep)
	}
	if len(store.resources) == 0 {
		t.Fatal("expected resource state save after apply")
	}
}

func TestCoreApplySaveFailureDoesNotPruneOrExecute(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.retentionCalls = nil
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
		t.Fatalf("expected save failure, got %v", err)
	}
	if len(store.retentionCalls) != 0 {
		t.Fatalf("retention calls = %d, want none after save failure", len(store.retentionCalls))
	}
	if got := tp.Generation("web"); got != 0 {
		t.Fatalf("provider mutated after save failure: generation %d", got)
	}
}

func TestCorePruneIncludesCurrentAndProtectedRevisions(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	protector := model.RevisionProtectorFunc(func(string) ([]string, error) {
		return []string{"rev-inflight", "rev-recovery"}, nil
	})
	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                  genClusterConfig(),
		Registry:              buildRegistry(tp),
		StateStore:            store,
		DesiredStateRetention: policy,
		RevisionProtector:     protector,
	})
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if len(store.retentionCalls) != 1 {
		t.Fatalf("retention calls = %d", len(store.retentionCalls))
	}
	protected := store.retentionCalls[0].Protected
	want := map[string]bool{
		"rev-inflight":            true,
		"rev-recovery":            true,
		store.desired[0].Revision: true,
	}
	for _, revision := range protected {
		delete(want, revision)
	}
	if len(want) != 0 {
		t.Fatalf("protected = %v, missing %v", protected, want)
	}
}

func TestCorePruneDefaultProtectorDoesNotClaimDurableOperations(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if len(store.retentionCalls) != 1 {
		t.Fatalf("retention calls = %d", len(store.retentionCalls))
	}
	protected := store.retentionCalls[0].Protected
	if len(protected) != 1 || protected[0] != store.desired[0].Revision {
		t.Fatalf("default protector fabricated durable pins: %v", protected)
	}
}

func TestCorePrunePartialFailurePreservesDeletedAccounting(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{revisions: []string{"rev-current"}}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	store.retentionErr = errors.New("injected prune failure")
	store.retentionDeleted = 2
	err := svc.PruneDesiredState(store, store.desired[0])
	if err == nil {
		t.Fatal("expected partial prune failure")
	}

	status := svc.RetentionStatus()
	if status.PruneRuns != 2 || status.PruneFailures != 1 {
		t.Fatalf("runs/failures = %d/%d, want 2/1", status.PruneRuns, status.PruneFailures)
	}
	if status.PrunedRevisions != 2 {
		t.Fatalf("pruned revisions = %d, want 2", status.PrunedRevisions)
	}
	if status.LastPrunedRevisions != 2 {
		t.Fatalf("last pruned revisions = %d, want 2", status.LastPrunedRevisions)
	}
	if status.RetainedRevisions != 1 {
		t.Fatalf("retained revisions = %d, want 1", status.RetainedRevisions)
	}
	if status.LastPruneError == "" {
		t.Fatal("last prune error is empty")
	}
}

func TestCorePruneFailureUpdatesStatusAndSuccessClearsLastError(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	store.retentionErr = errors.New("injected prune failure")
	store.retentionDeleted = 1
	_ = svc.PruneDesiredState(store, store.desired[0])
	status := svc.RetentionStatus()
	if status.PruneRuns < 2 || status.PruneFailures != 1 || status.LastPruneError == "" {
		t.Fatalf("failure status = %#v", status)
	}

	store.retentionErr = nil
	store.retentionDeleted = 0
	if err := svc.PruneDesiredState(store, store.desired[0]); err != nil {
		t.Fatalf("successful prune: %v", err)
	}
	status = svc.RetentionStatus()
	if status.PruneRuns < 3 || status.PruneFailures != 1 {
		t.Fatalf("runs/failures not cumulative: %#v", status)
	}
	if status.LastPruneError != "" {
		t.Fatalf("last error not cleared after success: %q", status.LastPruneError)
	}
	if status.ConfiguredRetention != model.DefaultDesiredStateRetention {
		t.Fatalf("configured retention = %d", status.ConfiguredRetention)
	}
}

func TestCorePruneFailureIsActionableAndSurfaced(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	svc := clusterWithStore(tp, store)
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	store.retentionErr = errors.New("consul unavailable")
	store.retentionDeleted = 1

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
	if err == nil || !strings.Contains(err.Error(), "pruning desired state revisions") || !strings.Contains(err.Error(), "1") {
		t.Fatalf("expected actionable prune failure, got %v", err)
	}
	if got := tp.Generation("web"); got == 0 {
		t.Fatal("prune failure should preserve existing post-save apply semantics, provider was not called")
	}
	if got := store.desired[len(store.desired)-1].Revision; got != desired.Revision {
		t.Fatalf("current desired revision corrupted: %q", got)
	}
}
