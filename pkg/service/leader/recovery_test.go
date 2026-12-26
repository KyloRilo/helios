package leader

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
)

func TestRecoveryBarrier_RunsOnlyOnLeaderBeforeSpinUp(t *testing.T) {
	leader := stubLeader(t, genClusterConfig())
	electTestLeader(t, leader)

	var calls atomic.Int32
	leader.recoveryRunner = func(context.Context) error {
		calls.Add(1)
		if leader.healthMonitor != nil {
			t.Error("work started before recovery completed")
		}
		return nil
	}

	if err := leader.RecoverAndSpinUp(t.Context()); err != nil {
		t.Fatalf("RecoverAndSpinUp: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("recovery calls = %d, want 1", calls.Load())
	}
	if leader.healthMonitor == nil {
		t.Fatal("SpinUp did not run after successful recovery")
	}

	follower := stubLeader(t, genClusterConfig())
	follower.raft = heliosRaft.NewRaftServiceForTest()
	follower.recoveryRunner = func(context.Context) error {
		calls.Add(1)
		return nil
	}
	if err := follower.RecoverOperationOwnership(t.Context()); err != nil {
		t.Fatalf("follower recovery barrier: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("follower ran recovery writes; calls = %d", calls.Load())
	}
}

func TestRecoveryBarrier_FailurePreventsWorkResume(t *testing.T) {
	leader := stubLeader(t, genClusterConfig())
	electTestLeader(t, leader)

	leader.recoveryRunner = func(context.Context) error {
		return errors.New("recovery failed")
	}

	if err := leader.RecoverAndSpinUp(t.Context()); err == nil {
		t.Fatal("expected recovery failure")
	}
	if leader.healthMonitor != nil {
		t.Fatal("SpinUp ran after recovery failure")
	}
}

func TestRecoveryBarrier_Idempotent(t *testing.T) {
	leader := stubLeader(t, genClusterConfig())
	electTestLeader(t, leader)

	var calls atomic.Int32
	leader.recoveryRunner = func(context.Context) error {
		calls.Add(1)
		return nil
	}

	if err := leader.RecoverOperationOwnership(t.Context()); err != nil {
		t.Fatalf("first RecoverOperationOwnership: %v", err)
	}
	if err := leader.RecoverOperationOwnership(t.Context()); err != nil {
		t.Fatalf("second RecoverOperationOwnership: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("recovery calls = %d, want exactly 1", calls.Load())
	}
}
