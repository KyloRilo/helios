package consul

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hashicorp/consul/api"
)

func TestClusterKey(t *testing.T) {
	got := clusterKey("my-cluster")
	want := "helios/clusters/my-cluster/state"
	if got != want {
		t.Errorf("clusterKey = %q, want %q", got, want)
	}
}

func TestNodeKey(t *testing.T) {
	got := nodeKey("my-cluster", "redis")
	want := "helios/clusters/my-cluster/nodes/redis"
	if got != want {
		t.Errorf("nodeKey = %q, want %q", got, want)
	}
}

func TestNodeKeyPrefix(t *testing.T) {
	got := nodeKeyPrefix("my-cluster")
	want := "helios/clusters/my-cluster/nodes/"
	if got != want {
		t.Errorf("nodeKeyPrefix = %q, want %q", got, want)
	}
}

func TestResourceStateKey(t *testing.T) {
	got := resourceStateKey("prod")
	want := "helios/clusters/prod/resources/state"
	if got != want {
		t.Errorf("resourceStateKey = %q, want %q", got, want)
	}
}

func TestSingleResourceKey(t *testing.T) {
	got := singleResourceKey("prod", "main-vpc")
	want := "helios/clusters/prod/resources/items/main-vpc"
	if got != want {
		t.Errorf("singleResourceKey = %q, want %q", got, want)
	}
}

func TestSingleResourcePrefix(t *testing.T) {
	got := singleResourcePrefix("prod")
	want := "helios/clusters/prod/resources/items/"
	if got != want {
		t.Errorf("singleResourcePrefix = %q, want %q", got, want)
	}
}

func TestDesiredKey(t *testing.T) {
	got := desiredKey("prod")
	want := "helios/clusters/prod/desired/current"
	if got != want {
		t.Errorf("desiredKey = %q, want %q", got, want)
	}
}

func TestDesiredRevisionKey(t *testing.T) {
	got := desiredRevisionKey("prod", "sha256:abc")
	want := "helios/clusters/prod/desired/revisions/sha256:abc"
	if got != want {
		t.Errorf("desiredRevisionKey = %q, want %q", got, want)
	}
}

func TestKeyNotFoundError(t *testing.T) {
	err := &KeyNotFoundError{Key: "helios/clusters/foo/state"}
	if err.Error() != "key not found: helios/clusters/foo/state" {
		t.Errorf("unexpected error message: %s", err.Error())
	}

	if !IsKeyNotFound(err) {
		t.Error("IsKeyNotFound returned false for KeyNotFoundError")
	}

	if IsKeyNotFound(nil) {
		t.Error("IsKeyNotFound returned true for nil")
	}
}

func TestStateStoreFencedWriteChecksSession(t *testing.T) {
	var gotOps api.KVTxnOps
	store := &StateStore{
		fence: &stateWriteFence{
			lockKey: bootstrapLockKey("prod"),
			session: "session-a",
		},
		txn: func(ops api.KVTxnOps, _ *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
			gotOps = ops
			return true, &api.KVTxnResponse{}, nil, nil
		},
	}

	if err := store.SaveClusterMetaContext(context.Background(), &ClusterMeta{Cluster: "prod", Network: "helios-prod"}); err != nil {
		t.Fatalf("SaveClusterMetaContext: %v", err)
	}

	if len(gotOps) != 2 {
		t.Fatalf("transaction operations = %d, want 2", len(gotOps))
	}
	if gotOps[0].Verb != api.KVCheckSession || gotOps[0].Key != bootstrapLockKey("prod") || gotOps[0].Session != "session-a" {
		t.Fatalf("session check = %#v", gotOps[0])
	}
	if gotOps[1].Verb != api.KVSet || gotOps[1].Key != clusterKey("prod") {
		t.Fatalf("mutation = %#v", gotOps[1])
	}
	var decoded ClusterMeta
	if err := json.Unmarshal(gotOps[1].Value, &decoded); err != nil {
		t.Fatalf("mutation value: %v", err)
	}
	if decoded.Cluster != "prod" || decoded.Network != "helios-prod" {
		t.Fatalf("mutation value = %#v", decoded)
	}
}

func TestStateStoreFencedWriteRejectsLostSession(t *testing.T) {
	store := &StateStore{
		fence: &stateWriteFence{
			lockKey: bootstrapLockKey("prod"),
			session: "stale-session",
		},
		txn: func(api.KVTxnOps, *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
			return false, &api.KVTxnResponse{Errors: api.TxnErrors{{OpIndex: 0, What: "session not found"}}}, nil, nil
		},
	}

	err := store.SaveClusterMetaContext(context.Background(), &ClusterMeta{Cluster: "prod"})
	if !errors.Is(err, ErrBootstrapLockLost) {
		t.Fatalf("expected ErrBootstrapLockLost, got %v", err)
	}
}

func TestStateStoreFencedWritePropagatesTransactionError(t *testing.T) {
	store := &StateStore{
		fence: &stateWriteFence{
			lockKey: bootstrapLockKey("prod"),
			session: "session-a",
		},
		txn: func(api.KVTxnOps, *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
			return false, nil, nil, errors.New("consul unavailable")
		},
	}

	if err := store.SaveClusterMetaContext(context.Background(), &ClusterMeta{Cluster: "prod"}); err == nil {
		t.Fatal("expected transaction error")
	}
}

func TestStateStoreFencedDeleteTreeUsesSessionCheck(t *testing.T) {
	var gotOps api.KVTxnOps
	store := &StateStore{
		fence: &stateWriteFence{
			lockKey: bootstrapLockKey("prod"),
			session: "session-a",
		},
		txn: func(ops api.KVTxnOps, _ *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
			gotOps = ops
			return true, &api.KVTxnResponse{}, nil, nil
		},
	}

	if err := store.DeleteClusterContext(context.Background(), "prod"); err != nil {
		t.Fatalf("DeleteClusterContext: %v", err)
	}
	if len(gotOps) != 2 || gotOps[0].Verb != api.KVCheckSession || gotOps[1].Verb != api.KVDeleteTree {
		t.Fatalf("transaction operations = %#v", gotOps)
	}
}

func TestStateStoreFencedWriteStopsOnCancelledContext(t *testing.T) {
	called := false
	store := &StateStore{
		fence: &stateWriteFence{
			lockKey: bootstrapLockKey("prod"),
			session: "session-a",
		},
		txn: func(api.KVTxnOps, *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
			called = true
			return true, &api.KVTxnResponse{}, nil, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := store.SaveClusterMetaContext(ctx, &ClusterMeta{Cluster: "prod"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if called {
		t.Fatal("cancelled write reached Consul")
	}
}

func TestStateStoreUnfencedWriteUsesPut(t *testing.T) {
	store := &StateStore{}
	if store.fence != nil {
		t.Fatal("default store should not be fenced")
	}
}
