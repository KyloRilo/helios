package model

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
)

func TestNewOperation(t *testing.T) {
	op := NewOperation("prod", OpTypeApply, "sha256:abc123")

	if op.ID == "" {
		t.Fatal("operation ID must not be empty")
	}
	if op.ClusterID != ClusterID("prod") {
		t.Errorf("ClusterID: got %s", op.ClusterID)
	}
	if op.ClusterName != "prod" {
		t.Errorf("ClusterName: got %s", op.ClusterName)
	}
	if op.Type != OpTypeApply {
		t.Errorf("Type: got %s", op.Type)
	}
	if op.Revision != "sha256:abc123" {
		t.Errorf("Revision: got %s", op.Revision)
	}
	if op.Status != OpPending {
		t.Errorf("Status: got %s", op.Status)
	}
	if op.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
	if op.SchemaVersion != 1 {
		t.Errorf("SchemaVersion: got %d", op.SchemaVersion)
	}
}

func TestNewOperation_UniqueIDs(t *testing.T) {
	op1 := NewOperation("prod", OpTypeApply, "")
	op2 := NewOperation("prod", OpTypeApply, "")
	if op1.ID == op2.ID {
		t.Error("two operations should have different IDs")
	}
}

func TestOperation_ValidTransitions(t *testing.T) {
	tests := []struct {
		name string
		path []OpStatus
	}{
		{"happy path", []OpStatus{OpAccepted, OpRunning, OpSucceeded}},
		{"failure", []OpStatus{OpAccepted, OpRunning, OpFailed}},
		{"interrupted then resumed", []OpStatus{OpAccepted, OpRunning, OpInterrupted, OpRunning, OpSucceeded}},
		{"interrupted then failed", []OpStatus{OpAccepted, OpInterrupted, OpFailed}},
		{"rejected", []OpStatus{OpRejected}},
		{"superseded", []OpStatus{OpSuperseded}},
		{"needs intervention", []OpStatus{OpAccepted, OpRunning, OpNeedsIntervention}},
		{"interrupted then superseded", []OpStatus{OpAccepted, OpInterrupted, OpSuperseded}},
		{"interrupted then needs intervention", []OpStatus{OpAccepted, OpInterrupted, OpNeedsIntervention}},
		{"failed then resumed", []OpStatus{OpAccepted, OpRunning, OpFailed, OpRunning, OpSucceeded}},
		{"failed then superseded", []OpStatus{OpAccepted, OpRunning, OpFailed, OpSuperseded}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			op := NewOperation("test", OpTypeApply, "")
			for _, status := range tt.path {
				if err := op.Transition(status); err != nil {
					t.Fatalf("transition to %s failed: %v", status, err)
				}
			}
		})
	}
}

func TestOperation_InvalidTransitions(t *testing.T) {
	tests := []struct {
		name string
		from OpStatus
		to   OpStatus
	}{
		{"pending to running", OpPending, OpRunning},
		{"pending to succeeded", OpPending, OpSucceeded},
		{"accepted to succeeded", OpAccepted, OpSucceeded},
		{"succeeded to running", OpSucceeded, OpRunning},
		{"rejected to accepted", OpRejected, OpAccepted},
		{"running to accepted", OpRunning, OpAccepted},
		{"running to pending", OpRunning, OpPending},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			op := NewOperation("test", OpTypeApply, "")
			op.Status = tt.from
			if err := op.Transition(tt.to); err == nil {
				t.Errorf("expected error for %s → %s", tt.from, tt.to)
			}
		})
	}
}

func TestOperation_Timestamps(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "")

	if err := op.Transition(OpAccepted); err != nil {
		t.Fatal(err)
	}
	if op.AcceptedAt == nil {
		t.Error("AcceptedAt should be set after accepted")
	}

	if err := op.Transition(OpRunning); err != nil {
		t.Fatal(err)
	}
	if op.StartedAt == nil {
		t.Error("StartedAt should be set after running")
	}
	startedAt := *op.StartedAt

	// Interrupted and resumed — StartedAt should not change
	if err := op.Transition(OpInterrupted); err != nil {
		t.Fatal(err)
	}
	if err := op.Transition(OpRunning); err != nil {
		t.Fatal(err)
	}
	if *op.StartedAt != startedAt {
		t.Error("StartedAt should not change on resume")
	}

	if err := op.Transition(OpSucceeded); err != nil {
		t.Fatal(err)
	}
	if op.EndedAt == nil {
		t.Error("EndedAt should be set after terminal state")
	}
}

