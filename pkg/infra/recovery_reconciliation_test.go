package infra

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

type recordingRecoveryStore struct {
	ops             []model.Operation
	all             map[string]model.Operation
	active          map[string]*ActiveOp
	tokens          map[string]uint64
	clusters        []string
	getActiveOpFunc func(cluster string) *ActiveOp
}

func newRecordingRecoveryStore(ops ...model.Operation) *recordingRecoveryStore {
	s := &recordingRecoveryStore{
		ops:    append([]model.Operation(nil), ops...),
		all:    make(map[string]model.Operation),
		active: make(map[string]*ActiveOp),
		tokens: make(map[string]uint64),
	}
	for _, op := range ops {
		s.all[op.ID] = op
		s.tokens[op.ClusterName] = op.FencingToken
	}
	return s
}

func (s *recordingRecoveryStore) NonTerminalOperations() []model.Operation {
	return append([]model.Operation(nil), s.ops...)
}

func (s *recordingRecoveryStore) GetActiveOp(clusterName string) *ActiveOp {
	if s.getActiveOpFunc != nil {
		return s.getActiveOpFunc(clusterName)
	}
	active := s.active[clusterName]
	if active == nil {
		return nil
	}
	clone := *active
	return &clone
}

func (s *recordingRecoveryStore) CurrentFencingToken(clusterName string) uint64 {
	return s.tokens[clusterName]
}

func (s *recordingRecoveryStore) GetOperation(operationID string) *model.Operation {
	op, ok := s.all[operationID]
	if !ok {
		return nil
	}
	return op.Clone()
}

func (s *recordingRecoveryStore) ActiveOperations() []ActiveOp {
	clusters := make([]string, 0, len(s.active))
	for cluster := range s.active {
		clusters = append(clusters, cluster)
	}
	sort.Strings(clusters)
	out := make([]ActiveOp, 0, len(clusters))
	for _, cluster := range clusters {
		active := s.active[cluster]
		out = append(out, ActiveOp{
			ClusterName:  cluster,
			OperationID:  active.OperationID,
			FencingToken: active.FencingToken,
		})
	}
	return out
}

type recordedRecoveryUpdate struct {
	opID   string
	from   model.OpStatus
	to     model.OpStatus
	errMsg string
}

type recordingRecoveryWriter struct {
	statuses map[string]model.OpStatus
	active   map[string]*ActiveOp
	store    *recordingRecoveryStore

	updates          []recordedRecoveryUpdate
	cleared          []opClear
	generationSeen   []string
	recoveryRecords  []model.RecoveryRecord
	failUpdates      map[string]error
	beforeUpdate     func(opID string, status model.OpStatus)
	failGeneration   error
	beforeGeneration func()
	enforceActive    bool
}

func newRecordingRecoveryWriter(ops ...model.Operation) *recordingRecoveryWriter {
	w := &recordingRecoveryWriter{
		statuses:    make(map[string]model.OpStatus),
		active:      make(map[string]*ActiveOp),
		failUpdates: make(map[string]error),
	}
	for _, op := range ops {
		w.statuses[op.ID] = op.Status
	}
	return w
}

func newLinkedRecordingRecoveryWriter(store *recordingRecoveryStore, ops ...model.Operation) *recordingRecoveryWriter {
	w := newRecordingRecoveryWriter(ops...)
	w.store = store
	return w
}

func (w *recordingRecoveryWriter) UpdateOperationStatus(opID string, status model.OpStatus, errMsg string) error {
	from := w.statuses[opID]
	if w.beforeUpdate != nil {
		w.beforeUpdate(opID, status)
	}
	if err := w.failUpdates[opID]; err != nil {
		return err
	}
	if !model.ValidOpTransition(from, status) {
		return fmt.Errorf("invalid operation transition: %s -> %s", from, status)
	}
	w.updates = append(w.updates, recordedRecoveryUpdate{opID: opID, from: from, to: status, errMsg: errMsg})
	w.statuses[opID] = status
	if w.store != nil {
		op := w.store.all[opID]
		op.Status = status
		w.store.all[opID] = op
	}
	return nil
}

