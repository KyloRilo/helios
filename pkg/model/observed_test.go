package model

import (
	"testing"
	"time"
)

func TestNewObservedState(t *testing.T) {
	os := NewObservedState("prod", "docker-inspect")
	if os.ClusterName != "prod" {
		t.Errorf("expected prod, got %s", os.ClusterName)
	}
	if os.ClusterID != ClusterID("prod") {
		t.Error("ClusterID mismatch")
	}
	if os.Source != "docker-inspect" {
		t.Errorf("expected docker-inspect, got %s", os.Source)
	}
	if os.ObservedAt.IsZero() {
		t.Error("ObservedAt should be set")
	}
}

func TestObservedResource_IsPresent(t *testing.T) {
	r := NewFoundResource("prod", "web", "docker", "abc123", "inspect")
	if !r.IsPresent() {
		t.Error("found resource should be present")
	}
	r2 := NewNotFoundResource("prod", "web", "docker", "inspect")
	if r2.IsPresent() {
		t.Error("not-found resource should not be present")
	}
	r3 := NewUnknownResource("prod", "web", "docker", "inspect", "timeout")
	if r3.IsPresent() {
		t.Error("unknown resource should not be present")
	}
}

func TestObservedResource_IsOrphan(t *testing.T) {
	r := NewFoundResource("prod", "web", "docker", "abc123", "inspect")
	r.Declared = false
	if !r.IsOrphan() {
		t.Error("found + undeclared should be orphan")
	}

	r2 := NewFoundResource("prod", "web", "docker", "abc123", "inspect")
	r2.Declared = true
	if r2.IsOrphan() {
		t.Error("found + declared should not be orphan")
	}

	r3 := NewNotFoundResource("prod", "web", "docker", "inspect")
	r3.Declared = false
	if r3.IsOrphan() {
		t.Error("not-found should not be orphan regardless of declared")
	}
}

func TestObservedState_AddResource(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewNotFoundResource("prod", "db", "docker", "inspect"))

	if len(os.Resources) != 2 {
		t.Fatalf("expected 2, got %d", len(os.Resources))
	}
}

func TestObservedState_ResourceByName(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewFoundResource("prod", "api", "docker", "c2", "inspect"))

	r := os.ResourceByName("web")
	if r == nil || r.ProviderID != "c1" {
		t.Error("expected web resource with provider ID c1")
	}
	if os.ResourceByName("nonexistent") != nil {
		t.Error("expected nil for unknown resource")
	}
}

func TestObservedState_ResourceMap(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewFoundResource("prod", "api", "docker", "c2", "inspect"))

	m := os.ResourceMap()
	if len(m) != 2 {
		t.Fatalf("expected 2, got %d", len(m))
	}
	if m["web"].ProviderID != "c1" {
		t.Error("web should have provider ID c1")
	}
}

func TestObservedState_PresentResources(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewNotFoundResource("prod", "db", "docker", "inspect"))
	os.AddResource(NewUnknownResource("prod", "cache", "docker", "inspect", "timeout"))

	present := os.PresentResources()
	if len(present) != 1 {
		t.Fatalf("expected 1 present, got %d", len(present))
	}
	if present[0].ID.Name != "web" {
		t.Errorf("expected web, got %s", present[0].ID.Name)
	}
}

func TestObservedState_UnknownResources(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewUnknownResource("prod", "cache", "docker", "inspect", "timeout"))

	unknown := os.UnknownResources()
	if len(unknown) != 1 {
		t.Fatalf("expected 1 unknown, got %d", len(unknown))
	}
	if unknown[0].Error != "timeout" {
		t.Errorf("expected timeout error, got %s", unknown[0].Error)
	}
}

func TestObservedState_Orphans(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	web := NewFoundResource("prod", "web", "docker", "c1", "inspect")
	web.Declared = true
	legacy := NewFoundResource("prod", "legacy", "docker", "c2", "inspect")
	legacy.Declared = false

	os.AddResource(web)
	os.AddResource(legacy)

	orphans := os.Orphans()
	if len(orphans) != 1 {
		t.Fatalf("expected 1 orphan, got %d", len(orphans))
	}
	if orphans[0].ID.Name != "legacy" {
		t.Errorf("expected legacy, got %s", orphans[0].ID.Name)
	}
}

func TestObservedState_CorrelateWithDesired(t *testing.T) {
	desired := &DesiredState{
		ClusterName: "prod",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "prod", Name: "web"}},
			{ID: ResourceID{Cluster: "prod", Name: "api"}},
			{ID: ResourceID{Cluster: "prod", Name: "db"}},
		},
	}

	os := NewObservedState("prod", "inspect")
	os.AddResource(NewFoundResource("prod", "web", "docker", "c1", "inspect"))
	os.AddResource(NewFoundResource("prod", "legacy", "docker", "c2", "inspect"))

	os.CorrelateWithDesired(desired)

	m := os.ResourceMap()

	// web: found + declared
	if !m["web"].Declared {
		t.Error("web should be declared")
	}
	// legacy: found + undeclared (orphan)
	if m["legacy"].Declared {
		t.Error("legacy should not be declared")
	}
	if !m["legacy"].IsOrphan() {
		t.Error("legacy should be orphan")
	}
	// api: not observed → added as not_found
	if m["api"] == nil {
		t.Fatal("api should be added as not_found")
	}
	if m["api"].Status != ObsNotFound {
		t.Errorf("api should be not_found, got %s", m["api"].Status)
	}
	if !m["api"].Declared {
		t.Error("api should be declared")
	}
	// db: not observed → added as not_found
	if m["db"] == nil {
		t.Fatal("db should be added as not_found")
	}
}

