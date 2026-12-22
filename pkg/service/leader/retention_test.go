package leader

import (
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

type leaderRetentionCall struct {
	Cluster   string
	Keep      int
	Protected []string
}

type leaderRecordingStore struct {
	saved      []*model.DesiredState
	prunes     []leaderRetentionCall
	saveErr    error
	pruneErr   error
	deleted    int
	currentRev string
	revisions  []string
}

func (s *leaderRecordingStore) SaveDesiredState(state *model.DesiredState) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	clone := *state
	s.saved = append(s.saved, &clone)
	s.currentRev = state.Revision
	s.revisions = append(s.revisions, state.Revision)
	return nil
}

func (s *leaderRecordingStore) LoadDesiredState(string) (*model.DesiredState, error) {
	return nil, errors.New("not implemented")
}

func (s *leaderRecordingStore) LoadDesiredStateByRevision(string, string) (*model.DesiredState, error) {
	return nil, errors.New("not implemented")
}

func (s *leaderRecordingStore) ListDesiredStateRevisions(string) ([]string, error) {
	return append([]string(nil), s.revisions...), nil
}

func (s *leaderRecordingStore) PruneDesiredStateRevisions(string, int) (int, error) {
	return 0, nil
}

func (s *leaderRecordingStore) PruneDesiredStateRevisionsWithPolicy(cluster string, policy model.DesiredStateRetentionPolicy, protected []string) (int, error) {
	s.prunes = append(s.prunes, leaderRetentionCall{
		Cluster:   cluster,
		Keep:      policy.Keep,
		Protected: append([]string(nil), protected...),
	})
	if s.pruneErr != nil {
		return s.deleted, s.pruneErr
	}
	return s.deleted, nil
}

func (s *leaderRecordingStore) DeleteDesiredState(string) error {
	return nil
}

func TestLeaderApplyNoChangesAutoPrunes(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	store := &leaderRecordingStore{}
	l.desiredStore = store

	desired := model.NewDesiredState(*genClusterConfig())
	resp := l.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", desired))
	if !resp.Success {
		t.Fatalf("no-change apply failed: %s", resp.Error)
	}
	if len(store.saved) != 1 || len(store.prunes) != 1 {
		t.Fatalf("saved=%d prunes=%d, want 1/1", len(store.saved), len(store.prunes))
	}
	if store.prunes[0].Cluster != desired.ClusterName || store.prunes[0].Keep != model.DefaultDesiredStateRetention {
		t.Fatalf("prune call = %#v", store.prunes[0])
	}
	if got := store.prunes[0].Protected; len(got) != 1 || got[0] != desired.Revision {
		t.Fatalf("protected = %v, want just-written revision", got)
	}
}

func TestLeaderChangedApplyPrunesOnceThroughCore(t *testing.T) {
	provider := newRecordingProvider("docker")
	base := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newPlanTestLeader(t, base, provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	store := &leaderRecordingStore{}
	l.desiredStore = store
	l.core.SetDesiredStateStore(store)
	l.core.SetDesiredStateRetentionPolicy(model.DefaultDesiredStateRetentionPolicy())

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "web", Image: "nginx:1.27"},
		},
	})
	resp := l.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", desired))
	if !resp.Success {
		t.Fatalf("apply failed: %s", resp.Error)
	}
	if len(store.saved) != 1 {
		t.Fatalf("desired saves = %d, want exactly 1 Core save", len(store.saved))
	}
	if len(store.prunes) != 1 {
		t.Fatalf("prunes = %d, want exactly 1", len(store.prunes))
	}
}

func TestLeaderApplyPruneFailureIsActionableAndDoesNotRollback(t *testing.T) {
	provider := newRecordingProvider("docker")
	base := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newPlanTestLeader(t, base, provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	store := &leaderRecordingStore{pruneErr: errors.New("consul unavailable"), deleted: 1}
	l.desiredStore = store
	l.core.SetDesiredStateStore(store)
	l.core.SetDesiredStateRetentionPolicy(model.DefaultDesiredStateRetentionPolicy())

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "web", Image: "nginx:1.27"},
		},
	})
	resp := l.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Success || !strings.Contains(resp.Error, "pruning desired state revisions") || !strings.Contains(resp.Error, "1") {
		t.Fatalf("expected actionable prune failure, got %#v", resp)
	}
	if provider.createdNode("web") == nil {
		t.Fatal("provider was rolled back or not called")
	}
	if store.currentRev != desired.Revision {
		t.Fatalf("current revision changed to %q, want %q", store.currentRev, desired.Revision)
	}
}

func TestLeaderNoChangeSaveFailureDoesNotPrune(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	store := &leaderRecordingStore{saveErr: errors.New("consul unavailable")}
	l.desiredStore = store

	desired := model.NewDesiredState(*genClusterConfig())
	resp := l.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Success {
		t.Fatal("expected save failure")
	}
	if len(store.prunes) != 0 {
		t.Fatalf("prune called after save failure: %d", len(store.prunes))
	}
}

func TestPersistDesiredStateToStoreWithRetentionSavesThenPrunes(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	store := &leaderRecordingStore{}
	desired := model.NewDesiredState(*genClusterConfig())

	if err := l.persistDesiredStateToStoreWithRetention(store, desired); err != nil {
		t.Fatalf("persist with retention: %v", err)
	}
	if len(store.saved) != 1 || len(store.prunes) != 1 {
		t.Fatalf("saved=%d prunes=%d, want 1/1", len(store.saved), len(store.prunes))
	}
}

func TestPersistDesiredStateToStoreWithRetentionSaveFailureSkipsPrune(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	store := &leaderRecordingStore{saveErr: errors.New("disk full")}
	desired := model.NewDesiredState(*genClusterConfig())

	if err := l.persistDesiredStateToStoreWithRetention(store, desired); err == nil {
		t.Fatal("expected save failure")
	}
	if len(store.prunes) != 0 {
		t.Fatalf("prune called after save failure: %d", len(store.prunes))
	}
}

func TestLeaderRetentionGuardPreventsPruneAfterLeadershipLoss(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), nil)
	store := &leaderRecordingStore{}
	l.core.SetDesiredStateStore(store)
	l.core.SetRetentionGuard(func() error { return ErrNotLeader })

	desired := model.NewDesiredState(*genClusterConfig())
	err := l.persistDesiredStateToStoreWithRetention(store, desired)
	if err == nil || !strings.Contains(err.Error(), "not the raft leader") {
		t.Fatalf("expected leadership error, got %v", err)
	}
	if len(store.saved) != 1 {
		t.Fatalf("desired saves = %d, want save to remain durable", len(store.saved))
	}
	if len(store.prunes) != 0 {
		t.Fatalf("pruned after leadership loss: %d", len(store.prunes))
	}
}
