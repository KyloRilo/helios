package consul

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/hashicorp/consul/api"
)

func validateLegacyBackupRecord(cluster, rel string, data []byte) (string, error) {
	if err := validateMigrationRelativeKey(rel); err != nil {
		return "", err
	}
	switch {
	case rel == "state":
		var meta ClusterMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			return "", fmt.Errorf("invalid legacy cluster metadata at %q", rel)
		}
		if meta.Cluster == "" || meta.Cluster != cluster {
			return "", fmt.Errorf("legacy cluster metadata identity mismatch at %q", rel)
		}
		return "ClusterMeta", nil

	case strings.HasPrefix(rel, "nodes/"):
		name := strings.TrimPrefix(rel, "nodes/")
		if name == "" || strings.Contains(name, "/") {
			return "", fmt.Errorf("invalid legacy node key %q", rel)
		}
		var node NodeState
		if err := json.Unmarshal(data, &node); err != nil {
			return "", fmt.Errorf("invalid legacy node record at %q", rel)
		}
		if node.Name == "" || node.Name != name {
			return "", fmt.Errorf("legacy node identity mismatch at %q", rel)
		}
		if !isValidLegacyStatus(node.Status) {
			return "", fmt.Errorf("legacy node at %q has an unrecognized status", rel)
		}
		return "NodeState", nil

	case rel == "resources/state":
		crs, err := model.UnmarshalClusterResourceState(data)
		if err != nil {
			return "", fmt.Errorf("invalid cluster resource state at %q", rel)
		}
		if crs.ClusterName != cluster {
			return "", fmt.Errorf("cluster resource state identity mismatch at %q", rel)
		}
		if crs.ClusterID == "" {
			return "", fmt.Errorf("cluster resource state at %q has no cluster ID", rel)
		}
		seen := make(map[string]struct{}, len(crs.Resources))
		for _, resource := range crs.Resources {
			if resource.ID.Name == "" {
				return "", fmt.Errorf("cluster resource state at %q has a resource with no name", rel)
			}
			if resource.ID.Cluster != cluster {
				return "", fmt.Errorf("cluster resource state at %q contains a resource for another cluster", rel)
			}
			key := resource.ID.Key()
			if _, exists := seen[key]; exists {
				return "", fmt.Errorf("cluster resource state at %q has duplicate resource %q", rel, key)
			}
			seen[key] = struct{}{}
		}
		return "ClusterResourceState", nil

	case strings.HasPrefix(rel, "resources/items/"):
		var resource model.ResourceState
		if err := json.Unmarshal(data, &resource); err != nil {
			return "", fmt.Errorf("invalid resource state at %q", rel)
		}
		if resource.ID.Name == "" || resource.ID.Cluster != cluster {
			return "", fmt.Errorf("resource identity mismatch at %q", rel)
		}
		resourceKey := resource.ID.Name
		if resource.ID.Scope != "" {
			resourceKey = resource.ID.Key()
		}
		if singleResourceKey(cluster, resourceKey) != kvPrefix+"/"+cluster+"/"+rel {
			return "", fmt.Errorf("resource key identity mismatch at %q", rel)
		}
		return "ResourceState", nil

	case rel == "desired/current" || strings.HasPrefix(rel, "desired/revisions/"):
		var desired model.DesiredState
		if err := json.Unmarshal(data, &desired); err != nil {
			return "", fmt.Errorf("invalid desired state at %q", rel)
		}
		if desired.SchemaVersion <= 0 || desired.ClusterName != cluster {
			return "", fmt.Errorf("desired state identity mismatch at %q", rel)
		}
		if strings.HasPrefix(rel, "desired/revisions/") {
			revision := strings.TrimPrefix(rel, "desired/revisions/")
			if revision == "" || strings.Contains(revision, "/") {
				return "", fmt.Errorf("invalid desired revision key %q", rel)
			}
		}
		return "DesiredState", nil

	case rel == "config/current":
		snapshot, err := model.UnmarshalLeaderConfigSnapshot(data)
		if err != nil {
			return "", fmt.Errorf("invalid leader config snapshot at %q", rel)
		}
		if err := snapshot.Validate(cluster); err != nil {
			return "", fmt.Errorf("invalid leader config snapshot at %q", rel)
		}
		return "LeaderConfigSnapshot", nil
	}
	return "", fmt.Errorf("unrecognized record key %q", rel)
}

