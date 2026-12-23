package consul

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/consul/api"
)

func (m *Migrator) writeRecoveryRecord(record *migrationRecoveryRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshaling rollback recovery record: %w", err)
	}
	return m.store.putBytes(migrationRecoveryKey(record.Cluster), data)
}

func (m *Migrator) loadRecoveryRecord(cluster string) (*migrationRecoveryRecord, bool, error) {
	pair, _, err := m.kv.Get(migrationRecoveryKey(cluster), nil)
	if err != nil {
		return nil, false, fmt.Errorf("loading rollback recovery record: %w", err)
	}
	if pair == nil {
		return nil, false, nil
	}
	var record migrationRecoveryRecord
	if err := json.Unmarshal(pair.Value, &record); err != nil {
		return nil, false, fmt.Errorf("parsing rollback recovery record: %w", err)
	}
	return &record, true, nil
}

func (m *Migrator) stagePairs(pairs api.KVPairs, sourcePrefix, stagingPrefix string) error {
	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, sourcePrefix)
		if err := validateMigrationRelativeKey(rel); err != nil {
			return err
		}
		if err := m.store.putBytes(stagingPrefix+rel, pair.Value); err != nil {
			return fmt.Errorf("staging key %q: %w", rel, err)
		}
		stored, _, err := m.kv.Get(stagingPrefix+rel, nil)
		if err != nil || stored == nil || checksumHex(stored.Value) != checksumHex(pair.Value) {
			return fmt.Errorf("verifying staged key %q failed", rel)
		}
	}
	return nil
}

func (m *Migrator) copyStagedToTarget(stagingPrefix, targetPrefix string) error {
	pairs, _, err := m.kv.List(stagingPrefix, nil)
	if err != nil {
		return fmt.Errorf("listing staged keys: %w", err)
	}
	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, stagingPrefix)
		if err := validateMigrationRelativeKey(rel); err != nil {
			return err
		}
		targetKey := targetPrefix + rel
		if err := m.store.putBytes(targetKey, pair.Value); err != nil {
			return fmt.Errorf("restoring key %q: %w", rel, err)
		}
		stored, _, err := m.kv.Get(targetKey, nil)
		if err != nil || stored == nil || checksumHex(stored.Value) != checksumHex(pair.Value) {
			return fmt.Errorf("verifying restored key %q failed", rel)
		}
	}
	return nil
}

func (m *Migrator) restoreOriginalAfterFailedRollback(cluster, stagingPrefix, targetPrefix string, cause error) error {
	beforePrefix := stagingPrefix + "before/"
	_ = m.store.deleteTree(targetPrefix)
	if err := m.copyStagedToTarget(beforePrefix, targetPrefix); err != nil {
		record, _, _ := m.loadRecoveryRecord(cluster)
		if record != nil {
			record.Phase = "recovery-required"
			record.LastError = err.Error()
			_ = m.writeRecoveryRecord(record)
		}
		return fmt.Errorf("rollback failed and original state could not be restored: %v (original error: %w)", err, cause)
	}
	_ = m.store.deleteTree(stagingPrefix)
	_ = m.store.delete(migrationRecoveryKey(cluster))
	return fmt.Errorf("rollback failed; original state was restored: %w", cause)
}

func (m *Migrator) rollbackFail(phase string) error {
	if m.rollbackFailHook != nil {
		return m.rollbackFailHook(phase)
	}
	return nil
}

// Rollback validates the complete backup before touching current cluster state,
// stages the restore, and only then swaps it into place. When a previous attempt
// left a recovery-required marker, the staged before/ snapshot is authoritative
// and is restored before the original backup is validated.
func (m *Migrator) Rollback(cluster, backupPrefix string) error {
	if err := validateMigrationClusterName(cluster); err != nil {
		return err
	}

	recovery, hasRecovery, err := m.loadRecoveryRecord(cluster)
	if err != nil {
		return err
	}
	if hasRecovery && recovery.Phase == "recovery-required" {
		targetPrefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
		if err := m.restoreOriginalAfterFailedRollback(cluster, recovery.StagingPrefix, targetPrefix, fmt.Errorf("retrying a previously interrupted rollback")); err != nil {
			return err
		}
		return fmt.Errorf("an earlier rollback for %q required recovery; original state was restored", cluster)
	}

	if _, err := validateBackupPrefix(cluster, backupPrefix); err != nil {
		return err
	}
	if hasRecovery && recovery.BackupPrefix != backupPrefix {
		return fmt.Errorf("an earlier rollback for %q requires recovery", cluster)
	}
	if _, err := m.validateBackup(cluster, backupPrefix); err != nil {
		return err
	}

	stagingPrefix := ""
	if hasRecovery && recovery.Phase == "applying" {
		stagingPrefix = recovery.StagingPrefix
	} else {
		suffix, err := randomSuffix()
		if err != nil {
			return err
		}
		stagingPrefix = migrationStagingRoot + cluster + "/" + m.clock().Format("20060102T150405.000000000Z") + "-" + suffix + "/"
	}
	stagingDataPrefix := stagingPrefix + "data/"
	targetPrefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)

	if !hasRecovery {
		backupPairs, _, err := m.kv.List(backupPrefix, nil)
		if err != nil {
			return fmt.Errorf("listing backup keys: %w", err)
		}
		dataPairs := make(api.KVPairs, 0, len(backupPairs))
		for _, pair := range backupPairs {
			if pair.Key != backupPrefix+migrationManifestName {
				dataPairs = append(dataPairs, pair)
			}
		}
		if err := m.stagePairs(dataPairs, backupPrefix, stagingDataPrefix); err != nil {
			_ = m.store.deleteTree(stagingPrefix)
			return err
		}

		currentPairs, _, err := m.kv.List(targetPrefix, nil)
		if err != nil {
			_ = m.store.deleteTree(stagingPrefix)
			return fmt.Errorf("listing current cluster keys: %w", err)
		}
		if err := m.stagePairs(currentPairs, targetPrefix, stagingPrefix+"before/"); err != nil {
			_ = m.store.deleteTree(stagingPrefix)
			return err
		}

		recovery = &migrationRecoveryRecord{
			Cluster:       cluster,
			BackupPrefix:  backupPrefix,
			StagingPrefix: stagingPrefix,
			Phase:         "applying",
			CreatedAt:     m.clock(),
		}
		if err := m.writeRecoveryRecord(recovery); err != nil {
			_ = m.store.deleteTree(stagingPrefix)
			return err
		}
	}

	if err := m.rollbackFail("before-delete"); err != nil {
		return err
	}
	if err := m.store.deleteTree(targetPrefix); err != nil {
		return fmt.Errorf("clearing cluster keys: %w", err)
	}
	if err := m.rollbackFail("after-delete"); err != nil {
		return m.restoreOriginalAfterFailedRollback(cluster, stagingPrefix, targetPrefix, err)
	}
	if err := m.rollbackFail("before-restore"); err != nil {
		return m.restoreOriginalAfterFailedRollback(cluster, stagingPrefix, targetPrefix, err)
	}
	if err := m.copyStagedToTarget(stagingDataPrefix, targetPrefix); err != nil {
		return m.restoreOriginalAfterFailedRollback(cluster, stagingPrefix, targetPrefix, err)
	}
	if err := m.rollbackFail("after-restore"); err != nil {
		return m.restoreOriginalAfterFailedRollback(cluster, stagingPrefix, targetPrefix, err)
	}

	_ = m.store.delete(migrationRecoveryKey(cluster))
	if err := m.store.deleteTree(stagingPrefix); err != nil {
		return fmt.Errorf("clearing rollback staging data: %w", err)
	}
	return nil
}
