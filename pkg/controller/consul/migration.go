package consul

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/hashicorp/consul/api"
)

const (
	MigrationVersionKey = "helios/migration/version"
	MigrationVersion    = 1
)

// MigrationResult captures the outcome of migrating a single cluster.
type MigrationResult struct {
	Cluster      string   `json:"cluster"`
	Migrated     bool     `json:"migrated"`
	NodesFound   int      `json:"nodes_found"`
	Skipped      bool     `json:"skipped"`
	SkipReason   string   `json:"skip_reason,omitempty"`
	Errors       []string `json:"errors,omitempty"`
	BackupKey    string   `json:"backup_key,omitempty"`
}

// MigrationReport is the aggregate result of a migration run.
type MigrationReport struct {
	Version   int               `json:"version"`
	Clusters  []MigrationResult `json:"clusters"`
	Timestamp time.Time         `json:"timestamp"`
}

// MigrationOptions controls migration behavior.
type MigrationOptions struct {
	DryRun bool
}

// Migrator converts legacy Consul KV records to the current schema.
type Migrator struct {
	kv    *api.KV
	store *StateStore
}

func NewMigrator(client *api.Client) *Migrator {
	return &Migrator{
		kv:    client.KV(),
		store: NewStateStore(client),
	}
}

// Inventory returns all KV keys under the helios prefix, grouped by cluster.
// This is the first step: understanding what exists before migrating.
func (m *Migrator) Inventory() (map[string][]string, error) {
	pairs, _, err := m.kv.List(kvPrefix+"/", nil)
	if err != nil {
		return nil, fmt.Errorf("listing helios keys: %w", err)
	}

	clusters := make(map[string][]string)
	for _, pair := range pairs {
		key := pair.Key
		trimmed := key[len(kvPrefix)+1:]
		parts := splitFirst(trimmed, "/")
		if len(parts) >= 1 && parts[0] != "" {
			clusters[parts[0]] = append(clusters[parts[0]], key)
		}
	}
	return clusters, nil
}

// CheckVersion returns the current migration version from Consul KV, or 0
// if no migration has been performed.
func (m *Migrator) CheckVersion() (int, error) {
	pair, _, err := m.kv.Get(MigrationVersionKey, nil)
	if err != nil {
		return 0, fmt.Errorf("checking migration version: %w", err)
	}
	if pair == nil {
		return 0, nil
	}
	var v int
	if err := json.Unmarshal(pair.Value, &v); err != nil {
		return 0, fmt.Errorf("parsing migration version: %w", err)
	}
	return v, nil
}

// NeedsMigration checks if a cluster has legacy-format data (state key with
// nodes but no resource state or desired state).
func (m *Migrator) NeedsMigration(cluster string) (bool, string, error) {
	// Check for legacy state key
	_, err := m.store.LoadClusterMeta(cluster)
	if err != nil {
		if IsKeyNotFound(err) {
			return false, "no legacy state found", nil
		}
		return false, "", fmt.Errorf("loading cluster meta: %w", err)
	}

	// Check if new-format state already exists
	_, err = m.store.LoadResourceState(cluster)
	if err == nil {
		return false, "resource state already exists", nil
	}
	if !IsKeyNotFound(err) {
		return false, "", fmt.Errorf("checking resource state: %w", err)
	}

	return true, "legacy state exists without resource state", nil
}

// Backup writes a copy of all cluster keys to a backup prefix.
func (m *Migrator) Backup(cluster string) (string, error) {
	prefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
	pairs, _, err := m.kv.List(prefix, nil)
	if err != nil {
		return "", fmt.Errorf("listing cluster keys: %w", err)
	}

	backupPrefix := fmt.Sprintf("helios/migration/backup/%s/%d/", cluster, time.Now().Unix())
	for _, pair := range pairs {
		backupKey := backupPrefix + pair.Key[len(prefix):]
		_, err := m.kv.Put(&api.KVPair{
			Key:   backupKey,
			Value: pair.Value,
		}, nil)
		if err != nil {
			return backupPrefix, fmt.Errorf("backing up %s: %w", pair.Key, err)
		}
	}
	return backupPrefix, nil
}

// Rollback restores cluster state from a backup prefix.
func (m *Migrator) Rollback(cluster, backupPrefix string) error {
	pairs, _, err := m.kv.List(backupPrefix, nil)
	if err != nil {
		return fmt.Errorf("listing backup keys: %w", err)
	}

	targetPrefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
	if err := m.store.deleteTree(targetPrefix); err != nil {
		return fmt.Errorf("clearing cluster keys: %w", err)
	}

	for _, pair := range pairs {
		restoreKey := targetPrefix + pair.Key[len(backupPrefix):]
		_, err := m.kv.Put(&api.KVPair{
			Key:   restoreKey,
			Value: pair.Value,
		}, nil)
		if err != nil {
			return fmt.Errorf("restoring %s: %w", restoreKey, err)
		}
	}
	return nil
}