func (w *recordingRecoveryWriter) ClearActiveOp(cluster, opID string, token uint64) error {
	if w.enforceActive {
		current := w.active[cluster]
		if current == nil {
			return nil
		}
		if current.OperationID != opID || current.FencingToken != token {
			return ErrActiveOpMismatch
		}
	}
	w.cleared = append(w.cleared, opClear{cluster: cluster, opID: opID, token: token})
	delete(w.active, cluster)
	return nil
}

func (w *recordingRecoveryWriter) SetActiveOp(cluster, opID string, token uint64) error {
	w.active[cluster] = &ActiveOp{OperationID: opID, FencingToken: token}
	return nil
}

func (w *recordingRecoveryWriter) EstablishRecoveryGeneration(_ context.Context, cluster, owner string) (RecoveryGeneration, error) {
	w.generationSeen = append(w.generationSeen, cluster)
	if w.beforeGeneration != nil {
		w.beforeGeneration()
	}
	if w.failGeneration != nil {
		return RecoveryGeneration{}, w.failGeneration
	}
	return RecoveryGeneration{ClusterName: cluster, OperationID: owner, FencingToken: w.nextGeneration(cluster)}, nil
}

func (w *recordingRecoveryWriter) nextGeneration(cluster string) uint64 {
	maxToken := uint64(0)
	for _, active := range w.active {
		if active != nil && active.FencingToken > maxToken {
			maxToken = active.FencingToken
		}
	}
	return maxToken + 1
}

func (w *recordingRecoveryWriter) RecordRecovery(_ context.Context, record model.RecoveryRecord) error {
	w.recoveryRecords = append(w.recoveryRecords, record)
	return nil
}

func acceptedRecoveryOperation(cluster, revision string, age time.Duration) model.Operation {
	op := model.NewOperation(cluster, model.OpTypeApply, revision)
	op.CreatedAt = time.Now().UTC().Add(age)
	_ = op.Transition(model.OpAccepted)
	return *op
}

func runningRecoveryOperation(cluster, revision string, age time.Duration) model.Operation {
	op := acceptedRecoveryOperation(cluster, revision, age)
	_ = op.Transition(model.OpRunning)
	return op
}

func TestRecovery_SupersedeAcceptedOperationUsesValidTransition(t *testing.T) {
	op := acceptedRecoveryOperation("prod", "rev1", 0)
	store := newRecordingRecoveryStore(op)
	writer := newRecordingRecoveryWriter(op)
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(writer.updates) == 0 {
		t.Fatal("accepted operation was not updated")
	}
	if got := writer.statuses[op.ID]; got != model.OpSuperseded {
		t.Fatalf("final status = %s, want superseded", got)
	}
	for _, update := range writer.updates {
		if !model.ValidOpTransition(update.from, update.to) {
			t.Fatalf("invalid transition proposed: %s -> %s", update.from, update.to)
		}
	}
}

func TestRecovery_SupersedeRunningOperationUsesValidTransitionOrIntermediate(t *testing.T) {
	op := runningRecoveryOperation("prod", "rev1", -time.Minute)
	newer := runningRecoveryOperation("prod", "rev2", 0)
	store := newRecordingRecoveryStore(op, newer)
	writer := newRecordingRecoveryWriter(op, newer)
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if got := writer.statuses[op.ID]; got != model.OpSuperseded {
		t.Fatalf("final status = %s, want superseded", got)
	}
	for _, update := range writer.updates {
		if !model.ValidOpTransition(update.from, update.to) {
			t.Fatalf("invalid transition proposed: %s -> %s", update.from, update.to)
		}
	}
}

