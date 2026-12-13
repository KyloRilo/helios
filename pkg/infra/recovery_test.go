package infra

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type mockOpStore struct {
	ops       []model.Operation
	activeOps map[string]*ActiveOp
	tokens    map[string]uint64
}

func (s *mockOpStore) NonTerminalOperations() []model.Operation { return s.ops }
func (s *mockOpStore) GetActiveOp(clusterName string) *ActiveOp {
	if s.activeOps == nil {
		return nil
	}
	return s.activeOps[clusterName]
}
func (s *mockOpStore) CurrentFencingToken(clusterName string) uint64 {
	if s.tokens == nil {
		return 0
	}
	return s.tokens[clusterName]
}

type mockOpWriter struct {
	updates    []opUpdate
	cleared    []opClear
	activated  []opActivate
}

type opUpdate struct {
	opID   string
	status model.OpStatus
	err    string
}
type opClear struct {
	cluster string
	opID    string
	token   uint64
}
type opActivate struct {
	cluster string
	opID    string
	token   uint64
}

func (w *mockOpWriter) UpdateOperationStatus(opID string, status model.OpStatus, errMsg string) error {
	w.updates = append(w.updates, opUpdate{opID, status, errMsg})
	return nil
}
func (w *mockOpWriter) ClearActiveOp(cluster, opID string, token uint64) error {
	w.cleared = append(w.cleared, opClear{cluster, opID, token})
	return nil
}
func (w *mockOpWriter) SetActiveOp(cluster, opID string, token uint64) error {
	w.activated = append(w.activated, opActivate{cluster, opID, token})
	return nil
}

func TestRecovery_NoPendingOps(t *testing.T) {
	store := &mockOpStore{}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 0 {
		t.Errorf("expected no decisions, got %d", len(result.Decisions))
	}
	if result.HasErrors() {
		t.Errorf("unexpected errors: %v", result.Errors)
	}
}

