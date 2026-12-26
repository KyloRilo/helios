package consul

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/hashicorp/consul/api"
)

var _ model.StateStore = (*ConsulStateStore)(nil)
var _ model.ContextStateStore = (*ConsulStateStore)(nil)
var _ model.DesiredStateStore = (*ConsulStateStore)(nil)
var _ model.ResourceStateStore = (*ConsulStateStore)(nil)
var _ model.LeaderConfigStore = (*ConsulStateStore)(nil)

// ConsulStateStore implements model.StateStore backed by Consul KV.
type ConsulStateStore struct {
	store *StateStore
}

func newConsulStateStore(client *api.Client) *ConsulStateStore {
	return newConsulStateStoreWithFence(client, "", "")
}

func newConsulStateStoreWithFence(client *api.Client, cluster, session string) *ConsulStateStore {
	store := NewStateStore(client)
	if session == "" {
		return &ConsulStateStore{store: store}
	}
	store = store.withFence(&stateWriteFence{
		lockKey: bootstrapLockKey(cluster),
		session: session,
	})
	return &ConsulStateStore{store: store}
}

// StateStoreForBootstrapLease returns a store whose writes only succeed while
// the supplied bootstrap lease still owns its Consul session. A missing lease
// or session is rejected rather than silently producing an unfenced store.
func (c *ConsulController) StateStoreForBootstrapLease(cluster string, lease *BootstrapLockLease) (*ConsulStateStore, error) {
	if c == nil || c.client == nil {
		return nil, fmt.Errorf("consul client is not initialized")
	}
	if lease == nil {
		return nil, fmt.Errorf("bootstrap lock lease is required for fenced state writes")
	}
	session := lease.SessionID()
	if session == "" {
		return nil, fmt.Errorf("bootstrap lock lease has no session for fenced state writes")
	}
	return newConsulStateStoreWithFence(c.client, cluster, session), nil
}

// StateStoreForBootstrapSession returns a store fenced to an existing
// bootstrap lock session. Writes still fail unless the lock key is currently
// held by that exact session.
func (c *ConsulController) StateStoreForBootstrapSession(cluster, session string) (*ConsulStateStore, error) {
	if c == nil || c.client == nil {
		return nil, fmt.Errorf("consul client is not initialized")
	}
	if session == "" {
		return nil, fmt.Errorf("bootstrap lock session is required for fenced state writes")
	}
	return newConsulStateStoreWithFence(c.client, cluster, session), nil
}

func (c *ConsulStateStore) Save(state *model.ClusterState) error {
	return c.saveContext(context.Background(), state)
}

// SaveContext persists the cluster metadata and each node only while ctx is
// still valid. Because the state spans multiple KV keys, this is not an
// all-or-nothing Consul transaction; cancellation stops subsequent writes
// rather than rolling back earlier ones.
func (c *ConsulStateStore) SaveContext(ctx context.Context, state *model.ClusterState) error {
	return c.saveContext(ctx, state)
}

func (c *ConsulStateStore) saveContext(ctx context.Context, state *model.ClusterState) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	meta := &ClusterMeta{
		ClusterID: state.ClusterID,
		Revision:  state.Revision,
		Cluster:   state.Cluster,
		Network:   state.Network,
		Manifest:  state.Manifest,
	}
	if err := c.store.SaveClusterMetaContext(ctx, meta); err != nil {
		return err
	}

	keep := make(map[string]bool, len(state.Nodes))
	for _, n := range state.Nodes {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		keep[n.Name] = true
		ns := &NodeState{
			Name:      n.Name,
			Id:        n.Id,
			Status:    string(n.Status),
			DependsOn: n.DependsOn,
		}
		if err := c.store.SaveNodeStateContext(ctx, state.Cluster, ns); err != nil {
			return err
		}
	}

	existing, err := c.store.LoadAllNodes(state.Cluster)
	if err != nil {
		return err
	}
	for _, n := range existing {
		if keep[n.Name] {
			continue
		}
		if err := c.store.DeleteNodeStateContext(ctx, state.Cluster, n.Name); err != nil {
			return err
		}
	}

	return nil
}

func (c *ConsulStateStore) Load(clusterName string) (*model.ClusterState, error) {
	meta, err := c.store.LoadClusterMeta(clusterName)
	if err != nil {
		return nil, err
	}

	kvNodes, err := c.store.LoadAllNodes(clusterName)
	if err != nil {
		return nil, err
	}

	nodes := make([]model.NodeState, len(kvNodes))
	for i, n := range kvNodes {
		nodes[i] = model.NodeState{
			Name:      n.Name,
			Id:        n.Id,
			Status:    compute.Status(n.Status),
			DependsOn: n.DependsOn,
		}
	}

	return &model.ClusterState{
		ClusterID: meta.ClusterID,
		Revision:  meta.Revision,
		Cluster:   meta.Cluster,
		Network:   meta.Network,
		Manifest:  meta.Manifest,
		Nodes:     nodes,
	}, nil
}