func TestRecovery_ActiveTerminalOperationLockClearedIndependently(t *testing.T) {
	op := runningRecoveryOperation("prod", "rev1", 0)
	_ = op.Transition(model.OpSucceeded)
	store := newRecordingRecoveryStore()
	store.all[op.ID] = op
	store.active["prod"] = &ActiveOp{OperationID: op.ID, FencingToken: 7}
	store.tokens["prod"] = 7
	writer := newRecordingRecoveryWriter()
	writer.active["prod"] = &ActiveOp{OperationID: op.ID, FencingToken: 7}
	writer.enforceActive = true
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(writer.cleared) != 1 || writer.cleared[0].opID != op.ID || writer.cleared[0].token != 7 {
		t.Fatalf("cleared locks = %#v, want %s/7", writer.cleared, op.ID)
	}
}

func TestRecovery_MissingActiveOperationLockCleared(t *testing.T) {
	store := newRecordingRecoveryStore()
	store.active["prod"] = &ActiveOp{OperationID: "missing-op", FencingToken: 11}
	store.tokens["prod"] = 11
	writer := newRecordingRecoveryWriter()
	writer.active["prod"] = &ActiveOp{OperationID: "missing-op", FencingToken: 11}
	writer.enforceActive = true
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(writer.cleared) != 1 || writer.cleared[0].opID != "missing-op" || writer.cleared[0].token != 11 {
		t.Fatalf("cleared locks = %#v, want missing-op/11", writer.cleared)
	}
}

func TestRecovery_StaleActiveLockDoesNotClearNewerOwner(t *testing.T) {
	oldOp := runningRecoveryOperation("prod", "rev1", -time.Minute)
	newer := runningRecoveryOperation("prod", "rev2", 0)
	store := newRecordingRecoveryStore(oldOp, newer)
	store.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	store.tokens["prod"] = 5
	writer := newRecordingRecoveryWriter(oldOp, newer)
	writer.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	writer.enforceActive = true
	writer.beforeUpdate = func(opID string, status model.OpStatus) {
		if opID == oldOp.ID {
			writer.active["prod"] = &ActiveOp{OperationID: "new-owner", FencingToken: 6}
		}
	}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	_ = result // a concurrent owner may cause a stale-clear error, but it must never be removed
	active := writer.active["prod"]
	if active == nil || active.OperationID != "new-owner" || active.FencingToken != 6 {
		t.Fatalf("newer owner was cleared: %#v", active)
	}
}

func TestRecovery_ReReadsOwnerBeforeClear(t *testing.T) {
	oldOp := runningRecoveryOperation("prod", "rev1", 0)
	_ = oldOp.Transition(model.OpSucceeded)
	store := newRecordingRecoveryStore()
	store.all[oldOp.ID] = oldOp
	store.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	store.tokens["prod"] = 5
	writer := newRecordingRecoveryWriter()
	writer.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	writer.enforceActive = true

	reads := 0
	store.getActiveOpFunc = func(cluster string) *ActiveOp {
		reads++
		if reads == 1 {
			return &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
		}
		return &ActiveOp{OperationID: "new-owner", FencingToken: 6}
	}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(writer.cleared) != 0 {
		t.Fatalf("newer owner was cleared: %#v", writer.cleared)
	}
	active := writer.active["prod"]
	if active == nil || active.OperationID != oldOp.ID {
		t.Fatalf("unexpected local active owner: %#v", active)
	}
	if len(writer.generationSeen) != 0 {
		t.Fatalf("generation should be blocked after newer owner appears: %#v", writer.generationSeen)
	}
}

