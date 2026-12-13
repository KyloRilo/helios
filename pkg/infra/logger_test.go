package infra

import (
	"fmt"
	"testing"
	"time"
)

func TestOpLogger_Prefix(t *testing.T) {
	l := &OpLogger{
		OperationID: "op-123",
		ClusterName: "test-cluster",
		Revision:    "rev-abc",
	}
	p := l.prefix()
	if p != "op=op-123 cluster=test-cluster rev=rev-abc" {
		t.Errorf("unexpected prefix: %s", p)
	}
}

func TestOpLogger_AllMethods(t *testing.T) {
	l := &OpLogger{
		OperationID: "op-1",
		ClusterName: "test",
		Revision:    "rev1",
	}

	// These should not panic.
	l.OpStart("apply")
	l.OpEnd("apply", "succeeded", 5*time.Second)
	l.OpError("apply", fmt.Errorf("something failed"))
	l.TaskStart("task-1", "api", "create")
	l.TaskEnd("task-1", "api", "create", "succeeded", 2*time.Second)
	l.TaskError("task-1", "api", "create", fmt.Errorf("image pull failed"))
	l.ReconcileStart()
	l.ReconcileEnd("converged", 100*time.Millisecond, nil)
	l.ReconcileEnd("unknown", 100*time.Millisecond, fmt.Errorf("provider timeout"))
}
