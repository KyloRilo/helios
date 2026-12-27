package model

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

// ResourceStatus tracks where a resource is in its lifecycle.
type ResourceStatus string

// ResourceStatusFromNodeStatus maps legacy compute-node status to the
// resource-state lifecycle used by the persistence layer.
func ResourceStatusFromNodeStatus(status compute.Status) ResourceStatus {
	switch status {
	case compute.Ready:
		return ResStatusPending
	case compute.Created:
		return ResStatusCreating
	case compute.Up, compute.Updating, compute.Down:
		return ResStatusActive
	case compute.Error:
		return ResStatusFailed
	case compute.Destroyed:
		return ResStatusDestroyed
	default:
		return ResStatusUnknown
	}
}

const (
	ResStatusPending    ResourceStatus = "pending"
	ResStatusCreating   ResourceStatus = "creating"
	ResStatusActive     ResourceStatus = "active"
	ResStatusUpdating   ResourceStatus = "updating"
	ResStatusDrifted    ResourceStatus = "drifted"
	ResStatusFailed     ResourceStatus = "failed"
	ResStatusDestroying ResourceStatus = "destroying"
	ResStatusDestroyed  ResourceStatus = "destroyed"
	ResStatusUnknown    ResourceStatus = "unknown"
)

func (s ResourceStatus) IsTerminal() bool {
	return s == ResStatusDestroyed
}

func (s ResourceStatus) IsActionable() bool {
	return s == ResStatusPending || s == ResStatusActive || s == ResStatusDrifted || s == ResStatusFailed
}

var validResourceTransitions = map[ResourceStatus][]ResourceStatus{
	ResStatusPending:    {ResStatusCreating, ResStatusDestroyed},
	ResStatusCreating:   {ResStatusActive, ResStatusFailed},
	ResStatusActive:     {ResStatusUpdating, ResStatusDrifted, ResStatusDestroying, ResStatusUnknown},
	ResStatusUpdating:   {ResStatusActive, ResStatusFailed},
	ResStatusDrifted:    {ResStatusUpdating, ResStatusActive, ResStatusDestroying},
	ResStatusFailed:     {ResStatusCreating, ResStatusUpdating, ResStatusDestroying, ResStatusDestroyed},
	ResStatusDestroying: {ResStatusDestroyed, ResStatusFailed},
	ResStatusUnknown:    {ResStatusActive, ResStatusFailed, ResStatusDestroying},
}