func TestOpStatus_IsTerminal(t *testing.T) {
	terminal := []OpStatus{OpSucceeded, OpNeedsIntervention, OpRejected, OpSuperseded}
	for _, s := range terminal {
		if !s.IsTerminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	nonTerminal := []OpStatus{OpPending, OpAccepted, OpRunning, OpInterrupted, OpFailed}
	for _, s := range nonTerminal {
		if s.IsTerminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
}

func TestOpStatus_IsRetryable(t *testing.T) {
	if !OpInterrupted.IsRetryable() {
		t.Error("interrupted should be retryable")
	}
	if !OpFailed.IsRetryable() {
		t.Error("failed should be retryable")
	}
	for _, s := range []OpStatus{OpPending, OpAccepted, OpRunning, OpSucceeded} {
		if s.IsRetryable() {
			t.Errorf("%s should not be retryable", s)
		}
	}
}

// --- Task tests ---

func TestNewTask(t *testing.T) {
	task := NewTask("op-1", "web", "create")

	if task.ID == "" {
		t.Fatal("task ID must not be empty")
	}
	if task.OperationID != "op-1" {
		t.Errorf("OperationID: got %s", task.OperationID)
	}
	if task.ResourceName != "web" {
		t.Errorf("ResourceName: got %s", task.ResourceName)
	}
	if task.Action != "create" {
		t.Errorf("Action: got %s", task.Action)
	}
	if task.Status != TaskPending {
		t.Errorf("Status: got %s", task.Status)
	}
}

func TestTask_ValidTransitions(t *testing.T) {
	tests := []struct {
		name string
		path []TaskStatus
	}{
		{"happy path", []TaskStatus{TaskDispatched, TaskRunning, TaskSucceeded}},
		{"failure", []TaskStatus{TaskDispatched, TaskRunning, TaskFailed}},
		{"unknown then resolved", []TaskStatus{TaskDispatched, TaskRunning, TaskUnknown, TaskSucceeded}},
		{"unknown then failed", []TaskStatus{TaskDispatched, TaskUnknown, TaskFailed}},
		{"unknown then resumed", []TaskStatus{TaskDispatched, TaskUnknown, TaskRunning, TaskSucceeded}},
		{"skipped", []TaskStatus{TaskSkipped}},
		{"dispatch failed", []TaskStatus{TaskDispatched, TaskFailed}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := NewTask("op-1", "web", "create")
			for _, status := range tt.path {
				if err := task.Transition(status); err != nil {
					t.Fatalf("transition to %s failed: %v", status, err)
				}
			}
		})
	}
}

func TestTask_InvalidTransitions(t *testing.T) {
	tests := []struct {
		name string
		from TaskStatus
		to   TaskStatus
	}{
		{"pending to running", TaskPending, TaskRunning},
		{"pending to succeeded", TaskPending, TaskSucceeded},
		{"succeeded to running", TaskSucceeded, TaskRunning},
		{"failed to running", TaskFailed, TaskRunning},
		{"skipped to running", TaskSkipped, TaskRunning},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := NewTask("op-1", "web", "create")
			task.Status = tt.from
			if err := task.Transition(tt.to); err == nil {
				t.Errorf("expected error for %s → %s", tt.from, tt.to)
			}
		})
	}
}

func TestTask_Timestamps(t *testing.T) {
	task := NewTask("op-1", "web", "create")

	if err := task.Transition(TaskDispatched); err != nil {
		t.Fatal(err)
	}
	if task.DispatchedAt == nil {
		t.Error("DispatchedAt should be set")
	}
	if task.Attempts != 1 {
		t.Errorf("Attempts should be 1, got %d", task.Attempts)
	}

	if err := task.Transition(TaskRunning); err != nil {
		t.Fatal(err)
	}
	if task.StartedAt == nil {
		t.Error("StartedAt should be set")
	}

	if err := task.Transition(TaskSucceeded); err != nil {
		t.Fatal(err)
	}
	if task.EndedAt == nil {
		t.Error("EndedAt should be set")
	}
}