func (c *ConsulStateStore) Remove(clusterName string) error {
	return c.store.DeleteCluster(clusterName)
}

func (c *ConsulStateStore) RemoveContext(ctx context.Context, clusterName string) error {
	return c.store.DeleteClusterContext(ctx, clusterName)
}

func (c *ConsulStateStore) Exists(clusterName string) (bool, error) {
	_, err := c.store.LoadClusterMeta(clusterName)
	if err != nil {
		if IsKeyNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (c *ConsulStateStore) SaveNodeState(cluster string, node *NodeState) error {
	return c.store.SaveNodeState(cluster, node)
}

func (c *ConsulStateStore) ListClusters() ([]string, error) {
	return c.store.ListClusters()
}

func (c *ConsulStateStore) SaveDesiredState(state *model.DesiredState) error {
	data, err := state.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling desired state: %w", err)
	}
	if err := c.store.SaveDesiredSnapshot(state.ClusterName, state.Revision, data); err != nil {
		return fmt.Errorf("saving desired revision and current pointer: %w", err)
	}
	return nil
}

func (c *ConsulStateStore) SaveDesiredStateWithLeaderConfig(state *model.DesiredState, snapshot *model.LeaderConfigSnapshot) error {
	desiredData, err := state.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling desired state: %w", err)
	}
	configData, err := snapshot.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling leader config snapshot: %w", err)
	}
	if err := c.store.SaveDesiredSnapshotWithLeaderConfig(state.ClusterName, state.Revision, desiredData, configData); err != nil {
		return fmt.Errorf("saving desired revision and leader config snapshot: %w", err)
	}
	return nil
}

func (c *ConsulStateStore) LoadDesiredState(clusterName string) (*model.DesiredState, error) {
	data, err := c.store.LoadDesiredState(clusterName)
	if err != nil {
		return nil, err
	}
	return model.UnmarshalDesiredState(data)
}

func (c *ConsulStateStore) LoadDesiredStateByRevision(clusterName, revision string) (*model.DesiredState, error) {
	data, err := c.store.LoadDesiredRevision(clusterName, revision)
	if err != nil {
		return nil, err
	}
	return model.UnmarshalDesiredState(data)
}

func (c *ConsulStateStore) ListDesiredStateRevisions(clusterName string) ([]string, error) {
	return c.store.ListDesiredRevisions(clusterName)
}

func (c *ConsulStateStore) PruneDesiredStateRevisions(clusterName string, keep int) (int, error) {
	return c.store.PruneDesiredRevisions(clusterName, keep)
}

func (c *ConsulStateStore) PruneDesiredStateRevisionsWithPolicy(clusterName string, policy model.DesiredStateRetentionPolicy, protectedRevisions []string) (int, error) {
	return c.store.PruneDesiredStateRevisionsWithPolicy(clusterName, policy, protectedRevisions)
}

func (c *ConsulStateStore) DeleteDesiredState(clusterName string) error {
	return c.store.DeleteDesiredState(clusterName)
}

func (c *ConsulStateStore) SaveResourceState(state *model.ClusterResourceState) error {
	data, err := state.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling resource state: %w", err)
	}
	return c.store.SaveResourceState(state.ClusterName, data)
}

func (c *ConsulStateStore) LoadResourceState(clusterName string) (*model.ClusterResourceState, error) {
	data, err := c.store.LoadResourceState(clusterName)
	if err != nil {
		return nil, err
	}
	return model.UnmarshalClusterResourceState(data)
}

func (c *ConsulStateStore) SaveSingleResourceState(clusterName string, rs *model.ResourceState) error {
	data, err := json.Marshal(rs)
	if err != nil {
		return fmt.Errorf("marshaling single resource state: %w", err)
	}
	return c.store.SaveSingleResource(clusterName, rs.ID.Key(), data)
}

func (c *ConsulStateStore) DeleteResourceState(clusterName string) error {
	return c.store.DeleteResourceState(clusterName)
}

func (c *ConsulStateStore) SaveLeaderConfigSnapshot(snapshot *model.LeaderConfigSnapshot) error {
	data, err := snapshot.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling leader config snapshot: %w", err)
	}
	return c.store.SaveLeaderConfig(snapshot.Cluster.Name, data)
}

func (c *ConsulStateStore) LoadLeaderConfigSnapshot(clusterName string) (*model.LeaderConfigSnapshot, error) {
	data, err := c.store.LoadLeaderConfig(clusterName)
	if err != nil {
		return nil, err
	}
	return model.UnmarshalLeaderConfigSnapshot(data)
}

func (c *ConsulStateStore) DeleteLeaderConfigSnapshot(clusterName string) error {
	return c.store.DeleteLeaderConfig(clusterName)
}
