package model

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

type NodeState struct {
	Name      string         `json:"name"`
	Id        string         `json:"id"`
	Status    compute.Status `json:"status"`
	DependsOn []string       `json:"depends_on,omitempty"`
}

type ClusterState struct {
	ClusterID string      `json:"cluster_id,omitempty"`
	Revision  string      `json:"revision,omitempty"`
	Cluster   string      `json:"cluster"`
	Network   string      `json:"network"`
	Manifest  string      `json:"manifest"`
	Nodes     []NodeState `json:"nodes"`
}

func (s *ClusterState) UpdateNodes(nodes []*compute.Node) {
	s.Nodes = make([]NodeState, len(nodes))
	for i, n := range nodes {
		s.Nodes[i] = NodeState{
			Name:      n.Name,
			Id:        n.Id,
			Status:    n.Status,
			DependsOn: n.DependsOn,
		}
	}
}

type StateStore interface {
	Save(state *ClusterState) error
	Load(clusterName string) (*ClusterState, error)
	Remove(clusterName string) error
	Exists(clusterName string) (bool, error)
}

// ContextStateStore is implemented by stores that can stop a multi-key
// write when its context is cancelled.
type ContextStateStore interface {
	StateStore
	SaveContext(ctx context.Context, state *ClusterState) error
	RemoveContext(ctx context.Context, clusterName string) error
}

// MigrateStateContext checks cancellation before loading, after loading,
// before source removal, and relies on the destination's ContextStateStore
// implementation to stop between individual key writes. Source cleanup stays
// best-effort so a local file removal failure cannot strand bootstrap.
func MigrateStateContext(ctx context.Context, clusterName string, src, dst StateStore) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	state, err := src.Load(clusterName)
	if err != nil {
		return fmt.Errorf("loading from source: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	if ctxStore, ok := dst.(ContextStateStore); ok {
		err = ctxStore.SaveContext(ctx, state)
	} else {
		err = dst.Save(state)
	}
	if err != nil {
		return fmt.Errorf("saving to destination: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}

	if ctxStore, ok := src.(ContextStateStore); ok {
		err = ctxStore.RemoveContext(ctx, clusterName)
	} else {
		err = src.Remove(clusterName)
	}
	_ = err
	return nil
}

type DesiredStateStore interface {
	SaveDesiredState(state *DesiredState) error
	LoadDesiredState(clusterName string) (*DesiredState, error)
	LoadDesiredStateByRevision(clusterName, revision string) (*DesiredState, error)
	ListDesiredStateRevisions(clusterName string) ([]string, error)
	PruneDesiredStateRevisions(clusterName string, keep int) (int, error)
	DeleteDesiredState(clusterName string) error
}

// ResourceStateStore persists infrastructure resource state per cluster.
// Resource state ties together desired config, observed provider state,
// and execution metadata for each managed resource.
type ResourceStateStore interface {
	SaveResourceState(state *ClusterResourceState) error
	LoadResourceState(clusterName string) (*ClusterResourceState, error)
	SaveSingleResourceState(clusterName string, rs *ResourceState) error
	DeleteResourceState(clusterName string) error
}

// LeaderConfigStore persists the effective config snapshot required by normal
// leader hydration. It is intentionally separate from desired-state snapshots:
// desired state is normalized and cannot restore all authored config fields.
type LeaderConfigStore interface {
	SaveLeaderConfigSnapshot(snapshot *LeaderConfigSnapshot) error
	LoadLeaderConfigSnapshot(clusterName string) (*LeaderConfigSnapshot, error)
}

// LeaderConfigHandoffStore is implemented by stores that can persist a new
// desired-state revision and its matching leader config snapshot atomically.
// Callers use it when a crash between separate writes would leave hydration
// with mismatched revisions.
type LeaderConfigHandoffStore interface {
	SaveDesiredStateWithLeaderConfig(state *DesiredState, snapshot *LeaderConfigSnapshot) error
}

// LeaderConfigDeleter is implemented by config stores that can remove the
// effective config artifact when a cluster is torn down.
type LeaderConfigDeleter interface {
	DeleteLeaderConfigSnapshot(clusterName string) error
}

func MigrateState(clusterName string, src, dst StateStore) error {
	return MigrateStateContext(context.Background(), clusterName, src, dst)
}

// FileStateStore persists cluster state to local JSON files.
type FileStateStore struct {
	dir string
}

func NewFileStateStore() *FileStateStore {
	return &FileStateStore{}
}

func NewFileStateStoreWithDir(dir string) *FileStateStore {
	return &FileStateStore{dir: dir}
}

func (f *FileStateStore) stateDir() string {
	if f.dir != "" {
		return f.dir
	}
	return ".helios"
}

func stateDir() string {
	return ".helios"
}

func StatePath(clusterName string) string {
	return filepath.Join(stateDir(), clusterName+".state.json")
}

func (f *FileStateStore) statePath(clusterName string) string {
	return filepath.Join(f.stateDir(), clusterName+".state.json")
}

func (f *FileStateStore) Save(state *ClusterState) error {
	if err := os.MkdirAll(f.stateDir(), 0755); err != nil {
		return fmt.Errorf("creating state dir: %w", err)
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling state: %w", err)
	}

	path := f.statePath(state.Cluster)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("writing state file: %w", err)
	}

	return nil
}

func (f *FileStateStore) Load(clusterName string) (*ClusterState, error) {
	path := f.statePath(clusterName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading state file: %w", err)
	}

	state := &ClusterState{}
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("parsing state file: %w", err)
	}

	return state, nil
}

func (f *FileStateStore) Remove(clusterName string) error {
	return os.Remove(f.statePath(clusterName))
}

func (f *FileStateStore) Exists(clusterName string) (bool, error) {
	_, err := os.Stat(f.statePath(clusterName))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Deprecated: Use StateStore.Save instead.
func (s *ClusterState) Save() error {
	fs := NewFileStateStore()
	return fs.Save(s)
}

// Deprecated: Use StateStore.Load instead.
func LoadState(clusterName string) (*ClusterState, error) {
	fs := NewFileStateStore()
	return fs.Load(clusterName)
}

// Deprecated: Use StateStore.Remove instead.
func RemoveState(clusterName string) error {
	fs := NewFileStateStore()
	return fs.Remove(clusterName)
}
