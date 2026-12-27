package raft

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

type workerFSMFixture struct {
	t      *testing.T
	fs     *OperationFSM
	op     *model.Operation
	task   model.Task
	lease  OperationLeaseResult
	result infra.WorkerTaskResult
	assign DispatchWorkerTaskPayload
}

func newWorkerFSMFixture(t *testing.T) *workerFSMFixture {
	t.Helper()
	fs := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev-1")
	op.CoordinatorID = "leader-a"
	op.CoordinatorInstance = "coord-instance-a"
	op.AddTasks(model.NewTask("", "api", "create"))
	submitted := mustApply(t, fs, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	mustApply(t, fs, makeCmd(t, CmdStartOperation, OperationMutationPayload{
		ClusterName: "prod", OperationID: submitted.Operation.ID, FencingToken: submitted.Operation.FencingToken,
	}))
	stored := fs.GetOperation(submitted.Operation.ID)
	task := stored.Tasks[0]
	assignment := DispatchWorkerTaskPayload{
		ClusterName:           "prod",
		OperationID:           stored.ID,
		TaskID:                task.ID,
		ResourceName:          task.ResourceName,
		Action:                task.Action,
		DispatchID:            "dispatch-a",
		FencingToken:          stored.FencingToken,
		CoordinatorID:         "leader-a",
		CoordinatorInstance:   "coord-instance-a",
		WorkerID:              "worker-a",
		WorkerInstance:        "worker-instance-a",
		PayloadSHA256:         "payload-a",
		EstablishmentSequence: 1,
		HeartbeatSequence:     1,
	}
	mustApply(t, fs, makeCmd(t, CmdDispatchWorkerTask, assignment))
	return &workerFSMFixture{
		t:      t,
		fs:     fs,
		op:     stored,
		task:   task,
		lease:  OperationLeaseResult{ClusterName: "prod", OperationID: stored.ID, FencingToken: stored.FencingToken},
		assign: assignment,
		result: infra.WorkerTaskResult{
			DispatchID:            "dispatch-a",
			ResultID:              "result-a",
			TaskID:                task.ID,
			OperationID:           stored.ID,
			ResourceName:          task.ResourceName,
			Action:                task.Action,
			Generation:            stored.FencingToken,
			CoordinatorID:         "leader-a",
			CoordinatorInstance:   "coord-instance-a",
			WorkerID:              "worker-a",
			WorkerInstance:        "worker-instance-a",
			Success:               true,
			ProviderID:            "provider-a",
			PayloadSHA256:         "payload-a",
			EstablishmentSequence: 1,
			HeartbeatSequence:     1,
		},
	}
}

func (f *workerFSMFixture) applyResult(result infra.WorkerTaskResult) interface{} {
	return applyCmd(f.t, f.fs, Command{Type: CmdApplyWorkerTaskResult, Payload: mustJSON(f.t, ApplyWorkerTaskResultPayload{WorkerTaskResult: result})})
}

func mustJSON(t *testing.T, value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func (f *workerFSMFixture) snapshot(t *testing.T) []byte {
	t.Helper()
	snap, err := f.fs.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sink := &workerSnapshotSink{}
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	snap.Release()
	return append([]byte(nil), sink.Bytes()...)
}

type workerSnapshotSink struct{ bytes.Buffer }

func (s *workerSnapshotSink) ID() string    { return "worker-result-test" }
func (s *workerSnapshotSink) Cancel() error { return nil }
func (s *workerSnapshotSink) Close() error  { return nil }

func (f *workerFSMFixture) assertUnchanged(t *testing.T, before []byte) {
	t.Helper()
	after := f.snapshot(t)
	if !bytes.Equal(before, after) {
		t.Fatal("rejected worker command mutated operation/task/lease state")
	}
}

func TestWorkerResult_RequiresExactActiveOperationAndGeneration(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.Generation++
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("future generation result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_RejectsFutureGeneration(t *testing.T) {
	TestWorkerResult_RequiresExactActiveOperationAndGeneration(t)
}

func TestWorkerResult_RejectsWrongCoordinatorInstance(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.CoordinatorInstance = "coord-instance-b"
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("wrong coordinator instance result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_RejectsWrongWorkerInstance(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.WorkerInstance = "worker-instance-b"
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("wrong worker instance result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_RejectsUnknownTask(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.TaskID = "missing-task"
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("unknown task result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_RejectsWrongOperationTaskResourceAction(t *testing.T) {
	for name, mutate := range map[string]func(*infra.WorkerTaskResult){
		"operation": func(r *infra.WorkerTaskResult) { r.OperationID = "other-op" },
		"resource":  func(r *infra.WorkerTaskResult) { r.ResourceName = "web" },
		"action":    func(r *infra.WorkerTaskResult) { r.Action = "delete" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWorkerFSMFixture(t)
			before := f.snapshot(t)
			bad := f.result
			mutate(&bad)
			if resp := f.applyResult(bad); resp == nil {
				t.Fatalf("wrong %s result accepted", name)
			}
			f.assertUnchanged(t, before)
		})
	}
}

func TestWorkerResult_DoesNotMutateOperationOnReject(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.DispatchID = "wrong-dispatch"
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("wrong dispatch result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_StaleCompletionCannotReleaseNewerLease(t *testing.T) {
	f := newWorkerFSMFixture(t)
	first := f.result
	mustApply(t, f.fs, makeCmd(t, CmdApplyWorkerTaskResult, ApplyWorkerTaskResultPayload{WorkerTaskResult: first}))
	mustApply(t, f.fs, makeCmd(t, CmdCompleteOperation, CompleteOperationPayload{
		ClusterName: "prod", OperationID: f.op.ID, FencingToken: f.op.FencingToken, Status: model.OpSucceeded,
	}))
	before := f.snapshot(t)
	late := f.result
	late.ResultID = "result-b"
	if resp := f.applyResult(late); resp == nil {
		t.Fatal("late result accepted after operation completion")
	}
	f.assertUnchanged(t, before)
	if active := f.fs.GetActiveOp("prod"); active != nil {
		t.Fatalf("stale result restored active lease: %#v", active)
	}
}

func TestWorkerResult_ResultReplayIsIdempotent(t *testing.T) {
	f := newWorkerFSMFixture(t)
	mustApply(t, f.fs, makeCmd(t, CmdApplyWorkerTaskResult, ApplyWorkerTaskResultPayload{WorkerTaskResult: f.result}))
	before := f.snapshot(t)
	mustApply(t, f.fs, makeCmd(t, CmdApplyWorkerTaskResult, ApplyWorkerTaskResultPayload{WorkerTaskResult: f.result}))
	f.assertUnchanged(t, before)
	stored := f.fs.GetOperation(f.op.ID)
	if stored.Tasks[0].Status != model.TaskSucceeded || stored.Status != model.OpRunning {
		t.Fatalf("result replay changed state: op=%s task=%s", stored.Status, stored.Tasks[0].Status)
	}
}

func TestWorkerResult_ConflictingResultIDFailsWithoutMutation(t *testing.T) {
	f := newWorkerFSMFixture(t)
	mustApply(t, f.fs, makeCmd(t, CmdApplyWorkerTaskResult, ApplyWorkerTaskResultPayload{WorkerTaskResult: f.result}))
	before := f.snapshot(t)
	conflict := f.result
	conflict.ProviderID = "provider-b"
	if resp := f.applyResult(conflict); resp == nil {
		t.Fatal("conflicting result ID accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_LegacyOperationWithoutCoordinatorBindingRejected(t *testing.T) {
	fs := NewOperationFSM()
	op := model.NewOperation("prod", model.OpTypeApply, "rev-1")
	op.AddTasks(model.NewTask("", "api", "create"))
	submitted := mustApply(t, fs, makeCmd(t, CmdSubmitOperation, SubmitOperationPayload{Operation: *op})).(SubmitOperationResult)
	mustApply(t, fs, makeCmd(t, CmdStartOperation, OperationMutationPayload{
		ClusterName: "prod", OperationID: submitted.Operation.ID, FencingToken: submitted.Operation.FencingToken,
	}))
	assignment := DispatchWorkerTaskPayload{
		ClusterName: "prod", OperationID: submitted.Operation.ID, TaskID: submitted.Operation.Tasks[0].ID,
		ResourceName: "api", Action: "create", DispatchID: "dispatch-a", FencingToken: submitted.Operation.FencingToken,
		CoordinatorID: "leader-a", CoordinatorInstance: "coord-instance-a", WorkerID: "worker-a",
		WorkerInstance: "worker-instance-a", PayloadSHA256: "payload-a",
		EstablishmentSequence: 1, HeartbeatSequence: 1,
	}
	resp := applyCmd(t, fs, makeCmd(t, CmdDispatchWorkerTask, assignment))
	if err, ok := resp.(error); !ok || err == nil {
		t.Fatalf("legacy operation without coordinator binding accepted dispatch: %v", resp)
	}
}

func TestWorkerObservation_AppendsMarkerWithoutChangingStatus(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.fs.GetOperation(f.op.ID)
	observation := infra.WorkerResultObservation{
		ObservationID: "obs-a", ResultID: "result-late", OperationID: f.op.ID, TaskID: f.task.ID,
		DispatchID: "dispatch-late", Generation: f.op.FencingToken, CoordinatorID: "leader-a",
		CoordinatorInstance: "coord-instance-a", WorkerID: "worker-a", WorkerInstance: "worker-instance-a",
		ResourceName: "api", Action: "create", Outcome: infra.WorkerCheckpointUnknown,
		ProviderID: "provider-a", Error: "coordinator lost", ObservedAt: time.Now().UTC(),
	}
	mustApply(t, f.fs, makeCmd(t, CmdRecordWorkerObservation, RecordWorkerObservationPayload{WorkerResultObservation: observation}))
	after := f.fs.GetOperation(f.op.ID)
	if after.Status != before.Status || len(after.Observations) != 1 {
		t.Fatalf("observation changed status or was not appended: status=%s observations=%d", after.Status, len(after.Observations))
	}
	if after.Tasks[0].Status != before.Tasks[0].Status || after.Tasks[0].ProviderID != before.Tasks[0].ProviderID {
		t.Fatal("observation mutated task/provider state")
	}
}

func TestWorkerObservation_DuplicateResultIDIsIdempotent(t *testing.T) {
	f := newWorkerFSMFixture(t)
	observation := infra.WorkerResultObservation{
		ObservationID: "obs-a", ResultID: "result-late", OperationID: f.op.ID, TaskID: f.task.ID,
		DispatchID: "dispatch-late", Generation: f.op.FencingToken, CoordinatorID: "leader-a",
		CoordinatorInstance: "coord-instance-a", WorkerID: "worker-a", WorkerInstance: "worker-instance-a",
		ResourceName: "api", Action: "create", Outcome: infra.WorkerCheckpointUnknown, ObservedAt: time.Now().UTC(),
	}
	cmd := makeCmd(t, CmdRecordWorkerObservation, RecordWorkerObservationPayload{WorkerResultObservation: observation})
	mustApply(t, f.fs, cmd)
	before := f.snapshot(t)
	mustApply(t, f.fs, cmd)
	f.assertUnchanged(t, before)
}

func TestWorkerObservation_MissingOperationFails(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	observation := infra.WorkerResultObservation{
		ObservationID: "obs-missing", ResultID: "result-missing", OperationID: "missing-op",
		Outcome: infra.WorkerCheckpointUnknown,
	}
	if resp := applyCmd(t, f.fs, makeCmd(t, CmdRecordWorkerObservation, RecordWorkerObservationPayload{WorkerResultObservation: observation})); resp == nil {
		t.Fatal("missing operation observation accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_FailedTransitionLeavesSnapshotByteIdentical(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	bad := f.result
	bad.Success = false
	bad.Error = "build failed"
	bad.HeartbeatSequence = f.assign.HeartbeatSequence + 1
	if resp := f.applyResult(bad); resp == nil {
		t.Fatal("future-heartbeat result accepted")
	}
	f.assertUnchanged(t, before)
}

func TestWorkerResult_LegacySnapshotRestores(t *testing.T) {
	legacy := []byte(`{"schema_version":1,"operations":{},"active_ops":{}}`)
	fs := NewOperationFSM()
	if err := fs.Restore(io.NopCloser(bytes.NewReader(legacy))); err != nil {
		t.Fatalf("legacy snapshot restore: %v", err)
	}
}

func TestWorkerResult_NewSnapshotRoundTrip(t *testing.T) {
	f := newWorkerFSMFixture(t)
	before := f.snapshot(t)
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(before))); err != nil {
		t.Fatalf("restore: %v", err)
	}
	snap, err := restored.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sink := &workerSnapshotSink{}
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	snap.Release()
	if !bytes.Equal(before, sink.Bytes()) {
		t.Fatal("worker snapshot round trip changed bytes")
	}
}

func TestWorkerResult_FutureSchemaStillRejected(t *testing.T) {
	future := []byte(`{"schema_version":2,"operations":{},"active_ops":{}}`)
	fs := NewOperationFSM()
	if err := fs.Restore(io.NopCloser(bytes.NewReader(future))); err == nil {
		t.Fatal("future schema restored")
	}
}

func TestWorkerObservation_SurvivesSnapshotRestore(t *testing.T) {
	f := newWorkerFSMFixture(t)
	observation := infra.WorkerResultObservation{
		ObservationID: "obs-a", ResultID: "result-late", OperationID: f.op.ID, TaskID: f.task.ID,
		DispatchID: "dispatch-late", Generation: f.op.FencingToken, CoordinatorID: "leader-a",
		CoordinatorInstance: "coord-instance-a", WorkerID: "worker-a", WorkerInstance: "worker-instance-a",
		ResourceName: "api", Action: "create", Outcome: infra.WorkerCheckpointUnknown, ObservedAt: time.Now().UTC(),
	}
	mustApply(t, f.fs, makeCmd(t, CmdRecordWorkerObservation, RecordWorkerObservationPayload{WorkerResultObservation: observation}))
	data := f.snapshot(t)
	restored := NewOperationFSM()
	if err := restored.Restore(io.NopCloser(bytes.NewReader(data))); err != nil {
		t.Fatal(err)
	}
	got := restored.GetOperation(f.op.ID)
	if len(got.Observations) != 1 || got.Observations[0].ResultID != "result-late" {
		t.Fatalf("observations did not survive restore: %#v", got.Observations)
	}
}

func TestWorkerObservation_MarshalRedactsSecrets(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev")
	op.SetRedactor(secret.NewRedactor("secret-provider", "secret-value"))
	op.Observations = []model.WorkerResultObservation{{
		ObservationID: "obs-a", ResultID: "result-a", ProviderID: "secret-provider", Error: "token=secret-value",
	}}
	data, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("secret-provider")) || bytes.Contains(data, []byte("secret-value")) {
		t.Fatalf("observation JSON leaked secrets: %s", data)
	}
}

func TestWorkerObservation_CloneDoesNotAlias(t *testing.T) {
	op := model.NewOperation("prod", model.OpTypeApply, "rev")
	op.Observations = append(op.Observations, model.WorkerResultObservation{ObservationID: "obs-a", ResultID: "result-a"})
	clone := op.Clone()
	clone.Observations[0].ResultID = "changed"
	if op.Observations[0].ResultID != "result-a" {
		t.Fatal("clone aliases observation slice")
	}
}
