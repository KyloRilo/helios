package consul

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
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

type fakeKV struct {
	mu         sync.Mutex
	data       map[string]*api.KVPair
	index      uint64
	beforeCAS  func(string)
	beforeTxn  func(api.KVTxnOps)
	failCAS    func(string) bool
	failCASErr func(string) error
	failTxnErr error
	beforeGet  func(string)
	failGet    bool
	failList   bool
}

func newFakeKV() *fakeKV {
	return &fakeKV{data: make(map[string]*api.KVPair)}
}

func cloneKVPair(p *api.KVPair) *api.KVPair {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Value = append([]byte(nil), p.Value...)
	return &cp
}

func (f *fakeKV) nextIndexLocked() uint64 {
	f.index++
	return f.index
}

func (f *fakeKV) Get(key string, _ *api.QueryOptions) (*api.KVPair, *api.QueryMeta, error) {
	if f.beforeGet != nil {
		f.beforeGet(key)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGet {
		return nil, nil, errors.New("injected get failure")
	}
	return cloneKVPair(f.data[key]), &api.QueryMeta{}, nil
}

func (f *fakeKV) Put(pair *api.KVPair, _ *api.WriteOptions) (*api.WriteMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putLocked(pair)
	return &api.WriteMeta{}, nil
}

func (f *fakeKV) putLocked(pair *api.KVPair) {
	idx := f.nextIndexLocked()
	if existing := f.data[pair.Key]; existing != nil {
		existing.Value = append([]byte(nil), pair.Value...)
		existing.Flags = pair.Flags
		existing.ModifyIndex = idx
		return
	}
	cp := cloneKVPair(pair)
	cp.CreateIndex = idx
	cp.ModifyIndex = idx
	f.data[pair.Key] = cp
}

func (f *fakeKV) CAS(pair *api.KVPair, _ *api.WriteOptions) (bool, *api.WriteMeta, error) {
	if f.beforeCAS != nil {
		f.beforeCAS(pair.Key)
	}
	if f.failCAS != nil && f.failCAS(pair.Key) {
		return false, &api.WriteMeta{}, nil
	}
	if f.failCASErr != nil {
		if err := f.failCASErr(pair.Key); err != nil {
			return false, nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	existing := f.data[pair.Key]
	if pair.ModifyIndex == 0 {
		if existing != nil {
			return false, &api.WriteMeta{}, nil
		}
	} else if existing == nil || existing.ModifyIndex != pair.ModifyIndex {
		return false, &api.WriteMeta{}, nil
	}
	f.putLocked(pair)
	return true, &api.WriteMeta{}, nil
}

func (f *fakeKV) Delete(key string, _ *api.WriteOptions) (*api.WriteMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.data, key)
	return &api.WriteMeta{}, nil
}

func (f *fakeKV) DeleteTree(prefix string, _ *api.WriteOptions) (*api.WriteMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key := range f.data {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			delete(f.data, key)
		}
	}
	return &api.WriteMeta{}, nil
}

func (f *fakeKV) List(prefix string, _ *api.QueryOptions) (api.KVPairs, *api.QueryMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failList {
		return nil, nil, errors.New("injected list failure")
	}
	var pairs api.KVPairs
	for key, pair := range f.data {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			pairs = append(pairs, cloneKVPair(pair))
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Key < pairs[j].Key })
	return pairs, &api.QueryMeta{}, nil
}

