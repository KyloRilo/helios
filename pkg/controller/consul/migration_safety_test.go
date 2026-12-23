package consul

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

func newMigrationTestMigrator(kv *fakeKV) *Migrator {
	return newMigratorWithStore(kv, &StateStore{kv: kv})
}

func seedLegacyCluster(t *testing.T, kv *fakeKV, cluster string, meta ClusterMeta, nodes ...NodeState) {
	t.Helper()
	if meta.Cluster == "" {
		meta.Cluster = cluster
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	kv.setRaw(clusterKey(cluster), data)
	for _, node := range nodes {
		data, err := json.Marshal(node)
		if err != nil {
			t.Fatalf("marshal node: %v", err)
		}
		kv.setRaw(nodeKey(cluster, node.Name), data)
	}
}

func readMigrationProgress(t *testing.T, kv *fakeKV, cluster string) (*MigrationProgress, bool) {
	t.Helper()
	pair, _, err := kv.Get(migrationProgressKey(cluster), nil)
	if err != nil {
		t.Fatalf("get progress: %v", err)
	}
	if pair == nil {
		return nil, false
	}
	var progress MigrationProgress
	if err := json.Unmarshal(pair.Value, &progress); err != nil {
		t.Fatalf("unmarshal progress: %v", err)
	}
	return &progress, true
}

func kvSnapshot(kv *fakeKV, prefix string) map[string]string {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	out := make(map[string]string)
	for key, pair := range kv.data {
		if strings.HasPrefix(key, prefix) {
			out[key] = string(pair.Value)
		}
	}
	return out
}

func assertSnapshotEqual(t *testing.T, want map[string]string, kv *fakeKV, prefix string) {
	t.Helper()
	got := kvSnapshot(kv, prefix)
	if len(got) != len(want) {
		t.Fatalf("key count changed for %q: got %d want %d", prefix, len(got), len(want))
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("value changed at %q", key)
		}
	}
}

func backupIDs(t *testing.T, kv *fakeKV, cluster string) []string {
	t.Helper()
	pairs, _, err := kv.List(migrationBackupRoot+cluster+"/", nil)
	if err != nil {
		t.Fatalf("list backups: %v", err)
	}
	seen := make(map[string]struct{})
	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, migrationBackupRoot+cluster+"/")
		id := strings.SplitN(rel, "/", 2)[0]
		if id != "" {
			seen[id] = struct{}{}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	return ids
}

func readBackupManifest(t *testing.T, kv *fakeKV, prefix string) migrationBackupManifest {
	t.Helper()
	pair, _, err := kv.Get(prefix+"manifest.json", nil)
	if err != nil || pair == nil {
		t.Fatalf("manifest missing at %q: %v", prefix, err)
	}
	var manifest migrationBackupManifest
	if err := json.Unmarshal(pair.Value, &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	return manifest
}

func saveTestDesiredState(t *testing.T, kv *fakeKV, cluster, revision string) {
	t.Helper()
	ds := model.DesiredState{
		SchemaVersion: 1,
		ClusterID:     model.ClusterID(cluster),
		ClusterName:   cluster,
		Revision:      revision,
		Resources: []model.DesiredResource{
			{
				ID:         model.ResourceID{Cluster: cluster, Name: "api"},
				Provider:   "docker",
				Properties: map[string]any{"password": "super-secret-value"},
			},
		},
	}
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	kv.setRaw(desiredKey(cluster), data)
}

func saveTestResourceState(t *testing.T, kv *fakeKV, cluster string, resources ...model.ResourceState) []byte {
	t.Helper()
	crs := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster),
		ClusterName: cluster,
		Resources:   resources,
		UpdatedAt:   time.Now().UTC(),
	}
	data, err := crs.Marshal()
	if err != nil {
		t.Fatalf("marshal resource state: %v", err)
	}
	kv.setRaw(resourceStateKey(cluster), data)
	return data
}