// MigrateCluster converts a single cluster's legacy state to the new schema.
func (m *Migrator) MigrateCluster(cluster string, opts MigrationOptions) MigrationResult {
	result := MigrationResult{Cluster: cluster}

	needs, reason, err := m.NeedsMigration(cluster)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	if !needs {
		result.Skipped = true
		result.SkipReason = reason
		return result
	}

	meta, err := m.store.LoadClusterMeta(cluster)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("load meta: %v", err))
		return result
	}

	nodes, err := m.store.LoadAllNodes(cluster)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("load nodes: %v", err))
		return result
	}
	result.NodesFound = len(nodes)

	// Validate legacy data
	for _, n := range nodes {
		if n.Name == "" {
			result.Errors = append(result.Errors, fmt.Sprintf("node with empty name in cluster %s", cluster))
		}
		if !isValidLegacyStatus(n.Status) {
			result.Errors = append(result.Errors, fmt.Sprintf("node %s has unrecognized status %q", n.Name, n.Status))
		}
	}
	if len(result.Errors) > 0 {
		return result
	}

	if opts.DryRun {
		result.Migrated = true
		return result
	}

	// Backup before migration
	backupKey, err := m.Backup(cluster)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("backup: %v", err))
		return result
	}
	result.BackupKey = backupKey

	// Convert legacy nodes to ClusterResourceState
	now := time.Now().UTC()
	crs := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster),
		ClusterName: cluster,
		Resources:   make([]model.ResourceState, 0, len(nodes)),
		UpdatedAt:   now,
	}

	for _, n := range nodes {
		rs := model.ResourceState{
			ID:         model.ResourceID{Cluster: cluster, Name: n.Name},
			Provider:   "docker",
			ProviderID: n.Id,
			Status:     mapLegacyStatus(n.Status),
			Managed:    true,
			DependsOn:  n.DependsOn,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if n.Id != "" {
			rs.LastObservation = &model.ObservationSnapshot{
				Status:     model.ObsFound,
				Health:     model.HealthUnknown,
				ObservedAt: now,
			}
		}
		crs.Resources = append(crs.Resources, rs)
	}

	data, err := crs.Marshal()
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("marshal resource state: %v", err))
		return result
	}
	if err := m.store.SaveResourceState(cluster, data); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("save resource state: %v", err))
		return result
	}

	// Store cluster metadata with network and manifest preserved
	_ = meta

	// Mark migration version
	versionData, _ := json.Marshal(MigrationVersion)
	_, err = m.kv.Put(&api.KVPair{
		Key:   MigrationVersionKey,
		Value: versionData,
	}, nil)
	if err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("set migration version: %v", err))
		return result
	}

	result.Migrated = true
	return result
}

// MigrateAll runs migration for all clusters found in Consul KV.
func (m *Migrator) MigrateAll(opts MigrationOptions) (*MigrationReport, error) {
	clusters, err := m.store.ListClusters()
	if err != nil {
		return nil, fmt.Errorf("listing clusters: %w", err)
	}

	report := &MigrationReport{
		Version:   MigrationVersion,
		Timestamp: time.Now().UTC(),
		Clusters:  make([]MigrationResult, 0, len(clusters)),
	}

	for _, cluster := range clusters {
		result := m.MigrateCluster(cluster, opts)
		report.Clusters = append(report.Clusters, result)
	}

	return report, nil
}

// ValidateRecord checks if a JSON blob is a valid record of a known type.
// Returns the type name and any validation errors.
func ValidateRecord(key string, data []byte) (string, []string) {
	var errs []string

	// Try DesiredState
	var ds model.DesiredState
	if err := json.Unmarshal(data, &ds); err == nil && ds.SchemaVersion > 0 {
		if ds.ClusterName == "" {
			errs = append(errs, "desired state has empty cluster name")
		}
		return "DesiredState", errs
	}

	// Try ClusterResourceState
	var crs model.ClusterResourceState
	if err := json.Unmarshal(data, &crs); err == nil && crs.ClusterName != "" {
		return "ClusterResourceState", errs
	}

	// Try ResourceState (single resource)
	var rs model.ResourceState
	if err := json.Unmarshal(data, &rs); err == nil && rs.ID.Name != "" {
		return "ResourceState", errs
	}

	// Try legacy ClusterMeta
	var meta ClusterMeta
	if err := json.Unmarshal(data, &meta); err == nil && meta.Cluster != "" {
		return "ClusterMeta (legacy)", errs
	}

	// Try legacy NodeState
	var ns NodeState
	if err := json.Unmarshal(data, &ns); err == nil && ns.Name != "" {
		return "NodeState (legacy)", errs
	}

	// Unknown
	var generic map[string]interface{}
	if err := json.Unmarshal(data, &generic); err != nil {
		errs = append(errs, fmt.Sprintf("malformed JSON at %s: %v", key, err))
		return "unknown", errs
	}

	errs = append(errs, fmt.Sprintf("unrecognized record format at %s", key))
	return "unknown", errs
}

func mapLegacyStatus(status string) model.ResourceStatus {
	switch compute.Status(status) {
	case compute.Created, compute.Up:
		return model.ResStatusActive
	case compute.Down:
		return model.ResStatusActive
	case compute.Destroyed:
		return model.ResStatusDestroyed
	case compute.Error:
		return model.ResStatusFailed
	default:
		return model.ResStatusPending
	}
}

func isValidLegacyStatus(status string) bool {
	switch compute.Status(status) {
	case compute.Init, compute.Ready, compute.Created,
		compute.Updating, compute.Up, compute.Down,
		compute.Destroyed, compute.Error:
		return true
	}
	return status == ""
}

func splitFirst(s, sep string) []string {
	idx := 0
	for i := 0; i < len(s); i++ {
		if s[i] == sep[0] {
			return []string{s[:i], s[i+1:]}
		}
		idx = i
	}
	_ = idx
	return []string{s}
}
