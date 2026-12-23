package consul

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/consul/api"
)

func validateMigrationClusterName(cluster string) error {
	if cluster == "" {
		return fmt.Errorf("cluster name is empty")
	}
	if strings.ContainsAny(cluster, `/\\`) || strings.ContainsRune(cluster, 0) {
		return fmt.Errorf("cluster name %q is not a safe key segment", cluster)
	}
	if cluster == "." || cluster == ".." {
		return fmt.Errorf("cluster name %q is not a safe key segment", cluster)
	}
	return nil
}

func checksumHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalManifestChecksum(records []migrationBackupKeyRecord) string {
	ordered := append([]migrationBackupKeyRecord(nil), records...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Key < ordered[j].Key })
	h := sha256.New()
	for _, record := range ordered {
		_, _ = h.Write([]byte(record.Key))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(record.SHA256))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func randomSuffix() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating unique id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func newMigrationBackupPrefix(cluster string, now time.Time) (string, error) {
	suffix, err := randomSuffix()
	if err != nil {
		return "", err
	}
	id := fmt.Sprintf("%s-%s", now.UTC().Format("20060102T150405.000000000Z"), suffix)
	return migrationBackupRoot + cluster + "/" + id + "/", nil
}

func validateMigrationRelativeKey(rel string) error {
	if rel == "" || rel == migrationManifestName || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\\`) {
		return fmt.Errorf("invalid backup key %q", rel)
	}
	if path.Clean(rel) != rel || rel == "." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("invalid backup key %q", rel)
	}
	return nil
}

func (m *Migrator) loadProgressRecord(cluster string) (*MigrationProgress, uint64, bool, error) {
	pair, _, err := m.kv.Get(migrationProgressKey(cluster), nil)
	if err != nil {
		return nil, 0, false, fmt.Errorf("loading migration progress: %w", err)
	}
	if pair == nil {
		return nil, 0, false, nil
	}
	var progress MigrationProgress
	if err := json.Unmarshal(pair.Value, &progress); err != nil {
		return nil, 0, false, fmt.Errorf("parsing migration progress for %q: %w", cluster, err)
	}
	return &progress, pair.ModifyIndex, true, nil
}

func (m *Migrator) loadProgress(cluster string) (*MigrationProgress, bool, error) {
	progress, _, ok, err := m.loadProgressRecord(cluster)
	return progress, ok, err
}

var errMigrationOwnershipLost = errors.New("migration ownership lost")

// writeProgress writes progress only while the caller still owns the migration.
// The CAS index comes from the current record, but the write is rejected unless
// the persisted owner still matches, so a stale owner cannot overwrite a claim
// that has moved to another owner.
func (m *Migrator) writeProgress(progress *MigrationProgress) error {
	if progress.Owner == "" {
		return fmt.Errorf("writing migration progress for %q without an owner", progress.ClusterName)
	}
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		current, index, exists, err := m.loadProgressRecord(progress.ClusterName)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("%w: progress for %q no longer exists", errMigrationOwnershipLost, progress.ClusterName)
		}
		if current.Owner != progress.Owner {
			return fmt.Errorf("%w: %q is owned by %q", errMigrationOwnershipLost, progress.ClusterName, current.Owner)
		}
		ok, err := m.compareAndSwapProgress(progress, index)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("writing migration progress for %q: concurrent modification", progress.ClusterName)
}

func (m *Migrator) compareAndSwapProgress(progress *MigrationProgress, index uint64) (bool, error) {
	progress.UpdatedAt = m.clock()
	data, err := json.Marshal(progress)
	if err != nil {
		return false, fmt.Errorf("marshaling migration progress: %w", err)
	}
	ok, _, err := m.kv.CAS(&api.KVPair{
		Key:         migrationProgressKey(progress.ClusterName),
		Value:       data,
		ModifyIndex: index,
	}, nil)
	if err != nil {
		return false, fmt.Errorf("compare-and-swap migration progress: %w", err)
	}
	return ok, nil
}

func setStep(progress *MigrationProgress, name, status string, now time.Time, cause error) {
	for i := range progress.Steps {
		if progress.Steps[i].Name != name {
			continue
		}
		progress.Steps[i].Status = status
		if status == migrationStepInProgress && progress.Steps[i].StartedAt.IsZero() {
			progress.Steps[i].StartedAt = now
		}
		if status == migrationStepCompleted {
			progress.Steps[i].CompletedAt = now
			progress.Steps[i].LastError = ""
		}
		if status == migrationStepFailed {
			progress.Steps[i].CompletedAt = now
			if cause != nil {
				progress.Steps[i].LastError = cause.Error()
			}
		}
		return
	}
	step := MigrationStep{Name: name, Status: status, StartedAt: now}
	if status == migrationStepCompleted || status == migrationStepFailed {
		step.CompletedAt = now
	}
	if cause != nil {
		step.LastError = cause.Error()
	}
	progress.Steps = append(progress.Steps, step)
}

func stepStatus(progress *MigrationProgress, name string) string {
	for _, step := range progress.Steps {
		if step.Name == name {
			return step.Status
		}
	}
	return ""
}

func (m *Migrator) claimMigration(cluster string, meta *ClusterMeta, owner string) (*MigrationProgress, bool, string, error) {
	now := m.clock()
	clusterID := meta.ClusterID
	if clusterID == "" {
		clusterID = model.ClusterID(cluster)
	}

	for attempt := 0; attempt < maxCASRetries; attempt++ {
		progress, index, exists, err := m.loadProgressRecord(cluster)
		if err != nil {
			return nil, false, "", err
		}
		if !exists {
			progress = &MigrationProgress{
				ClusterID:      clusterID,
				ClusterName:    cluster,
				Phase:          MigrationPhaseInventory,
				Status:         MigrationStatusInProgress,
				SourceVersion:  0,
				TargetVersion:  MigrationVersion,
				StartedAt:      now,
				UpdatedAt:      now,
				Owner:          owner,
				SourceRevision: meta.Revision,
				Network:        meta.Network,
				Manifest:       meta.Manifest,
			}
			setStep(progress, MigrationPhaseInventory, migrationStepCompleted, now, nil)
			setStep(progress, MigrationPhaseValidate, migrationStepCompleted, now, nil)
			ok, err := m.compareAndSwapProgress(progress, 0)
			if err != nil {
				return nil, false, "", err
			}
			if ok {
				return progress, true, "", nil
			}
			continue
		}

		if progress.Status == MigrationStatusCompleted {
			return progress, false, "migration already completed", nil
		}
		if progress.Owner != "" && progress.Owner != owner &&
			progress.Status == MigrationStatusInProgress &&
			now.Sub(progress.UpdatedAt) < migrationProgressLease {
			return progress, false, "migration already in progress", nil
		}

		progress.Owner = owner
		progress.Status = MigrationStatusInProgress
		progress.LastError = ""
		progress.UpdatedAt = now
		if progress.StartedAt.IsZero() {
			progress.StartedAt = now
		}
		if progress.ClusterID == "" {
			progress.ClusterID = clusterID
		}
		if progress.ClusterName == "" {
			progress.ClusterName = cluster
		}
		if progress.TargetVersion == 0 {
			progress.TargetVersion = MigrationVersion
		}
		if progress.SourceRevision == "" {
			progress.SourceRevision = meta.Revision
		}
		if progress.Network == "" {
			progress.Network = meta.Network
		}
		if progress.Manifest == "" {
			progress.Manifest = meta.Manifest
		}
		setStep(progress, MigrationPhaseInventory, migrationStepCompleted, now, nil)
		setStep(progress, MigrationPhaseValidate, migrationStepCompleted, now, nil)

		ok, err := m.compareAndSwapProgress(progress, index)
		if err != nil {
			return nil, false, "", err
		}
		if ok {
			return progress, true, "", nil
		}
	}
	return nil, false, "", fmt.Errorf("claiming migration for %q: concurrent modification", cluster)
}

func (m *Migrator) failProgress(progress *MigrationProgress, phase string, cause error) {
	progress.Status = MigrationStatusFailed
	progress.Phase = phase
	if cause != nil {
		progress.LastError = cause.Error()
	}
	setStep(progress, phase, migrationStepFailed, m.clock(), cause)
	_ = m.writeProgress(progress)
}

// NeedsMigration classifies legacy, mixed-version, and in-progress state.
func (m *Migrator) NeedsMigration(cluster string) (bool, string, error) {
	if err := validateMigrationClusterName(cluster); err != nil {
		return false, "", err
	}
	progress, hasProgress, err := m.loadProgress(cluster)
	if err != nil {
		return false, "", err
	}
	if hasProgress && progress.Status == MigrationStatusCompleted {
		return false, "migration already completed", nil
	}

	meta, err := m.store.LoadClusterMeta(cluster)
	if err != nil {
		if !IsKeyNotFound(err) {
			return false, "", fmt.Errorf("loading cluster meta: %w", err)
		}
		if hasProgress {
			return false, "", fmt.Errorf("migration progress exists for %q but legacy state is missing", cluster)
		}
		return false, "no legacy state found", nil
	}
	if meta.Cluster != "" && meta.Cluster != cluster {
		return false, "", fmt.Errorf("legacy cluster identity mismatch: key is for %q but record is for %q", cluster, meta.Cluster)
	}

	if hasProgress {
		return true, "incomplete migration can be resumed", nil
	}

	_, err = m.store.LoadResourceState(cluster)
	if err == nil {
		progress, hasProgress, err := m.loadProgress(cluster)
		if err != nil {
			return false, "", err
		}
		if hasProgress {
			if progress.Status == MigrationStatusCompleted {
				return false, "migration already completed", nil
			}
			return true, "incomplete migration can be resumed", nil
		}
		return false, "", fmt.Errorf("legacy state and resource state both exist for %q without migration progress", cluster)
	}
	if !IsKeyNotFound(err) {
		return false, "", fmt.Errorf("checking resource state: %w", err)
	}

	return true, "legacy state exists without resource state", nil
}

func (m *Migrator) ensureResourceState(cluster string, meta *ClusterMeta, nodes []NodeState, progress *MigrationProgress) error {
	expected := m.buildResourceState(cluster, meta, nodes)
	data, err := m.store.LoadResourceState(cluster)
	if err != nil && !IsKeyNotFound(err) {
		return fmt.Errorf("checking existing resource state: %w", err)
	}
	if err == nil {
		existing, err := model.UnmarshalClusterResourceState(data)
		if err != nil {
			return fmt.Errorf("existing resource state is invalid: %w", err)
		}
		if existing.ClusterName != cluster || existing.ClusterID != expected.ClusterID {
			return fmt.Errorf("existing resource state belongs to a different cluster")
		}
		if len(existing.Resources) != len(expected.Resources) {
			return fmt.Errorf("existing resource state has %d resources, expected %d", len(existing.Resources), len(expected.Resources))
		}
		for _, resource := range expected.Resources {
			if existing.ResourceByName(resource.ID.Name) == nil {
				return fmt.Errorf("existing resource state is missing resource %q", resource.ID.Name)
			}
		}
		setStep(progress, MigrationPhaseWriteResource, migrationStepCompleted, m.clock(), nil)
		return nil
	}

	setStep(progress, MigrationPhaseWriteResource, migrationStepInProgress, m.clock(), nil)
	progress.Phase = MigrationPhaseWriteResource
	if err := m.writeProgress(progress); err != nil {
		return err
	}

	marshaled, err := expected.Marshal()
	if err != nil {
		return fmt.Errorf("marshaling resource state: %w", err)
	}
	if err := m.store.SaveResourceState(cluster, marshaled); err != nil {
		return fmt.Errorf("saving resource state: %w", err)
	}
	setStep(progress, MigrationPhaseWriteResource, migrationStepCompleted, m.clock(), nil)
	return nil
}
