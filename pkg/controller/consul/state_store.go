package consul

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/consul/api"
)

const (
	kvPrefix      = "helios/clusters"
	maxCASRetries = 8
)

type kvStore interface {
	Get(key string, q *api.QueryOptions) (*api.KVPair, *api.QueryMeta, error)
	Put(pair *api.KVPair, q *api.WriteOptions) (*api.WriteMeta, error)
	CAS(pair *api.KVPair, q *api.WriteOptions) (bool, *api.WriteMeta, error)
	Delete(key string, q *api.WriteOptions) (*api.WriteMeta, error)
	DeleteTree(prefix string, q *api.WriteOptions) (*api.WriteMeta, error)
	List(prefix string, q *api.QueryOptions) (api.KVPairs, *api.QueryMeta, error)
	Txn(txn api.KVTxnOps, q *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error)
}

type stateWriteFence struct {
	lockKey string
	session string
}

type StateStore struct {
	kv    kvStore
	fence *stateWriteFence
	txn   func(api.KVTxnOps, *api.QueryOptions) (bool, *api.KVTxnResponse, *api.QueryMeta, error)
}

func NewStateStore(client *api.Client) *StateStore {
	store := &StateStore{kv: client.KV()}
	store.txn = store.kv.Txn
	return store
}

func (s *StateStore) withFence(fence *stateWriteFence) *StateStore {
	clone := *s
	clone.fence = fence
	return &clone
}

func clusterKey(cluster string) string {
	return fmt.Sprintf("%s/%s/state", kvPrefix, cluster)
}

func desiredKey(cluster string) string {
	return fmt.Sprintf("%s/%s/desired/current", kvPrefix, cluster)
}

func desiredRevisionKey(cluster, revision string) string {
	return fmt.Sprintf("%s/%s/desired/revisions/%s", kvPrefix, cluster, revision)
}

func desiredRevisionPrefix(cluster string) string {
	return fmt.Sprintf("%s/%s/desired/revisions/", kvPrefix, cluster)
}

func resourceStateKey(cluster string) string {
	return fmt.Sprintf("%s/%s/resources/state", kvPrefix, cluster)
}

func leaderConfigKey(cluster string) string {
	return fmt.Sprintf("%s/%s/config/current", kvPrefix, cluster)
}

func singleResourceKey(cluster, resourceName string) string {
	return fmt.Sprintf("%s/%s/resources/items/%s", kvPrefix, cluster, url.PathEscape(resourceName))
}

func singleResourcePrefix(cluster string) string {
	return fmt.Sprintf("%s/%s/resources/items/", kvPrefix, cluster)
}

func nodeKeyPrefix(cluster string) string {
	return fmt.Sprintf("%s/%s/nodes/", kvPrefix, cluster)
}

func nodeKey(cluster, nodeName string) string {
	return fmt.Sprintf("%s/%s/nodes/%s", kvPrefix, cluster, nodeName)
}

func (s *StateStore) put(key string, value interface{}) error {
	return s.putContext(context.Background(), key, value)
}

func (s *StateStore) putContext(ctx context.Context, key string, value interface{}) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshaling value: %w", err)
	}
	if s.fence != nil {
		return s.putFenced(ctx, &api.KVPair{Key: key, Value: data})
	}
	return s.putBytes(key, data)
}

// putBytes writes a key with create-only CAS for new keys and bounded
// read/CAS retries for existing keys.
func (s *StateStore) putBytes(key string, data []byte) error {
	return s.putBytesContext(context.Background(), key, data)
}