func TestTask_AttemptsIncrementOnRedispatch(t *testing.T) {
	task := NewTask("op-1", "web", "create")
	task.Transition(TaskDispatched)
	task.Transition(TaskUnknown)
	// Re-read and redispatch (simulating recovery)
	task.Status = TaskPending // reset by recovery logic
	task.Transition(TaskDispatched)

	if task.Attempts != 2 {
		t.Errorf("expected 2 attempts, got %d", task.Attempts)
	}
}

func TestTaskStatus_IsTerminal(t *testing.T) {
	terminal := []TaskStatus{TaskSucceeded, TaskFailed, TaskSkipped}
	for _, s := range terminal {
		if !s.IsTerminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	nonTerminal := []TaskStatus{TaskPending, TaskDispatched, TaskRunning, TaskUnknown}
	for _, s := range nonTerminal {
		if s.IsTerminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
}

func TestTaskStatus_IsRetryable(t *testing.T) {
	if !TaskUnknown.IsRetryable() {
		t.Error("unknown should be retryable")
	}
	for _, s := range []TaskStatus{TaskPending, TaskDispatched, TaskRunning, TaskSucceeded, TaskFailed} {
		if s.IsRetryable() {
			t.Errorf("%s should not be retryable", s)
		}
	}
}

// --- Operation + Task integration ---

func TestOperation_AddTasks(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	t1 := NewTask("", "web", "create")
	t2 := NewTask("", "db", "create")

	op.AddTasks(t1, t2)

	if len(op.Tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(op.Tasks))
	}
	for _, task := range op.Tasks {
		if task.OperationID != op.ID {
			t.Errorf("task %s: OperationID should be %s, got %s", task.ID, op.ID, task.OperationID)
		}
	}
}

func TestOperation_TaskByID(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	t1 := NewTask("", "web", "create")
	op.AddTasks(t1)

	found := op.TaskByID(op.Tasks[0].ID)
	if found == nil {
		t.Fatal("TaskByID returned nil")
	}
	if found.ResourceName != "web" {
		t.Errorf("expected web, got %s", found.ResourceName)
	}

	if op.TaskByID("nonexistent") != nil {
		t.Error("expected nil for nonexistent ID")
	}
}

func TestOperation_TaskByResource(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	op.AddTasks(NewTask("", "web", "create"), NewTask("", "db", "create"))

	found := op.TaskByResource("db")
	if found == nil || found.ResourceName != "db" {
		t.Errorf("TaskByResource(db) failed: %v", found)
	}
}

func TestOperation_AllTasksTerminal(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	op.AddTasks(NewTask("", "web", "create"), NewTask("", "db", "create"))

	if op.AllTasksTerminal() {
		t.Error("not all tasks are terminal yet")
	}

	for i := range op.Tasks {
		op.Tasks[i].Status = TaskSucceeded
	}
	if !op.AllTasksTerminal() {
		t.Error("all tasks should be terminal")
	}
}

func TestOperation_HasFailedTasks(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	op.AddTasks(NewTask("", "web", "create"), NewTask("", "db", "create"))

	if op.HasFailedTasks() {
		t.Error("no tasks have failed")
	}

	op.Tasks[1].Status = TaskFailed
	if !op.HasFailedTasks() {
		t.Error("db task has failed")
	}
}

func TestOperation_PendingTasks(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "rev1")
	op.AddTasks(NewTask("", "web", "create"), NewTask("", "db", "create"))

	pending := op.PendingTasks()
	if len(pending) != 2 {
		t.Errorf("expected 2 pending, got %d", len(pending))
	}

	op.Tasks[0].Status = TaskSucceeded
	pending = op.PendingTasks()
	if len(pending) != 1 || pending[0].ResourceName != "db" {
		t.Errorf("expected [db] pending, got %v", pending)
	}
}

func TestOperation_SetError(t *testing.T) {
	op := NewOperation("test", OpTypeApply, "")
	op.SetError("consul unavailable")
	if op.Error != "consul unavailable" {
		t.Errorf("Error: got %s", op.Error)
	}
}

func TestTask_SetError(t *testing.T) {
	task := NewTask("op-1", "web", "create")
	task.SetError("container OOM killed")
	if task.Error != "container OOM killed" {
		t.Errorf("Error: got %s", task.Error)
	}
}