func seedCurrentCluster(t *testing.T, kv *fakeKV, cluster string) {
	t.Helper()
	seedLegacyCluster(t, kv, cluster, ClusterMeta{Cluster: cluster, ClusterID: cluster + "-id"}, NodeState{Name: "api", Status: "UP"})
	saveTestDesiredState(t, kv, cluster, "rev-1")
	saveTestResourceState(t, kv, cluster, model.ResourceState{
		ID:       model.ResourceID{Cluster: cluster, Name: "api"},
		Provider: "docker",
		Status:   model.ResStatusActive,
	})
}

func TestMigrateClusterCreatesPerClusterProgressAndIsIdempotent(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{
		ClusterID: "cluster-id",
		Revision:  "rev-1",
		Cluster:   "prod",
		Network:   "net",
		Manifest:  "manifest.hcl",
	},
		NodeState{Name: "api", Id: "container-api", Status: "UP"},
		NodeState{Name: "db", Id: "container-db", Status: "CREATED"},
	)
	m := newMigrationTestMigrator(kv)

	first := m.MigrateCluster("prod", MigrationOptions{})
	if !first.Migrated || !first.Executed || first.DryRun {
		t.Fatalf("first result = %+v, want executed migration", first)
	}
	if first.BackupKey == "" {
		t.Fatal("expected a backup key")
	}

	progress, ok := readMigrationProgress(t, kv, "prod")
	if !ok {
		t.Fatal("per-cluster progress was not written")
	}
	if progress.ClusterName != "prod" || progress.ClusterID != "cluster-id" {
		t.Fatalf("progress identity = %q/%q", progress.ClusterID, progress.ClusterName)
	}
	if progress.Status != MigrationStatusCompleted || progress.Phase != MigrationPhaseCompleted {
		t.Fatalf("progress status/phase = %q/%q", progress.Status, progress.Phase)
	}
	if progress.TargetVersion != MigrationVersion || progress.CompletedAt.IsZero() {
		t.Fatalf("progress completion metadata = %+v", progress)
	}
	if progress.BackupKey != first.BackupKey {
		t.Fatalf("progress backup = %q, result backup = %q", progress.BackupKey, first.BackupKey)
	}
	if len(progress.Steps) == 0 {
		t.Fatal("expected per-step progress")
	}

	resourceBefore, err := m.store.LoadResourceState("prod")
	if err != nil {
		t.Fatalf("load resource state: %v", err)
	}
	backupsBefore := len(backupIDs(t, kv, "prod"))

	second := m.MigrateCluster("prod", MigrationOptions{})
	if !second.Skipped || second.Executed || !second.Migrated {
		t.Fatalf("second result = %+v, want idempotent skip", second)
	}
	resourceAfter, err := m.store.LoadResourceState("prod")
	if err != nil {
		t.Fatalf("load resource state after retry: %v", err)
	}
	if !bytes.Equal(resourceBefore, resourceAfter) {
		t.Fatal("idempotent retry changed resource state")
	}
	if after := len(backupIDs(t, kv, "prod")); after != backupsBefore {
		t.Fatalf("idempotent retry created another backup: %d -> %d", backupsBefore, after)
	}
	if pair, _, _ := kv.Get(MigrationVersionKey, nil); pair != nil {
		t.Fatal("single-cluster migration must not mark the global version complete")
	}
}

