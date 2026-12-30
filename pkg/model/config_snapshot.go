package model

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
)

const leaderConfigSnapshotSchemaVersion = 1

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
	return redactSensitiveEnvironmentWithRefs(environment, nil)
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
		if !isSecretReference(value) {
			redacted[key] = redactedEnvValue
			continue
		}
		redacted[key] = value
	}
	return redacted
}

func redactClusterSecrets(cluster HCluster) HCluster {
	redacted := cluster
	redacted.Services = make([]HService, len(cluster.Services))
	for i, service := range cluster.Services {
		redacted.Services[i] = service
		redacted.Services[i].Environment = redactSensitiveEnvironmentWithRefs(service.Environment, service.SecretEnvRefs)
		if service.Build != nil {
			build := *service.Build
			build.Args = redactSensitiveEnvironmentWithRefs(service.Build.Args, service.SecretBuildArgRefs)
			redacted.Services[i].Build = &build
		}
	}
	return redacted
}

// LeaderConfigSnapshot is the effective, evaluated cluster configuration a
// normal leader needs to resume planning and status after restart. It is not
// the original HCL source and does not include evaluator variables/locals.
// Sensitive environment and build-arg values are redacted in this artifact so
// it does not add a second durable copy of literal secret material.
type LeaderConfigSnapshot struct {
	SchemaVersion int       `json:"schema_version"`
	Cluster       HCluster  `json:"cluster"`
	ClusterID     string    `json:"cluster_id"`
	Revision      string    `json:"revision"`
	RecordedAt    time.Time `json:"recorded_at"`
}

func NewLeaderConfigSnapshot(cluster HCluster, revision ...string) *LeaderConfigSnapshot {
	rev := ConfigRevision(cluster)
	if len(revision) > 0 && revision[0] != "" {
		rev = revision[0]
	}
	return &LeaderConfigSnapshot{
		SchemaVersion: leaderConfigSnapshotSchemaVersion,
		Cluster:       redactClusterSecrets(cluster),
		ClusterID:     ClusterID(cluster.Name),
		Revision:      rev,
		RecordedAt:    time.Now().UTC(),
	}
}

func (s *LeaderConfigSnapshot) Marshal() ([]byte, error) {
	if s.SchemaVersion == 0 {
		s.SchemaVersion = leaderConfigSnapshotSchemaVersion
	}
	return json.Marshal(s)
}

func UnmarshalLeaderConfigSnapshot(data []byte) (*LeaderConfigSnapshot, error) {
	var snapshot LeaderConfigSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("unmarshaling leader config snapshot: %w", err)
	}
	if snapshot.SchemaVersion == 0 {
		return nil, fmt.Errorf("leader config snapshot has no schema version")
	}
	if snapshot.SchemaVersion > leaderConfigSnapshotSchemaVersion {
		return nil, fmt.Errorf("unsupported leader config snapshot schema version %d (max supported: %d)", snapshot.SchemaVersion, leaderConfigSnapshotSchemaVersion)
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
	if ok, err := s.Cluster.IsValid(); !ok {
		return fmt.Errorf("leader config snapshot for %q is invalid: %w", s.Cluster.Name, err)
	}
	return nil
}
