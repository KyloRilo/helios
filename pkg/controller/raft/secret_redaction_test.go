package raft

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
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
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}
