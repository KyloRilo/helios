package consul

import (
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/hashicorp/consul/api"
)

// ConsulStateStore implements model.StateStore backed by Consul KV.
type ConsulStateStore struct {
	store *StateStore
}

func newConsulStateStore(client *api.Client) *ConsulStateStore {
	return &ConsulStateStore{store: NewStateStore(client)}
}

func (c *ConsulStateStore) Save(state *model.ClusterState) error {
	meta := &ClusterMeta{
		Cluster:  state.Cluster,
		Network:  state.Network,
		Manifest: state.Manifest,
	}
	if err := c.store.SaveClusterMeta(meta); err != nil {
		return err
	}

	for _, n := range state.Nodes {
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
		Cluster:  meta.Cluster,
		Network:  meta.Network,
		Manifest: meta.Manifest,
		Nodes:    nodes,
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
