package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestExecutor_ResourceWriteRejectsStaleFencingToken(t *testing.T) {
	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", "", "rev-1")
	if err := rs.RecordOperationFenced(model.OperationRef{
		OperationID: "op-new", Type: model.OpTypeApply, FencingToken: 5,
		CoordinatorID: "leader-a", CoordinatorInstance: "coord-a",
	}); err != nil {
		t.Fatal(err)
	}
	opCtx := &operationContext{
		id:                  "op-old",
		opType:              model.OpTypeApply,
		revision:            "rev-1",
		lease:               &OperationLease{ClusterName: "prod", OperationID: "op-old", FencingToken: 4},
		coordinatorID:       "leader-a",
		coordinatorInstance: "coord-a",
	}
	executor := &PlanExecutor{}
	err := executor.recordSuccessFenced(rs, InfraAction{ResourceName: "api"}, opCtx, nil)
	if err == nil {
		t.Fatal("stale executor write succeeded")
	}
	if rs.LastOperation.OperationID != "op-new" || rs.LastOperation.FencingToken != 5 {
		t.Fatalf("stale executor write mutated resource: %#v", rs.LastOperation)
	}
	if !opCtx.fencingRejected.Load() {
		t.Fatal("stale executor write did not latch fencing rejection")
	}
}