func (f *fakeKV) Txn(ops api.KVTxnOps, _ *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error) {
	if f.beforeTxn != nil {
		f.beforeTxn(ops)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failTxnErr != nil {
		return false, nil, nil, f.failTxnErr
	}

	resp := &api.KVTxnResponse{}
	for i, op := range ops {
		existing := f.data[op.Key]
		ok := false
		switch op.Verb {
		case api.KVCAS:
			if op.Index == 0 {
				ok = existing == nil
			} else {
				ok = existing != nil && existing.ModifyIndex == op.Index
			}
		case api.KVCheckIndex:
			ok = existing != nil && existing.ModifyIndex == op.Index
		case api.KVCheckNotExists:
			ok = existing == nil
		case api.KVCheckSession:
			ok = existing != nil && existing.Session == op.Session
		case api.KVSet:
			ok = true
		case api.KVDelete, api.KVDeleteCAS:
			ok = op.Verb == api.KVDelete || (existing != nil && existing.ModifyIndex == op.Index)
		case api.KVDeleteTree:
			ok = true
		}
		if !ok {
			resp.Errors = append(resp.Errors, &api.TxnError{OpIndex: i, What: "operation failed"})
			return false, resp, &api.QueryMeta{}, nil
		}
	}

	for _, op := range ops {
		switch op.Verb {
		case api.KVCAS, api.KVSet:
			f.putLocked(&api.KVPair{Key: op.Key, Value: op.Value, Flags: op.Flags})
			resp.Results = append(resp.Results, cloneKVPair(f.data[op.Key]))
		case api.KVCheckIndex, api.KVCheckNotExists:
			resp.Results = append(resp.Results, cloneKVPair(f.data[op.Key]))
		case api.KVDelete, api.KVDeleteCAS:
			delete(f.data, op.Key)
		case api.KVDeleteTree:
			for key := range f.data {
				if len(key) >= len(op.Key) && key[:len(op.Key)] == op.Key {
					delete(f.data, key)
				}
			}
		}
	}
	return true, resp, &api.QueryMeta{}, nil
}

func (f *fakeKV) setRaw(key string, value []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := f.nextIndexLocked()
	if existing := f.data[key]; existing != nil {
		existing.Value = append([]byte(nil), value...)
		existing.ModifyIndex = idx
		return
	}
	f.data[key] = &api.KVPair{Key: key, Value: append([]byte(nil), value...), CreateIndex: idx, ModifyIndex: idx}
}

func testStateStore(kv kvStore) *StateStore {
	return &StateStore{kv: kv}
}

func newFencedTestStateStore(t *testing.T) (*StateStore, *fakeKV) {
	t.Helper()
	fake := newFakeKV()
	fake.mu.Lock()
	fake.data["helios/bootstrap/prod/lock"] = &api.KVPair{
		Key:         "helios/bootstrap/prod/lock",
		Value:       []byte("owner"),
		Session:     "session-a",
		CreateIndex: 1,
		ModifyIndex: 1,
	}
	fake.index = 1
	fake.mu.Unlock()
	store := testStateStore(fake).withFence(&stateWriteFence{
		lockKey: "helios/bootstrap/prod/lock",
		session: "session-a",
	})
	return store, fake
}

func requireFencedMutation(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrBootstrapLockLost) {
		t.Fatalf("error = %v, want ErrBootstrapLockLost", err)
	}
}

func assertFencedTxnHasSessionCheck(t *testing.T, ops api.KVTxnOps) {
	t.Helper()
	if len(ops) == 0 || ops[0].Verb != api.KVCheckSession {
		t.Fatalf("first txn op = %#v, want session check", ops)
	}
	if ops[0].Key != "helios/bootstrap/prod/lock" || ops[0].Session != "session-a" {
		t.Fatalf("session check = %#v", ops[0])
	}
}

