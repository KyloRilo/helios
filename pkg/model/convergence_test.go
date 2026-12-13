package model

import (
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestComputeConvergence_NilInputs(t *testing.T) {
	r := ComputeConvergence("test", nil, nil, time.Now())
	if r.Status != ConvergenceUnknown {
		t.Errorf("expected unknown, got %s", r.Status)
	}
	if r.ClusterName != "test" {
		t.Errorf("expected cluster name test, got %s", r.ClusterName)
	}
}

func TestComputeConvergence_DesiredOnlyAllMissing(t *testing.T) {
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
			{ID: ResourceID{Cluster: "test", Name: "db"}, Provider: "docker"},
		},
	}

	r := ComputeConvergence("test", desired, nil, time.Now())
	if r.Status != ConvergenceDrifted {
		t.Errorf("expected drifted, got %s", r.Status)
	}
	if r.Summary.Missing != 2 {
		t.Errorf("expected 2 missing, got %d", r.Summary.Missing)
	}
	if r.DesiredRevision != "rev1" {
		t.Errorf("expected revision rev1, got %s", r.DesiredRevision)
	}
}

func TestComputeConvergence_AllConverged(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
		UpdatedAt: now,
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceConverged {
		t.Errorf("expected converged, got %s", r.Status)
	}
	if r.Summary.Converged != 1 {
		t.Errorf("expected 1 converged, got %d", r.Summary.Converged)
	}
}

func TestComputeConvergence_MissingResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
			{ID: ResourceID{Cluster: "test", Name: "db"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceDrifted {
		t.Errorf("expected drifted, got %s", r.Status)
	}
	if r.Summary.Missing != 1 {
		t.Errorf("expected 1 missing, got %d", r.Summary.Missing)
	}
}

func TestComputeConvergence_OrphanedResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
			{
				ID:         ResourceID{Cluster: "test", Name: "cache"},
				Provider:   "docker",
				ProviderID: "abc123",
				Status:     ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceDrifted {
		t.Errorf("expected drifted, got %s", r.Status)
	}
	if r.Summary.Orphaned != 1 {
		t.Errorf("expected 1 orphaned, got %d", r.Summary.Orphaned)
	}
}

func TestComputeConvergence_UnhealthyResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthUnhealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceIncomplete {
		t.Errorf("expected incomplete, got %s", r.Status)
	}
	if r.Summary.Unhealthy != 1 {
		t.Errorf("expected 1 unhealthy, got %d", r.Summary.Unhealthy)
	}
}

func TestComputeConvergence_UnknownObservation(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusUnknown,
				LastObservation: &ObservationSnapshot{
					Status:     ObsUnknown,
					Health:     HealthUnknown,
					ObservedAt: now.Add(-1 * time.Minute),
					Error:      "provider timeout",
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceUnknown {
		t.Errorf("expected unknown, got %s", r.Status)
	}
	if r.Summary.Unknown != 1 {
		t.Errorf("expected 1 unknown, got %d", r.Summary.Unknown)
	}
}

func TestComputeConvergence_StaleObservation(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-10 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Summary.Stale != 1 {
		t.Errorf("expected 1 stale, got %d", r.Summary.Stale)
	}
	if !r.Resources[0].Stale {
		t.Error("expected resource to be marked stale")
	}
}

func TestComputeConvergence_DriftedResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:           ResourceID{Cluster: "test", Name: "api"},
				Provider:     "docker",
				ResourceType: compute.ResContainer,
				Status:       ResStatusDrifted,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceDrifted {
		t.Errorf("expected drifted, got %s", r.Status)
	}
	if r.Summary.Changed != 1 {
		t.Errorf("expected 1 changed, got %d", r.Summary.Changed)
	}
}

func TestComputeConvergence_FailedResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusFailed,
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthUnknown,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Status != ConvergenceDrifted {
		t.Errorf("expected drifted, got %s", r.Status)
	}
	if r.Summary.Changed != 1 {
		t.Errorf("expected 1 changed, got %d", r.Summary.Changed)
	}
}

func TestComputeConvergence_OrphanedTerminalSkipped(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources:   []DesiredResource{},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "old"},
				Provider: "docker",
				Status:   ResStatusDestroyed,
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Summary.Orphaned != 0 {
		t.Errorf("expected 0 orphaned (terminal skipped), got %d", r.Summary.Orphaned)
	}
}

func TestComputeConvergence_ResourcesSorted(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "z-svc"}, Provider: "docker"},
			{ID: ResourceID{Cluster: "test", Name: "a-svc"}, Provider: "docker"},
		},
	}

	r := ComputeConvergence("test", desired, nil, now)
	if r.Resources[0].Name != "a-svc" {
		t.Errorf("expected first resource a-svc, got %s", r.Resources[0].Name)
	}
}

