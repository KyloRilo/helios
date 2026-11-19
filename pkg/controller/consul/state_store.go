package consul

import (
	"encoding/json"
	"fmt"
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
	Name      string `json:"name"`
	Id        string `json:"id"`
	Status    string `json:"status"`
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