func TestStateStoreFencedWritesCheckSession(t *testing.T) {
	tests := []struct {
		name string
		run  func(*StateStore) error
	}{
		{"cluster metadata", func(s *StateStore) error {
			return s.SaveClusterMetaContext(context.Background(), &ClusterMeta{Cluster: "prod", Network: "changed"})
		}},
		{"node state", func(s *StateStore) error {
			return s.SaveNodeStateContext(context.Background(), "prod", &NodeState{Name: "n1", Status: "UP"})
		}},
		{"desired current", func(s *StateStore) error {
			return s.SaveDesiredState("prod", []byte(`{"revision":"rev2"}`))
		}},
		{"desired fallback", func(s *StateStore) error {
			return s.SaveDesiredState("prod", []byte(`{"cluster_name":"prod"}`))
		}},
		{"desired revision", func(s *StateStore) error {
			return s.SaveDesiredRevision("prod", "rev2", []byte(`{"revision":"rev2"}`))
		}},
		{"delete desired", func(s *StateStore) error {
			return s.DeleteDesiredState("prod")
		}},
		{"delete desired revision", func(s *StateStore) error {
			return s.DeleteDesiredRevision("prod", "rev2")
		}},
		{"resource state", func(s *StateStore) error {
			return s.SaveResourceState("prod", []byte(`{"resources":[]}`))
		}},
		{"single resource", func(s *StateStore) error {
			return s.SaveSingleResource("prod", "web", []byte(`{"id":"web"}`))
		}},
		{"delete resource state", func(s *StateStore) error {
			return s.DeleteResourceState("prod")
		}},
		{"delete cluster", func(s *StateStore) error {
			return s.DeleteCluster("prod")
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, fake := newFencedTestStateStore(t)
			var txnOps []api.KVTxnOps
			fake.beforeTxn = func(ops api.KVTxnOps) {
				txnOps = append(txnOps, append(api.KVTxnOps(nil), ops...))
			}
			if err := tc.run(store); err != nil {
				t.Fatalf("write: %v", err)
			}
			if len(txnOps) == 0 {
				t.Fatal("write did not use a transaction")
			}
			for _, ops := range txnOps {
				assertFencedTxnHasSessionCheck(t, ops)
			}
		})
	}
}

func TestStateStoreFencedWritesFailWhenSessionLost(t *testing.T) {
	tests := []struct {
		name string
		run  func(*StateStore) error
	}{
		{"cluster metadata", func(s *StateStore) error {
			return s.SaveClusterMetaContext(context.Background(), &ClusterMeta{Cluster: "prod", Network: "changed"})
		}},
		{"node state", func(s *StateStore) error {
			return s.SaveNodeStateContext(context.Background(), "prod", &NodeState{Name: "n1", Status: "UP"})
		}},
		{"desired current", func(s *StateStore) error {
			return s.SaveDesiredState("prod", []byte(`{"revision":"rev3"}`))
		}},
		{"desired fallback", func(s *StateStore) error {
			return s.SaveDesiredState("prod", []byte(`{"cluster_name":"prod"}`))
		}},
		{"desired revision", func(s *StateStore) error {
			return s.SaveDesiredRevision("prod", "rev3", []byte(`{"revision":"rev3"}`))
		}},
		{"delete desired", func(s *StateStore) error {
			return s.DeleteDesiredState("prod")
		}},
		{"delete desired revision", func(s *StateStore) error {
			return s.DeleteDesiredRevision("prod", "rev4")
		}},
		{"resource state", func(s *StateStore) error {
			return s.SaveResourceState("prod", []byte(`{"resources":[]}`))
		}},
		{"single resource", func(s *StateStore) error {
			return s.SaveSingleResource("prod", "web", []byte(`{"id":"web"}`))
		}},
		{"delete resource state", func(s *StateStore) error {
			return s.DeleteResourceState("prod")
		}},
		{"delete node", func(s *StateStore) error {
			return s.DeleteNodeState("prod", "n1")
		}},
		{"delete cluster", func(s *StateStore) error {
			return s.DeleteCluster("prod")
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, fake := newFencedTestStateStore(t)
			baseline := []byte(`{"baseline":true}`)
			fake.setRaw("helios/clusters/prod/state", baseline)
			fake.setRaw("helios/clusters/prod/nodes/n1", baseline)
			fake.setRaw("helios/clusters/prod/desired/current", baseline)
			fake.setRaw("helios/clusters/prod/desired/revisions/rev4", baseline)
			fake.setRaw("helios/clusters/prod/resources/state", baseline)
			fake.setRaw("helios/clusters/prod/resources/items/web", baseline)
			fake.data["helios/bootstrap/prod/lock"].Session = "replacement-session"

			before := make(map[string]uint64)
			for key, pair := range fake.data {
				before[key] = pair.ModifyIndex
			}

			requireFencedMutation(t, tc.run(store))

			for key, pair := range fake.data {
				if before[key] != pair.ModifyIndex {
					t.Fatalf("key %s changed despite lost session", key)
				}
			}
		})
	}
}