func TestComputeConvergence_MixedStates(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev2",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
			{ID: ResourceID{Cluster: "test", Name: "db"}, Provider: "docker"},
			{ID: ResourceID{Cluster: "test", Name: "cache"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker", Status: ResStatusActive,
				LastObservation: &ObservationSnapshot{Status: ObsFound, Health: HealthHealthy, ObservedAt: now.Add(-1 * time.Minute)},
			},
			{
				ID: ResourceID{Cluster: "test", Name: "db"}, Provider: "docker", Status: ResStatusActive,
				LastObservation: &ObservationSnapshot{Status: ObsFound, Health: HealthUnhealthy, ObservedAt: now.Add(-1 * time.Minute)},
			},
			// cache is missing from resource state
			{
				ID: ResourceID{Cluster: "test", Name: "legacy"}, Provider: "docker", Status: ResStatusActive,
				LastObservation: &ObservationSnapshot{Status: ObsFound, Health: HealthHealthy, ObservedAt: now.Add(-1 * time.Minute)},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Summary.Converged != 1 {
		t.Errorf("converged: got %d", r.Summary.Converged)
	}
	if r.Summary.Unhealthy != 1 {
		t.Errorf("unhealthy: got %d", r.Summary.Unhealthy)
	}
	if r.Summary.Missing != 1 {
		t.Errorf("missing: got %d", r.Summary.Missing)
	}
	if r.Summary.Orphaned != 1 {
		t.Errorf("orphaned: got %d", r.Summary.Orphaned)
	}
	if r.Summary.Total != 4 {
		t.Errorf("total: got %d", r.Summary.Total)
	}
}

func TestFormatConvergenceReport(t *testing.T) {
	now := time.Now()
	r := &ConvergenceReport{
		ClusterName:     "test",
		DesiredRevision: "rev1",
		Status:          ConvergenceDrifted,
		ObservationTime: now,
		Resources: []ResourceConvergenceDetail{
			{Name: "api", Provider: "docker", Status: ResConverged, ProviderID: "abc123"},
			{Name: "db", Provider: "docker", Status: ResMissing},
		},
		Summary: ConvergenceSummary{Total: 2, Converged: 1, Missing: 1},
	}

	out := FormatConvergenceReport(r)
	if !strings.Contains(out, "drifted") {
		t.Error("expected output to contain status 'drifted'")
	}
	if !strings.Contains(out, "api") {
		t.Error("expected output to contain resource 'api'")
	}
	if !strings.Contains(out, "abc123") {
		t.Error("expected output to contain provider ID")
	}
	if !strings.Contains(out, "1 missing") {
		t.Error("expected output to contain missing count")
	}
}

func TestFormatConvergenceReport_StaleCount(t *testing.T) {
	r := &ConvergenceReport{
		ClusterName:     "test",
		DesiredRevision: "rev1",
		Status:          ConvergenceConverged,
		Resources: []ResourceConvergenceDetail{
			{Name: "api", Provider: "docker", Status: ResConverged, Stale: true},
		},
		Summary: ConvergenceSummary{Total: 1, Converged: 1, Stale: 1},
	}
	out := FormatConvergenceReport(r)
	if !strings.Contains(out, "(1 stale)") {
		t.Error("expected output to include stale count")
	}
	if !strings.Contains(out, "(stale)") {
		t.Error("expected resource to show stale marker")
	}
}

func TestComputeConvergence_NotFoundObservation(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusActive,
				LastObservation: &ObservationSnapshot{
					Status:     ObsNotFound,
					Health:     HealthUnknown,
					ObservedAt: now.Add(-1 * time.Minute),
				},
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Summary.Missing != 1 {
		t.Errorf("expected 1 missing for not_found observation, got %d", r.Summary.Missing)
	}
}

func TestComputeConvergence_PendingResource(t *testing.T) {
	now := time.Now()
	desired := &DesiredState{
		ClusterName: "test",
		Revision:    "rev1",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "test", Name: "api"}, Provider: "docker"},
		},
	}
	resources := &ClusterResourceState{
		ClusterName: "test",
		Resources: []ResourceState{
			{
				ID:       ResourceID{Cluster: "test", Name: "api"},
				Provider: "docker",
				Status:   ResStatusPending,
			},
		},
	}

	r := ComputeConvergence("test", desired, resources, now)
	if r.Summary.Missing != 1 {
		t.Errorf("expected 1 missing for pending resource, got %d", r.Summary.Missing)
	}
}
