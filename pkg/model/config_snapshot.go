package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
)

const leaderConfigSnapshotLegacySchemaVersion = 1
const leaderConfigSnapshotSchemaVersion = 2

const redactedEnvValue = secret.Marker

// RedactedEnvValue is the marker persisted in place of literal env/build-arg
// values in leader config snapshots.
func RedactedEnvValue() string {
	return redactedEnvValue
}

func isSecretReference(value string) bool {
	return secret.IsVaultReference(value)
}

// redactSensitiveEnvironment keeps references usable but never persists a
// second copy of literal environment or build-arg values. Runtime values are
// restored from desired state, the existing durable source, during hydration.
// This is deliberately conservative: the new snapshot must not duplicate the
// secret surface already present in desired state.
func redactSensitiveEnvironment(environment map[string]string) map[string]string {
	if environment == nil {
		return nil
	}
	redacted := make(map[string]string, len(environment))
	for key, value := range environment {
		if !isSecretReference(value) {
			redacted[key] = redactedEnvValue
			continue
		}
		redacted[key] = value
	}
	return redacted
}

func redactSensitiveEnvironmentWithRefs(environment map[string]string, refs map[string]SecretRef) map[string]string {
	if environment == nil {
		return nil
	}
	redacted := make(map[string]string, len(environment))
	for key, value := range environment {
		if ref, ok := refs[key]; ok && ref.ReferenceName() == value {
			redacted[key] = value
			continue
		}
		if isSecretReference(value) {
			redacted[key] = value
			continue
		}
		if looksLikeNamedSecretRef(value) {
			redacted[key] = value
			continue
		}
		if secret.IsSensitiveKey(key) {
			redacted[key] = redactedEnvValue
			continue
		}
		redacted[key] = value
	}
	return redacted
}

func redactLegacyClusterSecrets(cluster HCluster) HCluster {
	redacted := cluster
	redacted.Services = make([]HService, len(cluster.Services))
	for i, service := range cluster.Services {
		redacted.Services[i] = service
		redacted.Services[i].Environment = redactSensitiveEnvironment(service.Environment)
		redacted.Services[i].SecretEnvRefs = cloneSecretRefMap(service.SecretEnvRefs)
		redacted.Services[i].SecretBuildArgRefs = cloneSecretRefMap(service.SecretBuildArgRefs)
		if service.Build != nil {
			build := *service.Build
			build.Args = redactSensitiveEnvironment(service.Build.Args)
			build.SecretBuildArgRefs = cloneSecretRefMap(service.SecretBuildArgRefs)
			redacted.Services[i].Build = &build
		}
	}
	return redacted
}

func redactClusterSecrets(cluster HCluster) HCluster {
	redacted := cluster
	redacted.Services = make([]HService, len(cluster.Services))
	for i, service := range cluster.Services {
		redacted.Services[i] = service
		redacted.Services[i].Environment = redactSensitiveEnvironmentWithRefs(service.Environment, service.SecretEnvRefs)
		redacted.Services[i].SecretEnvRefs = cloneSecretRefMap(service.SecretEnvRefs)
		redacted.Services[i].SecretBuildArgRefs = cloneSecretRefMap(service.SecretBuildArgRefs)
		if service.Build != nil {
			build := *service.Build
			build.Args = redactSensitiveEnvironmentWithRefs(service.Build.Args, service.SecretBuildArgRefs)
			build.SecretBuildArgRefs = cloneSecretRefMap(service.SecretBuildArgRefs)
			redacted.Services[i].Build = &build
		}
	}
	return redacted
}

// LeaderConfigSnapshot is the effective, evaluated cluster configuration a
// normal leader needs to resume planning and status after restart. It is not
// the original HCL source and does not include evaluator variables/locals.
// Sensitive environment and build-arg values are redacted in this artifact so
// it does not add a second durable copy of literal secret material. Explicit
// Secrets and SecretRefs fields preserve named declarations and bindings that
// HCluster intentionally excludes from its own JSON surface.
type LeaderConfigSnapshot struct {
	SchemaVersion int                          `json:"schema_version"`
	Cluster       HCluster                     `json:"cluster"`
	ClusterID     string                       `json:"cluster_id"`
	Revision      string                       `json:"revision"`
	RecordedAt    time.Time                    `json:"recorded_at"`
	Secrets       []SecretDeclaration          `json:"secrets,omitempty"`
	SecretRefs    map[string]ServiceSecretRefs `json:"secret_refs,omitempty"`
}

func NewLeaderConfigSnapshot(cluster HCluster, revision ...string) *LeaderConfigSnapshot {
	rev := ConfigRevision(cluster)
	if len(revision) > 0 && revision[0] != "" {
		rev = revision[0]
	}
	schemaVersion := leaderConfigSnapshotLegacySchemaVersion
	named := len(cluster.Secrets) > 0 || hasNamedServiceRefs(cluster.Services)
	if named {
		schemaVersion = leaderConfigSnapshotSchemaVersion
	}
	redacted := redactClusterSecrets(cluster)
	if !named {
		redacted = redactLegacyClusterSecrets(cluster)
	}
	return &LeaderConfigSnapshot{
		SchemaVersion: schemaVersion,
		Cluster:       redacted,
		ClusterID:     ClusterID(cluster.Name),
		Revision:      rev,
		RecordedAt:    time.Now().UTC(),
		Secrets:       cloneSecretDeclarations(cluster.Secrets),
		SecretRefs:    cloneServiceSecretRefsMap(cluster.SecretRefs),
	}
}