func TestStateStoreFencedDesiredSnapshotPreservesImmutability(t *testing.T) {
	store, _ := newFencedTestStateStore(t)
	rev1 := []byte(`{"cluster_name":"prod","revision":"rev1"}`)
	rev2 := []byte(`{"cluster_name":"prod","revision":"rev2"}`)
	rev1Changed := []byte(`{"cluster_name":"prod","revision":"rev1","changed":true}`)

	if err := store.SaveDesiredSnapshot("prod", "rev1", rev1); err != nil {
		t.Fatalf("save rev1: %v", err)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev2", rev2); err != nil {
		t.Fatalf("save rev2: %v", err)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev1", rev1Changed); err == nil {
		t.Fatal("expected immutable revision conflict")
	}
	current, err := store.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load current: %v", err)
	}
	if string(current) != string(rev2) {
		t.Fatalf("current = %s, want rev2", current)
	}
}

func TestStateStoreFencedResourceCASRetries(t *testing.T) {
	store, fake := newFencedTestStateStore(t)
	if err := store.SaveSingleResource("prod", "web", []byte(`{"writer":"first"}`)); err != nil {
		t.Fatalf("create: %v", err)
	}

	injected := false
	fake.beforeTxn = func(ops api.KVTxnOps) {
		if injected {
			return
		}
		injected = true
		fake.setRaw(singleResourceKey("prod", "web"), []byte(`{"writer":"other"}`))
	}
	if err := store.SaveSingleResource("prod", "web", []byte(`{"writer":"updated"}`)); err != nil {
		t.Fatalf("update after conflict: %v", err)
	}
	got, err := store.LoadSingleResource("prod", "web")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(got) != `{"writer":"updated"}` {
		t.Fatalf("value = %s", got)
	}
}

func TestStateStoreFencedPruneChecksSession(t *testing.T) {
	store, fake := newFencedTestStateStore(t)
	for _, rev := range []string{"rev1", "rev2", "rev3"} {
		data := []byte(fmt.Sprintf(`{"cluster_name":"prod","revision":%q}`, rev))
		if err := store.SaveDesiredSnapshot("prod", rev, data); err != nil {
			t.Fatalf("save %s: %v", rev, err)
		}
	}

	var txnOps []api.KVTxnOps
	fake.beforeTxn = func(ops api.KVTxnOps) {
		txnOps = append(txnOps, append(api.KVTxnOps(nil), ops...))
	}
	deleted, err := store.PruneDesiredRevisions("prod", 2)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if len(txnOps) == 0 {
		t.Fatal("prune did not use a transaction")
	}
	for _, ops := range txnOps {
		assertFencedTxnHasSessionCheck(t, ops)
	}
}

func TestStateStoreFencedPruneStopsWhenSessionLost(t *testing.T) {
	store, fake := newFencedTestStateStore(t)
	for _, rev := range []string{"rev1", "rev2", "rev3"} {
		data := []byte(fmt.Sprintf(`{"cluster_name":"prod","revision":%q}`, rev))
		if err := store.SaveDesiredSnapshot("prod", rev, data); err != nil {
			t.Fatalf("save %s: %v", rev, err)
		}
	}
	fake.data["helios/bootstrap/prod/lock"].Session = "replacement-session"
	before := make(map[string]uint64)
	for key, pair := range fake.data {
		before[key] = pair.ModifyIndex
	}

	if _, err := store.PruneDesiredRevisions("prod", 2); !errors.Is(err, ErrBootstrapLockLost) {
		t.Fatalf("error = %v, want ErrBootstrapLockLost", err)
	}
	for key, pair := range fake.data {
		if before[key] != pair.ModifyIndex {
			t.Fatalf("key %s changed despite lost session", key)
		}
	}
}

