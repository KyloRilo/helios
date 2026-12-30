package raft

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

func TestSecretRedaction_OperationHistoryPersistedAndRestored(t *testing.T) {
	const sentinel = "helios-test-secret-7f3a91"
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev1")
	op.SetError("password=" + sentinel)
	task := model.NewTask(op.ID, "db", "create")
	task.SetError("token=" + sentinel)
	op.AddTasks(task)

	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	stored := fsm.GetOperation(op.ID)
	if stored == nil {
		t.Fatal("operation was not persisted")
	}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("marshal stored operation: %v", err)
	}
	assertRaftNoSecret(t, string(data), sentinel)

	snapshot, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	sink := &memorySnapshotSink{Buffer: &buf}
	if err := snapshot.Persist(sink); err != nil {
		t.Fatalf("persist snapshot: %v", err)
	}
	assertRaftNoSecret(t, buf.String(), sentinel)

	restored := NewOperationFSM()
	if err := restored.Restore(&memoryReadCloser{Reader: bytes.NewReader(buf.Bytes())}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restoredOp := restored.GetOperation(op.ID)
	if restoredOp == nil {
		t.Fatal("operation missing after restore")
	}
	restoredData, err := json.Marshal(restoredOp)
	if err != nil {
		t.Fatalf("marshal restored operation: %v", err)
	}
	assertRaftNoSecret(t, string(restoredData), sentinel)
	if restoredOp.Status != model.OpPending {
		t.Fatal("restore changed operation state")
	}
}

func TestSecretRedaction_RecoveryHistoryAndSnapshotRestore(t *testing.T) {
	const sentinel = "HELIOS305-BUILD-9c4e28"
	redactor := secret.NewRedactor(sentinel)
	fsm := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:named-ref-revision")
	op.SetRedactor(redactor)
	task := model.NewTask(op.ID, "api", "create")
	task.SetRedactor(redactor)
	task.ProviderID = redactor.Redact("provider-" + sentinel)
	task.Error = redactor.Redact("task error " + sentinel)
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))
	mustApply(t, fsm, makeCmd(t, CmdUpdateOperation, UpdateOperationPayload{
		OperationID: op.ID,
		Status:      model.OpAccepted,
	}))

	record := model.RecoveryRecord{
		ClusterName: "prod",
		Errors:      []string{redactor.Redact("recovery failed " + sentinel)},
		RecoveredOperations: []model.RecoveryOperationRecord{{
			OperationID: op.ID,
			Action:      "resume",
			Reason:      redactor.Redact("reason " + sentinel),
			Error:       redactor.Redact("error " + sentinel),
		}},
	}
	record.SetRedactor(redactor)
	mustApply(t, fsm, makeCmd(t, CmdRecordRecovery, RecordRecoveryPayload{Record: record}))
	mustApply(t, fsm, makeCmd(t, CmdRecoverOperation, RecoverOperationStatusPayload{
		OperationID: op.ID,
		Status:      model.OpRunning,
		Error:       redactor.Redact("recovery error " + sentinel),
		Action:      "resume",
		Reason:      redactor.Redact("reason " + sentinel),
	}))

	snapshot, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	sink := &memorySnapshotSink{Buffer: &buf}
	if err := snapshot.Persist(sink); err != nil {
		t.Fatalf("persist: %v", err)
	}
	assertRaftNoSecretForms(t, buf.String(), sentinel)

	restored := NewOperationFSM()
	if err := restored.Restore(&memoryReadCloser{Reader: bytes.NewReader(buf.Bytes())}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restoredOp := restored.GetOperation(op.ID)
	if restoredOp == nil || restoredOp.Revision != op.Revision {
		t.Fatalf("restored operation revision linkage: %#v", restoredOp)
	}
	if restoredOp.Recovery == nil {
		t.Fatal("restored operation lost recovery metadata")
	}
	history := restored.RecoveryHistory("prod")
	if len(history) != 1 {
		t.Fatalf("recovery history = %d", len(history))
	}
	encoded, err := json.Marshal(history)
	if err != nil {
		t.Fatalf("marshal history: %v", err)
	}
	assertRaftNoSecretForms(t, string(encoded), sentinel)
	if string(encoded) == "" || !strings.Contains(string(encoded), "sha256:named-ref-revision") {
		// The revision lives on the operation, not the recovery record; this
		// branch intentionally just ensures the encoded history is inspected.
	}
}

func TestSecretRedaction_SnapshotKeepsRevisionAndRedactedMetadata(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	fsm := NewOperationFSM()
	redactor := secret.NewRedactor(sentinel)
	op := model.NewOperation("prod", model.OpTypeApply, "sha256:abc")
	op.SetRedactor(redactor)
	task := model.NewTask(op.ID, "api", "create")
	task.SetRedactor(redactor)
	task.Error = redactor.Redact("token=" + sentinel)
	op.AddTasks(task)
	mustApply(t, fsm, makeCmd(t, CmdCreateOperation, CreateOperationPayload{Operation: *op}))

	snap, err := fsm.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var buf bytes.Buffer
	if err := snap.Persist(&memorySnapshotSink{Buffer: &buf}); err != nil {
		t.Fatalf("persist: %v", err)
	}
	assertRaftNoSecretForms(t, buf.String(), sentinel)
	if !strings.Contains(buf.String(), "sha256:abc") {
		t.Fatalf("snapshot lost revision linkage: %s", buf.String())
	}
}

type memorySnapshotSink struct {
	*bytes.Buffer
	closed bool
	cancel bool
}

func (s *memorySnapshotSink) ID() string { return "memory" }
func (s *memorySnapshotSink) Cancel() error {
	s.cancel = true
	return nil
}
func (s *memorySnapshotSink) Close() error {
	s.closed = true
	return nil
}

type memoryReadCloser struct {
	*bytes.Reader
}

func (r *memoryReadCloser) Close() error { return nil }

func assertRaftNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	assertRaftNoSecretForms(t, text, secrets...)
}

func assertRaftNoSecretForms(t *testing.T, text string, secrets ...string) {
	t.Helper()
	forms := map[string]bool{}
	for _, value := range secrets {
		if value == "" {
			continue
		}
		forms[value] = true
		forms[base64.StdEncoding.EncodeToString([]byte(value))] = true
		forms[base64.RawURLEncoding.EncodeToString([]byte(value))] = true
		forms[url.QueryEscape(value)] = true
		forms[url.PathEscape(value)] = true
		encoded, _ := json.Marshal(value)
		forms[string(encoded)] = true
		forms[strings.Trim(string(encoded), `"`)] = true
	}
	for form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Fatalf("secret leaked in form %q", form)
		}
	}
}
