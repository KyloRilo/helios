package leader

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestHandleClusterStatusIncludesDesiredRetention(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	store := &leaderRecordingStore{revisions: []string{"rev1", "rev2", "rev3", "rev4", "rev5"}}
	l.desiredStore = store
	l.core.SetDesiredStateStore(store)
	policy, err := model.NewDesiredStateRetentionPolicy(3)
	if err != nil {
		t.Fatal(err)
	}
	l.core.SetDesiredStateRetentionPolicy(policy)

	resp := l.handleClusterStatus()
	if resp.DesiredRetention == nil {
		t.Fatal("retention status is nil")
	}
	if resp.DesiredRetention.RetainedRevisions != 5 || resp.DesiredRetention.ConfiguredRetention != 3 {
		t.Fatalf("retention status = %#v, want retained 5 configured 3", resp.DesiredRetention)
	}
	if resp.DesiredRetention.StatusError != "" {
		t.Fatalf("unexpected status error: %q", resp.DesiredRetention.StatusError)
	}
}

func TestHandleClusterStatusReportsRetentionStoreError(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	resp := l.handleClusterStatus()
	if resp.DesiredRetention == nil {
		t.Fatal("retention status is nil")
	}
	if resp.DesiredRetention.StatusError == "" {
		t.Fatal("expected explicit retention status error when store is unavailable")
	}
}

func TestRetentionStatusRecordsActivityAndFailure(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	store := &leaderRecordingStore{revisions: []string{"rev1"}}
	l.core.SetDesiredStateStore(store)
	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	l.core.SetDesiredStateRetentionPolicy(policy)

	desired := model.NewDesiredState(*genClusterConfig())
	if err := l.persistDesiredStateToStoreWithRetention(store, desired); err != nil {
		t.Fatalf("successful prune: %v", err)
	}
	store.pruneErr = errTestPruneFailure
	_ = l.persistDesiredStateToStoreWithRetention(store, desired)

	status := l.core.RetentionStatus()
	if status.PruneRuns != 2 {
		t.Fatalf("prune runs = %d, want 2", status.PruneRuns)
	}
	if status.PruneFailures != 1 {
		t.Fatalf("prune failures = %d, want 1", status.PruneFailures)
	}
	if status.LastPruneError == "" {
		t.Fatal("last prune error is empty")
	}
	if status.LastPruneTime.IsZero() {
		t.Fatal("last prune time is zero")
	}
	if status.ConfiguredRetention != 2 {
		t.Fatalf("configured retention = %d, want 2", status.ConfiguredRetention)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

const errTestPruneFailure = errString("injected prune failure")