func TestMigrateClusterResumesAfterResourceWriteFailure(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"},
		NodeState{Name: "api", Id: "container-api", Status: "UP"},
		NodeState{Name: "db", Id: "container-db", Status: "UP"},
	)
	m := newMigrationTestMigrator(kv)

	var failed atomic.Bool
	kv.failCASErr = func(key string) error {
		if key != resourceStateKey("prod") {
			return nil
		}
		if failed.Swap(true) {
			return nil
		}
		return errors.New("injected resource-state write failure")
	}
	first := m.MigrateCluster("prod", MigrationOptions{})
	if len(first.Errors) == 0 || first.Migrated {
		t.Fatalf("first result = %+v, want resource write failure", first)
	}
	progress, ok := readMigrationProgress(t, kv, "prod")
	if !ok {
		t.Fatal("expected non-complete progress after interruption")
	}
	if progress.Status == MigrationStatusCompleted || progress.Phase == MigrationPhaseCompleted {
		t.Fatalf("failed migration marked complete: %+v", progress)
	}

	kv.failCASErr = nil
	second := m.MigrateCluster("prod", MigrationOptions{})
	if len(second.Errors) > 0 || !second.Executed {
		t.Fatalf("resume result = %+v, want success", second)
	}
	progress, _ = readMigrationProgress(t, kv, "prod")
	if progress.Status != MigrationStatusCompleted {
		t.Fatalf("resume did not complete progress: %+v", progress)
	}
	data, err := m.store.LoadResourceState("prod")
	if err != nil {
		t.Fatalf("load resumed state: %v", err)
	}
	crs, err := model.UnmarshalClusterResourceState(data)
	if err != nil {
		t.Fatalf("unmarshal resumed state: %v", err)
	}
	if len(crs.Resources) != 2 {
		t.Fatalf("resumed resource count = %d, want 2", len(crs.Resources))
	}
	if second.BackupKey != first.BackupKey {
		t.Fatalf("resume changed backup from %q to %q", first.BackupKey, second.BackupKey)
	}
	if len(backupIDs(t, kv, "prod")) != 1 {
		t.Fatal("resume created a duplicate backup")
	}
}

func TestMigrateAllIsolatesFailuresAndDoesNotAdvanceGlobalVersion(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "good", ClusterMeta{Cluster: "good"}, NodeState{Name: "api", Status: "UP"})
	seedLegacyCluster(t, kv, "bad", ClusterMeta{Cluster: "bad"}, NodeState{Name: "api", Status: "BOGUS"})
	m := newMigrationTestMigrator(kv)

	report, err := m.MigrateAll(MigrationOptions{})
	if err != nil {
		t.Fatalf("MigrateAll: %v", err)
	}
	if len(report.Clusters) != 2 {
		t.Fatalf("report has %d clusters, want 2", len(report.Clusters))
	}
	if good, ok := readMigrationProgress(t, kv, "good"); !ok || good.Status != MigrationStatusCompleted {
		t.Fatalf("good progress = %+v, ok=%v", good, ok)
	}
	if bad, ok := readMigrationProgress(t, kv, "bad"); ok && bad.Status == MigrationStatusCompleted {
		t.Fatalf("bad cluster marked complete: %+v", bad)
	}
	if pair, _, _ := kv.Get(MigrationVersionKey, nil); pair != nil {
		t.Fatal("global version advanced despite a failed cluster")
	}
	if report.Version != 0 {
		t.Fatalf("report version = %d, want 0", report.Version)
	}
}

func TestMigrateAllAdvancesGlobalVersionOnlyAfterEveryClusterSucceeds(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "one", ClusterMeta{Cluster: "one"}, NodeState{Name: "api", Status: "UP"})
	seedLegacyCluster(t, kv, "two", ClusterMeta{Cluster: "two"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)

	report, err := m.MigrateAll(MigrationOptions{})
	if err != nil {
		t.Fatalf("MigrateAll: %v", err)
	}
	if report.Version != MigrationVersion {
		t.Fatalf("report version = %d, want %d", report.Version, MigrationVersion)
	}
	pair, _, _ := kv.Get(MigrationVersionKey, nil)
	if pair == nil || string(pair.Value) != "1" {
		t.Fatalf("global version pair = %#v", pair)
	}
}

func TestMigrateClusterDryRunIsReadOnlyAndDistinct(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)
	before := kvSnapshot(kv, "helios/")

	result := m.MigrateCluster("prod", MigrationOptions{DryRun: true})
	if !result.DryRun || !result.WouldMigrate || result.Executed || result.Migrated {
		t.Fatalf("dry-run result = %+v", result)
	}
	assertSnapshotEqual(t, before, kv, "helios/")

	real := m.MigrateCluster("prod", MigrationOptions{})
	if !real.Executed || !real.Migrated || real.DryRun {
		t.Fatalf("real migration after dry-run = %+v", real)
	}
}

