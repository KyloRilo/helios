package infra

import (
	"context"
	"testing"
	"time"
)

func TestNewMetrics(t *testing.T) {
	m := NewMetrics()
	if m == nil {
		t.Fatal("NewMetrics returned nil")
	}
	if m.opCount == nil {
		t.Error("opCount instrument not initialized")
	}
	if m.opDuration == nil {
		t.Error("opDuration instrument not initialized")
	}
	if m.reconcileCount == nil {
		t.Error("reconcileCount instrument not initialized")
	}
	if m.tracer == nil {
		t.Error("tracer not initialized")
	}
}

func TestMetrics_NilSafe(t *testing.T) {
	var m *Metrics
	ctx := context.Background()

	// All methods should be safe with nil receiver.
	m.RecordOperationEnd(ctx, "test", "apply", "succeeded", time.Second)
	m.RecordReconcile(ctx, "test", time.Second, "converged", nil)
	m.RecordQueuedOp(ctx, "test")
	m.RecordDequeuedOp(ctx, "test")

	ctx2, span := m.RecordOperationStart(ctx, "test", "apply", "op-1", "rev1")
	if ctx2 == nil {
		t.Error("nil metrics RecordOperationStart returned nil context")
	}
	span.End()

	ctx3, span2 := m.StartTaskSpan(ctx, "task-1", "api", "create")
	if ctx3 == nil {
		t.Error("nil metrics StartTaskSpan returned nil context")
	}
	span2.End()
}

func TestMetrics_RecordOperationLifecycle(t *testing.T) {
	m := NewMetrics()
	ctx := context.Background()

	ctx, span := m.RecordOperationStart(ctx, "test", "apply", "op-1", "rev1")
	if span == nil {
		t.Fatal("span should not be nil")
	}
	span.End()

	m.RecordOperationEnd(ctx, "test", "apply", "succeeded", 5*time.Second)
}

func TestMetrics_RecordReconcile(t *testing.T) {
	m := NewMetrics()
	ctx := context.Background()
	m.RecordReconcile(ctx, "test", 100*time.Millisecond, "converged", nil)
}

func TestMetrics_RecordReconcileWithError(t *testing.T) {
	m := NewMetrics()
	ctx := context.Background()
	m.RecordReconcile(ctx, "test", 100*time.Millisecond, "unknown", context.DeadlineExceeded)
}

func TestMetrics_QueuedOps(t *testing.T) {
	m := NewMetrics()
	ctx := context.Background()
	m.RecordQueuedOp(ctx, "test")
	m.RecordQueuedOp(ctx, "test")
	m.RecordDequeuedOp(ctx, "test")
}

func TestMetrics_TaskSpan(t *testing.T) {
	m := NewMetrics()
	ctx := context.Background()
	ctx, span := m.StartTaskSpan(ctx, "task-1", "api", "create")
	if span == nil {
		t.Fatal("task span should not be nil")
	}
	span.End()
	_ = ctx
}
