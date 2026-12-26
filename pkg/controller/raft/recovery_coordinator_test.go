package raft

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

var (
	_ infra.OperationStore  = (*OperationCoordinator)(nil)
	_ infra.OperationWriter = (*OperationCoordinator)(nil)
)

func submittedRecoveryOperation(t *testing.T, coord *OperationCoordinator, cluster, revision string) infra.SubmittedOperation {
	t.Helper()
	op := model.NewOperation(cluster, model.OpTypeApply, revision)
	submitted, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return *submitted
}

func TestRecoveryStoreWriter_UsesFSMCommands(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.AddTasks(model.NewTask("", "web", "create"))
	submitted, err := coord.Submit(context.Background(), op)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if err := coord.Start(context.Background(), submitted.Lease); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := coord.Clear(context.Background(), submitted.Lease); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	if err := coord.UpdateOperationStatus(op.ID, model.OpInterrupted, "leader lost"); err != nil {
		t.Fatalf("UpdateOperationStatus without active lease: %v", err)
	}
	stored := svc.FSM().GetOperation(op.ID)
	if stored == nil || stored.Status != model.OpInterrupted {
		t.Fatalf("stored operation = %#v, want interrupted", stored)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("status update unexpectedly restored active ownership: %#v", active)
	}

	before := svc.FSM().CurrentFencingToken("prod")
	lease, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", op.ID)
	if err != nil {
		t.Fatalf("EstablishRecoveryGeneration: %v", err)
	}
	if lease.FencingToken <= before {
		t.Fatalf("generation = %d, want > %d", lease.FencingToken, before)
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != op.ID || active.FencingToken != lease.FencingToken {
		t.Fatalf("active after recovery generation = %#v", active)
	}

	if err := coord.ClearActiveOp("prod", op.ID, lease.FencingToken); err != nil {
		t.Fatalf("ClearActiveOp: %v", err)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("active op remained after clear: %#v", active)
	}
	if err := coord.ClearActiveOp("prod", op.ID, lease.FencingToken); err != nil {
		t.Fatalf("idempotent ClearActiveOp: %v", err)
	}
}

func TestRecoveryGeneration_AllocatesStrictlyNewGeneration(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
	oldToken := submitted.Lease.FencingToken

	first, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", submitted.Operation.ID)
	if err != nil {
		t.Fatalf("first EstablishRecoveryGeneration: %v", err)
	}
	if first.FencingToken <= oldToken {
		t.Fatalf("first recovery generation = %d, want > %d", first.FencingToken, oldToken)
	}
	if first.PreviousOperationID != submitted.Operation.ID || first.PreviousFencingToken != oldToken {
		t.Fatalf("previous owner = %s/%d, want %s/%d", first.PreviousOperationID, first.PreviousFencingToken, submitted.Operation.ID, oldToken)
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.FencingToken != first.FencingToken || active.OperationID != submitted.Operation.ID {
		t.Fatalf("active after first recovery generation = %#v", active)
	}
	if got := svc.FSM().GetOperation(submitted.Operation.ID); got == nil || got.FencingToken != first.FencingToken {
		t.Fatalf("operation generation = %#v, want %d", got, first.FencingToken)
	}

	second, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", submitted.Operation.ID)
	if err != nil {
		t.Fatalf("second EstablishRecoveryGeneration: %v", err)
	}
	if second.FencingToken <= first.FencingToken {
		t.Fatalf("second recovery generation = %d, want > %d", second.FencingToken, first.FencingToken)
	}
	if second.PreviousFencingToken != first.FencingToken {
		t.Fatalf("second previous token = %d, want %d", second.PreviousFencingToken, first.FencingToken)
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.FencingToken != second.FencingToken {
		t.Fatalf("active after second recovery generation = %#v", active)
	}
}

func TestRecoveryGeneration_WithoutOwnerAdvancesDurableGenerationOnly(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
	oldToken := submitted.Lease.FencingToken

	lease, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", "")
	if err != nil {
		t.Fatalf("EstablishRecoveryGeneration: %v", err)
	}
	if lease.FencingToken <= oldToken || lease.OperationID != "" {
		t.Fatalf("generation without owner = %#v", lease)
	}
	active := svc.FSM().GetActiveOp("prod")
	if active == nil || active.OperationID != submitted.Operation.ID || active.FencingToken != oldToken {
		t.Fatalf("generation-only command changed active ownership: %#v", active)
	}
}

func TestRecoveryGeneration_GuardedAgainstNewerOwner(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
	expected := &infra.ActiveOp{OperationID: submitted.Operation.ID, FencingToken: submitted.Lease.FencingToken}

	newer := model.NewOperation("prod", model.OpTypeApply, "rev2")
	createCmd, err := MakeCommand(CmdCreateOperation, CreateOperationPayload{Operation: *newer})
	if err != nil {
		t.Fatalf("MakeCommand: %v", err)
	}
	if err := svc.ApplyCommand(createCmd, coordinatorApplyTimeout); err != nil {
		t.Fatalf("Create newer operation: %v", err)
	}
	setActiveCmd, err := MakeCommand(CmdSetActiveOp, SetActiveOpPayload{
		ClusterName: "prod", OperationID: newer.ID, FencingToken: submitted.Lease.FencingToken + 1,
	})
	if err != nil {
		t.Fatalf("MakeCommand: %v", err)
	}
	if err := svc.ApplyCommand(setActiveCmd, coordinatorApplyTimeout); err != nil {
		t.Fatalf("install newer owner: %v", err)
	}

	_, err = coord.EstablishRecoveryGenerationGuarded(context.Background(), "prod", submitted.Operation.ID, expected, false)
	if !errors.Is(err, infra.ErrActiveOpMismatch) {
		t.Fatalf("guarded generation error = %v, want ErrActiveOpMismatch", err)
	}
	active := svc.FSM().GetActiveOp("prod")
	if active == nil || active.OperationID != newer.ID || active.FencingToken != submitted.Lease.FencingToken+1 {
		t.Fatalf("newer owner was overwritten: %#v", active)
	}
}

func TestRecoveryGeneration_InvalidOwnerLeavesStateUnchanged(t *testing.T) {
	t.Run("missing operation", func(t *testing.T) {
		coord, svc := newTestOperationCoordinator(t)
		submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
		beforeToken := svc.FSM().CurrentFencingToken("prod")
		beforeActive := svc.FSM().GetActiveOp("prod")
		beforeOp := svc.FSM().GetOperation(submitted.Operation.ID)
		if beforeActive == nil || beforeOp == nil {
			t.Fatalf("test setup missing state: active=%#v op=%#v", beforeActive, beforeOp)
		}

		_, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", "missing-op")
		if !errors.Is(err, infra.ErrOperationNotFound) {
			t.Fatalf("error = %v, want ErrOperationNotFound", err)
		}

		if got := svc.FSM().CurrentFencingToken("prod"); got != beforeToken {
			t.Fatalf("generation advanced on failed owner validation: got %d, want %d", got, beforeToken)
		}
		active := svc.FSM().GetActiveOp("prod")
		if active == nil || active.OperationID != beforeActive.OperationID || active.FencingToken != beforeActive.FencingToken {
			t.Fatalf("active owner changed on failed owner validation: %#v", active)
		}
		stored := svc.FSM().GetOperation(submitted.Operation.ID)
		if stored == nil || stored.FencingToken != beforeOp.FencingToken {
			t.Fatalf("operation changed on failed owner validation: %#v", stored)
		}
	})

	t.Run("wrong cluster", func(t *testing.T) {
		coord, svc := newTestOperationCoordinator(t)
		submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
		other := model.NewOperation("staging", model.OpTypeApply, "rev2")
		createCmd, err := MakeCommand(CmdCreateOperation, CreateOperationPayload{Operation: *other})
		if err != nil {
			t.Fatalf("MakeCommand: %v", err)
		}
		if err := svc.ApplyCommand(createCmd, coordinatorApplyTimeout); err != nil {
			t.Fatalf("create other-cluster operation: %v", err)
		}
		beforeToken := svc.FSM().CurrentFencingToken("prod")
		beforeActive := svc.FSM().GetActiveOp("prod")
		beforeOp := svc.FSM().GetOperation(submitted.Operation.ID)
		if beforeActive == nil || beforeOp == nil {
			t.Fatalf("test setup missing state: active=%#v op=%#v", beforeActive, beforeOp)
		}

		_, err = coord.EstablishRecoveryGeneration(context.Background(), "prod", other.ID)
		if !errors.Is(err, infra.ErrInvalidOperationLease) {
			t.Fatalf("error = %v, want ErrInvalidOperationLease", err)
		}

		if got := svc.FSM().CurrentFencingToken("prod"); got != beforeToken {
			t.Fatalf("generation advanced on failed owner validation: got %d, want %d", got, beforeToken)
		}
		active := svc.FSM().GetActiveOp("prod")
		if active == nil || active.OperationID != beforeActive.OperationID || active.FencingToken != beforeActive.FencingToken {
			t.Fatalf("active owner changed on failed owner validation: %#v", active)
		}
		stored := svc.FSM().GetOperation(submitted.Operation.ID)
		if stored == nil || stored.FencingToken != beforeOp.FencingToken {
			t.Fatalf("operation changed on failed owner validation: %#v", stored)
		}
		if storedOther := svc.FSM().GetOperation(other.ID); storedOther == nil || storedOther.FencingToken != 0 {
			t.Fatalf("other-cluster operation changed: %#v", storedOther)
		}
	})
}

func TestRecoveryStatusUpdate_DoesNotRequireOldActiveLease(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
	if err := coord.Start(context.Background(), submitted.Lease); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := coord.Clear(context.Background(), submitted.Lease); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	if err := coord.UpdateOperationStatus(submitted.Operation.ID, model.OpInterrupted, "recovery interrupted stale running operation"); err != nil {
		t.Fatalf("UpdateOperationStatus: %v", err)
	}
	stored := svc.FSM().GetOperation(submitted.Operation.ID)
	if stored == nil || stored.Status != model.OpInterrupted || stored.Error == "" {
		t.Fatalf("stored operation = %#v", stored)
	}

	if err := coord.UpdateOperationStatus(submitted.Operation.ID, model.OpSuperseded, "recovery superseded interrupted operation"); err != nil {
		t.Fatalf("second UpdateOperationStatus: %v", err)
	}
	if err := coord.UpdateOperationStatus(submitted.Operation.ID, model.OpRunning, "must be rejected"); !errors.Is(err, infra.ErrInvalidOperationLease) {
		t.Fatalf("invalid recovery transition error = %v, want ErrInvalidOperationLease", err)
	}
}

func TestRecoveryGeneration_SnapshotRoundTrip(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	submitted := submittedRecoveryOperation(t, coord, "prod", "rev1")
	lease, err := coord.EstablishRecoveryGeneration(context.Background(), "prod", submitted.Operation.ID)
	if err != nil {
		t.Fatalf("EstablishRecoveryGeneration: %v", err)
	}
	record := infra.RecoveryRecord{
		ClusterName:          "prod",
		PreviousOperationID:  submitted.Operation.ID,
		PreviousFencingToken: submitted.Lease.FencingToken,
		NewGeneration:        lease.FencingToken,
		RecoveredOperations: []infra.RecoveryOperationRecord{{
			OperationID:  submitted.Operation.ID,
			Action:       string(infra.RecoveryResume),
			Status:       string(model.OpAccepted),
			FencingToken: lease.FencingToken,
		}},
	}
	if err := coord.RecordRecovery(context.Background(), record); err != nil {
		t.Fatalf("RecordRecovery: %v", err)
	}

	snapshot, err := svc.FSM().Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := NewOperationFSM()
	sink := &recoverySnapshotSink{}
	if err := snapshot.Persist(sink); err != nil {
		t.Fatalf("Persist: %v", err)
	}
	if err := restored.Restore(sink.Reader()); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got := restored.CurrentFencingToken("prod"); got != lease.FencingToken {
		t.Fatalf("restored generation = %d, want %d", got, lease.FencingToken)
	}
	if active := restored.GetActiveOp("prod"); active == nil || active.OperationID != submitted.Operation.ID || active.FencingToken != lease.FencingToken {
		t.Fatalf("restored active = %#v", active)
	}
	history := restored.RecoveryHistory("prod")
	if len(history) != 1 {
		t.Fatalf("restored recovery history = %#v", history)
	}
	if history[0].NewGeneration != lease.FencingToken || len(history[0].RecoveredOperations) != 1 {
		t.Fatalf("restored recovery record = %#v", history[0])
	}
	if history[0].Timestamp.IsZero() {
		t.Fatal("recovery timestamp was not populated")
	}
}

type recoverySnapshotSink struct {
	data []byte
}

func (s *recoverySnapshotSink) Write(p []byte) (int, error) {
	s.data = append(s.data, p...)
	return len(p), nil
}
func (s *recoverySnapshotSink) Close() error { return nil }
func (s *recoverySnapshotSink) ID() string   { return "recovery-test" }
func (s *recoverySnapshotSink) Cancel() error {
	s.data = nil
	return nil
}
func (s *recoverySnapshotSink) Reader() io.ReadCloser {
	return io.NopCloser(bytes.NewReader(s.data))
}
