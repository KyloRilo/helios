package consul

import (
	"encoding/json"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/hashicorp/consul/api"
)

var _ model.DesiredStateStore = (*ConsulStateStore)(nil)
var _ model.ResourceStateStore = (*ConsulStateStore)(nil)

// ConsulStateStore implements model.StateStore backed by Consul KV.
type ConsulStateStore struct {
	store *StateStore
}

func newConsulStateStore(client *api.Client) *ConsulStateStore {
	return &ConsulStateStore{store: NewStateStore(client)}
}

func (c *ConsulStateStore) Save(state *model.ClusterState) error {
	meta := &ClusterMeta{
		ClusterID: state.ClusterID,
		Revision:  state.Revision,
		Cluster:   state.Cluster,
		Network:   state.Network,
		Manifest:  state.Manifest,
	}
	if err := c.store.SaveClusterMeta(meta); err != nil {
		return err
	}

	keep := make(map[string]bool, len(state.Nodes))
	for _, n := range state.Nodes {
		keep[n.Name] = true
		ns := &NodeState{
			Name:      n.Name,
			Id:        n.Id,
			Status:    string(n.Status),
			DependsOn: n.DependsOn,
		}
		if err := c.store.SaveNodeState(state.Cluster, ns); err != nil {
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
		if err := c.store.DeleteNodeState(state.Cluster, n.Name); err != nil {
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