func TestStateStoreFencedCancelledContextStopsMutation(t *testing.T) {
	store, fake := newFencedTestStateStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := store.SaveClusterMetaContext(ctx, &ClusterMeta{Cluster: "prod"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if len(fake.data) != 1 {
		t.Fatalf("mutation occurred with cancelled context: %d keys", len(fake.data))
	}
}

func TestStateStoreLeaderConfigRoundTripAndNotFound(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)

	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:        "api",
			Image:       "nginx:1.27",
			Environment: map[string]string{"LOG_LEVEL": "info"},
		}},
	}
	snapshot := model.NewLeaderConfigSnapshot(cluster, "sha256:rev1")
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := store.SaveLeaderConfig("prod", data); err != nil {
		t.Fatalf("save leader config: %v", err)
	}
	got, err := store.LoadLeaderConfig("prod")
	if err != nil {
		t.Fatalf("load leader config: %v", err)
	}
	decoded, err := model.UnmarshalLeaderConfigSnapshot(got)
	if err != nil {
		t.Fatalf("decode leader config: %v", err)
	}
	if decoded.Cluster.Name != "prod" || decoded.Revision != "sha256:rev1" {
		t.Fatalf("decoded snapshot = %#v", decoded)
	}
	if decoded.Cluster.Services[0].Environment["LOG_LEVEL"] != model.RedactedEnvValue() {
		t.Fatal("leader config must redact literal environment values")
	}
	if _, ok := fake.data[leaderConfigKey("prod")]; !ok {
		t.Fatalf("expected config key %q", leaderConfigKey("prod"))
	}

	if _, err := store.LoadLeaderConfig("missing"); !IsKeyNotFound(err) {
		t.Fatalf("expected key-not-found, got %v", err)
	}

	if err := store.DeleteLeaderConfig("prod"); err != nil {
		t.Fatalf("delete leader config: %v", err)
	}
	if _, err := store.LoadLeaderConfig("prod"); !IsKeyNotFound(err) {
		t.Fatalf("expected key-not-found after delete, got %v", err)
	}
}

func TestConsulStateStoreLeaderConfigRoundTrip(t *testing.T) {
	fake := newFakeKV()
	store := &ConsulStateStore{store: testStateStore(fake)}
	cluster := model.HCluster{
		Name:     "prod",
		Services: []model.HService{{Name: "api", Image: "nginx:1.27"}},
	}
	snapshot := model.NewLeaderConfigSnapshot(cluster, "sha256:rev1")
	if err := store.SaveLeaderConfigSnapshot(snapshot); err != nil {
		t.Fatalf("SaveLeaderConfigSnapshot: %v", err)
	}
	got, err := store.LoadLeaderConfigSnapshot("prod")
	if err != nil {
		t.Fatalf("LoadLeaderConfigSnapshot: %v", err)
	}
	if got.Cluster.Name != "prod" || got.Revision != "sha256:rev1" {
		t.Fatalf("snapshot = %#v", got)
	}
}

func TestStateStoreSaveSingleResourceCreateOnlyAndRetries(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)

	if err := store.SaveSingleResource("prod", "web", []byte(`{"id":"first"}`)); err != nil {
		t.Fatalf("create single resource: %v", err)
	}

	injected := false
	fake.beforeCAS = func(key string) {
		if !injected {
			injected = true
			fake.setRaw(key, []byte(`{"id":"concurrent"}`))
		}
	}
	if err := store.SaveSingleResource("prod", "web", []byte(`{"id":"updated"}`)); err != nil {
		t.Fatalf("update single resource: %v", err)
	}

	got, err := store.LoadSingleResource("prod", "web")
	if err != nil {
		t.Fatalf("load single resource: %v", err)
	}
	if string(got) != `{"id":"updated"}` {
		t.Fatalf("value = %s, want updated value", got)
	}
}

func TestStateStoreBoundedCASRetries(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)

	fake.beforeCAS = func(key string) {
		fake.setRaw(key, []byte(`{"writer":"other"}`))
	}

	err := store.SaveSingleResource("prod", "web", []byte(`{"writer":"me"}`))
	if err == nil {
		t.Fatal("expected bounded CAS failure")
	}
	if want := fmt.Sprintf("after %d attempts", maxCASRetries); !contains(err.Error(), want) {
		t.Fatalf("error = %v, want mention of %q", err, want)
	}
}