func TestBackupUsesUniqueIDsAndValidatedManifests(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)

	first, err := m.Backup("prod")
	if err != nil {
		t.Fatalf("first backup: %v", err)
	}
	second, err := m.Backup("prod")
	if err != nil {
		t.Fatalf("second backup: %v", err)
	}
	if first == second {
		t.Fatalf("backup prefixes collide: %q", first)
	}
	if len(backupIDs(t, kv, "prod")) != 2 {
		t.Fatalf("expected 2 distinct backups, got %v", backupIDs(t, kv, "prod"))
	}

	manifest := readBackupManifest(t, kv, first)
	if manifest.BackupID == "" || manifest.ClusterName != "prod" {
		t.Fatalf("manifest identity = %+v", manifest)
	}
	if manifest.TargetVersion != MigrationVersion || len(manifest.Keys) == 0 {
		t.Fatalf("manifest contents = %+v", manifest)
	}
	for _, record := range manifest.Keys {
		if record.SHA256 == "" || record.Key == "" || record.Type == "" {
			t.Fatalf("incomplete manifest record: %+v", record)
		}
		pair, _, err := kv.Get(first+record.Key, nil)
		if err != nil || pair == nil {
			t.Fatalf("backup key %q missing", record.Key)
		}
		if got := checksumHex(pair.Value); got != record.SHA256 {
			t.Fatalf("checksum mismatch for %q", record.Key)
		}
	}

	kv.setRaw(nodeKey("prod", "api"), []byte(`{"name":"api","id":"changed","status":"DOWN"}`))
	third, err := m.Backup("prod")
	if err != nil {
		t.Fatalf("third backup: %v", err)
	}
	if third == first || third == second {
		t.Fatalf("third backup reused an existing ID: %q", third)
	}
	thirdManifest := readBackupManifest(t, kv, third)
	if thirdManifest.Checksum == manifest.Checksum {
		t.Fatal("changed cluster content produced an identical backup checksum")
	}
}

