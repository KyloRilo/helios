package consul

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestRollbackRestoresOriginalStateWhenApplyingStagedDataFails(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")

	m.rollbackFailHook = func(phase string) error {
		if phase == "after-restore" {
			return errors.New("injected restore failure")
		}
		return nil
	}
	if err := m.Rollback("prod", backup); err == nil {
		t.Fatal("expected rollback failure")
	}
	m.rollbackFailHook = nil

	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	if pairs, _, _ := kv.List(migrationStagingRoot, nil); len(pairs) != 0 {
		t.Fatalf("staging data left after restored rollback: %d keys", len(pairs))
	}
	if pair, _, _ := kv.Get(migrationRecoveryKey("prod"), nil); pair != nil {
		t.Fatal("recovery record left after successful restoration")
	}
}

func TestRollbackRecoveryMarkerDrivesSafeRetry(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")

	stagingPrefix := migrationStagingRoot + "prod/manual-recovery/"
	pairs, _, _ := kv.List(backup, nil)
	for _, pair := range pairs {
		if pair.Key == backup+migrationManifestName {
			continue
		}
		rel := strings.TrimPrefix(pair.Key, backup)
		kv.setRaw(stagingPrefix+"data/"+rel, pair.Value)
	}
	currentPairs, _, _ := kv.List(kvPrefix+"/prod/", nil)
	for _, pair := range currentPairs {
		rel := strings.TrimPrefix(pair.Key, kvPrefix+"/prod/")
		kv.setRaw(stagingPrefix+"before/"+rel, pair.Value)
	}
	recovery := migrationRecoveryRecord{
		Cluster:       "prod",
		BackupPrefix:  backup,
		StagingPrefix: stagingPrefix,
		Phase:         "applying",
	}
	data, _ := json.Marshal(recovery)
	kv.setRaw(migrationRecoveryKey("prod"), data)
	kv.setRaw(resourceStateKey("prod"), []byte(`{"cluster_id":"changed","cluster_name":"prod","resources":[]}`))

	if err := m.Rollback("prod", backup); err != nil {
		t.Fatalf("resume rollback: %v", err)
	}
	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	if pair, _, _ := kv.Get(migrationRecoveryKey("prod"), nil); pair != nil {
		t.Fatal("recovery marker remained after resumed rollback")
	}
	if pairs, _, _ := kv.List(migrationStagingRoot, nil); len(pairs) != 0 {
		t.Fatalf("staging keys remained after resumed rollback: %d", len(pairs))
	}
}

func TestRollbackRecoveryRequiredRestoresOriginalWithoutValidBackup(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")

	stagingPrefix := migrationStagingRoot + "prod/interrupted-recovery/"
	currentPairs, _, _ := kv.List(kvPrefix+"/prod/", nil)
	for _, pair := range currentPairs {
		rel := strings.TrimPrefix(pair.Key, kvPrefix+"/prod/")
		kv.setRaw(stagingPrefix+"before/"+rel, pair.Value)
	}
	backupPairs, _, _ := kv.List(backup, nil)
	for _, pair := range backupPairs {
		if pair.Key == backup+migrationManifestName {
			continue
		}
		rel := strings.TrimPrefix(pair.Key, backup)
		kv.setRaw(stagingPrefix+"data/"+rel, pair.Value)
	}
	recovery := migrationRecoveryRecord{
		Cluster:       "prod",
		BackupPrefix:  backup,
		StagingPrefix: stagingPrefix,
		Phase:         "recovery-required",
	}
	data, _ := json.Marshal(recovery)
	kv.setRaw(migrationRecoveryKey("prod"), data)
	if _, err := kv.DeleteTree(kvPrefix+"/prod/", nil); err != nil {
		t.Fatal(err)
	}
	kv.setRaw(backup+migrationManifestName, []byte("{"))

	if err := m.Rollback("prod", backup); err == nil {
		t.Fatal("expected recovery-required rollback to report restoration")
	}
	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	if pair, _, _ := kv.Get(migrationRecoveryKey("prod"), nil); pair != nil {
		t.Fatal("recovery marker remained after recovery")
	}
	if pairs, _, _ := kv.List(stagingPrefix, nil); len(pairs) != 0 {
		t.Fatalf("staging keys remained after recovery: %d", len(pairs))
	}
}

func TestMigrationDryRunDoesNotAdvanceGlobalVersion(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)
	report, err := m.MigrateAll(MigrationOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Version != 0 {
		t.Fatalf("dry-run report version = %d", report.Version)
	}
	if pair, _, _ := kv.Get(MigrationVersionKey, nil); pair != nil {
		t.Fatal("dry-run advanced the global migration version")
	}
	if _, ok := readMigrationProgress(t, kv, "prod"); ok {
		t.Fatal("dry-run wrote migration progress")
	}
}

func TestBackupRejectsMalformedAndUnknownKeys(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
	kv.setRaw(kvPrefix+"/prod/unknown/key", []byte(`{"foo":"bar"}`))
	m := newMigrationTestMigrator(kv)
	if _, err := m.Backup("prod"); err == nil {
		t.Fatal("expected unknown key rejection")
	}

	kv2 := newFakeKV()
	seedLegacyCluster(t, kv2, "prod", ClusterMeta{Cluster: "prod"})
	kv2.setRaw(nodeKey("prod", "api"), []byte(`{"name":"api","status":"BOGUS"}`))
	m2 := newMigrationTestMigrator(kv2)
	if _, err := m2.Backup("prod"); err == nil {
		t.Fatal("expected malformed node status rejection")
	}
}

func TestBackupAndRollbackPreserveResourceItemsAndDesiredRevisions(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	saveTestResourceState(t, kv, "prod", model.ResourceState{
		ID:       model.ResourceID{Cluster: "prod", Name: "worker", Scope: "jobs"},
		Provider: "docker",
		Status:   model.ResStatusActive,
	})
	item := model.ResourceState{
		ID:       model.ResourceID{Cluster: "prod", Name: "worker", Scope: "jobs"},
		Provider: "docker",
		Status:   model.ResStatusActive,
	}
	itemData, _ := json.Marshal(item)
	kv.setRaw(singleResourceKey("prod", "jobs/worker"), itemData)
	kv.setRaw(desiredRevisionKey("prod", "rev-1"), mustMarshalDesired(t, "prod", "rev-1"))

	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")
	kv.setRaw(resourceStateKey("prod"), []byte(`{"cluster_id":"changed","cluster_name":"prod","resources":[]}`))
	kv.setRaw(singleResourceKey("prod", "jobs/worker"), []byte(`{"id":{"cluster":"prod","name":"tampered"}}`))
	kv.setRaw(desiredRevisionKey("prod", "rev-1"), []byte(`{"schema_version":1,"cluster_name":"prod","revision":"tampered"}`))

	if err := m.Rollback("prod", backup); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
}

func mustMarshalDesired(t *testing.T, cluster, revision string) []byte {
	t.Helper()
	ds := model.DesiredState{SchemaVersion: 1, ClusterID: model.ClusterID(cluster), ClusterName: cluster, Revision: revision}
	data, err := ds.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return data
}