func TestRecovery_FailedGenerationEstablishmentDoesNotClearNewerOwner(t *testing.T) {
	oldOp := runningRecoveryOperation("prod", "rev1", -time.Minute)
	newer := runningRecoveryOperation("prod", "rev2", 0)
	store := newRecordingRecoveryStore(oldOp, newer)
	store.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	store.tokens["prod"] = 5
	writer := newRecordingRecoveryWriter(oldOp, newer)
	writer.active["prod"] = &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	writer.enforceActive = true
	writer.failGeneration = fmt.Errorf("establish generation failed")
	writer.beforeGeneration = func() {
		// A newer owner is installed while generation establishment fails.
		writer.active["prod"] = &ActiveOp{OperationID: "new-owner", FencingToken: 6}
	}
	// The recovery snapshot sees the old owner; after the failed generation
	// attempt, the newer owner must be re-read and left untouched.
	store.getActiveOpFunc = func(cluster string) *ActiveOp {
		if writer.generationSeen != nil {
			return &ActiveOp{OperationID: "new-owner", FencingToken: 6}
		}
		return &ActiveOp{OperationID: oldOp.ID, FencingToken: 5}
	}
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if !result.HasErrors() {
		t.Fatal("expected generation establishment error")
	}
	active := writer.active["prod"]
	if active == nil || active.OperationID != "new-owner" || active.FencingToken != 6 {
		t.Fatalf("newer owner was cleared after generation establishment error: %#v", active)
	}
	for _, clear := range writer.cleared {
		if clear.opID == "new-owner" {
			t.Fatalf("newer owner clear was attempted after generation establishment error: %#v", writer.cleared)
		}
	}
	if len(writer.updates) != 0 {
		t.Fatalf("operation reconciliation ran after generation establishment error: %#v", writer.updates)
	}
}

func TestRecovery_HistoryRecordsPostRecoveryTerminalStatus(t *testing.T) {
	tests := []struct {
		name string
		op   model.Operation
	}{
		{name: "accepted", op: acceptedRecoveryOperation("prod", "rev1", 0)},
		{name: "running", op: runningRecoveryOperation("prod", "rev1", -time.Minute)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newer := runningRecoveryOperation("prod", "rev2", 0)
			store := newRecordingRecoveryStore(tt.op, newer)
			writer := newLinkedRecordingRecoveryWriter(store, tt.op, newer)
			recovery := NewOperationRecovery(store, writer, nil)

			result := recovery.Recover(context.Background())

			if result.HasErrors() {
				t.Fatalf("unexpected errors: %v", result.Errors)
			}
			if len(writer.recoveryRecords) != 1 {
				t.Fatalf("recovery records = %d, want 1", len(writer.recoveryRecords))
			}
			var status string
			for _, op := range writer.recoveryRecords[0].RecoveredOperations {
				if op.OperationID == tt.op.ID {
					status = op.Status
				}
			}
			if status != string(model.OpSuperseded) {
				t.Fatalf("recorded status = %q, want %q", status, model.OpSuperseded)
			}
		})
	}
}

func TestRecovery_UnrecoverableOperationTransitionsValidly(t *testing.T) {
	op := acceptedRecoveryOperation("prod", "rev1", 0)
	store := newRecordingRecoveryStore(op)
	writer := newRecordingRecoveryWriter(op)
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	if result.HasErrors() {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	for _, update := range writer.updates {
		if !model.ValidOpTransition(update.from, update.to) {
			t.Fatalf("invalid transition proposed: %s -> %s", update.from, update.to)
		}
	}
	if got := writer.statuses[op.ID]; got.IsTerminal() == false {
		t.Fatalf("unrecoverable operation left non-terminal: %s", got)
	}
}

func TestRecovery_MultipleClustersReportsAllErrors(t *testing.T) {
	prod := acceptedRecoveryOperation("prod", "rev1", 0)
	staging := acceptedRecoveryOperation("staging", "rev1", 0)
	store := newRecordingRecoveryStore(prod, staging)
	writer := newRecordingRecoveryWriter(prod, staging)
	writer.failUpdates[prod.ID] = fmt.Errorf("prod write failed")
	writer.failUpdates[staging.ID] = fmt.Errorf("staging write failed")
	recovery := NewOperationRecovery(store, writer, nil)

	result := recovery.Recover(context.Background())

	joined := strings.Join(result.Errors, "\n")
	if !strings.Contains(joined, "prod write failed") || !strings.Contains(joined, "staging write failed") {
		t.Fatalf("errors = %v, want both cluster failures", result.Errors)
	}
	for i := 1; i < len(result.Errors); i++ {
		if result.Errors[i-1] > result.Errors[i] {
			t.Fatalf("errors not deterministic: %v", result.Errors)
		}
	}
}