func TestStateStoreDesiredSnapshotAtomicAndImmutable(t *testing.T) {
	store := testStateStore(newFakeKV())
	rev1 := []byte(`{"cluster_name":"prod","revision":"rev1","resources":[]}`)
	rev2 := []byte(`{"cluster_name":"prod","revision":"rev2","resources":[]}`)
	rev1Changed := []byte(`{"cluster_name":"prod","revision":"rev1","resources":[1]}`)

	if err := store.SaveDesiredSnapshot("prod", "rev1", rev1); err != nil {
		t.Fatalf("save rev1: %v", err)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev2", rev2); err != nil {
		t.Fatalf("save rev2: %v", err)
	}
	if err := store.SaveDesiredSnapshot("prod", "rev1", rev1Changed); err == nil {
		t.Fatal("expected immutable revision conflict")
	}

	current, err := store.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load current: %v", err)
	}
	if string(current) != string(rev2) {
		t.Fatalf("current = %s, want rev2 after rejected revision write", current)
	}
	stored, err := store.LoadDesiredRevision("prod", "rev1")
	if err != nil {
		t.Fatalf("load rev1: %v", err)
	}
	if string(stored) != string(rev1) {
		t.Fatalf("rev1 = %s, want original content", stored)
	}
}

func TestStateStorePruneRetainsActiveRevision(t *testing.T) {
	store := testStateStore(newFakeKV())

	for _, rev := range []string{"rev1", "rev2", "rev3"} {
		data := []byte(fmt.Sprintf(`{"cluster_name":"prod","revision":%q}`, rev))
		if err := store.SaveDesiredSnapshot("prod", rev, data); err != nil {
			t.Fatalf("save %s: %v", rev, err)
		}
	}
	if err := store.SaveDesiredSnapshot("prod", "rev1", []byte(`{"cluster_name":"prod","revision":"rev1"}`)); err != nil {
		t.Fatalf("reset current to rev1: %v", err)
	}

	deleted, err := store.PruneDesiredRevisions("prod", 2)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	revisions, err := store.ListDesiredRevisions("prod")
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	want := map[string]bool{"rev1": true, "rev3": true}
	if len(revisions) != 2 || !want[revisions[0]] || !want[revisions[1]] {
		t.Fatalf("revisions = %v, want rev1 and rev3", revisions)
	}

	before, _ := store.ListDesiredRevisions("prod")
	if _, err := store.PruneDesiredRevisions("prod", 0); err == nil {
		t.Fatal("expected retention 0 to fail")
	}
	if _, err := store.PruneDesiredRevisions("prod", -1); err == nil {
		t.Fatal("expected negative retention to fail")
	}
	after, _ := store.ListDesiredRevisions("prod")
	if len(before) != len(after) {
		t.Fatalf("invalid retention changed revisions: before=%v after=%v", before, after)
	}
}

func TestStateStoreDeleteDesiredStateRemovesRevisions(t *testing.T) {
	store := testStateStore(newFakeKV())
	data := []byte(`{"cluster_name":"prod","revision":"rev1"}`)
	if err := store.SaveDesiredSnapshot("prod", "rev1", data); err != nil {
		t.Fatalf("save desired: %v", err)
	}
	if err := store.DeleteDesiredState("prod"); err != nil {
		t.Fatalf("delete desired: %v", err)
	}
	if _, err := store.LoadDesiredState("prod"); !IsKeyNotFound(err) {
		t.Fatalf("current still exists, err = %v", err)
	}
	revisions, err := store.ListDesiredRevisions("prod")
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revisions) != 0 {
		t.Fatalf("revisions remain after deletion: %v", revisions)
	}
}

