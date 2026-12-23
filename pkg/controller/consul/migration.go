package consul

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/hashicorp/consul/api"
)

const (
	MigrationVersionKey = "helios/migration/version"
	MigrationVersion    = 1

	migrationProgressRoot = "helios/migration/progress/"
	migrationBackupRoot   = "helios/migration/backup/"
	migrationStagingRoot  = "helios/migration/staging/"
	migrationRecoveryRoot = "helios/migration/recovery/"
	migrationManifestName = "manifest.json"

	MigrationStatusInProgress = "in_progress"
	MigrationStatusCompleted  = "completed"
	MigrationStatusFailed     = "failed"

	MigrationPhaseInventory     = "inventory"
	MigrationPhaseValidate      = "validate"
	MigrationPhaseBackup        = "backup"
	MigrationPhaseWriteResource = "write-resource"
	MigrationPhaseWriteProgress = "write-progress"
	MigrationPhaseCompleted     = "completed"

	migrationStepPending    = "pending"
	migrationStepInProgress = "in_progress"
	migrationStepCompleted  = "completed"
	migrationStepFailed     = "failed"

	migrationProgressLease = 5 * time.Minute
)

type MigrationStep struct {
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
}

type MigrationProgress struct {
	ClusterID      string          `json:"cluster_id"`
	ClusterName    string          `json:"cluster_name"`
	Phase          string          `json:"phase"`
	Status         string          `json:"status"`
	BackupKey      string          `json:"backup_key,omitempty"`
	SourceVersion  int             `json:"source_version"`
	TargetVersion  int             `json:"target_version"`
	StartedAt      time.Time       `json:"started_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	CompletedAt    time.Time       `json:"completed_at,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	Steps          []MigrationStep `json:"steps,omitempty"`
	Owner          string          `json:"owner,omitempty"`
	SourceRevision string          `json:"source_revision,omitempty"`
	Network        string          `json:"network,omitempty"`
	Manifest       string          `json:"manifest,omitempty"`
}

type migrationBackupKeyRecord struct {
	Key    string `json:"key"`
	Type   string `json:"type"`
	SHA256 string `json:"sha256"`
}

type migrationBackupManifest struct {
	BackupID      string                     `json:"backup_id"`
	ClusterID     string                     `json:"cluster_id"`
	ClusterName   string                     `json:"cluster_name"`
	CreatedAt     time.Time                  `json:"created_at"`
	SourceVersion int                        `json:"source_version"`
	TargetVersion int                        `json:"target_version"`
	Keys          []migrationBackupKeyRecord `json:"keys"`
	Checksum      string                     `json:"checksum"`
}

type migrationRecoveryRecord struct {
	Cluster       string    `json:"cluster"`
	BackupPrefix  string    `json:"backup_prefix"`
	StagingPrefix string    `json:"staging_prefix"`
	Phase         string    `json:"phase"`
	CreatedAt     time.Time `json:"created_at"`
	LastError     string    `json:"last_error,omitempty"`
}

// MigrationResult captures the outcome of migrating a single cluster.
type MigrationResult struct {
	Cluster      string   `json:"cluster"`
	Migrated     bool     `json:"migrated"`
	DryRun       bool     `json:"dry_run,omitempty"`
	Executed     bool     `json:"executed,omitempty"`
	WouldMigrate bool     `json:"would_migrate,omitempty"`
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
	kv               kvStore
	store            *StateStore
	now              func() time.Time
	rollbackFailHook func(string) error
}

func NewMigrator(client *api.Client) *Migrator {
	return newMigratorWithStore(client.KV(), NewStateStore(client))
}

