package consul

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/hashicorp/consul/api"
)

const kvPrefix = "helios/clusters"

type StateStore struct {
	kv *api.KV
}

func NewStateStore(client *api.Client) *StateStore {
	return &StateStore{kv: client.KV()}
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
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshaling value: %w", err)
	}

	pair := &api.KVPair{
		Key:   key,
		Value: data,
	}

	_, err = s.kv.Put(pair, nil)
	if err != nil {
		return fmt.Errorf("consul kv put %q: %w", key, err)
	}

	return nil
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
	_, err := s.kv.Delete(key, nil)
	if err != nil {
		return fmt.Errorf("consul kv delete %q: %w", key, err)
	}
	return nil
}

func (s *StateStore) deleteTree(prefix string) error {
	_, err := s.kv.DeleteTree(prefix, nil)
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
	pair := &api.KVPair{
		Key:   desiredKey(cluster),
		Value: data,
	}
	_, err := s.kv.Put(pair, nil)
	if err != nil {
		return fmt.Errorf("consul kv put desired state for %q: %w", cluster, err)
	}
	return nil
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

func (s *StateStore) DeleteDesiredState(cluster string) error {
	return s.delete(desiredKey(cluster))
}

// SaveDesiredRevision writes a revision-keyed snapshot using CAS with
// ModifyIndex=0, so an existing revision is never overwritten.
func (s *StateStore) SaveDesiredRevision(cluster, revision string, data []byte) error {
	key := desiredRevisionKey(cluster, revision)
	success, _, err := s.kv.CAS(&api.KVPair{
		Key:         key,
		Value:       data,
		ModifyIndex: 0,
	}, nil)
	if err != nil {
		return fmt.Errorf("consul kv cas desired revision %q: %w", key, err)
	}
	// success=false means the key already exists — that's fine, the
	// revision is immutable and the existing content is correct.
	_ = success
	return nil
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

// PruneDesiredRevisions deletes the oldest revision snapshots, keeping at
// most keep revisions. Ordering uses Consul's CreateIndex (write order).
// Returns the number of revisions deleted.
func (s *StateStore) PruneDesiredRevisions(cluster string, keep int) (int, error) {
	prefix := desiredRevisionPrefix(cluster)
	pairs, err := s.list(prefix)
	if err != nil {
		return 0, err
	}
	if len(pairs) <= keep {
		return 0, nil
	}

	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].CreateIndex < pairs[j].CreateIndex
	})

	toDelete := pairs[:len(pairs)-keep]
	deleted := 0
	for _, pair := range toDelete {
		if err := s.delete(pair.Key); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

func (s *StateStore) SaveResourceState(cluster string, data []byte) error {
	pair := &api.KVPair{
		Key:   resourceStateKey(cluster),
		Value: data,
	}
	_, err := s.kv.Put(pair, nil)
	if err != nil {
		return fmt.Errorf("consul kv put resource state for %q: %w", cluster, err)
	}
	return nil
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
	if err := s.delete(resourceStateKey(cluster)); err != nil {
		return err
	}
	return s.deleteTree(singleResourcePrefix(cluster))
}

// SaveSingleResource writes a single resource state entry using CAS.
// The ModifyIndex from the existing entry is used for optimistic concurrency.
func (s *StateStore) SaveSingleResource(cluster, resourceName string, data []byte) error {
	key := singleResourceKey(cluster, resourceName)

	existing, _, err := s.kv.Get(key, nil)
	if err != nil {
		return fmt.Errorf("consul kv get %q for CAS: %w", key, err)
	}

	pair := &api.KVPair{
		Key:   key,
		Value: data,
	}
	if existing != nil {
		pair.ModifyIndex = existing.ModifyIndex
		success, _, err := s.kv.CAS(pair, nil)
		if err != nil {
			return fmt.Errorf("consul kv cas %q: %w", key, err)
		}
		if !success {
			return fmt.Errorf("consul kv cas %q: concurrent modification", key)
		}
		return nil
	}

	_, err = s.kv.Put(pair, nil)
	if err != nil {
		return fmt.Errorf("consul kv put %q: %w", key, err)
	}
	return nil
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
	return s.put(clusterKey(meta.Cluster), meta)
}

func (s *StateStore) LoadClusterMeta(cluster string) (*ClusterMeta, error) {
	meta := &ClusterMeta{}
	if err := s.get(clusterKey(cluster), meta); err != nil {
		return nil, err
	}
	return meta, nil
}

func (s *StateStore) SaveNodeState(cluster string, node *NodeState) error {
	return s.put(nodeKey(cluster, node.Name), node)
}

func (s *StateStore) LoadNodeState(cluster, nodeName string) (*NodeState, error) {
	ns := &NodeState{}
	if err := s.get(nodeKey(cluster, nodeName), ns); err != nil {
		return nil, err
	}
	return ns, nil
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
	prefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
	return s.deleteTree(prefix)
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
	Cluster  string `json:"cluster"`
	Network  string `json:"network"`
	Manifest string `json:"manifest"`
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
