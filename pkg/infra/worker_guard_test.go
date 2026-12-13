package infra

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestWorkerGuard_AcceptValidToken(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 5}
	if err := g.ValidateRequest(req); err != nil {
		t.Errorf("valid token should be accepted: %v", err)
	}
}

func TestWorkerGuard_RejectStaleToken(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 3}
	if err := g.ValidateRequest(req); err != ErrStaleToken {
		t.Errorf("expected ErrStaleToken, got %v", err)
	}
}

func TestWorkerGuard_RejectNoCoordinator(t *testing.T) {
	g := NewWorkerGuard()

	req := &TaskRequest{TaskID: "t1", FencingToken: 1}
	if err := g.ValidateRequest(req); err != ErrNoCoordinator {
		t.Errorf("expected ErrNoCoordinator, got %v", err)
	}
}

func TestWorkerGuard_NewGenerationCancelsInFlight(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 5}
	ctx, err := g.AcquireTask(context.Background(), req)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}

	if g.ActiveTaskCount() != 1 {
		t.Fatalf("expected 1 active task, got %d", g.ActiveTaskCount())
	}

	// New coordinator generation
	g.SetCoordinator("leader-2", 10)

	select {
	case <-ctx.Done():
		// expected — task cancelled by generation change
	default:
		t.Error("task context should be cancelled after generation change")
	}

	if g.ActiveTaskCount() != 0 {
		t.Errorf("expected 0 active tasks after generation change, got %d", g.ActiveTaskCount())
	}
}

func TestWorkerGuard_StaleResultRejected(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)
	g.SetCoordinator("leader-2", 10)

	result := &TaskResult{TaskID: "t1", FencingToken: 5}
	if err := g.ValidateResult(result); err != ErrStaleToken {
		t.Errorf("expected ErrStaleToken for stale result, got %v", err)
	}

	result.FencingToken = 10
	if err := g.ValidateResult(result); err != nil {
		t.Errorf("current token result should be accepted: %v", err)
	}
}

func TestWorkerGuard_CoordinatorLossDetected(t *testing.T) {
	g := NewWorkerGuard(WithHeartbeatTimeout(50 * time.Millisecond))
	g.SetCoordinator("leader-1", 5)

	if !g.IsCoordinatorAlive() {
		t.Error("coordinator should be alive immediately after set")
	}

	time.Sleep(100 * time.Millisecond)

	if g.IsCoordinatorAlive() {
		t.Error("coordinator should be detected as lost after timeout")
	}
}

func TestWorkerGuard_HeartbeatKeepsAlive(t *testing.T) {
	g := NewWorkerGuard(WithHeartbeatTimeout(100 * time.Millisecond))
	g.SetCoordinator("leader-1", 5)

	time.Sleep(50 * time.Millisecond)
	g.RecordHeartbeat()
	time.Sleep(50 * time.Millisecond)

	if !g.IsCoordinatorAlive() {
		t.Error("coordinator should still be alive after heartbeat")
	}
}

func TestWorkerGuard_CheckHealthCancelsOnTimeout(t *testing.T) {
	g := NewWorkerGuard(WithHeartbeatTimeout(50 * time.Millisecond))
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 5}
	ctx, _ := g.AcquireTask(context.Background(), req)

	time.Sleep(100 * time.Millisecond)

	healthy := g.CheckCoordinatorHealth()
	if healthy {
		t.Error("should not be healthy after timeout")
	}

	select {
	case <-ctx.Done():
		// expected
	default:
		t.Error("tasks should be cancelled on health check failure")
	}
}

func TestWorkerGuard_ReleaseTask(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 5}
	g.AcquireTask(context.Background(), req)

	if g.ActiveTaskCount() != 1 {
		t.Fatalf("expected 1 active, got %d", g.ActiveTaskCount())
	}

	g.ReleaseTask("t1")
	if g.ActiveTaskCount() != 0 {
		t.Errorf("expected 0 active after release, got %d", g.ActiveTaskCount())
	}
}

func TestWorkerGuard_AcquireRejectsStaleToken(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 3}
	_, err := g.AcquireTask(context.Background(), req)
	if err != ErrStaleToken {
		t.Errorf("expected ErrStaleToken, got %v", err)
	}
}

func TestWorkerGuard_SetCoordinatorRejectsStaleToken(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 10)

	err := g.SetCoordinator("leader-old", 5)
	if err != ErrStaleToken {
		t.Errorf("expected ErrStaleToken, got %v", err)
	}

	id, token := g.CurrentGeneration()
	if id != "leader-1" || token != 10 {
		t.Errorf("generation should not change: got %s/%d", id, token)
	}
}

func TestWorkerGuard_SameTokenNoCancel(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	req := &TaskRequest{TaskID: "t1", FencingToken: 5}
	ctx, _ := g.AcquireTask(context.Background(), req)

	// Same token, same coordinator (e.g., heartbeat re-registration)
	g.SetCoordinator("leader-1", 5)

	select {
	case <-ctx.Done():
		t.Error("same-token set should not cancel in-flight tasks")
	default:
		// expected
	}

	if g.ActiveTaskCount() != 1 {
		t.Errorf("expected 1 active task, got %d", g.ActiveTaskCount())
	}
}

func TestWorkerGuard_CancelAll(t *testing.T) {
	g := NewWorkerGuard()
	g.SetCoordinator("leader-1", 5)

	for i := 0; i < 3; i++ {
		req := &TaskRequest{TaskID: fmt.Sprintf("t%d", i), FencingToken: 5}
		g.AcquireTask(context.Background(), req)
	}

	if g.ActiveTaskCount() != 3 {
		t.Fatalf("expected 3 active, got %d", g.ActiveTaskCount())
	}

	g.CancelAll()
	if g.ActiveTaskCount() != 0 {
		t.Errorf("expected 0 after cancel all, got %d", g.ActiveTaskCount())
	}
}