func TestObservedState_CorrelateWithDesired_Sorted(t *testing.T) {
	desired := &DesiredState{
		ClusterName: "prod",
		Resources: []DesiredResource{
			{ID: ResourceID{Cluster: "prod", Name: "z-last"}},
			{ID: ResourceID{Cluster: "prod", Name: "a-first"}},
		},
	}

	os := NewObservedState("prod", "inspect")
	os.CorrelateWithDesired(desired)

	if len(os.Resources) != 2 {
		t.Fatalf("expected 2, got %d", len(os.Resources))
	}
	if os.Resources[0].ID.Name != "a-first" {
		t.Errorf("expected a-first first, got %s", os.Resources[0].ID.Name)
	}
}

func TestNewUnknownResource_PreservesError(t *testing.T) {
	r := NewUnknownResource("prod", "web", "docker", "inspect", "connection refused")
	if r.Status != ObsUnknown {
		t.Errorf("expected unknown, got %s", r.Status)
	}
	if r.Error != "connection refused" {
		t.Errorf("expected error message, got %s", r.Error)
	}
	if r.IsPresent() {
		t.Error("unknown should not be present")
	}
}

func TestObservedState_SetError(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	os.SetError("docker daemon unavailable")
	if os.Error != "docker daemon unavailable" {
		t.Errorf("expected error, got %s", os.Error)
	}
}

func TestObservedResource_Attrs(t *testing.T) {
	r := NewFoundResource("prod", "web", "docker", "abc123", "inspect")
	r.Attrs = map[string]string{
		"image":  "nginx:latest",
		"status": "running",
	}
	if r.Attrs["image"] != "nginx:latest" {
		t.Error("attrs should be preserved")
	}
}

func TestObservedResource_Health(t *testing.T) {
	r := NewFoundResource("prod", "web", "docker", "abc123", "inspect")
	if r.Health != HealthUnknown {
		t.Errorf("default health should be unknown, got %s", r.Health)
	}
	r.Health = HealthHealthy
	if r.Health != HealthHealthy {
		t.Error("health should be settable")
	}
}

func TestObservedState_JSONRoundTrip(t *testing.T) {
	os := NewObservedState("prod", "inspect")
	r := NewFoundResource("prod", "web", "docker", "c1", "inspect")
	r.Health = HealthHealthy
	r.Attrs = map[string]string{"image": "nginx:latest"}
	os.AddResource(r)
	os.AddResource(NewNotFoundResource("prod", "db", "docker", "inspect"))
	os.AddResource(NewUnknownResource("prod", "cache", "docker", "inspect", "timeout"))

	data, err := os.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	restored, err := UnmarshalObservedState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.ClusterName != "prod" {
		t.Errorf("expected prod, got %s", restored.ClusterName)
	}
	if len(restored.Resources) != 3 {
		t.Fatalf("expected 3, got %d", len(restored.Resources))
	}

	m := restored.ResourceMap()
	if m["web"].Health != HealthHealthy {
		t.Error("health should survive round-trip")
	}
	if m["web"].Attrs["image"] != "nginx:latest" {
		t.Error("attrs should survive round-trip")
	}
	if m["db"].Status != ObsNotFound {
		t.Error("not_found should survive round-trip")
	}
	if m["cache"].Status != ObsUnknown {
		t.Error("unknown should survive round-trip")
	}
	if m["cache"].Error != "timeout" {
		t.Error("error should survive round-trip")
	}
}

func TestObservedState_EmptyCluster(t *testing.T) {
	os := NewObservedState("empty", "inspect")
	if len(os.PresentResources()) != 0 {
		t.Error("empty cluster should have no present resources")
	}
	if len(os.UnknownResources()) != 0 {
		t.Error("empty cluster should have no unknown resources")
	}
	if len(os.Orphans()) != 0 {
		t.Error("empty cluster should have no orphans")
	}
}

func TestObservedResource_ObservationTimestamp(t *testing.T) {
	before := time.Now().UTC()
	r := NewFoundResource("prod", "web", "docker", "c1", "inspect")
	after := time.Now().UTC()

	if r.ObservedAt.Before(before) || r.ObservedAt.After(after) {
		t.Error("ObservedAt should be between before and after")
	}
}

func TestProviderErrorNotDeletion(t *testing.T) {
	r := NewUnknownResource("prod", "web", "docker", "inspect", "connection refused")
	if r.Status == ObsNotFound {
		t.Error("provider error must not be treated as not_found")
	}
	if r.IsPresent() {
		t.Error("unknown is not present")
	}
}