func (s *StateStore) putBytesContext(ctx context.Context, key string, data []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	for attempt := 0; attempt < maxCASRetries; attempt++ {
		existing, _, err := s.kv.Get(key, (&api.QueryOptions{}).WithContext(ctx))
		if err != nil {
			return fmt.Errorf("consul kv get %q for CAS: %w", key, err)
		}

		op := &api.KVTxnOp{Verb: api.KVCAS, Key: key, Value: data, Index: 0}
		if existing != nil {
			op.Index = existing.ModifyIndex
		}

		var ok bool
		if s.fence != nil {
			ok, err = s.txnWithFence(ctx, op)
		} else {
			ok, _, err = s.kv.CAS(&api.KVPair{Key: key, Value: data, ModifyIndex: op.Index}, (&api.WriteOptions{}).WithContext(ctx))
		}
		if err != nil {
			return fmt.Errorf("consul kv cas %q: %w", key, err)
		}
		if ok {
			return nil
		}
		if err := casBackoffContext(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("consul kv cas %q: concurrent modification after %d attempts", key, maxCASRetries)
}

func (s *StateStore) doTxn(ctx context.Context, ops api.KVTxnOps) (bool, *api.KVTxnResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return false, nil, err
	}
	txn := s.txn
	if txn == nil {
		txn = s.kv.Txn
	}
	ok, resp, _, err := txn(ops, (&api.QueryOptions{}).WithContext(ctx))
	return ok, resp, err
}

// txnWithFence applies mutations atomically with a check that the bootstrap
// lock key is still owned by this store's session. A session-check failure is
// permanent for the caller; ordinary CAS/check conflicts remain retryable.
func (s *StateStore) txnWithFence(ctx context.Context, mutations ...*api.KVTxnOp) (bool, error) {
	ops := make(api.KVTxnOps, 0, len(mutations)+1)
	if s.fence != nil {
		ops = append(ops, &api.KVTxnOp{
			Verb:    api.KVCheckSession,
			Key:     s.fence.lockKey,
			Session: s.fence.session,
		})
	}
	ops = append(ops, mutations...)

	ok, resp, err := s.doTxn(ctx, ops)
	if err != nil {
		return false, err
	}
	if !ok && s.fence != nil && resp != nil {
		for _, txnErr := range resp.Errors {
			if txnErr.OpIndex == 0 {
				return false, fmt.Errorf("%w: %v", ErrBootstrapLockLost, resp.Errors)
			}
		}
	}
	return ok, nil
}

func (s *StateStore) fencedTxn(ctx context.Context, mutation *api.KVTxnOp) error {
	ok, err := s.txnWithFence(ctx, mutation)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("consul fenced transaction failed")
	}
	return nil
}

func (s *StateStore) putFenced(ctx context.Context, pair *api.KVPair) error {
	return s.fencedTxn(ctx, &api.KVTxnOp{
		Verb:  api.KVSet,
		Key:   pair.Key,
		Value: pair.Value,
		Flags: pair.Flags,
	})
}

func (s *StateStore) deleteFenced(ctx context.Context, key string) error {
	return s.fencedTxn(ctx, &api.KVTxnOp{
		Verb: api.KVDelete,
		Key:  key,
	})
}

func (s *StateStore) deleteTreeFenced(ctx context.Context, prefix string) error {
	return s.fencedTxn(ctx, &api.KVTxnOp{
		Verb: api.KVDeleteTree,
		Key:  prefix,
	})
}

func casBackoff(attempt int) {
	d := time.Duration(attempt+1) * time.Millisecond
	if d > 10*time.Millisecond {
		d = 10 * time.Millisecond
	}
	time.Sleep(d)
}

