package model

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// ObservationStatus distinguishes what the provider reported about a resource.
type ObservationStatus string

const (
	// ObsFound means the provider confirmed the resource exists.
	ObsFound ObservationStatus = "found"
	// ObsNotFound means the provider confirmed the resource does not exist.
	ObsNotFound ObservationStatus = "not_found"
	// ObsUnknown means the provider could not determine the resource's existence
	// (timeout, error, partial response). This must NOT be treated as deletion.
	ObsUnknown ObservationStatus = "unknown"
)

// ResourceHealth represents the health of an observed resource.
type ResourceHealth string

const (
	HealthHealthy   ResourceHealth = "healthy"
	HealthUnhealthy ResourceHealth = "unhealthy"
	HealthDegraded  ResourceHealth = "degraded"
	HealthUnknown   ResourceHealth = "unknown"
)

// ObservedResource is a single provider observation of a resource.
type ObservedResource struct {
	ID         ResourceID        `json:"id"`
	Provider   string            `json:"provider"`
	ProviderID string            `json:"provider_id,omitempty"`
	Status     ObservationStatus `json:"status"`
	Health     ResourceHealth    `json:"health"`

	// Attrs contains provider-reported configuration relevant to drift detection.
	// Keys are provider-defined; see provider-specific observation contracts.
	Attrs map[string]string `json:"attrs,omitempty"`

	// Declared is true when the resource appears in desired state.
	// A found resource with Declared=false is an orphan.
	Declared bool `json:"declared"`

	ObservedAt time.Time `json:"observed_at"`
	Source     string    `json:"source"`
	Error      string    `json:"error,omitempty"`
}

// IsPresent returns true when the provider confirmed the resource exists.
func (r *ObservedResource) IsPresent() bool {
	return r.Status == ObsFound
}

// IsOrphan returns true when a resource exists but is not declared.
func (r *ObservedResource) IsOrphan() bool {
	return r.Status == ObsFound && !r.Declared
}

// ObservedState is the full observed state of a cluster at a point in time.
type ObservedState struct {
	ClusterID   string             `json:"cluster_id"`
	ClusterName string             `json:"cluster_name"`
	Resources   []ObservedResource `json:"resources"`
	ObservedAt  time.Time          `json:"observed_at"`
	Source      string             `json:"source"`
	Error       string             `json:"error,omitempty"`
}

// NewObservedState creates an observed state snapshot for a cluster.
func NewObservedState(clusterName, source string) *ObservedState {
	now := time.Now().UTC()
	return &ObservedState{
		ClusterID:   ClusterID(clusterName),
		ClusterName: clusterName,
		Resources:   nil,
		ObservedAt:  now,
		Source:      source,
	}
}

// AddResource appends an observed resource to the snapshot.
func (os *ObservedState) AddResource(r ObservedResource) {
	os.Resources = append(os.Resources, r)
}

// SetError marks the entire observation as failed with a cluster-level error.
// Individual resources should still be ObsUnknown when this is set.
func (os *ObservedState) SetError(err string) {
	os.Error = err
}

// ResourceByName returns the observed resource with the given canonical key,
// or nil. For compatibility, an unambiguous bare name is also accepted.
func (os *ObservedState) ResourceByName(name string) *ObservedResource {
	for i := range os.Resources {
		if os.Resources[i].ID.Key() == name {
			return &os.Resources[i]
		}
	}
	var match *ObservedResource
	for i := range os.Resources {
		r := &os.Resources[i]
		if r.ID.Name != name {
			continue
		}
		if match != nil {
			return nil
		}
		match = r
	}
	return match
}

// ResourceMap returns observed resources indexed by canonical scoped key.
func (os *ObservedState) ResourceMap() map[string]*ObservedResource {
	m := make(map[string]*ObservedResource, len(os.Resources))
	for i := range os.Resources {
		m[os.Resources[i].ID.Key()] = &os.Resources[i]
	}
	return m
}