func TestOperation_JSONRoundTrip(t *testing.T) {
	op := NewOperation("prod", OpTypeApply, "sha256:abc")
	op.FencingToken = 42
	op.IdempotencyKey = "req-123"
	op.AddTasks(NewTask("", "web", "create"))
	op.Transition(OpAccepted)

	data, err := json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored Operation
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.ID != op.ID {
		t.Errorf("ID: %s vs %s", op.ID, restored.ID)
	}
	if restored.Status != OpAccepted {
		t.Errorf("Status: got %s", restored.Status)
	}
	if restored.FencingToken != 42 {
		t.Errorf("FencingToken: got %d", restored.FencingToken)
	}
	if restored.IdempotencyKey != "req-123" {
		t.Errorf("IdempotencyKey: got %s", restored.IdempotencyKey)
	}
	if len(restored.Tasks) != 1 {
		t.Fatalf("Tasks: got %d", len(restored.Tasks))
	}
	if restored.Tasks[0].OperationID != op.ID {
		t.Errorf("Task.OperationID: got %s", restored.Tasks[0].OperationID)
	}
}

func TestSecretRedaction_OperationSerialization(t *testing.T) {
	const sentinel = "helios-test-secret-7f3a91"
	r := secret.NewRedactor(sentinel)

	op := NewOperation("prod", OpTypeApply, "sha256:abc")
	op.SetErrorWithRedactor("failed password="+sentinel, r)
	task := NewTask(op.ID, "web", "create")
	task.SetErrorWithRedactor("auth failed for "+sentinel, r)
	op.AddTasks(task)

	data, err := json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertModelNoSecret(t, string(data), sentinel)
	if op.Status != OpPending {
		t.Fatalf("status changed: %s", op.Status)
	}
	if op.Revision != "sha256:abc" || op.IdempotencyKey == "" {
		t.Fatal("operation identity/idempotency metadata changed")
	}

	clone := op.Clone()
	cloneData, err := json.Marshal(clone)
	if err != nil {
		t.Fatalf("marshal clone: %v", err)
	}
	assertModelNoSecret(t, string(cloneData), sentinel)
	if clone.Error != op.Error || clone.Tasks[0].Error != op.Tasks[0].Error {
		t.Fatal("clone did not preserve redacted errors")
	}

	direct := NewOperation("prod", OpTypeApply, "sha256:def")
	direct.SetError("password=" + sentinel)
	directTask := NewTask(direct.ID, "db", "create")
	directTask.SetError("token=" + sentinel)
	direct.AddTasks(directTask)
	directData, err := json.Marshal(direct)
	if err != nil {
		t.Fatalf("marshal direct: %v", err)
	}
	assertModelNoSecret(t, string(directData), sentinel)
}

func TestSecretRedaction_OperationRecoveryAndTaskProviderIDMarshal(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	redactor := secret.NewRedactor(sentinel)
	op := NewOperation("prod", OpTypeApply, "sha256:named-ref-revision")
	op.SetRedactor(redactor)
	op.Recovery = &OperationRecovery{
		ClusterName: "prod",
		Action:      "resume",
		Reason:      "recovery reason " + sentinel,
		Error:       "recovery error " + sentinel,
	}
	task := NewTask(op.ID, "api", "create")
	task.SetRedactor(redactor)
	task.ProviderID = "provider-" + sentinel
	task.Error = "task error " + sentinel
	op.AddTasks(task)

	data, err := json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertNoModelSecretForms(t, string(data), sentinel)
	if !strings.Contains(string(data), secret.Marker) {
		t.Fatalf("expected redacted marker in %s", data)
	}
	if op.Recovery.Error != "recovery error "+sentinel {
		t.Fatal("marshal mutated recovery error in memory")
	}
	if op.Tasks[0].ProviderID != "provider-"+sentinel {
		t.Fatal("marshal mutated task provider ID in memory")
	}

	record := RecoveryRecord{
		ClusterName: "prod",
		Errors:      []string{"recovery failed password=" + sentinel},
		RecoveredOperations: []RecoveryOperationRecord{{
			OperationID: op.ID,
			Action:      "resume",
			Reason:      "reason " + sentinel,
			Error:       "password=" + sentinel,
		}},
	}
	record.SetRedactor(redactor)
	recordData, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal recovery record: %v", err)
	}
	assertNoModelSecretForms(t, string(recordData), sentinel)
	if !strings.Contains(string(recordData), secret.Marker) {
		t.Fatalf("expected recovery record marker in %s", recordData)
	}
}

