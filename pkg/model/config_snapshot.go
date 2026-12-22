package model

import (
	"encoding/json"
	"fmt"
	"time"
)

const leaderConfigSnapshotSchemaVersion = 1

// LeaderConfigSnapshot is the effective, evaluated cluster configuration a
// normal leader needs to resume planning and status after restart. It is not
// the original HCL source and does not include evaluator variables/locals.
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
		Cluster:       cluster,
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