func TestRecovery_SupersedeOlderPending(t *testing.T) {
	now := time.Now().UTC()
	oldOp := model.NewOperation("prod", model.OpTypeApply, "rev1")
	oldOp.CreatedAt = now.Add(-10 * time.Minute)

	newOp := model.NewOperation("prod", model.OpTypeApply, "rev2")
	newOp.CreatedAt = now

	store := &mockOpStore{ops: []model.Operation{*oldOp, *newOp}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 2 {
		t.Fatalf("expected 2 decisions, got %d", len(result.Decisions))
	}

	// Both pending ops should be superseded (pending ops that never started)
	for _, d := range result.Decisions {
		if d.Action != RecoverySupersede {
			t.Errorf("op %s: expected supersede, got %s", d.OperationID, d.Action)
		}
	}

	if len(writer.updates) != 2 {
		t.Fatalf("expected 2 updates, got %d", len(writer.updates))
	}
	for _, u := range writer.updates {
		if u.status != model.OpSuperseded {
			t.Errorf("expected superseded status, got %s", u.status)
		}
	}
}

func TestRecovery_ResumeInterruptedOp(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	op.Transition(model.OpInterrupted)

	webTask := model.NewTask(op.ID, "web", "create")
	webTask.Transition(model.TaskDispatched)
	webTask.Transition(model.TaskRunning)
	webTask.Transition(model.TaskSucceeded)
	apiTask := model.NewTask(op.ID, "api", "create")
	// api task was pending when interrupted
	op.AddTasks(webTask, apiTask)

	store := &mockOpStore{ops: []model.Operation{*op}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 1 {
		t.Fatalf("expected 1 decision, got %d", len(result.Decisions))
	}

	d := result.Decisions[0]
	if d.Action != RecoveryResume {
		t.Errorf("expected resume, got %s (%s)", d.Action, d.Reason)
	}

	// Resume doesn't write status changes — that's the executor's job
	if len(writer.updates) != 0 {
		t.Errorf("resume should not write status updates, got %d", len(writer.updates))
	}
}

func TestRecovery_SupersedeInterruptedWhenNewerExists(t *testing.T) {
	now := time.Now().UTC()

	oldOp := model.NewOperation("prod", model.OpTypeApply, "rev1")
	oldOp.CreatedAt = now.Add(-10 * time.Minute)
	oldOp.Transition(model.OpAccepted)
	oldOp.Transition(model.OpRunning)
	oldOp.Transition(model.OpInterrupted)

	newOp := model.NewOperation("prod", model.OpTypeApply, "rev2")
	newOp.CreatedAt = now
	newOp.Transition(model.OpAccepted)
	newOp.Transition(model.OpRunning)
	newOp.Transition(model.OpInterrupted)

	store := &mockOpStore{ops: []model.Operation{*oldOp, *newOp}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	var oldDecision, newDecision *RecoveryDecision
	for i := range result.Decisions {
		if result.Decisions[i].OperationID == oldOp.ID {
			oldDecision = &result.Decisions[i]
		}
		if result.Decisions[i].OperationID == newOp.ID {
			newDecision = &result.Decisions[i]
		}
	}

	if oldDecision == nil || oldDecision.Action != RecoverySupersede {
		t.Error("old op should be superseded")
	}
	if newDecision == nil || newDecision.Action != RecoveryResume {
		t.Error("new op should be resumed")
	}
}

func TestRecovery_ClearsStaleActiveLock(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	op.Transition(model.OpInterrupted)

	newerOp := model.NewOperation("prod", model.OpTypeApply, "rev2")
	newerOp.CreatedAt = op.CreatedAt.Add(time.Minute)
	newerOp.Transition(model.OpAccepted)
	newerOp.Transition(model.OpRunning)
	newerOp.Transition(model.OpInterrupted)

	store := &mockOpStore{
		ops: []model.Operation{*op, *newerOp},
		activeOps: map[string]*ActiveOp{
			"prod": {OperationID: op.ID, FencingToken: 5},
		},
	}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	recovery.Recover(context.Background())

	// The old op held the active lock and was superseded — lock should be cleared
	if len(writer.cleared) != 1 {
		t.Fatalf("expected 1 lock clear, got %d", len(writer.cleared))
	}
	if writer.cleared[0].opID != op.ID {
		t.Errorf("expected clear for old op %s, got %s", op.ID, writer.cleared[0].opID)
	}
	if writer.cleared[0].token != 5 {
		t.Errorf("expected fencing token 5, got %d", writer.cleared[0].token)
	}
}

func TestRecovery_UncertainTaskNeedsIntervention(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)

	// Task was running when leader died — uncertain outcome
	task := model.NewTask(op.ID, "web", "create")
	task.Transition(model.TaskDispatched)
	task.Transition(model.TaskRunning)
	op.AddTasks(task)

	// Provider returns unknown for the resource
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	// Override Inspect to return error (which observer records as unknown)
	prov2 := &errorInspectProvider{
		execProvider: *prov,
	}
	rc := newExecRC(prov2)
	observer := NewClusterObserver(rc)

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "container-1"

	stateLoader := &mockStateLoader{
		states: map[string]*model.ClusterResourceState{
			"prod": {ClusterName: "prod", Resources: []model.ResourceState{*rs}},
		},
	}

	store := &mockOpStore{ops: []model.Operation{*op}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, stateLoader,
		WithRecoveryObserver(observer))

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 1 {
		t.Fatalf("expected 1 decision, got %d", len(result.Decisions))
	}

	d := result.Decisions[0]
	if d.Action != RecoveryIntervene {
		t.Errorf("expected needs_intervention, got %s (%s)", d.Action, d.Reason)
	}

	// Should update operation status
	if len(writer.updates) != 1 {
		t.Fatalf("expected 1 update, got %d", len(writer.updates))
	}
	if writer.updates[0].status != model.OpNeedsIntervention {
		t.Errorf("expected needs_intervention status, got %s", writer.updates[0].status)
	}
}

type errorInspectProvider struct {
	execProvider
}

func (p *errorInspectProvider) Inspect(_ context.Context, _ *compute.Node) (*model.ObservedResource, error) {
	return nil, fmt.Errorf("connection refused")
}

type mockStateLoader struct {
	states map[string]*model.ClusterResourceState
}

func (l *mockStateLoader) SaveResourceState(_ *model.ClusterResourceState) error { return nil }
func (l *mockStateLoader) LoadResourceState(name string) (*model.ClusterResourceState, error) {
	s := l.states[name]
	if s == nil {
		return nil, fmt.Errorf("not found")
	}
	return s, nil
}
func (l *mockStateLoader) SaveSingleResourceState(_ string, _ *model.ResourceState) error {
	return nil
}
func (l *mockStateLoader) DeleteResourceState(_ string) error { return nil }

func TestRecovery_RunningOpResumedWhenProviderConfirms(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)

	task := model.NewTask(op.ID, "web", "create")
	task.Transition(model.TaskDispatched)
	task.Transition(model.TaskRunning)
	op.AddTasks(task)

	// Provider confirms resource exists
	prov := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}
	rc := newExecRC(prov)
	observer := NewClusterObserver(rc)

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "container-1"

	stateLoader := &mockStateLoader{
		states: map[string]*model.ClusterResourceState{
			"prod": {ClusterName: "prod", Resources: []model.ResourceState{*rs}},
		},
	}

	store := &mockOpStore{ops: []model.Operation{*op}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, stateLoader,
		WithRecoveryObserver(observer))

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 1 {
		t.Fatalf("expected 1 decision, got %d", len(result.Decisions))
	}

	d := result.Decisions[0]
	if d.Action != RecoveryResume {
		t.Errorf("expected resume after provider confirms, got %s", d.Action)
	}
}

func TestRecovery_FailedOpResumed(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.Transition(model.OpAccepted)
	op.Transition(model.OpRunning)
	op.Transition(model.OpFailed)

	store := &mockOpStore{ops: []model.Operation{*op}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	d := result.Decisions[0]
	if d.Action != RecoveryResume {
		t.Errorf("expected resume for failed op, got %s", d.Action)
	}
}

func TestRecovery_MultiClusterIndependent(t *testing.T) {
	prodOp := model.NewOperation("prod", model.OpTypeApply, "rev1")
	prodOp.Transition(model.OpAccepted)
	prodOp.Transition(model.OpRunning)
	prodOp.Transition(model.OpInterrupted)

	stagingOp := model.NewOperation("staging", model.OpTypeApply, "rev1")
	// staging op is pending

	store := &mockOpStore{ops: []model.Operation{*prodOp, *stagingOp}}
	writer := &mockOpWriter{}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if len(result.Decisions) != 2 {
		t.Fatalf("expected 2 decisions, got %d", len(result.Decisions))
	}

	decisions := make(map[string]RecoveryAction)
	for _, d := range result.Decisions {
		decisions[d.ClusterName] = d.Action
	}

	if decisions["prod"] != RecoveryResume {
		t.Errorf("prod: expected resume, got %s", decisions["prod"])
	}
	if decisions["staging"] != RecoverySupersede {
		t.Errorf("staging: expected supersede (pending, never ran), got %s", decisions["staging"])
	}
}
