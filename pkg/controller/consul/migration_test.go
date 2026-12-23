package consul

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestMapLegacyStatus(t *testing.T) {
	tests := []struct {
		legacy string
		want   model.ResourceStatus
	}{
		{"CREATED", model.ResStatusCreating},
		{"UP", model.ResStatusActive},
		{"DOWN", model.ResStatusUnknown},
		{"DESTROYED", model.ResStatusDestroyed},
		{"ERROR", model.ResStatusFailed},
		{"INIT", model.ResStatusPending},
		{"READY", model.ResStatusPending},
		{"UPDATING", model.ResStatusUpdating},
		{"", model.ResStatusUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.legacy, func(t *testing.T) {
			got := mapLegacyStatus(tt.legacy)
			if got != tt.want {
				t.Errorf("mapLegacyStatus(%q) = %s, want %s", tt.legacy, got, tt.want)
			}
		})
	}
}

func TestIsValidLegacyStatus(t *testing.T) {
	valid := []string{
		"INIT", "READY", "CREATED", "UPDATING", "UP", "DOWN", "DESTROYED", "ERROR", "",
	}
	for _, s := range valid {
		if !isValidLegacyStatus(s) {
			t.Errorf("expected %q to be valid", s)
		}
	}

	invalid := []string{"BOGUS", "running", "stopped", "unknown"}
	for _, s := range invalid {
		if isValidLegacyStatus(s) {
			t.Errorf("expected %q to be invalid", s)
		}
	}
}