func (m *Migrator) backupIdentity(cluster string) string {
	meta, err := m.store.LoadClusterMeta(cluster)
	if err == nil && meta.ClusterID != "" {
		return meta.ClusterID
	}
	data, err := m.store.LoadResourceState(cluster)
	if err == nil {
		if crs, err := model.UnmarshalClusterResourceState(data); err == nil && crs.ClusterID != "" {
			return crs.ClusterID
		}
	}
	return model.ClusterID(cluster)
}

// Backup writes a validated, uniquely named copy of all cluster keys.
func (m *Migrator) Backup(cluster string) (string, error) {
	if err := validateMigrationClusterName(cluster); err != nil {
		return "", err
	}
	prefix := fmt.Sprintf("%s/%s/", kvPrefix, cluster)
	pairs, _, err := m.kv.List(prefix, nil)
	if err != nil {
		return "", fmt.Errorf("listing cluster keys: %w", err)
	}
	if len(pairs) == 0 {
		return "", fmt.Errorf("no cluster keys found for %q", cluster)
	}

	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Key < pairs[j].Key })
	manifest := migrationBackupManifest{
		ClusterID:     m.backupIdentity(cluster),
		ClusterName:   cluster,
		CreatedAt:     m.clock(),
		SourceVersion: 0,
		TargetVersion: MigrationVersion,
		Keys:          make([]migrationBackupKeyRecord, 0, len(pairs)),
	}
	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, prefix)
		typeName, err := validateLegacyBackupRecord(cluster, rel, pair.Value)
		if err != nil {
			return "", err
		}
		manifest.Keys = append(manifest.Keys, migrationBackupKeyRecord{
			Key:    rel,
			Type:   typeName,
			SHA256: checksumHex(pair.Value),
		})
	}
	manifest.Checksum = canonicalManifestChecksum(manifest.Keys)

	backupPrefix, err := newMigrationBackupPrefix(cluster, m.clock())
	if err != nil {
		return "", err
	}
	manifest.BackupID = strings.TrimSuffix(strings.TrimPrefix(backupPrefix, migrationBackupRoot+cluster+"/"), "/")

	ok := false
	defer func() {
		if !ok {
			_ = m.store.deleteTree(backupPrefix)
		}
	}()

	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, prefix)
		key := backupPrefix + rel
		if err := m.store.putBytes(key, pair.Value); err != nil {
			return "", fmt.Errorf("writing backup key %q: %w", rel, err)
		}
		stored, _, err := m.kv.Get(key, nil)
		if err != nil || stored == nil || checksumHex(stored.Value) != checksumHex(pair.Value) {
			return "", fmt.Errorf("verifying backup key %q failed", rel)
		}
	}

	manifestData, err := json.Marshal(manifest)
	if err != nil {
		return "", fmt.Errorf("marshaling backup manifest: %w", err)
	}
	manifestKey := backupPrefix + migrationManifestName
	if err := m.store.putBytes(manifestKey, manifestData); err != nil {
		return "", fmt.Errorf("writing backup manifest: %w", err)
	}
	stored, _, err := m.kv.Get(manifestKey, nil)
	if err != nil || stored == nil || checksumHex(stored.Value) != checksumHex(manifestData) {
		return "", fmt.Errorf("verifying backup manifest failed")
	}

	ok = true
	return backupPrefix, nil
}

func validateBackupPrefix(cluster, backupPrefix string) (string, error) {
	if err := validateMigrationClusterName(cluster); err != nil {
		return "", err
	}
	root := migrationBackupRoot + cluster + "/"
	if !strings.HasPrefix(backupPrefix, root) {
		return "", fmt.Errorf("backup prefix does not belong to cluster %q", cluster)
	}
	remainder := strings.TrimSuffix(strings.TrimPrefix(backupPrefix, root), "/")
	if remainder == "" || strings.Contains(remainder, "/") || remainder == "." || remainder == ".." {
		return "", fmt.Errorf("invalid backup prefix")
	}
	return remainder, nil
}

