package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestResourceState_RecordOperationFencedRejectsZeroToken(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "api"}, "docker", "", "rev-1")
	before := *rs
	if err := rs.RecordOperationFenced(OperationRef{OperationID: "op-zero", Type: OpTypeApply}); err == nil {
		t.Fatal("zero fencing token accepted")
	}
	if rs.LastOperation != nil || !rs.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("zero-token rejection mutated resource: %#v", rs.LastOperation)
	}
}

func TestResourceState_RejectsStaleWorkerGeneration(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "api"}, "docker", "", "rev-1")
	ref := OperationRef{
		OperationID: "op-new", Type: OpTypeApply, Revision: "rev-2", FencingToken: 5,
		CoordinatorID: "leader-a", CoordinatorInstance: "coord-a", Timestamp: time.Now().UTC(),
	}
	if err := rs.RecordOperationFenced(ref); err != nil {
		t.Fatalf("new generation rejected: %v", err)
	}
	stale := ref
	stale.OperationID = "op-old"
	stale.FencingToken = 4
	stale.Revision = "rev-1"
	if err := rs.RecordOperationFenced(stale); err == nil {
		t.Fatal("stale generation overwrote newer resource metadata")
	}
	if rs.LastOperation.OperationID != "op-new" || rs.LastOperation.FencingToken != 5 || rs.LastOperation.Revision != "rev-2" {
		t.Fatalf("stale write mutated resource metadata: %#v", rs.LastOperation)
	}
}

func TestResourceState_NewerGenerationNotOverwrittenByStaleResult(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "api"}, "docker", "", "rev-1")
	if err := rs.RecordOperationFenced(OperationRef{OperationID: "op-1", Type: OpTypeApply, FencingToken: 1, Timestamp: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := rs.RecordOperationFenced(OperationRef{OperationID: "op-2", Type: OpTypeApply, FencingToken: 2, Timestamp: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := rs.RecordOperationFenced(OperationRef{OperationID: "op-3", Type: OpTypeApply, FencingToken: 1, Timestamp: time.Now().UTC()}); err == nil {
		t.Fatal("stale result overwrote newer generation")
	}
	if rs.LastOperation.OperationID != "op-2" {
		t.Fatalf("last operation = %s, want op-2", rs.LastOperation.OperationID)
	}
}

func TestResourceState_RecordOperationFencedPersistsMetadata(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "api"}, "docker", "", "rev-1")
	ref := OperationRef{
		OperationID: "op-a", Type: OpTypeApply, Revision: "rev-2", FencingToken: 9,
		CoordinatorID: "leader-a", CoordinatorInstance: "coord-a", Timestamp: time.Unix(123, 0).UTC(),
	}
	if err := rs.RecordOperationFenced(ref); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rs)
	if err != nil {
		t.Fatal(err)
	}
	var restored ResourceState
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	got := restored.LastOperation
	if got == nil || got.FencingToken != 9 || got.CoordinatorID != "leader-a" || got.CoordinatorInstance != "coord-a" {
		t.Fatalf("fenced metadata did not round trip: %#v", got)
	}
}

func TestResourceState_LegacyOperationRefStillLoads(t *testing.T) {
	data := []byte(`{"id":{"cluster":"prod","name":"api"},"provider":"docker","status":"active","managed":true,"last_operation":{"operation_id":"legacy-op","type":"apply","revision":"rev-1","timestamp":"2026-01-01T00:00:00Z"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`)
	var rs ResourceState
	if err := json.Unmarshal(data, &rs); err != nil {
		t.Fatalf("legacy operation ref did not load: %v", err)
	}
	if rs.LastOperation == nil || rs.LastOperation.OperationID != "legacy-op" || rs.LastOperation.FencingToken != 0 {
		t.Fatalf("legacy operation ref = %#v", rs.LastOperation)
	}
}
