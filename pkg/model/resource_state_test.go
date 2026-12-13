package model

import (
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestNewResourceState(t *testing.T) {
	id := ResourceID{Cluster: "prod", Name: "main-vpc", Scope: "network"}
	rs := NewResourceState(id, "aws", compute.ResVPC, "sha256:abc")

	if rs.Status != ResStatusPending {
		t.Errorf("expected pending, got %s", rs.Status)
	}
	if rs.Provider != "aws" {
		t.Errorf("provider: got %s", rs.Provider)
	}
	if rs.ResourceType != compute.ResVPC {
		t.Errorf("type: got %s", rs.ResourceType)
	}
	if rs.DesiredRev != "sha256:abc" {
		t.Errorf("desired rev: got %s", rs.DesiredRev)
	}
	if rs.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}

func TestResourceState_Transition_Valid(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")

	transitions := []ResourceStatus{
		ResStatusCreating,
		ResStatusActive,
		ResStatusUpdating,
		ResStatusActive,
		ResStatusDestroying,
		ResStatusDestroyed,
	}

	for _, to := range transitions {
		if err := rs.Transition(to); err != nil {
			t.Fatalf("valid transition to %s failed: %v", to, err)
		}
	}
}

func TestResourceState_Transition_Invalid(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")

	if err := rs.Transition(ResStatusActive); err == nil {
		t.Error("pending → active should be invalid")
	}
	if err := rs.Transition(ResStatusDestroying); err == nil {
		t.Error("pending → destroying should be invalid")
	}
}

func TestResourceState_Transition_FailedRecovery(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	rs.Transition(ResStatusCreating)
	rs.Transition(ResStatusFailed)

	if err := rs.Transition(ResStatusCreating); err != nil {
		t.Fatalf("failed → creating (retry) should be valid: %v", err)
	}
}

func TestResourceState_Transition_UnknownRecovery(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	rs.Transition(ResStatusCreating)
	rs.Transition(ResStatusActive)
	rs.Status = ResStatusUnknown

	if err := rs.Transition(ResStatusActive); err != nil {
		t.Fatalf("unknown → active should be valid: %v", err)
	}
}

func TestResourceState_DriftedPath(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	rs.Transition(ResStatusCreating)
	rs.Transition(ResStatusActive)
	rs.Transition(ResStatusDrifted)

	if err := rs.Transition(ResStatusUpdating); err != nil {
		t.Fatalf("drifted → updating should be valid: %v", err)
	}
}

func TestResourceState_SetProviderID(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	before := rs.UpdatedAt

	time.Sleep(time.Millisecond)
	rs.SetProviderID("vpc-123")

	if rs.ProviderID != "vpc-123" {
		t.Errorf("provider ID: got %s", rs.ProviderID)
	}
	if !rs.UpdatedAt.After(before) {
		t.Error("UpdatedAt should advance")
	}
}

func TestResourceState_RecordObservation(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")

	obs := &ObservedResource{
		Status:     ObsFound,
		Health:     HealthHealthy,
		ProviderID: "vpc-123",
		Attrs:      map[string]string{"cidr_block": "10.0.0.0/16"},
		ObservedAt: time.Now().UTC(),
	}
	rs.RecordObservation(obs)

	if rs.LastObservation == nil {
		t.Fatal("observation not recorded")
	}
	if rs.LastObservation.Status != ObsFound {
		t.Errorf("obs status: got %s", rs.LastObservation.Status)
	}
	if rs.LastObservation.Attrs["cidr_block"] != "10.0.0.0/16" {
		t.Errorf("obs attrs: got %v", rs.LastObservation.Attrs)
	}
	if rs.ProviderID != "vpc-123" {
		t.Errorf("provider ID should be updated from observation: got %s", rs.ProviderID)
	}
}

func TestResourceState_RecordOperation(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	rs.RecordOperation("op-123", OpTypeApply, "rev1")

	if rs.LastOperation == nil {
		t.Fatal("operation not recorded")
	}
	if rs.LastOperation.OperationID != "op-123" {
		t.Errorf("op ID: got %s", rs.LastOperation.OperationID)
	}
	if rs.LastOperation.Type != OpTypeApply {
		t.Errorf("op type: got %s", rs.LastOperation.Type)
	}
}

func TestResourceStatus_IsTerminal(t *testing.T) {
	if !ResStatusDestroyed.IsTerminal() {
		t.Error("destroyed should be terminal")
	}
	if ResStatusActive.IsTerminal() {
		t.Error("active should not be terminal")
	}
	if ResStatusFailed.IsTerminal() {
		t.Error("failed should not be terminal")
	}
}

func TestResourceStatus_IsActionable(t *testing.T) {
	actionable := []ResourceStatus{ResStatusPending, ResStatusActive, ResStatusDrifted, ResStatusFailed}
	for _, s := range actionable {
		if !s.IsActionable() {
			t.Errorf("%s should be actionable", s)
		}
	}

	notActionable := []ResourceStatus{ResStatusCreating, ResStatusUpdating, ResStatusDestroying, ResStatusDestroyed}
	for _, s := range notActionable {
		if s.IsActionable() {
			t.Errorf("%s should not be actionable", s)
		}
	}
}

func TestClusterResourceState_ResourceByName(t *testing.T) {
	crs := &ClusterResourceState{
		ClusterName: "prod",
		Resources: []ResourceState{
			*NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1"),
			*NewResourceState(ResourceID{Cluster: "prod", Name: "subnet"}, "aws", compute.ResSubnet, "rev1"),
		},
	}

	if rs := crs.ResourceByName("vpc"); rs == nil || rs.ID.Name != "vpc" {
		t.Error("vpc not found")
	}
	if rs := crs.ResourceByName("missing"); rs != nil {
		t.Error("missing should return nil")
	}
}

func TestClusterResourceState_UpsertResource(t *testing.T) {
	crs := &ClusterResourceState{ClusterName: "prod"}

	rs1 := *NewResourceState(ResourceID{Cluster: "prod", Name: "vpc"}, "aws", compute.ResVPC, "rev1")
	crs.UpsertResource(rs1)
	if len(crs.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(crs.Resources))
	}

	rs2 := rs1
	rs2.ProviderID = "vpc-123"
	rs2.Status = ResStatusActive
	crs.UpsertResource(rs2)
	if len(crs.Resources) != 1 {
		t.Fatalf("upsert should replace, got %d", len(crs.Resources))
	}
	if crs.Resources[0].ProviderID != "vpc-123" {
		t.Errorf("upsert didn't update: got %s", crs.Resources[0].ProviderID)
	}
}