func (m *Migrator) validateBackup(cluster, backupPrefix string) (*migrationBackupManifest, error) {
	if _, err := validateBackupPrefix(cluster, backupPrefix); err != nil {
		return nil, err
	}
	pairs, _, err := m.kv.List(backupPrefix, nil)
	if err != nil {
		return nil, fmt.Errorf("listing backup keys: %w", err)
	}
	if len(pairs) == 0 {
		return nil, fmt.Errorf("backup is empty")
	}

	pairByKey := make(map[string]*api.KVPair, len(pairs))
	for _, pair := range pairs {
		rel := strings.TrimPrefix(pair.Key, backupPrefix)
		if rel == migrationManifestName {
			continue
		}
		if err := validateMigrationRelativeKey(rel); err != nil {
			return nil, err
		}
		pairByKey[rel] = pair
	}

	manifestPair := pairByKey[migrationManifestName]
	if manifestPair == nil {
		for _, pair := range pairs {
			if pair.Key == backupPrefix+migrationManifestName {
				manifestPair = pair
				break
			}
		}
	}
	if manifestPair == nil {
		return nil, fmt.Errorf("backup manifest is missing")
	}
	var manifest migrationBackupManifest
	if err := json.Unmarshal(manifestPair.Value, &manifest); err != nil {
		return nil, fmt.Errorf("parsing backup manifest: %w", err)
	}
	expectedID := strings.TrimSuffix(strings.TrimPrefix(backupPrefix, migrationBackupRoot+cluster+"/"), "/")
	if manifest.BackupID == "" || manifest.BackupID != expectedID {
		return nil, fmt.Errorf("backup manifest identity mismatch")
	}
	if manifest.ClusterName != cluster {
		return nil, fmt.Errorf("backup belongs to cluster %q, not %q", manifest.ClusterName, cluster)
	}
	if manifest.ClusterID == "" {
		return nil, fmt.Errorf("backup manifest has no cluster ID")
	}
	if meta, err := m.store.LoadClusterMeta(cluster); err == nil {
		if meta.ClusterID != "" && meta.ClusterID != manifest.ClusterID {
			return nil, fmt.Errorf("backup cluster ID does not match current legacy state")
		}
	}
	if manifest.TargetVersion > MigrationVersion {
		return nil, fmt.Errorf("backup target version %d is newer than supported version %d", manifest.TargetVersion, MigrationVersion)
	}
	if len(manifest.Keys) == 0 || len(pairByKey) == 0 {
		return nil, fmt.Errorf("backup contains no data keys")
	}
	if manifest.Checksum == "" || manifest.Checksum != canonicalManifestChecksum(manifest.Keys) {
		return nil, fmt.Errorf("backup manifest checksum mismatch")
	}

	seen := make(map[string]struct{}, len(manifest.Keys))
	for _, record := range manifest.Keys {
		if record.Key == "" || record.Type == "" || record.SHA256 == "" {
			return nil, fmt.Errorf("backup manifest contains an incomplete record")
		}
		if err := validateMigrationRelativeKey(record.Key); err != nil {
			return nil, err
		}
		if _, exists := seen[record.Key]; exists {
			return nil, fmt.Errorf("backup manifest contains duplicate key %q", record.Key)
		}
		seen[record.Key] = struct{}{}
		pair := pairByKey[record.Key]
		if pair == nil {
			return nil, fmt.Errorf("backup is missing key %q", record.Key)
		}
		if checksumHex(pair.Value) != record.SHA256 {
			return nil, fmt.Errorf("backup checksum mismatch for key %q", record.Key)
		}
		typeName, err := validateLegacyBackupRecord(cluster, record.Key, pair.Value)
		if err != nil {
			return nil, err
		}
		if typeName != record.Type {
			return nil, fmt.Errorf("backup record type mismatch for key %q", record.Key)
		}
		delete(pairByKey, record.Key)
	}
	if len(pairByKey) != 0 {
		return nil, fmt.Errorf("backup contains keys not listed in its manifest")
	}
	return &manifest, nil
}

// ValidateRecord checks if a JSON blob is a valid record of a known type.
func ValidateRecord(key string, data []byte) (string, []string) {
	var errs []string

	var ds model.DesiredState
	if err := json.Unmarshal(data, &ds); err == nil && ds.SchemaVersion > 0 {
		if ds.ClusterName == "" {
			errs = append(errs, "desired state has empty cluster name")
		}
		return "DesiredState", errs
	}

	var crs model.ClusterResourceState
	if err := json.Unmarshal(data, &crs); err == nil && crs.ClusterName != "" {
		return "ClusterResourceState", errs
	}

	var rs model.ResourceState
	if err := json.Unmarshal(data, &rs); err == nil && rs.ID.Name != "" {
		return "ResourceState", errs
	}

	var meta ClusterMeta
	if err := json.Unmarshal(data, &meta); err == nil && meta.Cluster != "" {
		return "ClusterMeta (legacy)", errs
	}

	var ns NodeState
	if err := json.Unmarshal(data, &ns); err == nil && ns.Name != "" {
		return "NodeState (legacy)", errs
	}

	var generic map[string]interface{}
	if err := json.Unmarshal(data, &generic); err != nil {
		errs = append(errs, fmt.Sprintf("malformed JSON at %s: %v", key, err))
		return "unknown", errs
	}

	errs = append(errs, fmt.Sprintf("unrecognized record format at %s", key))
	return "unknown", errs
}
