package consul

import (
	"fmt"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func saveTestDesiredRevision(t *testing.T, store *StateStore, cluster, revision string) {
	t.Helper()
	data := []byte(fmt.Sprintf(`{"cluster_name":%q,"revision":%q}`, cluster, revision))
	if err := store.SaveDesiredSnapshot(cluster, revision, data); err != nil {
		t.Fatalf("save %s: %v", revision, err)
	}
}

func revisionSet(t *testing.T, store *StateStore, cluster string) map[string]bool {
	t.Helper()
	revisions, err := store.ListDesiredRevisions(cluster)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	set := make(map[string]bool, len(revisions))
	for _, revision := range revisions {
		set[revision] = true
	}
	return set
}

func TestPruneWithPolicyProtectsCurrentAndCallerPins(t *testing.T) {
	store := testStateStore(newFakeKV())
	for _, revision := range []string{"rev1", "rev2", "rev3", "rev4", "rev5"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev2", []byte(`{"cluster_name":"prod","revision":"rev2"}`)); err != nil {
		t.Fatalf("set current rev2: %v", err)
	}

	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := store.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{"rev4"})
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}

	got := revisionSet(t, store, "prod")
	for _, want := range []string{"rev2", "rev4", "rev5"} {
		if !got[want] {
			t.Errorf("revision %s was not retained: %v", want, got)
		}
	}
	if got["rev1"] || got["rev3"] {
		t.Fatalf("unexpected unprotected revisions retained: %v", got)
	}
}

func TestPruneWithPolicyRetainsMoreThanKeepWhenPinsRequireIt(t *testing.T) {
	store := testStateStore(newFakeKV())
	for _, revision := range []string{"rev1", "rev2", "rev3"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	policy, err := model.NewDesiredStateRetentionPolicy(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{"rev1", "rev2"}); err != nil {
		t.Fatalf("prune: %v", err)
	}
	got := revisionSet(t, store, "prod")
	for _, want := range []string{"rev1", "rev2", "rev3"} {
		if !got[want] {
			t.Errorf("pinned revision %s was not retained: %v", want, got)
		}
	}
}

func TestPruneCompatibilityWrapperStillRetainsCurrentWithinKeep(t *testing.T) {
	store := testStateStore(newFakeKV())
	for _, revision := range []string{"rev1", "rev2", "rev3"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev1", []byte(`{"cluster_name":"prod","revision":"rev1"}`)); err != nil {
		t.Fatalf("set current rev1: %v", err)
	}
	deleted, err := store.PruneDesiredRevisions("prod", 2)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	got := revisionSet(t, store, "prod")
	if !got["rev1"] || !got["rev3"] || got["rev2"] {
		t.Fatalf("revisions = %v, want current rev1 and newest rev3", got)
	}
}

func TestPruneWithPolicyIsIdempotentAndRestartSafe(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	for _, revision := range []string{"rev1", "rev2", "rev3", "rev4"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{"rev1"})
	if err != nil {
		t.Fatalf("first prune: %v", err)
	}
	if first != 1 {
		t.Fatalf("first deleted = %d, want 1", first)
	}

	// Simulate a new process over the same Consul KV, then perform the normal
	// save-before-prune write sequence before applying configured retention.
	restarted := testStateStore(fake)
	second, err := restarted.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{"rev1"})
	if err != nil {
		t.Fatalf("restart prune: %v", err)
	}
	if second != 0 {
		t.Fatalf("second deleted = %d, want idempotent 0", second)
	}
	saveTestDesiredRevision(t, restarted, "prod", "rev5")
	deleted, err := restarted.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{"rev1"})
	if err != nil {
		t.Fatalf("post-restart write prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("post-restart write deleted = %d, want 1", deleted)
	}
	got := revisionSet(t, restarted, "prod")
	if len(got) != 3 || !got["rev1"] || !got["rev4"] || !got["rev5"] {
		t.Fatalf("revisions after restart write = %v, want rev1, rev4, and rev5", got)
	}
	current, err := restarted.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load current after restart write: %v", err)
	}
	var state struct {
		Revision string `json:"revision"`
	}
	if err := unmarshalJSON(current, &state); err != nil {
		t.Fatalf("decode current after restart write: %v", err)
	}
	if state.Revision != "rev5" {
		t.Fatalf("current revision = %q, want rev5", state.Revision)
	}
}

func TestPruneListFailureDoesNotDelete(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	for _, revision := range []string{"rev1", "rev2", "rev3"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	fake.failList = true

	deleted, err := store.PruneDesiredStateRevisionsWithPolicy("prod", model.DefaultDesiredStateRetentionPolicy(), nil)
	if err == nil {
		t.Fatal("expected list failure")
	}
	if deleted != 0 {
		t.Fatalf("deleted = %d, want 0", deleted)
	}
	fake.failList = false
	if got := revisionSet(t, store, "prod"); len(got) != 3 {
		t.Fatalf("revisions changed after list failure: %v", got)
	}
}

func TestPruneWithPolicyRejectsInvalidKeepWithoutDeleting(t *testing.T) {
	store := testStateStore(newFakeKV())
	saveTestDesiredRevision(t, store, "prod", "rev1")
	_, err := store.PruneDesiredStateRevisionsWithPolicy("prod", model.DesiredStateRetentionPolicy{Keep: 0}, nil)
	if err == nil {
		t.Fatal("expected invalid policy to fail")
	}
	if got := revisionSet(t, store, "prod"); len(got) != 1 {
		t.Fatalf("invalid policy changed revisions: %v", got)
	}
}

func TestDeleteDesiredStateRemovesRetentionWithoutMetadata(t *testing.T) {
	store := testStateStore(newFakeKV())
	for _, revision := range []string{"rev1", "rev2"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	if err := store.DeleteDesiredState("prod"); err != nil {
		t.Fatalf("delete desired: %v", err)
	}
	if got := revisionSet(t, store, "prod"); len(got) != 0 {
		t.Fatalf("revisions remain after cluster deletion: %v", got)
	}
	keys, err := store.list("helios/clusters/prod/")
	if err != nil {
		t.Fatalf("list cluster keys: %v", err)
	}
	for _, pair := range keys {
		if pair.Key == desiredKey("prod") || pair.Key == desiredRevisionPrefix("prod")+"rev1" {
			t.Fatalf("retention key remains after deletion: %s", pair.Key)
		}
	}
}