func TestStateStoreDeleteDesiredStateFencesConcurrentSave(t *testing.T) {
	fake := newFakeKV()
	store := testStateStore(fake)
	rev1 := []byte(`{"cluster_name":"prod","revision":"rev1"}`)
	rev2 := []byte(`{"cluster_name":"prod","revision":"rev2"}`)
	if err := store.SaveDesiredSnapshot("prod", "rev1", rev1); err != nil {
		t.Fatalf("save rev1: %v", err)
	}

	injected := false
	fake.beforeTxn = func(api.KVTxnOps) {
		if injected {
			return
		}
		injected = true
		fake.beforeTxn = nil
		if err := store.SaveDesiredSnapshot("prod", "rev2", rev2); err != nil {
			t.Fatalf("concurrent save: %v", err)
		}
	}

	if err := store.DeleteDesiredState("prod"); err != nil {
		t.Fatalf("delete desired: %v", err)
	}
	if _, err := store.LoadDesiredState("prod"); !IsKeyNotFound(err) {
		t.Fatalf("current still exists after delete, err = %v", err)
	}
	revisions, err := store.ListDesiredRevisions("prod")
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revisions) != 0 {
		t.Fatalf("revisions remain after deletion: %v", revisions)
	}
}

func TestStateStoreErrorsPropagate(t *testing.T) {
	fake := newFakeKV()
	fake.failGet = true
	store := testStateStore(fake)
	if err := store.SaveResourceState("prod", []byte(`{}`)); err == nil {
		t.Fatal("expected get/CAS failure to propagate")
	}
	if err := store.SaveDesiredState("prod", []byte(`{}`)); err == nil {
		t.Fatal("expected desired-state failure to propagate")
	}
}

func TestLegacyNodeSaveRemovesDeletedNodesAndPreservesIdentity(t *testing.T) {
	store := &ConsulStateStore{store: testStateStore(newFakeKV())}
	state := &model.ClusterState{
		ClusterID: "cluster-id",
		Revision:  "rev1",
		Cluster:   "prod",
		Network:   "helios-prod",
		Manifest:  "cluster.hcl",
		Nodes: []model.NodeState{
			{Name: "api", Id: "container-1", Status: "UP"},
			{Name: "db", Id: "container-2", Status: "UP"},
		},
	}
	if err := store.Save(state); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	state.Revision = "rev2"
	state.Nodes = []model.NodeState{{Name: "api", Id: "container-3", Status: "UP"}}
	if err := store.Save(state); err != nil {
		t.Fatalf("second save: %v", err)
	}

	loaded, err := store.Load("prod")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.ClusterID != "cluster-id" || loaded.Revision != "rev2" {
		t.Fatalf("identity = %q/%q, want cluster-id/rev2", loaded.ClusterID, loaded.Revision)
	}
	if len(loaded.Nodes) != 1 || loaded.Nodes[0].Name != "api" || loaded.Nodes[0].Id != "container-3" {
		t.Fatalf("nodes = %#v, want only updated api", loaded.Nodes)
	}
}

func TestLegacyNodeSaveStateJSON(t *testing.T) {
	meta := &ClusterMeta{ClusterID: "id", Revision: "rev", Cluster: "prod"}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ClusterMeta
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ClusterID != "id" || decoded.Revision != "rev" {
		t.Fatalf("decoded = %#v", decoded)
	}
}

func assertConsulNoSecretForms(t *testing.T, text string, secrets ...string) {
	t.Helper()
	forms := map[string]bool{}
	for _, value := range secrets {
		if value == "" {
			continue
		}
		forms[value] = true
		forms[base64.StdEncoding.EncodeToString([]byte(value))] = true
		forms[base64.RawURLEncoding.EncodeToString([]byte(value))] = true
		forms[url.QueryEscape(value)] = true
		forms[url.PathEscape(value)] = true
		encoded, _ := json.Marshal(value)
		forms[string(encoded)] = true
		forms[strings.Trim(string(encoded), `"`)] = true
	}
	for form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Fatalf("secret leaked in form %q", form)
		}
	}
}

