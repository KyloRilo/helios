package raft

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type failingUpdateCoordinator struct {
	*OperationCoordinator
	status model.TaskStatus
	err    error
}

func (c *failingUpdateCoordinator) UpdateTask(ctx context.Context, lease infra.OperationLease, taskID string, status model.TaskStatus, providerID, errMsg string) error {
	if status == c.status {
		return c.err
	}
	return c.OperationCoordinator.UpdateTask(ctx, lease, taskID, status, providerID, errMsg)
}

type failingCompleteCoordinator struct {
	*OperationCoordinator
	err error
}

func (c *failingCompleteCoordinator) Complete(ctx context.Context, lease infra.OperationLease, status model.OpStatus, errMsg string) error {
	return c.err
}

func TestOperationCoordinator_UpdateTaskPersistenceFailureReleasesOwnership(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	wrapped := &failingUpdateCoordinator{
		OperationCoordinator: coord,
		status:               model.TaskSucceeded,
		err:                  errors.New("injected progress persistence failure"),
	}
	provider := &durableTestProvider{
		create: func(context.Context, *compute.Node) (string, error) {
			return "id-web", nil
		},
	}

	_, _, err := newRealDurableExecutor(provider).ExecuteDurable(
		context.Background(), wrapped, durablePlan(durableAction("web")), durableState("web"), model.OpTypeApply,
	)
	if err == nil || !strings.Contains(err.Error(), "injected progress persistence failure") {
		t.Fatalf("error = %v, want injected persistence failure", err)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("progress persistence failure left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after progress failure: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}

func TestOperationCoordinator_CompletePersistenceFailureReleasesOwnership(t *testing.T) {
	coord, svc := newTestOperationCoordinator(t)
	wrapped := &failingCompleteCoordinator{
		OperationCoordinator: coord,
		err:                  errors.New("injected completion persistence failure"),
	}
	provider := &durableTestProvider{
		create: func(context.Context, *compute.Node) (string, error) {
			return "id-web", nil
		},
	}

	_, _, err := newRealDurableExecutor(provider).ExecuteDurable(
		context.Background(), wrapped, durablePlan(durableAction("web")), durableState("web"), model.OpTypeApply,
	)
	if err == nil || !strings.Contains(err.Error(), "injected completion persistence failure") {
		t.Fatalf("error = %v, want injected persistence failure", err)
	}
	if active := svc.FSM().GetActiveOp("prod"); active != nil {
		t.Fatalf("completion persistence failure left active ownership: %#v", active)
	}

	followUp, err := coord.Submit(context.Background(), model.NewOperation("prod", model.OpTypeApply, "rev2"))
	if err != nil {
		t.Fatalf("follow-up Submit after completion failure: %v", err)
	}
	if followUp.Existing {
		t.Fatal("follow-up submission must be new")
	}
	if active := svc.FSM().GetActiveOp("prod"); active == nil || active.OperationID != followUp.Operation.ID {
		t.Fatalf("follow-up did not acquire ownership: %#v", active)
	}
}
