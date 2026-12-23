package consul

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/consul/api"
)

// TestConcurrentWritersAndPrunerNeverDeleteCurrent proves the prune transaction
// fences against concurrent current-pointer advances. The pruner may skip a
// candidate it raced with, but it must never delete a revision that is current
// at the time of its delete transaction.
func TestConcurrentWritersAndPrunerNeverDeleteCurrent(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	for _, revision := range []string{"rev0", "rev1", "rev2", "rev3", "rev4", "rev5"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}
	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			revision := []string{"rev1", "rev2", "rev3", "rev4", "rev5"}[i%5]
			_, _ = store.PruneDesiredStateRevisionsWithPolicy("prod", policy, []string{revision})
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			revision := []string{"rev1", "rev2", "rev3", "rev4", "rev5"}[i%5]
			_ = store.SaveDesiredSnapshot("prod", revision, []byte(`{"cluster_name":"prod","revision":"`+revision+`"}`))
		}(i)
	}
	wg.Wait()

	current, err := store.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load current: %v", err)
	}
	var state struct {
		Revision string `json:"revision"`
	}
	if err := unmarshalJSON(current, &state); err != nil {
		t.Fatalf("decode current: %v", err)
	}
	if state.Revision == "" {
		t.Fatal("current revision is empty")
	}
	if _, err := store.LoadDesiredRevision("prod", state.Revision); err != nil {
		t.Fatalf("current revision %q was deleted: %v", state.Revision, err)
	}
}

func TestPruneDoesNotDeleteRevisionWhenCurrentChangesDuringTransaction(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	for _, revision := range []string{"rev1", "rev2", "rev3", "rev4"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}

	// Replace rev1's delete CAS with a concurrent current-pointer advance.
	// The transaction must fail rather than delete the now-current rev1.
	injected := false
	fake.beforeTxn = func(ops api.KVTxnOps) {
		if injected {
			return
		}
		for _, op := range ops {
			if op.Verb == api.KVDeleteCAS && op.Key == desiredRevisionKey("prod", "rev1") {
				injected = true
				_ = store.SaveDesiredSnapshot("prod", "rev1", []byte(`{"cluster_name":"prod","revision":"rev1"}`))
			}
		}
	}
	if _, err := store.PruneDesiredStateRevisionsWithPolicy("prod", model.DesiredStateRetentionPolicy{Keep: 1}, nil); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, err := store.LoadDesiredRevision("prod", "rev1"); err != nil {
		t.Fatalf("rev1 was pruned after becoming current: %v", err)
	}
}

func TestConcurrentPrunersAreIdempotent(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	for _, revision := range []string{"rev1", "rev2", "rev3", "rev4", "rev5", "rev6"} {
		saveTestDesiredRevision(t, store, "prod", revision)
	}

	// Force the first delete transaction from each pruner to overlap. Both may
	// observe the same candidates; DeleteCAS must make the loser a no-op rather
	// than an error. The hook runs before the fake's lock, so waiting here does
	// not deadlock the transaction path.
	var arrivals atomic.Int32
	bothListed := make(chan struct{})
	var closeOnce sync.Once
	fake.beforeTxn = func(api.KVTxnOps) {
		if arrivals.Add(1) >= 2 {
			closeOnce.Do(func() { close(bothListed) })
		}
		<-bothListed
	}

	policy, err := model.NewDesiredStateRetentionPolicy(2)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan int, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			deleted, err := store.PruneDesiredStateRevisionsWithPolicy("prod", policy, nil)
			results <- deleted
			errs <- err
		}()
	}
	close(start)

	totalDeleted := 0
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent prune: %v", err)
		}
		totalDeleted += <-results
	}
	if totalDeleted > 4 {
		t.Fatalf("combined deleted = %d, want at most 4", totalDeleted)
	}
	got := revisionSet(t, store, "prod")
	if len(got) != 2 || !got["rev5"] || !got["rev6"] {
		t.Fatalf("revisions after concurrent prune = %v, want rev5 and rev6", got)
	}
	current, err := store.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load current after concurrent prune: %v", err)
	}
	var state struct {
		Revision string `json:"revision"`
	}
	if err := unmarshalJSON(current, &state); err != nil {
		t.Fatalf("decode current after concurrent prune: %v", err)
	}
	if _, err := store.LoadDesiredRevision("prod", state.Revision); err != nil {
		t.Fatalf("current revision %q was deleted: %v", state.Revision, err)
	}
}

func unmarshalJSON(data []byte, out interface{}) error {
	return json.Unmarshal(data, out)
}