func helios305ConsulCluster(t *testing.T, sentinel string) (*model.DesiredState, *model.LeaderConfigSnapshot, *model.ClusterResourceState) {
	t.Helper()
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args       = { BUILD_TOKEN = secret.db.value }
    }
    environment = { DB_PASSWORD = secret.db.value }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	desired := model.NewDesiredState(*cluster)
	snapshot := model.NewLeaderConfigSnapshot(desired.ToHCluster(), desired.Revision)
	redactor := secret.NewRedactor(sentinel)
	resources := &model.ClusterResourceState{
		ClusterID:   desired.ClusterID,
		ClusterName: "prod",
		Resources: []model.ResourceState{{
			ID:         model.ResourceID{Cluster: "prod", Name: "api"},
			Provider:   "docker",
			Status:     model.ResStatusActive,
			DesiredRev: model.ResourceRevisionForDesired(desired.Resources[0]),
			ProviderID: redactor.Redact("provider-" + sentinel),
			Outputs:    map[string]string{"password": sentinel},
		}},
	}
	resources.Resources[0].SetSecretRedactor(redactor)
	return desired, snapshot, resources
}

func TestSecretRedaction_ConsulDesiredLeaderAndResourceSaves(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	desired, snapshot, resources := helios305ConsulCluster(t, sentinel)
	store := &ConsulStateStore{store: testStateStore(newFakeKV())}

	if err := store.SaveDesiredStateWithLeaderConfig(desired, snapshot); err != nil {
		t.Fatalf("save desired/config: %v", err)
	}
	if err := store.SaveResourceState(resources); err != nil {
		t.Fatalf("save resource state: %v", err)
	}
	if err := store.SaveSingleResourceState("prod", &resources.Resources[0]); err != nil {
		t.Fatalf("save single resource: %v", err)
	}

	loadedDesired, err := store.LoadDesiredState("prod")
	if err != nil {
		t.Fatalf("load desired: %v", err)
	}
	if loadedDesired.Revision != desired.Revision {
		t.Fatalf("loaded revision = %q, want %q", loadedDesired.Revision, desired.Revision)
	}
	if loadedDesired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("loaded desired lost env ref")
	}
	if loadedDesired.Resources[0].Service.Build.SecretArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("loaded desired lost build ref")
	}

	loadedConfig, err := store.LoadLeaderConfigSnapshot("prod")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if len(loadedConfig.Secrets) != 1 || loadedConfig.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatalf("loaded config lost secret metadata: %#v %#v", loadedConfig.Secrets, loadedConfig.SecretRefs)
	}

	loadedResources, err := store.LoadResourceState("prod")
	if err != nil {
		t.Fatalf("load resource state: %v", err)
	}
	if loadedResources.Resources[0].DesiredRev != model.ResourceRevisionForDesired(desired.Resources[0]) {
		t.Fatalf("resource revision = %q, want %q", loadedResources.Resources[0].DesiredRev, model.ResourceRevisionForDesired(desired.Resources[0]))
	}

	for name, pair := range store.store.kv.(*fakeKV).data {
		if !strings.HasPrefix(name, kvPrefix+"/prod/") {
			continue
		}
		assertConsulNoSecretForms(t, string(pair.Value), sentinel)
		if strings.Contains(string(pair.Value), "secret.db.value") == false && strings.Contains(name, "desired") {
			t.Fatalf("desired/config key %s lost reference", name)
		}
	}
}

func TestSecretRedaction_ConsulRejectsInvalidNamedReferenceState(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	desired, snapshot, _ := helios305ConsulCluster(t, sentinel)
	store := &ConsulStateStore{store: testStateStore(newFakeKV())}

	desired.Resources[0].Service.Environment["DB_PASSWORD"] = sentinel
	if err := store.SaveDesiredState(desired); err == nil {
		t.Fatal("SaveDesiredState accepted literal env")
	} else {
		assertConsulNoSecretForms(t, err.Error(), sentinel)
	}
	if len(store.store.kv.(*fakeKV).data) != 0 {
		t.Fatal("invalid desired state reached Consul")
	}

	snapshot.Cluster.Services[0].Environment["DB_PASSWORD"] = sentinel
	if err := store.SaveLeaderConfigSnapshot(snapshot); err == nil {
		t.Fatal("SaveLeaderConfigSnapshot accepted literal env")
	} else {
		assertConsulNoSecretForms(t, err.Error(), sentinel)
	}
	if len(store.store.kv.(*fakeKV).data) != 0 {
		t.Fatal("invalid leader config reached Consul")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