func (s *LeaderConfigSnapshot) Marshal() ([]byte, error) {
	if s.SchemaVersion == 0 {
		s.SchemaVersion = leaderConfigSnapshotSchemaVersion
	}
	return json.Marshal(s)
}

// MarshalJSON validates the snapshot envelope before producing bytes.
func (s LeaderConfigSnapshot) MarshalJSON() ([]byte, error) {
	if err := s.validatePersistence(); err != nil {
		return nil, err
	}
	type alias LeaderConfigSnapshot
	return json.Marshal(alias(s))
}

func (s *LeaderConfigSnapshot) UnmarshalJSON(data []byte) error {
	type alias LeaderConfigSnapshot
	if err := json.Unmarshal(data, (*alias)(s)); err != nil {
		return err
	}
	return s.validatePersistence()
}

func (s *LeaderConfigSnapshot) validatePersistence() error {
	if s.SchemaVersion == 0 {
		return fmt.Errorf("leader config snapshot has no schema version")
	}
	if s.SchemaVersion > leaderConfigSnapshotSchemaVersion {
		return fmt.Errorf("unsupported leader config snapshot schema version %d (max supported: %d)", s.SchemaVersion, leaderConfigSnapshotSchemaVersion)
	}
	named := len(s.Secrets) > 0 || len(s.SecretRefs) > 0 || hasNamedServiceRefs(s.Cluster.Services)
	if named && s.SchemaVersion < leaderConfigSnapshotSchemaVersion {
		return fmt.Errorf("leader config snapshot schema version %d cannot carry named secret references", s.SchemaVersion)
	}
	cluster := s.Cluster
	cluster.Secrets = cloneSecretDeclarations(s.Secrets)
	cluster.SecretRefs = cloneServiceSecretRefsMap(s.SecretRefs)
	// Schema is the legacy boundary. Declaration presence must not make a
	// schema-2 envelope permissive, and schema-0/1 snapshots remain legacy
	// even if they carry declaration-like metadata.
	legacy := s.SchemaVersion < leaderConfigSnapshotSchemaVersion
	if err := validateClusterSecretPersistence(cluster, legacy); err != nil {
		return fmt.Errorf("leader config snapshot for %q is invalid: %w", s.Cluster.Name, err)
	}
	if !legacy && strings.HasPrefix(s.Revision, "sha256:") {
		expected := ConfigRevision(cluster)
		if s.Revision != expected {
			return fmt.Errorf("leader config snapshot for %q revision mismatch: contents hash to %q, not %q", s.Cluster.Name, expected, s.Revision)
		}
	}
	return nil
}

func UnmarshalLeaderConfigSnapshot(data []byte) (*LeaderConfigSnapshot, error) {
	var snapshot LeaderConfigSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("unmarshaling leader config snapshot: %w", err)
	}
	return &snapshot, nil
}

func (s *LeaderConfigSnapshot) Validate(clusterName string) error {
	if s == nil {
		return fmt.Errorf("leader config snapshot is nil")
	}
	if s.Cluster.Name == "" {
		return fmt.Errorf("leader config snapshot has no cluster name")
	}
	if clusterName != "" && s.Cluster.Name != clusterName {
		return fmt.Errorf("leader config snapshot cluster identity mismatch: snapshot is for %q, expected %q", s.Cluster.Name, clusterName)
	}
	if s.ClusterID == "" {
		return fmt.Errorf("leader config snapshot for %q has no cluster ID", s.Cluster.Name)
	}
	if s.ClusterID != ClusterID(s.Cluster.Name) {
		return fmt.Errorf("leader config snapshot cluster ID mismatch: snapshot is for %q (%s)", s.Cluster.Name, s.ClusterID)
	}
	if s.Revision == "" {
		return fmt.Errorf("leader config snapshot for %q has no revision", s.Cluster.Name)
	}
	if err := s.validatePersistence(); err != nil {
		return err
	}
	legacy := s.SchemaVersion < leaderConfigSnapshotSchemaVersion
	cluster := s.Cluster
	cluster.Secrets = cloneSecretDeclarations(s.Secrets)
	cluster.SecretRefs = cloneServiceSecretRefsMap(s.SecretRefs)
	if ok, err := cluster.isValid(legacy); !ok {
		return fmt.Errorf("leader config snapshot for %q is invalid: %w", s.Cluster.Name, err)
	}
	if !legacy && strings.HasPrefix(s.Revision, "sha256:") {
		expected := ConfigRevision(cluster)
		if s.Revision != expected {
			return fmt.Errorf("leader config snapshot for %q revision mismatch: contents hash to %q, not %q", s.Cluster.Name, expected, s.Revision)
		}
	}
	return nil
}