func newMigratorWithStore(kv kvStore, store *StateStore) *Migrator {
	return &Migrator{
		kv:    kv,
		store: store,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

func migrationProgressKey(cluster string) string {
	return migrationProgressRoot + cluster
}

func migrationRecoveryKey(cluster string) string {
	return migrationRecoveryRoot + cluster
}

func (m *Migrator) clock() time.Time {
	if m.now != nil {
		return m.now().UTC()
	}
	return time.Now().UTC()
}

// Inventory returns all KV keys under the helios prefix, grouped by cluster.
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

func (m *Migrator) buildResourceState(cluster string, meta *ClusterMeta, nodes []NodeState) *model.ClusterResourceState {
	now := m.clock()
	clusterID := meta.ClusterID
	if clusterID == "" {
		clusterID = model.ClusterID(cluster)
	}
	crs := &model.ClusterResourceState{
		ClusterID:   clusterID,
		ClusterName: cluster,
		Resources:   make([]model.ResourceState, 0, len(nodes)),
		UpdatedAt:   now,
	}

	for _, node := range nodes {
		resource := model.ResourceState{
			ID:         model.ResourceID{Cluster: cluster, Name: node.Name},
			Provider:   "docker",
			ProviderID: node.Id,
			Status:     mapLegacyStatus(node.Status),
			Managed:    true,
			DependsOn:  append([]string(nil), node.DependsOn...),
			Outputs:    map[string]string{"legacy_status": node.Status},
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if node.Id != "" {
			resource.LastObservation = &model.ObservationSnapshot{
				Status:     model.ObsFound,
				Health:     model.HealthUnknown,
				ObservedAt: now,
			}
		}
		crs.Resources = append(crs.Resources, resource)
	}
	return crs
}

func (m *Migrator) validateLegacyNodes(nodes []NodeState) []string {
	errs := make([]string, 0)
	seen := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		if node.Name == "" {
			errs = append(errs, "legacy node has an empty name")
			continue
		}
		if _, exists := seen[node.Name]; exists {
			errs = append(errs, fmt.Sprintf("duplicate legacy node %q", node.Name))
			continue
		}
		seen[node.Name] = struct{}{}
		if !isValidLegacyStatus(node.Status) {
			errs = append(errs, fmt.Sprintf("legacy node %q has an unrecognized status", node.Name))
		}
	}
	return errs
}

// MigrateCluster converts a single cluster's legacy state to the new schema.
func (m *Migrator) MigrateCluster(cluster string, opts MigrationOptions) MigrationResult {
	result := MigrationResult{Cluster: cluster, DryRun: opts.DryRun}
	if err := validateMigrationClusterName(cluster); err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}

	needs, reason, err := m.NeedsMigration(cluster)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	if !needs {
		result.Skipped = true
		result.SkipReason = reason
		result.Migrated = reason == "migration already completed"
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
	if errs := m.validateLegacyNodes(nodes); len(errs) > 0 {
		result.Errors = append(result.Errors, errs...)
		return result
	}

	progress, _, err := m.loadProgress(cluster)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}

	if opts.DryRun {
		result.WouldMigrate = true
		return result
	}

	ownerSuffix, err := randomSuffix()
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	owner := ownerSuffix

	progress, claimed, skipReason, err := m.claimMigration(cluster, meta, owner)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	if !claimed {
		result.Skipped = true
		result.SkipReason = skipReason
		result.Migrated = skipReason == "migration already completed"
		if progress != nil {
			result.BackupKey = progress.BackupKey
		}
		return result
	}

	if progress.BackupKey == "" || stepStatus(progress, MigrationPhaseBackup) != migrationStepCompleted {
		setStep(progress, MigrationPhaseBackup, migrationStepInProgress, m.clock(), nil)
		progress.Phase = MigrationPhaseBackup
		if err := m.writeProgress(progress); err != nil {
			result.Errors = append(result.Errors, err.Error())
			return result
		}
		backupKey, err := m.Backup(cluster)
		if err != nil {
			m.failProgress(progress, MigrationPhaseBackup, err)
			result.Errors = append(result.Errors, fmt.Sprintf("backup: %v", err))
			return result
		}
		progress.BackupKey = backupKey
		setStep(progress, MigrationPhaseBackup, migrationStepCompleted, m.clock(), nil)
		progress.Phase = MigrationPhaseWriteResource
		if err := m.writeProgress(progress); err != nil {
			result.Errors = append(result.Errors, err.Error())
			return result
		}
	}
	result.BackupKey = progress.BackupKey

	if err := m.ensureResourceState(cluster, meta, nodes, progress); err != nil {
		m.failProgress(progress, MigrationPhaseWriteResource, err)
		result.Errors = append(result.Errors, err.Error())
		return result
	}

	setStep(progress, MigrationPhaseWriteProgress, migrationStepInProgress, m.clock(), nil)
	progress.Phase = MigrationPhaseWriteProgress
	progress.SourceRevision = meta.Revision
	progress.Network = meta.Network
	progress.Manifest = meta.Manifest
	if err := m.writeProgress(progress); err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	setStep(progress, MigrationPhaseWriteProgress, migrationStepCompleted, m.clock(), nil)
	progress.Phase = MigrationPhaseCompleted
	progress.Status = MigrationStatusCompleted
	progress.CompletedAt = m.clock()
	progress.LastError = ""
	setStep(progress, MigrationPhaseCompleted, migrationStepCompleted, m.clock(), nil)
	if err := m.writeProgress(progress); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("completing migration progress: %v", err))
		return result
	}

	result.Executed = true
	result.Migrated = true
	return result
}

func migrationCompleted(cluster string, kv kvStore) (bool, error) {
	pair, _, err := kv.Get(migrationProgressKey(cluster), nil)
	if err != nil {
		return false, err
	}
	if pair == nil {
		return false, nil
	}
	var progress MigrationProgress
	if err := json.Unmarshal(pair.Value, &progress); err != nil {
		return false, err
	}
	return progress.Status == MigrationStatusCompleted, nil
}

// MigrateAll runs migration for all clusters found in Consul KV.
func (m *Migrator) MigrateAll(opts MigrationOptions) (*MigrationReport, error) {
	clusters, err := m.store.ListClusters()
	if err != nil {
		return nil, fmt.Errorf("listing clusters: %w", err)
	}
	sort.Strings(clusters)

	report := &MigrationReport{
		Version:   0,
		Timestamp: m.clock(),
		Clusters:  make([]MigrationResult, 0, len(clusters)),
	}

	allComplete := true
	for _, cluster := range clusters {
		result := m.MigrateCluster(cluster, opts)
		report.Clusters = append(report.Clusters, result)
		if len(result.Errors) > 0 {
			allComplete = false
			continue
		}
		complete, err := migrationCompleted(cluster, m.kv)
		if err != nil {
			result.Errors = append(result.Errors, err.Error())
			report.Clusters[len(report.Clusters)-1] = result
			allComplete = false
			continue
		}
		if !complete {
			allComplete = false
		}
	}

	if !opts.DryRun && allComplete {
		versionData, _ := json.Marshal(MigrationVersion)
		if err := m.store.putBytes(MigrationVersionKey, versionData); err != nil {
			return nil, fmt.Errorf("setting migration version: %w", err)
		}
		report.Version = MigrationVersion
	}

	return report, nil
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

func mapLegacyStatus(status string) model.ResourceStatus {
	switch compute.Status(status) {
	case compute.Init, compute.Ready:
		return model.ResStatusPending
	case compute.Created:
		return model.ResStatusCreating
	case compute.Up:
		return model.ResStatusActive
	case compute.Updating:
		return model.ResStatusUpdating
	case compute.Down:
		return model.ResStatusUnknown
	case compute.Destroyed:
		return model.ResStatusDestroyed
	case compute.Error:
		return model.ResStatusFailed
	default:
		return model.ResStatusUnknown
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