func IsValidResourceTransition(from, to ResourceStatus) bool {
	targets, ok := validResourceTransitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

// ValidTransitionsFrom returns the lifecycle states reachable from status.
func ValidTransitionsFrom(status ResourceStatus) []ResourceStatus {
	return append([]ResourceStatus(nil), validResourceTransitions[status]...)
}

// OperationRef is a lightweight reference to an operation that last touched a resource.
type OperationRef struct {
	OperationID         string    `json:"operation_id"`
	Type                OpType    `json:"type"`
	Revision            string    `json:"revision,omitempty"`
	FencingToken        uint64    `json:"fencing_token,omitempty"`
	CoordinatorID       string    `json:"coordinator_id,omitempty"`
	CoordinatorInstance string    `json:"coordinator_instance,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
}

// FencingError identifies a stale executor/resource write rejected by an exact
// generation and coordinator-instance check.
type FencingError struct {
	ClusterName  string
	OperationID  string
	Generation   uint64
	CurrentOwner string
}

func (e *FencingError) Error() string {
	return fmt.Sprintf("fencing rejected for operation %s in cluster %s at generation %d", e.OperationID, e.ClusterName, e.Generation)
}

// ResourceState is the unified state of a single infrastructure resource,
// tying together desired config, observed provider state, and execution metadata.
type ResourceState struct {
	ID           ResourceID           `json:"id"`
	Provider     string               `json:"provider"`
	ProviderID   string               `json:"provider_id,omitempty"`
	ResourceType compute.ResourceType `json:"resource_type,omitempty"`

	Status     ResourceStatus `json:"status"`
	DesiredRev string         `json:"desired_rev,omitempty"`

	// Managed indicates whether Helios created and owns this resource.
	// true = Helios-managed (safe to delete when removed from desired state).
	// false = discovered but not Helios-owned (never auto-deleted).
	Managed bool `json:"managed"`

	// DependsOn records the resource names this resource depends on,
	// preserved from the desired state for destruction ordering.
	DependsOn []string `json:"depends_on,omitempty"`

	LastObservation *ObservationSnapshot `json:"last_observation,omitempty"`
	LastOperation   *OperationRef        `json:"last_operation,omitempty"`
	Outputs         map[string]string    `json:"outputs,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	redactor *secret.Redactor
}

// ObservationSnapshot captures the essential fields from an ObservedResource
// at a point in time, stored inline in ResourceState.
type ObservationSnapshot struct {
	Status     ObservationStatus `json:"status"`
	Health     ResourceHealth    `json:"health"`
	Attrs      map[string]string `json:"attrs,omitempty"`
	ObservedAt time.Time         `json:"observed_at"`
	Error      string            `json:"error,omitempty"`

	redactor *secret.Redactor
}

// NewResourceState creates a pending resource state from a desired resource definition.
func NewResourceState(id ResourceID, provider string, resourceType compute.ResourceType, desiredRev string) *ResourceState {
	now := time.Now().UTC()
	return &ResourceState{
		ID:           id,
		Provider:     provider,
		ResourceType: resourceType,
		Status:       ResStatusPending,
		Managed:      true,
		DesiredRev:   desiredRev,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// Transition moves the resource to a new lifecycle status. Returns an error
// if the transition is invalid.
func (rs *ResourceState) Transition(to ResourceStatus) error {
	if !IsValidResourceTransition(rs.Status, to) {
		return fmt.Errorf("invalid resource transition: %s → %s for %s", rs.Status, to, rs.ID)
	}
	rs.Status = to
	rs.UpdatedAt = time.Now().UTC()
	return nil
}

// SetSecretRedactor installs execution-scoped exact values for defensive
// resource serialization. It does not alter persisted reference strings.
func (rs *ResourceState) SetSecretRedactor(redactor *secret.Redactor) {
	rs.redactor = redactor
}

// SetProviderID records the provider-assigned identifier after creation.
func (rs *ResourceState) SetProviderID(id string) {
	rs.ProviderID = id
	rs.UpdatedAt = time.Now().UTC()
}

// RecordObservation updates the resource state with a provider observation.
// It updates the observation snapshot and may adjust lifecycle status.
func (rs *ResourceState) RecordObservation(obs *ObservedResource) {
	redactor := rs.redactor
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	rs.LastObservation = &ObservationSnapshot{
		Status:     obs.Status,
		Health:     obs.Health,
		Attrs:      redactStringMap(redactor, obs.Attrs),
		ObservedAt: obs.ObservedAt,
		Error:      redactor.Redact(obs.Error),
		redactor:   redactor,
	}
	if obs.ProviderID != "" {
		rs.ProviderID = obs.ProviderID
	}
	rs.UpdatedAt = time.Now().UTC()
}

func redactStringMap(redactor *secret.Redactor, values map[string]string) map[string]string {
	out := secret.RedactMap(values)
	for key, value := range out {
		out[key] = redactor.Redact(value)
	}
	return out
}

// MarshalJSON defends provider-observed data persisted in resource state.
func (o ObservationSnapshot) MarshalJSON() ([]byte, error) {
	type alias ObservationSnapshot
	out := alias(o)
	redactor := o.redactor
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	out.Attrs = redactStringMap(redactor, o.Attrs)
	out.Error = redactor.Redact(o.Error)
	return json.Marshal(out)
}

// MarshalJSON redacts provider-visible output and observation fields without
// mutating the in-memory resource state.
func (rs ResourceState) MarshalJSON() ([]byte, error) {
	type alias ResourceState
	out := alias(rs)
	redactor := rs.redactor
	if redactor == nil {
		redactor = secret.NewRedactor()
	}
	out.ProviderID = redactor.Redact(rs.ProviderID)
	out.Outputs = redactStringMap(redactor, rs.Outputs)
	if rs.LastObservation != nil {
		observation := *rs.LastObservation
		observation.redactor = redactor
		out.LastObservation = &observation
	}
	return json.Marshal(out)
}

// RecordOperation records a reference to the last operation that touched this
// resource through the legacy non-fenced path.
func (rs *ResourceState) RecordOperation(opID string, opType OpType, revision string) {
	rs.LastOperation = &OperationRef{
		OperationID: opID,
		Type:        opType,
		Revision:    revision,
		Timestamp:   time.Now().UTC(),
	}
	rs.UpdatedAt = time.Now().UTC()
}

// RecordOperationFenced records operation provenance only when it is not stale.
// A zero token is rejected; legacy snapshots remain readable because loading
// does not call this method. A newer generation may replace older metadata;
// equal generations require the exact same operation ID and are idempotent.
func (rs *ResourceState) RecordOperationFenced(ref OperationRef) error {
	if err := rs.ValidateOperationFenced(ref); err != nil {
		return err
	}
	rs.ApplyOperationFenced(ref)
	return nil
}

func (rs *ResourceState) ValidateOperationFenced(ref OperationRef) error {
	if ref.FencingToken == 0 {
		return &FencingError{OperationID: ref.OperationID, Generation: 0}
	}
	current := rs.LastOperation
	if current == nil {
		return nil
	}
	if current.FencingToken > ref.FencingToken {
		return &FencingError{
			OperationID:  ref.OperationID,
			Generation:   ref.FencingToken,
			CurrentOwner: current.OperationID,
		}
	}
	if current.FencingToken < ref.FencingToken {
		return nil
	}
	if current.OperationID != ref.OperationID {
		return &FencingError{
			OperationID:  ref.OperationID,
			Generation:   ref.FencingToken,
			CurrentOwner: current.OperationID,
		}
	}
	if current.CoordinatorID != "" && current.CoordinatorID != ref.CoordinatorID {
		return &FencingError{
			OperationID:  ref.OperationID,
			Generation:   ref.FencingToken,
			CurrentOwner: current.OperationID,
		}
	}
	if current.CoordinatorInstance != "" && current.CoordinatorInstance != ref.CoordinatorInstance {
		return &FencingError{
			OperationID:  ref.OperationID,
			Generation:   ref.FencingToken,
			CurrentOwner: current.OperationID,
		}
	}
	return nil
}

func (rs *ResourceState) ApplyOperationFenced(ref OperationRef) {
	clone := ref
	if clone.Timestamp.IsZero() {
		clone.Timestamp = time.Now().UTC()
	}
	rs.LastOperation = &clone
	rs.UpdatedAt = time.Now().UTC()
}

// ClusterResourceState holds the complete infrastructure state for a cluster.
type ClusterResourceState struct {
	ClusterID   string          `json:"cluster_id"`
	ClusterName string          `json:"cluster_name"`
	Incarnation string          `json:"incarnation,omitempty"`
	Resources   []ResourceState `json:"resources"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// ResourceByName returns the state for a canonical resource key, or nil if
// not found. For compatibility, an unambiguous bare name is also accepted.
func (crs *ClusterResourceState) ResourceByName(name string) *ResourceState {
	for i := range crs.Resources {
		if crs.Resources[i].ID.Key() == name {
			return &crs.Resources[i]
		}
	}
	var match *ResourceState
	for i := range crs.Resources {
		rs := &crs.Resources[i]
		if rs.ID.Name != name {
			continue
		}
		if match != nil {
			return nil
		}
		match = rs
	}
	return match
}

// ResourceMap returns resources indexed by canonical scoped key.
func (crs *ClusterResourceState) ResourceMap() map[string]*ResourceState {
	m := make(map[string]*ResourceState, len(crs.Resources))
	for i := range crs.Resources {
		m[crs.Resources[i].ID.Key()] = &crs.Resources[i]
	}
	return m
}

// ActiveResources returns resources that are not terminal.
func (crs *ClusterResourceState) ActiveResources() []*ResourceState {
	var active []*ResourceState
	for i := range crs.Resources {
		if !crs.Resources[i].Status.IsTerminal() {
			active = append(active, &crs.Resources[i])
		}
	}
	return active
}

// FailedResources returns resources in a failed state.
func (crs *ClusterResourceState) FailedResources() []*ResourceState {
	var failed []*ResourceState
	for i := range crs.Resources {
		if crs.Resources[i].Status == ResStatusFailed {
			failed = append(failed, &crs.Resources[i])
		}
	}
	return failed
}

// UpsertResource adds or updates a resource in the cluster state.
// If a resource with the same canonical scoped key exists, it is replaced.
func (crs *ClusterResourceState) UpsertResource(rs ResourceState) {
	for i := range crs.Resources {
		if crs.Resources[i].ID.Key() == rs.ID.Key() {
			crs.Resources[i] = rs
			crs.UpdatedAt = time.Now().UTC()
			return
		}
	}
	crs.Resources = append(crs.Resources, rs)
	crs.UpdatedAt = time.Now().UTC()
}

// MarshalJSON ensures direct JSON encoding receives the same defensive
// redaction as ClusterResourceState.Marshal.
func (crs ClusterResourceState) MarshalJSON() ([]byte, error) {
	type alias ClusterResourceState
	out := alias(crs)
	out.Resources = append([]ResourceState(nil), crs.Resources...)
	return json.Marshal(out)
}

func (crs *ClusterResourceState) Marshal() ([]byte, error) {
	return json.Marshal(crs)
}

func UnmarshalClusterResourceState(data []byte) (*ClusterResourceState, error) {
	var crs ClusterResourceState
	if err := json.Unmarshal(data, &crs); err != nil {
		return nil, fmt.Errorf("unmarshaling cluster resource state: %w", err)
	}
	return &crs, nil
}