func TestValidateRecord_DesiredState(t *testing.T) {
	ds := &model.DesiredState{
		SchemaVersion: 1,
		ClusterName:   "prod",
		Revision:      "rev1",
	}
	data, _ := ds.Marshal()

	typeName, errs := ValidateRecord("helios/clusters/prod/desired/current", data)
	if typeName != "DesiredState" {
		t.Errorf("expected DesiredState, got %s", typeName)
	}
	if len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestValidateRecord_DesiredState_EmptyCluster(t *testing.T) {
	ds := &model.DesiredState{
		SchemaVersion: 1,
		ClusterName:   "",
	}
	data, _ := ds.Marshal()

	typeName, errs := ValidateRecord("test", data)
	if typeName != "DesiredState" {
		t.Errorf("expected DesiredState, got %s", typeName)
	}
	if len(errs) != 1 {
		t.Errorf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestValidateRecord_ClusterResourceState(t *testing.T) {
	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		UpdatedAt:   time.Now(),
	}
	data, _ := crs.Marshal()

	typeName, errs := ValidateRecord("helios/clusters/prod/resources/state", data)
	if typeName != "ClusterResourceState" {
		t.Errorf("expected ClusterResourceState, got %s", typeName)
	}
	if len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestValidateRecord_ResourceState(t *testing.T) {
	rs := model.ResourceState{
		ID:       model.ResourceID{Cluster: "prod", Name: "api"},
		Provider: "docker",
		Status:   model.ResStatusActive,
	}
	data, _ := json.Marshal(rs)

	typeName, errs := ValidateRecord("helios/clusters/prod/resources/items/api", data)
	if typeName != "ResourceState" {
		t.Errorf("expected ResourceState, got %s", typeName)
	}
	if len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestValidateRecord_LegacyClusterMeta(t *testing.T) {
	meta := ClusterMeta{
		Cluster:  "prod",
		Network:  "helios-net",
		Manifest: "/path/to/manifest.hcl",
	}
	data, _ := json.Marshal(meta)

	typeName, errs := ValidateRecord("helios/clusters/prod/state", data)
	if typeName != "ClusterMeta (legacy)" {
		t.Errorf("expected ClusterMeta (legacy), got %s", typeName)
	}
	if len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestValidateRecord_LegacyNodeState(t *testing.T) {
	ns := NodeState{
		Name:   "api",
		Id:     "container-123",
		Status: "UP",
	}
	data, _ := json.Marshal(ns)

	typeName, errs := ValidateRecord("helios/clusters/prod/nodes/api", data)
	if typeName != "NodeState (legacy)" {
		t.Errorf("expected NodeState (legacy), got %s", typeName)
	}
	if len(errs) > 0 {
		t.Errorf("unexpected errors: %v", errs)
	}
}

func TestValidateRecord_MalformedJSON(t *testing.T) {
	typeName, errs := ValidateRecord("test", []byte("not json"))
	if typeName != "unknown" {
		t.Errorf("expected unknown, got %s", typeName)
	}
	if len(errs) != 1 {
		t.Errorf("expected 1 error, got %d", len(errs))
	}
}

func TestValidateRecord_UnrecognizedFormat(t *testing.T) {
	data, _ := json.Marshal(map[string]string{"foo": "bar"})
	typeName, errs := ValidateRecord("test", data)
	if typeName != "unknown" {
		t.Errorf("expected unknown, got %s", typeName)
	}
	if len(errs) != 1 {
		t.Errorf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestSplitFirst(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"prod/state", []string{"prod", "state"}},
		{"prod", []string{"prod"}},
		{"prod/nodes/api", []string{"prod", "nodes/api"}},
	}
	for _, tt := range tests {
		got := splitFirst(tt.input, "/")
		if len(got) != len(tt.want) {
			t.Errorf("splitFirst(%q) = %v, want %v", tt.input, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("splitFirst(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
			}
		}
	}
}

// TestMigrationResult_NodeConversion verifies that legacy NodeState records
// are correctly converted to ResourceState entries.
func TestMigrationResult_NodeConversion(t *testing.T) {
	nodes := []NodeState{
		{Name: "api", Id: "container-abc", Status: "UP", DependsOn: []string{"db"}},
		{Name: "db", Id: "container-def", Status: "CREATED"},
		{Name: "cache", Id: "", Status: "ERROR"},
		{Name: "old", Id: "container-ghi", Status: "DESTROYED"},
	}

	now := time.Now().UTC()
	crs := &model.ClusterResourceState{
		ClusterID:   model.ClusterID("test"),
		ClusterName: "test",
		Resources:   make([]model.ResourceState, 0, len(nodes)),
		UpdatedAt:   now,
	}

	for _, n := range nodes {
		rs := model.ResourceState{
			ID:         model.ResourceID{Cluster: "test", Name: n.Name},
			Provider:   "docker",
			ProviderID: n.Id,
			Status:     mapLegacyStatus(n.Status),
			Managed:    true,
			DependsOn:  n.DependsOn,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if n.Id != "" {
			rs.LastObservation = &model.ObservationSnapshot{
				Status:     model.ObsFound,
				Health:     model.HealthUnknown,
				ObservedAt: now,
			}
		}
		crs.Resources = append(crs.Resources, rs)
	}

	if len(crs.Resources) != 4 {
		t.Fatalf("expected 4 resources, got %d", len(crs.Resources))
	}

	// api: UP → Active, has provider ID → has observation
	api := crs.ResourceByName("api")
	if api == nil {
		t.Fatal("api not found")
	}
	if api.Status != model.ResStatusActive {
		t.Errorf("api: expected active, got %s", api.Status)
	}
	if api.ProviderID != "container-abc" {
		t.Errorf("api: expected container-abc, got %s", api.ProviderID)
	}
	if api.LastObservation == nil {
		t.Error("api: expected observation")
	}
	if len(api.DependsOn) != 1 || api.DependsOn[0] != "db" {
		t.Errorf("api: expected depends_on [db], got %v", api.DependsOn)
	}

	// db: CREATED → Creating
	db := crs.ResourceByName("db")
	if db.Status != model.ResStatusCreating {
		t.Errorf("db: expected creating, got %s", db.Status)
	}

	// cache: ERROR → Failed, no provider ID → no observation
	cache := crs.ResourceByName("cache")
	if cache.Status != model.ResStatusFailed {
		t.Errorf("cache: expected failed, got %s", cache.Status)
	}
	if cache.LastObservation != nil {
		t.Error("cache: should not have observation (no provider ID)")
	}

	// old: DESTROYED → Destroyed
	old := crs.ResourceByName("old")
	if old.Status != model.ResStatusDestroyed {
		t.Errorf("old: expected destroyed, got %s", old.Status)
	}

	// Round-trip through marshal/unmarshal
	data, err := crs.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	restored, err := model.UnmarshalClusterResourceState(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(restored.Resources) != 4 {
		t.Fatalf("restored: expected 4, got %d", len(restored.Resources))
	}
	if restored.ClusterName != "test" {
		t.Errorf("restored: expected cluster test, got %s", restored.ClusterName)
	}
}

// TestMigration_AllStatusesMapped ensures every defined compute.Status maps
// to a valid ResourceStatus.
func TestMigration_AllStatusesMapped(t *testing.T) {
	statuses := []compute.Status{
		compute.Init, compute.Ready, compute.Created,
		compute.Updating, compute.Up, compute.Down,
		compute.Destroyed, compute.Error,
	}
	for _, s := range statuses {
		rs := mapLegacyStatus(string(s))
		if rs == "" {
			t.Errorf("status %s mapped to empty", s)
		}
	}
}

// TestMigration_MixedVersionDetection verifies we can tell old from new data.
func TestMigration_MixedVersionDetection(t *testing.T) {
	// Legacy meta
	legacyMeta, _ := json.Marshal(ClusterMeta{Cluster: "prod", Network: "net"})
	typeName, _ := ValidateRecord("state", legacyMeta)
	if typeName != "ClusterMeta (legacy)" {
		t.Errorf("expected legacy meta, got %s", typeName)
	}

	// New resource state
	newState := &model.ClusterResourceState{ClusterName: "prod", UpdatedAt: time.Now()}
	newData, _ := newState.Marshal()
	typeName, _ = ValidateRecord("resources/state", newData)
	if typeName != "ClusterResourceState" {
		t.Errorf("expected ClusterResourceState, got %s", typeName)
	}
}