func TestRollbackRejectsInvalidBackupsWithoutTouchingCurrentState(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", migrationBackupRoot+"prod/does-not-exist/"); err == nil {
			t.Fatal("expected missing backup error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("empty", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", migrationBackupRoot+"prod/empty/"); err == nil {
			t.Fatal("expected empty backup error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("malformed key", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		backup, err := m.Backup("prod")
		if err != nil {
			t.Fatal(err)
		}
		manifest := readBackupManifest(t, kv, backup)
		kv.setRaw(backup+manifest.Keys[0].Key, []byte("{"))
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", backup); err == nil {
			t.Fatal("expected malformed backup error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("wrong cluster", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		seedLegacyCluster(t, kv, "other", ClusterMeta{Cluster: "other"}, NodeState{Name: "api", Status: "UP"})
		m := newMigrationTestMigrator(kv)
		otherBackup, err := m.Backup("other")
		if err != nil {
			t.Fatal(err)
		}
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", otherBackup); err == nil {
			t.Fatal("expected wrong-cluster backup error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("wrong manifest identity", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		backup, err := m.Backup("prod")
		if err != nil {
			t.Fatal(err)
		}
		manifest := readBackupManifest(t, kv, backup)
		manifest.ClusterName = "other"
		data, _ := json.Marshal(manifest)
		kv.setRaw(backup+"manifest.json", data)
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", backup); err == nil {
			t.Fatal("expected identity mismatch error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("tampered checksum", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		backup, err := m.Backup("prod")
		if err != nil {
			t.Fatal(err)
		}
		manifest := readBackupManifest(t, kv, backup)
		kv.setRaw(backup+manifest.Keys[0].Key, []byte(`{"name":"api","id":"tampered","status":"UP"}`))
		before := kvSnapshot(kv, kvPrefix+"/prod/")
		if err := m.Rollback("prod", backup); err == nil {
			t.Fatal("expected checksum mismatch error")
		}
		assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	})

	t.Run("valid restores and removes extras", func(t *testing.T) {
		kv := newFakeKV()
		seedCurrentCluster(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		backup, err := m.Backup("prod")
		if err != nil {
			t.Fatal(err)
		}
		original := kvSnapshot(kv, kvPrefix+"/prod/")
		kv.setRaw(resourceStateKey("prod"), []byte(`{"cluster_id":"changed","cluster_name":"prod","resources":[]}`))
		kv.setRaw(singleResourceKey("prod", "extra"), []byte(`{"id":{"cluster":"prod","name":"extra"}}`))

		if err := m.Rollback("prod", backup); err != nil {
			t.Fatalf("Rollback: %v", err)
		}
		restored := kvSnapshot(kv, kvPrefix+"/prod/")
		assertSnapshotEqual(t, original, kv, kvPrefix+"/prod/")
		if _, exists := restored[singleResourceKey("prod", "extra")]; exists {
			t.Fatal("rollback left an extra key that was absent from the backup")
		}
	})
}

func TestRollbackStagingFailurePreservesCurrentState(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")

	var fail atomic.Bool
	fail.Store(true)
	kv.failCASErr = func(key string) error {
		if fail.Load() && strings.HasPrefix(key, migrationStagingRoot) {
			return errors.New("injected staging failure")
		}
		return nil
	}
	if err := m.Rollback("prod", backup); err == nil {
		t.Fatal("expected staging failure")
	}
	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
}

func TestMigrationPreservesLegacyLifecycleAndClusterMetadata(t *testing.T) {
	kv := newFakeKV()
	statuses := []string{"INIT", "READY", "CREATED", "UPDATING", "UP", "DOWN", "ERROR", "DESTROYED", ""}
	nodes := make([]NodeState, 0, len(statuses))
	for _, status := range statuses {
		name := strings.ToLower(status)
		if name == "" {
			name = "empty"
		}
		nodes = append(nodes, NodeState{Name: name, Id: "id-" + name, Status: status})
	}
	seedLegacyCluster(t, kv, "prod", ClusterMeta{
		ClusterID: "cluster-id",
		Revision:  "rev-7",
		Cluster:   "prod",
		Network:   "net",
		Manifest:  "manifest.hcl",
	}, nodes...)
	m := newMigrationTestMigrator(kv)

	result := m.MigrateCluster("prod", MigrationOptions{})
	if !result.Executed || len(result.Errors) > 0 {
		t.Fatalf("migration result = %+v", result)
	}
	data, err := m.store.LoadResourceState("prod")
	if err != nil {
		t.Fatal(err)
	}
	crs, err := model.UnmarshalClusterResourceState(data)
	if err != nil {
		t.Fatal(err)
	}
	if crs.ClusterID != "cluster-id" {
		t.Fatalf("cluster id = %q, want source cluster id", crs.ClusterID)
	}
	wantStatuses := map[string]model.ResourceStatus{
		"init":      model.ResStatusPending,
		"ready":     model.ResStatusPending,
		"created":   model.ResStatusCreating,
		"updating":  model.ResStatusUpdating,
		"up":        model.ResStatusActive,
		"down":      model.ResStatusUnknown,
		"error":     model.ResStatusFailed,
		"destroyed": model.ResStatusDestroyed,
		"empty":     model.ResStatusUnknown,
	}
	for _, rs := range crs.Resources {
		want := wantStatuses[rs.ID.Name]
		if rs.Status != want {
			t.Errorf("resource %q status = %s, want %s", rs.ID.Name, rs.Status, want)
		}
		legacyStatus := ""
		for _, status := range statuses {
			name := strings.ToLower(status)
			if name == "" {
				name = "empty"
			}
			if name == rs.ID.Name {
				legacyStatus = status
			}
		}
		if rs.Outputs["legacy_status"] != legacyStatus {
			t.Errorf("resource %q legacy status output = %q, want %q", rs.ID.Name, rs.Outputs["legacy_status"], legacyStatus)
		}
	}
	progress, _ := readMigrationProgress(t, kv, "prod")
	if progress.SourceRevision != "rev-7" || progress.Network != "net" || progress.Manifest != "manifest.hcl" {
		t.Fatalf("source metadata not preserved in progress: %+v", progress)
	}
}

func TestMigrateClusterRejectsMalformedLegacyRecordsBeforeWrites(t *testing.T) {
	cases := map[string][]byte{
		"malformed JSON": []byte("{"),
		"empty name":     []byte(`{"name":"","status":"UP"}`),
		"bad status":     []byte(`{"name":"api","status":"BOGUS"}`),
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			kv := newFakeKV()
			seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"})
			kv.setRaw(nodeKey("prod", "api"), value)
			m := newMigrationTestMigrator(kv)
			before := kvSnapshot(kv, "helios/")

			result := m.MigrateCluster("prod", MigrationOptions{})
			if len(result.Errors) == 0 || result.Migrated {
				t.Fatalf("result = %+v, want validation failure", result)
			}
			assertSnapshotEqual(t, before, kv, "helios/")

			dry := m.MigrateCluster("prod", MigrationOptions{DryRun: true})
			if len(dry.Errors) == 0 || dry.Executed {
				t.Fatalf("dry-run result = %+v", dry)
			}
			assertSnapshotEqual(t, before, kv, "helios/")
		})
	}
}

func TestNeedsMigrationMixedVersionStates(t *testing.T) {
	t.Run("legacy only", func(t *testing.T) {
		kv := newFakeKV()
		seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
		m := newMigrationTestMigrator(kv)
		needs, _, err := m.NeedsMigration("prod")
		if err != nil || !needs {
			t.Fatalf("NeedsMigration = %v, %v", needs, err)
		}
	})

	t.Run("legacy plus resource without progress is a conflict", func(t *testing.T) {
		kv := newFakeKV()
		seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
		saveTestResourceState(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		if _, _, err := m.NeedsMigration("prod"); err == nil {
			t.Fatal("expected conflicting mixed-version error")
		}
	})

	t.Run("completed progress skips even with legacy keys", func(t *testing.T) {
		kv := newFakeKV()
		seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
		m := newMigrationTestMigrator(kv)
		if result := m.MigrateCluster("prod", MigrationOptions{}); !result.Executed {
			t.Fatalf("setup migration = %+v", result)
		}
		needs, reason, err := m.NeedsMigration("prod")
		if err != nil || needs {
			t.Fatalf("NeedsMigration = %v, %q, %v", needs, reason, err)
		}
	})

	t.Run("incomplete progress resumes", func(t *testing.T) {
		kv := newFakeKV()
		seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
		m := newMigrationTestMigrator(kv)
		progress := MigrationProgress{
			ClusterID:     model.ClusterID("prod"),
			ClusterName:   "prod",
			Phase:         MigrationPhaseWriteResource,
			Status:        MigrationStatusInProgress,
			TargetVersion: MigrationVersion,
		}
		data, _ := json.Marshal(progress)
		kv.setRaw(migrationProgressKey("prod"), data)
		needs, _, err := m.NeedsMigration("prod")
		if err != nil || !needs {
			t.Fatalf("NeedsMigration = %v, %v", needs, err)
		}
	})

	t.Run("new format only is not legacy", func(t *testing.T) {
		kv := newFakeKV()
		saveTestDesiredState(t, kv, "prod", "rev-1")
		saveTestResourceState(t, kv, "prod")
		m := newMigrationTestMigrator(kv)
		needs, _, err := m.NeedsMigration("prod")
		if err != nil || needs {
			t.Fatalf("NeedsMigration = %v, %v", needs, err)
		}
		result := m.MigrateCluster("prod", MigrationOptions{})
		if !result.Skipped || result.Executed {
			t.Fatalf("MigrateCluster = %+v", result)
		}
	})
}

func TestRollbackValidatesPrefixIdentity(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	seedLegacyCluster(t, kv, "other", ClusterMeta{Cluster: "other"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)

	valid, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	otherBackup, err := m.Backup("other")
	if err != nil {
		t.Fatal(err)
	}
	before := kvSnapshot(kv, kvPrefix+"/prod/")
	if err := m.Rollback("prod", otherBackup); err == nil {
		t.Fatal("expected cross-cluster prefix rejection")
	}
	if err := m.Rollback("prod", valid+"../other/"); err == nil {
		t.Fatal("expected escaping prefix rejection")
	}
	assertSnapshotEqual(t, before, kv, kvPrefix+"/prod/")
	if err := m.Rollback("prod", valid); err != nil {
		t.Fatalf("valid rollback failed: %v", err)
	}
}

func TestBackupPreservesSecretValuesOutOfManifestAndErrors(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	manifest := readBackupManifest(t, kv, backup)
	raw, _ := json.Marshal(manifest)
	if strings.Contains(string(raw), "super-secret-value") {
		t.Fatal("manifest leaked a secret value")
	}
	for _, record := range manifest.Keys {
		if strings.Contains(record.Key, "super-secret-value") {
			t.Fatal("manifest key leaked a secret value")
		}
	}

	kv.setRaw(backup+manifest.Keys[0].Key, []byte(`{"secret":"super-secret-value"`))
	if err := m.Rollback("prod", backup); err == nil {
		t.Fatal("expected malformed backup failure")
	} else if strings.Contains(err.Error(), "super-secret-value") {
		t.Fatalf("rollback error leaked a secret value: %v", err)
	}
}

func TestMigrateAllReportsPartialSuccess(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "good", ClusterMeta{Cluster: "good"}, NodeState{Name: "api", Status: "UP"})
	seedLegacyCluster(t, kv, "bad", ClusterMeta{Cluster: "bad"}, NodeState{Name: "api", Status: "BOGUS"})
	m := newMigrationTestMigrator(kv)
	if result := m.MigrateCluster("bad", MigrationOptions{}); len(result.Errors) == 0 {
		t.Fatal("expected bad cluster failure")
	}

	report, err := m.MigrateAll(MigrationOptions{})
	if err != nil {
		t.Fatalf("MigrateAll: %v", err)
	}
	outcomes := make(map[string]MigrationResult)
	for _, result := range report.Clusters {
		outcomes[result.Cluster] = result
	}
	if len(outcomes) != 2 {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	if !outcomes["good"].Migrated {
		t.Fatalf("good outcome = %+v", outcomes["good"])
	}
	if len(outcomes["bad"].Errors) == 0 && !outcomes["bad"].Skipped {
		t.Fatalf("bad outcome = %+v", outcomes["bad"])
	}
	if report.Version != 0 {
		t.Fatalf("report version = %d, want 0", report.Version)
	}
}

func TestConcurrentMigrateClusterConverges(t *testing.T) {
	for i := 0; i < 20; i++ {
		t.Run(fmt.Sprintf("iteration-%d", i), func(t *testing.T) {
			kv := newFakeKV()
			seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"},
				NodeState{Name: "api", Id: "container-api", Status: "UP"},
				NodeState{Name: "db", Id: "container-db", Status: "UP"},
			)
			m := newMigrationTestMigrator(kv)

			start := make(chan struct{})
			arrived := make(chan struct{}, 2)
			release := []chan struct{}{make(chan struct{}), make(chan struct{})}
			var checks atomic.Int32
			kv.beforeGet = func(key string) {
				if key != resourceStateKey("prod") {
					return
				}
				idx := int(checks.Add(1)) - 1
				if idx >= len(release) {
					return
				}
				arrived <- struct{}{}
				<-release[idx]
			}

			var wg sync.WaitGroup
			results := make([]MigrationResult, 2)
			for i := range results {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					results[i] = m.MigrateCluster("prod", MigrationOptions{})
				}(i)
			}
			close(start)
			waitForArrival := func(message string) {
				t.Helper()
				select {
				case <-arrived:
				case <-time.After(5 * time.Second):
					t.Fatal(message)
				}
			}
			waitForArrival("first migration did not reach the resource-state check")
			waitForArrival("second migration did not reach the resource-state check")
			close(release[0])
			deadline := time.Now().Add(5 * time.Second)
			for {
				progress, ok := readMigrationProgress(t, kv, "prod")
				if ok && progress.Status == MigrationStatusCompleted {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("first migration did not complete")
				}
				time.Sleep(time.Millisecond)
			}
			close(release[1])
			wg.Wait()

			for _, result := range results {
				if len(result.Errors) > 0 {
					t.Fatalf("concurrent result = %+v", result)
				}
			}
			executed := 0
			for _, result := range results {
				if result.Executed {
					executed++
				}
			}
			if executed != 1 {
				t.Fatalf("concurrent executed count = %d, want exactly one", executed)
			}
			progress, ok := readMigrationProgress(t, kv, "prod")
			if !ok || progress.Status != MigrationStatusCompleted {
				t.Fatalf("concurrent progress = %+v, ok=%v", progress, ok)
			}
			data, err := m.store.LoadResourceState("prod")
			if err != nil {
				t.Fatal(err)
			}
			crs, err := model.UnmarshalClusterResourceState(data)
			if err != nil {
				t.Fatal(err)
			}
			if len(crs.Resources) != 2 {
				t.Fatalf("concurrent resource count = %d, want 2", len(crs.Resources))
			}
			if len(backupIDs(t, kv, "prod")) != 1 {
				t.Fatalf("concurrent backups = %v, want one", backupIDs(t, kv, "prod"))
			}
		})
	}
}

func TestStaleMigrationOwnerCannotOverwriteReclaimedProgress(t *testing.T) {
	kv := newFakeKV()
	seedLegacyCluster(t, kv, "prod", ClusterMeta{Cluster: "prod"}, NodeState{Name: "api", Status: "UP"})
	m := newMigrationTestMigrator(kv)

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	meta := &ClusterMeta{Cluster: "prod", ClusterID: "prod-id"}

	ownerA, claimed, _, err := m.claimMigration("prod", meta, "owner-a")
	if err != nil || !claimed {
		t.Fatalf("owner A claim = %v, %v", claimed, err)
	}

	now = now.Add(migrationProgressLease + time.Second)
	ownerB, claimed, _, err := m.claimMigration("prod", meta, "owner-b")
	if err != nil || !claimed {
		t.Fatalf("owner B reclaim = %v, %v", claimed, err)
	}

	before := kvSnapshot(kv, migrationProgressRoot)
	ownerA.Phase = MigrationPhaseBackup
	ownerA.Status = MigrationStatusInProgress
	if err := m.writeProgress(ownerA); err == nil {
		t.Fatal("stale owner A write succeeded after owner B reclaimed")
	}
	assertSnapshotEqual(t, before, kv, migrationProgressRoot)

	persisted, ok := readMigrationProgress(t, kv, "prod")
	if !ok {
		t.Fatal("progress missing after stale write")
	}
	if persisted.Owner != "owner-b" {
		t.Fatalf("persisted owner = %q, want owner-b", persisted.Owner)
	}

	ownerB.Phase = MigrationPhaseWriteResource
	if err := m.writeProgress(ownerB); err != nil {
		t.Fatalf("current owner B write failed: %v", err)
	}
}

func TestValidateBackupRecordsRejectsUnknownAndDuplicateResources(t *testing.T) {
	kv := newFakeKV()
	seedCurrentCluster(t, kv, "prod")
	m := newMigrationTestMigrator(kv)
	backup, err := m.Backup("prod")
	if err != nil {
		t.Fatal(err)
	}
	manifest := readBackupManifest(t, kv, backup)

	duplicate := saveTestResourceState(t, kv, "prod", model.ResourceState{
		ID:       model.ResourceID{Cluster: "prod", Name: "api"},
		Provider: "docker",
		Status:   model.ResStatusActive,
	})
	crs, _ := model.UnmarshalClusterResourceState(duplicate)
	crs.Resources = append(crs.Resources, crs.Resources[0])
	dupData, _ := crs.Marshal()
	for i, record := range manifest.Keys {
		if record.Type == "ClusterResourceState" {
			manifest.Keys[i].SHA256 = checksumHex(dupData)
		}
	}
	manifest.Checksum = canonicalManifestChecksum(manifest.Keys)
	manifestData, _ := json.Marshal(manifest)
	kv.setRaw(backup+"manifest.json", manifestData)
	kv.setRaw(backup+"resources/state", dupData)
	if err := m.Rollback("prod", backup); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate resource validation error, got %v", err)
	}
}