func TestClusterResourceState_ActiveAndFailed(t *testing.T) {
	crs := &ClusterResourceState{
		ClusterName: "prod",
		Resources: []ResourceState{
			{ID: ResourceID{Name: "vpc"}, Status: ResStatusActive},
			{ID: ResourceID{Name: "subnet"}, Status: ResStatusFailed},
			{ID: ResourceID{Name: "old"}, Status: ResStatusDestroyed},
		},
	}

	active := crs.ActiveResources()
	if len(active) != 2 {
		t.Errorf("expected 2 active, got %d", len(active))
	}

	failed := crs.FailedResources()
	if len(failed) != 1 || failed[0].ID.Name != "subnet" {
		t.Errorf("expected 1 failed (subnet), got %v", failed)
	}
}

func TestClusterResourceState_RoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	crs := &ClusterResourceState{
		ClusterID:   "uuid-123",
		ClusterName: "prod",
		UpdatedAt:   now,
		Resources: []ResourceState{
			{
				ID:           ResourceID{Cluster: "prod", Name: "vpc", Scope: "network"},
				Provider:     "aws",
				ProviderID:   "vpc-123",
				ResourceType: compute.ResVPC,
				Status:       ResStatusActive,
				DesiredRev:   "sha256:abc",
				LastObservation: &ObservationSnapshot{
					Status:     ObsFound,
					Health:     HealthHealthy,
					Attrs:      map[string]string{"cidr_block": "10.0.0.0/16"},
					ObservedAt: now,
				},
				LastOperation: &OperationRef{
					OperationID: "op-1",
					Type:        OpTypeApply,
					Revision:    "sha256:abc",
					Timestamp:   now,
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	}

	data, err := crs.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	restored, err := UnmarshalClusterResourceState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.ClusterName != "prod" {
		t.Errorf("cluster name: got %s", restored.ClusterName)
	}
	if len(restored.Resources) != 1 {
		t.Fatalf("resources: got %d", len(restored.Resources))
	}

	r := restored.Resources[0]
	if r.ID.Scope != "network" {
		t.Errorf("scope: got %s", r.ID.Scope)
	}
	if r.ProviderID != "vpc-123" {
		t.Errorf("provider ID: got %s", r.ProviderID)
	}
	if r.Status != ResStatusActive {
		t.Errorf("status: got %s", r.Status)
	}
	if r.LastObservation.Attrs["cidr_block"] != "10.0.0.0/16" {
		t.Errorf("observation attrs: got %v", r.LastObservation.Attrs)
	}
	if r.LastOperation.OperationID != "op-1" {
		t.Errorf("operation ID: got %s", r.LastOperation.OperationID)
	}
}

func TestClusterResourceState_ScopedIdentityCollision(t *testing.T) {
	crs := &ClusterResourceState{ClusterName: "prod"}
	a := NewResourceState(ResourceID{Cluster: "prod", Scope: "a", Name: "db"}, "docker", compute.ResContainer, "rev1")
	b := NewResourceState(ResourceID{Cluster: "prod", Scope: "b", Name: "db"}, "docker", compute.ResContainer, "rev1")

	crs.UpsertResource(*a)
	crs.UpsertResource(*b)
	if len(crs.Resources) != 2 {
		t.Fatalf("expected two scoped resources, got %d", len(crs.Resources))
	}
	if got := crs.ResourceByName("a/db"); got == nil || got.ID.Scope != "a" {
		t.Fatalf("a/db not found: %#v", got)
	}
	if got := crs.ResourceByName("b/db"); got == nil || got.ID.Scope != "b" {
		t.Fatalf("b/db not found: %#v", got)
	}
	if got := crs.ResourceByName("db"); got != nil {
		t.Fatal("ambiguous bare name should not resolve")
	}

	updated := *a
	updated.ProviderID = "a-id"
	crs.UpsertResource(updated)
	if len(crs.Resources) != 2 {
		t.Fatalf("upsert should replace only matching scoped resource, got %d", len(crs.Resources))
	}
	if crs.ResourceByName("b/db").ProviderID != "" {
		t.Fatal("upsert of a/db must not affect b/db")
	}
}
