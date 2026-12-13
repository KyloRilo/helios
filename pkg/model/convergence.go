package model

import (
	"fmt"
	"sort"
	"time"
)

// ConvergenceStatus represents the overall convergence state of a cluster.
type ConvergenceStatus string

const (
	ConvergenceConverged  ConvergenceStatus = "converged"
	ConvergenceDrifted    ConvergenceStatus = "drifted"
	ConvergenceIncomplete ConvergenceStatus = "incomplete"
	ConvergenceUnknown    ConvergenceStatus = "unknown"
)

// ResourceConvergence describes how a single resource compares between desired and observed state.
type ResourceConvergence string

const (
	ResConverged ResourceConvergence = "converged"
	ResMissing   ResourceConvergence = "missing"
	ResChanged   ResourceConvergence = "changed"
	ResUnhealthy ResourceConvergence = "unhealthy"
	ResOrphaned  ResourceConvergence = "orphaned"
	ResUnknown   ResourceConvergence = "unknown"
)

// StalenessThreshold is how old an observation can be before it's flagged as stale.
const StalenessThreshold = 5 * time.Minute

// ResourceConvergenceDetail holds convergence info for a single resource.
type ResourceConvergenceDetail struct {
	Name       string              `json:"name"`
	ResourceID ResourceID          `json:"resource_id,omitempty"`
	Provider   string              `json:"provider"`
	Status     ResourceConvergence `json:"status"`
	ProviderID string              `json:"provider_id,omitempty"`
	Health     ResourceHealth      `json:"health,omitempty"`
	Error      string              `json:"error,omitempty"`
	Stale      bool                `json:"stale,omitempty"`
	ObservedAt time.Time           `json:"observed_at,omitempty"`
}

// ConvergenceReport is the full convergence comparison for a cluster.
type ConvergenceReport struct {
	ClusterName       string                      `json:"cluster_name"`
	DesiredRevision   string                      `json:"desired_revision"`
	Status            ConvergenceStatus           `json:"status"`
	Resources         []ResourceConvergenceDetail `json:"resources"`
	ObservationTime   time.Time                   `json:"observation_time"`
	ObservationSource string                      `json:"observation_source,omitempty"`
	ObservationError  string                      `json:"observation_error,omitempty"`
	Summary           ConvergenceSummary          `json:"summary"`
}

// ConvergenceSummary holds counts by convergence status.
type ConvergenceSummary struct {
	Total     int `json:"total"`
	Converged int `json:"converged"`
	Missing   int `json:"missing"`
	Changed   int `json:"changed"`
	Unhealthy int `json:"unhealthy"`
	Orphaned  int `json:"orphaned"`
	Unknown   int `json:"unknown"`
	Stale     int `json:"stale"`
}