func casBackoffContext(ctx context.Context, attempt int) error {
	d := time.Duration(attempt+1) * time.Millisecond
	if d > 10*time.Millisecond {
		d = 10 * time.Millisecond
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

func (s *StateStore) get(key string, out interface{}) error {
	pair, _, err := s.kv.Get(key, nil)
	if err != nil {
		return fmt.Errorf("consul kv get %q: %w", key, err)
	}
	if pair == nil {
		return &KeyNotFoundError{Key: key}
	}

	if err := json.Unmarshal(pair.Value, out); err != nil {
		return fmt.Errorf("unmarshaling value for %q: %w", key, err)
	}

	return nil
}

func (s *StateStore) delete(key string) error {
	return s.deleteContext(context.Background(), key)
}

func (s *StateStore) deleteContext(ctx context.Context, key string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	var err error
	if s.fence != nil {
		err = s.deleteFenced(ctx, key)
	} else {
		_, err = s.kv.Delete(key, (&api.WriteOptions{}).WithContext(ctx))
	}
	if err != nil {
		return fmt.Errorf("consul kv delete %q: %w", key, err)
	}
	return nil
}

func (s *StateStore) deleteTree(prefix string) error {
	return s.deleteTreeContext(context.Background(), prefix)
}

func (s *StateStore) deleteTreeContext(ctx context.Context, prefix string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	var err error
	if s.fence != nil {
		err = s.deleteTreeFenced(ctx, prefix)
	} else {
		_, err = s.kv.DeleteTree(prefix, (&api.WriteOptions{}).WithContext(ctx))
	}
	if err != nil {
		return fmt.Errorf("consul kv delete-tree %q: %w", prefix, err)
	}
	return nil
}

func (s *StateStore) list(prefix string) (api.KVPairs, error) {
	pairs, _, err := s.kv.List(prefix, nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv list %q: %w", prefix, err)
	}
	return pairs, nil
}

func (s *StateStore) SaveDesiredState(cluster string, data []byte) error {
	return s.SaveDesiredStateContext(context.Background(), cluster, data)
}

func (s *StateStore) SaveDesiredStateContext(ctx context.Context, cluster string, data []byte) error {
	var snapshot struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(data, &snapshot); err == nil && snapshot.Revision != "" {
		return s.saveDesiredSnapshot(ctx, cluster, snapshot.Revision, data)
	}
	return s.putBytesContext(ctx, desiredKey(cluster), data)
}

func (s *StateStore) desiredSnapshotTxnOps(ctx context.Context, cluster, revision string, data []byte) (*api.KVTxnOp, *api.KVTxnOp, error) {
	revKey := desiredRevisionKey(cluster, revision)
	currentKey := desiredKey(cluster)

	revisionPair, _, err := s.kv.Get(revKey, (&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("consul kv get desired revision %q: %w", revKey, err)
	}
	if revisionPair != nil && !bytes.Equal(revisionPair.Value, data) {
		return nil, nil, fmt.Errorf("desired revision %q already exists with different content", revision)
	}

	currentPair, _, err := s.kv.Get(currentKey, (&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("consul kv get desired state for %q: %w", cluster, err)
	}

	revisionOp := &api.KVTxnOp{
		Verb:  api.KVCAS,
		Key:   revKey,
		Value: data,
		Index: 0,
	}
	if revisionPair != nil {
		// The snapshot already exists and was verified above. Check its
		// index without rewriting it; only the current pointer moves.
		revisionOp.Verb = api.KVCheckIndex
		revisionOp.Index = revisionPair.ModifyIndex
		revisionOp.Value = nil
	}

	currentOp := &api.KVTxnOp{
		Verb:  api.KVCAS,
		Key:   currentKey,
		Value: data,
		Index: 0,
	}
	if currentPair != nil {
		currentOp.Index = currentPair.ModifyIndex
	}
	return revisionOp, currentOp, nil
}

// SaveDesiredSnapshot writes the immutable revision and the current pointer
// in one transaction. The revision is created with CAS and an existing
// revision must already contain identical content.
func (s *StateStore) SaveDesiredSnapshot(cluster, revision string, data []byte) error {
	return s.saveDesiredSnapshot(context.Background(), cluster, revision, data)
}

func (s *StateStore) saveDesiredSnapshot(ctx context.Context, cluster, revision string, data []byte) error {
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		revisionOp, currentOp, err := s.desiredSnapshotTxnOps(ctx, cluster, revision, data)
		if err != nil {
			return err
		}

		ok, err := s.txnWithFence(ctx, revisionOp, currentOp)
		if err != nil {
			return fmt.Errorf("consul kv transaction for desired state %q: %w", cluster, err)
		}
		if ok {
			return nil
		}
		if err := casBackoffContext(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("consul kv transaction for desired state %q: concurrent modification after %d attempts", cluster, maxCASRetries)
}

// SaveDesiredSnapshotWithLeaderConfig atomically advances the desired
// revision, current desired pointer, and leader config snapshot. A transaction
// failure leaves all three keys unchanged.
func (s *StateStore) SaveDesiredSnapshotWithLeaderConfig(cluster, revision string, desiredData, configData []byte) error {
	return s.saveDesiredSnapshotWithLeaderConfig(context.Background(), cluster, revision, desiredData, configData)
}

func (s *StateStore) saveDesiredSnapshotWithLeaderConfig(ctx context.Context, cluster, revision string, desiredData, configData []byte) error {
	configKey := leaderConfigKey(cluster)

	for attempt := 0; attempt < maxCASRetries; attempt++ {
		revisionOp, currentOp, err := s.desiredSnapshotTxnOps(ctx, cluster, revision, desiredData)
		if err != nil {
			return err
		}

		configPair, _, err := s.kv.Get(configKey, (&api.QueryOptions{}).WithContext(ctx))
		if err != nil {
			return fmt.Errorf("consul kv get leader config for %q: %w", cluster, err)
		}
		configOp := &api.KVTxnOp{
			Verb:  api.KVCAS,
			Key:   configKey,
			Value: configData,
			Index: 0,
		}
		if configPair != nil {
			configOp.Index = configPair.ModifyIndex
		}

		ok, err := s.txnWithFence(ctx, revisionOp, currentOp, configOp)
		if err != nil {
			return fmt.Errorf("consul kv transaction for desired state and leader config %q: %w", cluster, err)
		}
		if ok {
			return nil
		}
		if err := casBackoffContext(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("consul kv transaction for desired state and leader config %q: concurrent modification after %d attempts", cluster, maxCASRetries)
}

func (s *StateStore) LoadDesiredState(cluster string) ([]byte, error) {
	pair, _, err := s.kv.Get(desiredKey(cluster), nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv get desired state for %q: %w", cluster, err)
	}
	if pair == nil {
		return nil, &KeyNotFoundError{Key: desiredKey(cluster)}
	}
	return pair.Value, nil
}

// DeleteDesiredState removes the current pointer and every revision snapshot
// in one transaction. A concurrent SaveDesiredSnapshot must either complete
// before the deletion transaction or fail and retry against the post-delete
// state, so it cannot leave a pointer to a revision removed by delete-tree.
func (s *StateStore) DeleteDesiredState(cluster string) error {
	return s.deleteDesiredState(context.Background(), cluster)
}

func (s *StateStore) deleteDesiredState(ctx context.Context, cluster string) error {
	currentKey := desiredKey(cluster)
	revisionPrefix := desiredRevisionPrefix(cluster)

	for attempt := 0; attempt < maxCASRetries; attempt++ {
		currentPair, _, err := s.kv.Get(currentKey, (&api.QueryOptions{}).WithContext(ctx))
		if err != nil {
			return fmt.Errorf("consul kv get desired state for %q: %w", cluster, err)
		}

		currentOp := &api.KVTxnOp{Verb: api.KVCheckNotExists, Key: currentKey}
		if currentPair != nil {
			currentOp.Verb = api.KVDeleteCAS
			currentOp.Index = currentPair.ModifyIndex
		}

		ok, err := s.txnWithFence(ctx,
			&api.KVTxnOp{Verb: api.KVDeleteTree, Key: revisionPrefix},
			currentOp,
		)
		if err != nil {
			return fmt.Errorf("consul kv transaction deleting desired state %q: %w", cluster, err)
		}
		if ok {
			return nil
		}
		if err := casBackoffContext(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("consul kv transaction deleting desired state %q: concurrent modification after %d attempts", cluster, maxCASRetries)
}

// SaveDesiredRevision writes a revision-keyed snapshot using create-only CAS.
// If the revision already exists, its content must match exactly.
func (s *StateStore) SaveDesiredRevision(cluster, revision string, data []byte) error {
	return s.saveDesiredRevision(context.Background(), cluster, revision, data)
}

func (s *StateStore) saveDesiredRevision(ctx context.Context, cluster, revision string, data []byte) error {
	key := desiredRevisionKey(cluster, revision)
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		existing, _, err := s.kv.Get(key, (&api.QueryOptions{}).WithContext(ctx))
		if err != nil {
			return fmt.Errorf("consul kv get desired revision %q: %w", key, err)
		}
		if existing != nil {
			if !bytes.Equal(existing.Value, data) {
				return fmt.Errorf("desired revision %q already exists with different content", revision)
			}
			ok, err := s.txnWithFence(ctx, &api.KVTxnOp{
				Verb:  api.KVCheckIndex,
				Key:   key,
				Index: existing.ModifyIndex,
			})
			if err != nil {
				return fmt.Errorf("consul kv check desired revision %q: %w", key, err)
			}
			if ok {
				return nil
			}
			casBackoff(attempt)
			continue
		}

		success, err := s.txnWithFence(ctx, &api.KVTxnOp{
			Verb:  api.KVCAS,
			Key:   key,
			Value: data,
			Index: 0,
		})
		if err != nil {
			return fmt.Errorf("consul kv cas desired revision %q: %w", key, err)
		}
		if success {
			return nil
		}
		if err := casBackoffContext(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("consul kv cas desired revision %q: concurrent modification after %d attempts", key, maxCASRetries)
}

func (s *StateStore) LoadDesiredRevision(cluster, revision string) ([]byte, error) {
	key := desiredRevisionKey(cluster, revision)
	pair, _, err := s.kv.Get(key, nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv get desired revision %q: %w", key, err)
	}
	if pair == nil {
		return nil, &KeyNotFoundError{Key: key}
	}
	return pair.Value, nil
}

// ListDesiredRevisions returns the revision strings stored for a cluster,
// ordered by Consul's lexicographic key ordering.
func (s *StateStore) ListDesiredRevisions(cluster string) ([]string, error) {
	prefix := desiredRevisionPrefix(cluster)
	pairs, err := s.list(prefix)
	if err != nil {
		return nil, err
	}
	revisions := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		rev := strings.TrimPrefix(pair.Key, prefix)
		if rev != "" {
			revisions = append(revisions, rev)
		}
	}
	return revisions, nil
}

// DeleteDesiredRevision removes a single revision snapshot.
func (s *StateStore) DeleteDesiredRevision(cluster, revision string) error {
	return s.delete(desiredRevisionKey(cluster, revision))
}

// PruneDesiredRevisions is the compatibility wrapper for the original
// retention contract: keep at most keep revisions in total, always including
// the current revision. New callers should use
// PruneDesiredStateRevisionsWithPolicy so protected revisions can be supplied.
func (s *StateStore) PruneDesiredRevisions(cluster string, keep int) (int, error) {
	return s.pruneDesiredRevisions(context.Background(), cluster, keep)
}

func (s *StateStore) pruneDesiredRevisions(ctx context.Context, cluster string, keep int) (int, error) {
	if keep < 1 {
		return 0, fmt.Errorf("desired-state retention must be at least 1, got %d", keep)
	}

	pairs, err := s.list(desiredRevisionPrefix(cluster))
	if err != nil {
		return 0, err
	}
	if len(pairs) <= keep {
		return 0, nil
	}

	activeRevision, err := s.currentDesiredRevision(cluster)
	if err != nil {
		return 0, err
	}
	activeKey := ""
	if activeRevision != "" {
		activeKey = desiredRevisionKey(cluster, activeRevision)
	}

	candidates := make(api.KVPairs, 0, len(pairs))
	for _, pair := range pairs {
		if pair.Key != activeKey {
			candidates = append(candidates, pair)
		}
	}
	sortRevisionPairsOldestFirst(candidates)

	toDelete := len(pairs) - keep
	if toDelete > len(candidates) {
		toDelete = len(candidates)
	}
	return s.deleteRevisionCandidatesContext(ctx, cluster, candidates[:toDelete])
}

// PruneDesiredStateRevisionsWithPolicy keeps the newest policy.Keep revisions
// and also retains every protected revision, including the current revision.
// Protected revisions may push the retained count above policy.Keep.
// Caller-supplied pins are the protection seam; durable operation, recovery,
// and rollback sources must be connected explicitly by callers.
func (s *StateStore) PruneDesiredStateRevisionsWithPolicy(cluster string, policy model.DesiredStateRetentionPolicy, protectedRevisions []string) (int, error) {
	if policy.Keep == 0 {
		return 0, fmt.Errorf("desired-state retention must be at least %d", model.MinDesiredStateRetention)
	}
	policy = policy.Normalized()
	if err := policy.Validate(); err != nil {
		return 0, err
	}

	pairs, err := s.list(desiredRevisionPrefix(cluster))
	if err != nil {
		return 0, err
	}
	if len(pairs) == 0 {
		return 0, nil
	}

	protected := make(map[string]struct{}, len(protectedRevisions)+1)
	for _, revision := range protectedRevisions {
		if revision != "" {
			protected[desiredRevisionKey(cluster, revision)] = struct{}{}
		}
	}
	currentRevision, err := s.currentDesiredRevision(cluster)
	if err != nil {
		return 0, err
	}
	if currentRevision != "" {
		protected[desiredRevisionKey(cluster, currentRevision)] = struct{}{}
	}

	sortRevisionPairsOldestFirst(pairs)
	keep := make(map[string]struct{}, policy.Keep+len(protected))
	for i := len(pairs) - 1; i >= 0 && len(keep) < policy.Keep; i-- {
		keep[pairs[i].Key] = struct{}{}
	}
	for key := range protected {
		keep[key] = struct{}{}
	}

	candidates := make(api.KVPairs, 0, len(pairs))
	for _, pair := range pairs {
		if _, ok := keep[pair.Key]; !ok {
			candidates = append(candidates, pair)
		}
	}
	return s.deleteRevisionCandidates(cluster, candidates)
}

func sortRevisionPairsOldestFirst(pairs api.KVPairs) {
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].CreateIndex == pairs[j].CreateIndex {
			return pairs[i].Key < pairs[j].Key
		}
		return pairs[i].CreateIndex < pairs[j].CreateIndex
	})
}

func (s *StateStore) currentDesiredRevision(cluster string) (string, error) {
	current, err := s.LoadDesiredState(cluster)
	if err != nil {
		if IsKeyNotFound(err) {
			return "", nil
		}
		return "", err
	}
	var state struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(current, &state); err != nil {
		return "", fmt.Errorf("parsing current desired state for %q: %w", cluster, err)
	}
	return state.Revision, nil
}

func (s *StateStore) deleteRevisionCandidates(cluster string, candidates api.KVPairs) (int, error) {
	deleted := 0
	for _, pair := range candidates {
		removed, err := s.deleteRevisionIfNotCurrent(cluster, pair.Key, pair.ModifyIndex)
		if err != nil {
			return deleted, err
		}
		if removed {
			deleted++
		}
	}
	return deleted, nil
}

func (s *StateStore) deleteRevisionCandidatesContext(ctx context.Context, cluster string, candidates api.KVPairs) (int, error) {
	deleted := 0
	for _, pair := range candidates {
		removed, err := s.deleteRevisionIfNotCurrentContext(ctx, cluster, pair.Key, pair.ModifyIndex)
		if err != nil {
			return deleted, err
		}
		if removed {
			deleted++
		}
	}
	return deleted, nil
}

// deleteRevisionIfNotCurrent atomically verifies that the current pointer and
// revision key are unchanged, then deletes the revision. A concurrent writer
// that advances the current pointer makes the transaction fail and leaves the
// revision in place.
func (s *StateStore) deleteRevisionIfNotCurrent(cluster, key string, revisionIndex uint64) (bool, error) {
	return s.deleteRevisionIfNotCurrentContext(context.Background(), cluster, key, revisionIndex)
}

func (s *StateStore) deleteRevisionIfNotCurrentContext(ctx context.Context, cluster, key string, revisionIndex uint64) (bool, error) {
	currentPair, _, err := s.kv.Get(desiredKey(cluster), (&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return false, fmt.Errorf("consul kv get desired state for %q: %w", cluster, err)
	}

	checkCurrent := &api.KVTxnOp{
		Verb:  api.KVCheckIndex,
		Key:   desiredKey(cluster),
		Index: 0,
	}
	if currentPair == nil {
		checkCurrent.Verb = api.KVCheckNotExists
	} else {
		var state struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(currentPair.Value, &state); err != nil {
			return false, fmt.Errorf("parsing current desired state for %q: %w", cluster, err)
		}
		if state.Revision != "" && key == desiredRevisionKey(cluster, state.Revision) {
			return false, nil
		}
		checkCurrent.Index = currentPair.ModifyIndex
	}

	ok, err := s.txnWithFence(ctx,
		checkCurrent,
		&api.KVTxnOp{Verb: api.KVDeleteCAS, Key: key, Index: revisionIndex},
	)
	if err != nil {
		return false, fmt.Errorf("consul kv prune revision %q: %w", key, err)
	}
	return ok, nil
}

func (s *StateStore) SaveResourceState(cluster string, data []byte) error {
	return s.putBytesContext(context.Background(), resourceStateKey(cluster), data)
}

func (s *StateStore) LoadResourceState(cluster string) ([]byte, error) {
	pair, _, err := s.kv.Get(resourceStateKey(cluster), nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv get resource state for %q: %w", cluster, err)
	}
	if pair == nil {
		return nil, &KeyNotFoundError{Key: resourceStateKey(cluster)}
	}
	return pair.Value, nil
}

func (s *StateStore) DeleteResourceState(cluster string) error {
	return s.deleteResourceState(context.Background(), cluster)
}

func (s *StateStore) deleteResourceState(ctx context.Context, cluster string) error {
	if err := s.deleteContext(ctx, resourceStateKey(cluster)); err != nil {
		return err
	}
	return s.deleteTreeContext(ctx, singleResourcePrefix(cluster))
}

func (s *StateStore) SaveLeaderConfig(cluster string, data []byte) error {
	return s.putBytes(leaderConfigKey(cluster), data)
}

func (s *StateStore) LoadLeaderConfig(cluster string) ([]byte, error) {
	pair, _, err := s.kv.Get(leaderConfigKey(cluster), nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv get leader config for %q: %w", cluster, err)
	}
	if pair == nil {
		return nil, &KeyNotFoundError{Key: leaderConfigKey(cluster)}
	}
	return pair.Value, nil
}

func (s *StateStore) DeleteLeaderConfig(cluster string) error {
	return s.delete(leaderConfigKey(cluster))
}

// SaveSingleResource writes a single resource state entry. New entries use
// create-only CAS; concurrent updates retry against the latest ModifyIndex.
func (s *StateStore) SaveSingleResource(cluster, resourceName string, data []byte) error {
	return s.putBytesContext(context.Background(), singleResourceKey(cluster, resourceName), data)
}

func (s *StateStore) LoadSingleResource(cluster, resourceName string) ([]byte, error) {
	key := singleResourceKey(cluster, resourceName)
	pair, _, err := s.kv.Get(key, nil)
	if err != nil {
		return nil, fmt.Errorf("consul kv get %q: %w", key, err)
	}
	if pair == nil {
		return nil, &KeyNotFoundError{Key: key}
	}
	return pair.Value, nil
}

func (s *StateStore) SaveClusterMeta(meta *ClusterMeta) error {
	return s.SaveClusterMetaContext(context.Background(), meta)
}

func (s *StateStore) SaveClusterMetaContext(ctx context.Context, meta *ClusterMeta) error {
	return s.putContext(ctx, clusterKey(meta.Cluster), meta)
}

func (s *StateStore) LoadClusterMeta(cluster string) (*ClusterMeta, error) {
	meta := &ClusterMeta{}
	if err := s.get(clusterKey(cluster), meta); err != nil {
		return nil, err
	}
	return meta, nil
}

func (s *StateStore) SaveNodeState(cluster string, node *NodeState) error {
	return s.SaveNodeStateContext(context.Background(), cluster, node)
}

func (s *StateStore) SaveNodeStateContext(ctx context.Context, cluster string, node *NodeState) error {
	return s.putContext(ctx, nodeKey(cluster, node.Name), node)
}

func (s *StateStore) LoadNodeState(cluster, nodeName string) (*NodeState, error) {
	ns := &NodeState{}
	if err := s.get(nodeKey(cluster, nodeName), ns); err != nil {
		return nil, err
	}
	return ns, nil
}

func (s *StateStore) DeleteNodeState(cluster, nodeName string) error {
	return s.DeleteNodeStateContext(context.Background(), cluster, nodeName)
}

func (s *StateStore) DeleteNodeStateContext(ctx context.Context, cluster, nodeName string) error {
	return s.deleteContext(ctx, nodeKey(cluster, nodeName))
}

func (s *StateStore) LoadAllNodes(cluster string) ([]NodeState, error) {
	pairs, err := s.list(nodeKeyPrefix(cluster))
	if err != nil {
		return nil, err
	}

	nodes := make([]NodeState, 0, len(pairs))
	for _, pair := range pairs {
		ns := NodeState{}
		if err := json.Unmarshal(pair.Value, &ns); err != nil {
			return nil, fmt.Errorf("unmarshaling node at %q: %w", pair.Key, err)
		}
		nodes = append(nodes, ns)
	}

	return nodes, nil
}

func (s *StateStore) DeleteCluster(cluster string) error {
	return s.DeleteClusterContext(context.Background(), cluster)
}

func (s *StateStore) DeleteClusterContext(ctx context.Context, cluster string) error {
	prefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
	return s.deleteTreeContext(ctx, prefix)
}

func (s *StateStore) ListClusters() ([]string, error) {
	pairs, err := s.list(kvPrefix + "/")
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	for _, pair := range pairs {
		trimmed := strings.TrimPrefix(pair.Key, kvPrefix+"/")
		parts := strings.SplitN(trimmed, "/", 2)
		if len(parts) > 0 && parts[0] != "" {
			seen[parts[0]] = true
		}
	}

	clusters := make([]string, 0, len(seen))
	for name := range seen {
		clusters = append(clusters, name)
	}
	return clusters, nil
}

type ClusterMeta struct {
	ClusterID string `json:"cluster_id,omitempty"`
	Revision  string `json:"revision,omitempty"`
	Cluster   string `json:"cluster"`
	Network   string `json:"network"`
	Manifest  string `json:"manifest"`
}

type NodeState struct {
	Name      string   `json:"name"`
	Id        string   `json:"id"`
	Status    string   `json:"status"`
	DependsOn []string `json:"depends_on,omitempty"`
}

type KeyNotFoundError struct {
	Key string
}

func (e *KeyNotFoundError) Error() string {
	return fmt.Sprintf("key not found: %s", e.Key)
}

func IsKeyNotFound(err error) bool {
	_, ok := err.(*KeyNotFoundError)
	return ok
}