func assertNoModelSecretForms(t *testing.T, text string, secrets ...string) {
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

func TestOperation_EmptyTasks(t *testing.T) {
	op := NewOperation("test", OpTypeRefresh, "")
	if op.AllTasksTerminal() {
		t.Error("operation with no tasks should not report all terminal")
	}
	if op.HasFailedTasks() {
		t.Error("operation with no tasks should not have failed tasks")
	}
	if len(op.PendingTasks()) != 0 {
		t.Error("operation with no tasks should have no pending tasks")
	}
}

func TestNewOperation_HasIdempotencyKey(t *testing.T) {
	op := NewOperation("prod", OpTypeApply, "sha256:abc")
	if op.IdempotencyKey == "" {
		t.Error("NewOperation should derive an idempotency key")
	}
}

func TestNewOperation_SameInputsSameKey(t *testing.T) {
	op1 := NewOperation("prod", OpTypeApply, "sha256:abc")
	op2 := NewOperation("prod", OpTypeApply, "sha256:abc")
	if op1.IdempotencyKey != op2.IdempotencyKey {
		t.Errorf("same inputs should produce same key: %s vs %s", op1.IdempotencyKey, op2.IdempotencyKey)
	}
	if op1.ID == op2.ID {
		t.Error("different operations should have different UUIDs")
	}
}

func TestNewOperationWithKey(t *testing.T) {
	op := NewOperationWithKey("prod", OpTypeApply, "rev1", "my-custom-key")
	if op.IdempotencyKey != "my-custom-key" {
		t.Errorf("expected custom key, got %s", op.IdempotencyKey)
	}
}

func TestOperation_PayloadFingerprint_Deterministic(t *testing.T) {
	op1 := NewOperation("prod", OpTypeApply, "rev1")
	op2 := NewOperation("prod", OpTypeApply, "rev1")
	if op1.PayloadFingerprint() != op2.PayloadFingerprint() {
		t.Error("same payload fields should produce same fingerprint")
	}
}

func TestOperation_PayloadFingerprint_DifferentRevision(t *testing.T) {
	op1 := NewOperation("prod", OpTypeApply, "rev1")
	op2 := NewOperation("prod", OpTypeApply, "rev2")
	if op1.PayloadFingerprint() == op2.PayloadFingerprint() {
		t.Error("different revisions should produce different fingerprints")
	}
}

func TestOperation_Clone_DeepCopiesMutableFields(t *testing.T) {
	op := NewOperation("prod", OpTypeApply, "rev1")
	op.AddTasks(NewTask("", "web", "create"))
	accepted := time.Now().UTC()
	started := accepted.Add(time.Second)
	ended := started.Add(time.Second)
	op.AcceptedAt = &accepted
	op.StartedAt = &started
	op.EndedAt = &ended
	task := &op.Tasks[0]
	dispatched := accepted.Add(100 * time.Millisecond)
	taskStarted := accepted.Add(200 * time.Millisecond)
	taskEnded := accepted.Add(300 * time.Millisecond)
	task.DispatchedAt = &dispatched
	task.StartedAt = &taskStarted
	task.EndedAt = &taskEnded

	clone := op.Clone()
	clone.Tasks[0].Status = TaskFailed
	clone.Tasks[0].ResourceName = "changed"
	*clone.AcceptedAt = time.Time{}
	*clone.StartedAt = time.Time{}
	*clone.EndedAt = time.Time{}
	*clone.Tasks[0].DispatchedAt = time.Time{}
	*clone.Tasks[0].StartedAt = time.Time{}
	*clone.Tasks[0].EndedAt = time.Time{}

	if op.Tasks[0].Status != TaskPending || op.Tasks[0].ResourceName != "web" {
		t.Error("mutating the clone's tasks affected the original operation")
	}
	if op.AcceptedAt.IsZero() || op.StartedAt.IsZero() || op.EndedAt.IsZero() {
		t.Error("mutating the clone's timestamps affected the original operation")
	}
	if task.DispatchedAt.IsZero() || task.StartedAt.IsZero() || task.EndedAt.IsZero() {
		t.Error("mutating the clone's task timestamps affected the original task")
	}
}

func TestOperation_Clone_NilReceiver(t *testing.T) {
	var op *Operation
	if clone := op.Clone(); clone != nil {
		t.Fatalf("expected nil clone, got %#v", clone)
	}
}