// ComputeConvergence compares desired state against resource state to produce a convergence report.
// Either input can be nil — the report degrades gracefully.
func ComputeConvergence(clusterName string, desired *DesiredState, resources *ClusterResourceState, now time.Time) *ConvergenceReport {
	report := &ConvergenceReport{
		ClusterName: clusterName,
	}

	if desired != nil {
		report.DesiredRevision = desired.Revision
	}

	if desired == nil && resources == nil {
		report.Status = ConvergenceUnknown
		return report
	}

	desiredMap := make(map[string]*DesiredResource)
	if desired != nil {
		for i := range desired.Resources {
			desiredMap[desired.Resources[i].ID.Key()] = &desired.Resources[i]
		}
	}

	resourceMap := make(map[string]*ResourceState)
	if resources != nil {
		report.ObservationTime = resources.UpdatedAt
		for i := range resources.Resources {
			resourceMap[resources.Resources[i].ID.Key()] = &resources.Resources[i]
		}
	}

	seen := make(map[string]bool)

	// Check all desired resources against resource state.
	if desired != nil {
		for _, dr := range desired.Resources {
			key := dr.ID.Key()
			seen[key] = true
			detail := ResourceConvergenceDetail{
				Name:       key,
				ResourceID: dr.ID,
				Provider:   dr.Provider,
			}

			rs, exists := resourceMap[key]
			if !exists {
				detail.Status = ResMissing
			} else {
				detail.ProviderID = rs.ProviderID
				if rs.LastObservation != nil {
					detail.Health = rs.LastObservation.Health
					detail.ObservedAt = rs.LastObservation.ObservedAt
					detail.Stale = now.Sub(rs.LastObservation.ObservedAt) > StalenessThreshold
					detail.Error = rs.LastObservation.Error
				}

				switch {
				case rs.LastObservation != nil && rs.LastObservation.Status == ObsNotFound:
					detail.Status = ResMissing
				case rs.LastObservation != nil && rs.LastObservation.Status == ObsUnknown:
					detail.Status = ResUnknown
				case rs.Status == ResStatusFailed:
					detail.Status = ResChanged
					if detail.Error == "" {
						detail.Error = "resource in failed state"
					}
				case rs.Status == ResStatusDrifted:
					detail.Status = ResChanged
				case rs.LastObservation != nil && rs.LastObservation.Health == HealthUnhealthy:
					detail.Status = ResUnhealthy
				case rs.LastObservation != nil && rs.LastObservation.Health == HealthDegraded:
					detail.Status = ResUnhealthy
				case rs.Status == ResStatusActive:
					detail.Status = ResConverged
				case rs.Status == ResStatusPending || rs.Status == ResStatusCreating:
					detail.Status = ResMissing
				default:
					detail.Status = ResUnknown
				}
			}

			report.Resources = append(report.Resources, detail)
		}
	}

	// Check resource state for orphans (resources not in desired state).
	if resources != nil {
		for _, rs := range resources.Resources {
			if seen[rs.ID.Key()] {
				continue
			}
			if rs.Status.IsTerminal() {
				continue
			}
			detail := ResourceConvergenceDetail{
				Name:       rs.ID.Key(),
				ResourceID: rs.ID,
				Provider:   rs.Provider,
				ProviderID: rs.ProviderID,
				Status:     ResOrphaned,
			}
			if rs.LastObservation != nil {
				detail.Health = rs.LastObservation.Health
				detail.ObservedAt = rs.LastObservation.ObservedAt
				detail.Stale = now.Sub(rs.LastObservation.ObservedAt) > StalenessThreshold
			}
			report.Resources = append(report.Resources, detail)
		}
	}

	sort.Slice(report.Resources, func(i, j int) bool {
		return report.Resources[i].Name < report.Resources[j].Name
	})

	// Compute summary and overall status.
	summary := ConvergenceSummary{Total: len(report.Resources)}
	for _, r := range report.Resources {
		switch r.Status {
		case ResConverged:
			summary.Converged++
		case ResMissing:
			summary.Missing++
		case ResChanged:
			summary.Changed++
		case ResUnhealthy:
			summary.Unhealthy++
		case ResOrphaned:
			summary.Orphaned++
		case ResUnknown:
			summary.Unknown++
		}
		if r.Stale {
			summary.Stale++
		}
	}
	report.Summary = summary

	switch {
	case summary.Total == 0:
		report.Status = ConvergenceUnknown
	case summary.Unknown > 0:
		report.Status = ConvergenceUnknown
	case summary.Missing > 0 || summary.Changed > 0 || summary.Orphaned > 0:
		report.Status = ConvergenceDrifted
	case summary.Unhealthy > 0:
		report.Status = ConvergenceIncomplete
	case summary.Converged == summary.Total:
		report.Status = ConvergenceConverged
	default:
		report.Status = ConvergenceUnknown
	}

	return report
}

// FormatConvergenceReport returns a human-readable text summary.
func FormatConvergenceReport(r *ConvergenceReport) string {
	var out string

	out += fmt.Sprintf("Cluster: %s\n", r.ClusterName)
	out += fmt.Sprintf("Desired Revision: %s\n", r.DesiredRevision)
	out += fmt.Sprintf("Status: %s\n", r.Status)

	if r.ObservationError != "" {
		out += fmt.Sprintf("Observation Error: %s\n", r.ObservationError)
	}
	if !r.ObservationTime.IsZero() {
		out += fmt.Sprintf("Last Observation: %s\n", r.ObservationTime.Format(time.RFC3339))
	}

	out += fmt.Sprintf("\nResources: %d total, %d converged, %d missing, %d changed, %d unhealthy, %d orphaned, %d unknown",
		r.Summary.Total, r.Summary.Converged, r.Summary.Missing, r.Summary.Changed,
		r.Summary.Unhealthy, r.Summary.Orphaned, r.Summary.Unknown)
	if r.Summary.Stale > 0 {
		out += fmt.Sprintf(" (%d stale)", r.Summary.Stale)
	}
	out += "\n"

	if len(r.Resources) > 0 {
		out += "\n"
		for _, res := range r.Resources {
			line := fmt.Sprintf("  %-30s %-12s %-10s", res.Name, res.Status, res.Provider)
			if res.ProviderID != "" {
				line += fmt.Sprintf(" [%s]", res.ProviderID)
			}
			if res.Stale {
				line += " (stale)"
			}
			if res.Health != "" && res.Health != HealthUnknown {
				line += fmt.Sprintf(" health=%s", res.Health)
			}
			if res.Error != "" {
				line += fmt.Sprintf(" error=%q", res.Error)
			}
			out += line + "\n"
		}
	}

	return out
}