// PresentResources returns only resources the provider confirmed as existing.
func (os *ObservedState) PresentResources() []ObservedResource {
	var result []ObservedResource
	for _, r := range os.Resources {
		if r.Status == ObsFound {
			result = append(result, r)
		}
	}
	return result
}

// UnknownResources returns resources whose existence could not be determined.
func (os *ObservedState) UnknownResources() []ObservedResource {
	var result []ObservedResource
	for _, r := range os.Resources {
		if r.Status == ObsUnknown {
			result = append(result, r)
		}
	}
	return result
}

// Orphans returns resources that exist but are not declared in desired state.
func (os *ObservedState) Orphans() []ObservedResource {
	var result []ObservedResource
	for _, r := range os.Resources {
		if r.IsOrphan() {
			result = append(result, r)
		}
	}
	return result
}

// NewFoundResource creates an observed resource that the provider confirmed exists.
func NewFoundResource(clusterName, name, provider, providerID, source string) ObservedResource {
	return ObservedResource{
		ID:         ResourceID{Cluster: clusterName, Name: name},
		Provider:   provider,
		ProviderID: providerID,
		Status:     ObsFound,
		Health:     HealthUnknown,
		Declared:   true,
		ObservedAt: time.Now().UTC(),
		Source:     source,
	}
}

// NewNotFoundResource creates an observed resource that the provider confirmed does not exist.
func NewNotFoundResource(clusterName, name, provider, source string) ObservedResource {
	return ObservedResource{
		ID:         ResourceID{Cluster: clusterName, Name: name},
		Provider:   provider,
		Status:     ObsNotFound,
		Health:     HealthUnknown,
		Declared:   true,
		ObservedAt: time.Now().UTC(),
		Source:     source,
	}
}

// NewUnknownResource creates an observed resource whose existence could not be determined.
func NewUnknownResource(clusterName, name, provider, source, errMsg string) ObservedResource {
	return ObservedResource{
		ID:         ResourceID{Cluster: clusterName, Name: name},
		Provider:   provider,
		Status:     ObsUnknown,
		Health:     HealthUnknown,
		Declared:   true,
		ObservedAt: time.Now().UTC(),
		Source:     source,
		Error:      errMsg,
	}
}

// CorrelateWithDesired marks each observed resource as declared or undeclared
// based on the desired state's resource names. Resources in desired but missing
// from observed are added as not-found observations.
func (os *ObservedState) CorrelateWithDesired(desired *DesiredState) {
	desiredByKey := make(map[string]*DesiredResource, len(desired.Resources))
	for i := range desired.Resources {
		desiredByKey[desired.Resources[i].ID.Key()] = &desired.Resources[i]
	}

	for i := range os.Resources {
		_, os.Resources[i].Declared = desiredByKey[os.Resources[i].ID.Key()]
	}

	observedKeys := make(map[string]bool, len(os.Resources))
	for _, r := range os.Resources {
		observedKeys[r.ID.Key()] = true
	}
	for key, desiredResource := range desiredByKey {
		if !observedKeys[key] {
			os.Resources = append(os.Resources, ObservedResource{
				ID:         desiredResource.ID,
				Provider:   desiredResource.Provider,
				Status:     ObsNotFound,
				Health:     HealthUnknown,
				Declared:   true,
				ObservedAt: os.ObservedAt,
				Source:     os.Source,
			})
		}
	}

	sort.Slice(os.Resources, func(i, j int) bool {
		return os.Resources[i].ID.Key() < os.Resources[j].ID.Key()
	})
}

// Marshal serializes the observed state to JSON.
func (os *ObservedState) Marshal() ([]byte, error) {
	return json.Marshal(os)
}

// UnmarshalObservedState deserializes an observed state from JSON.
func UnmarshalObservedState(data []byte) (*ObservedState, error) {
	var s ObservedState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("unmarshal observed state: %w", err)
	}
	return &s, nil
}
