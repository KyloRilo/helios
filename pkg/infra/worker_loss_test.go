package infra

import (
	"context"
	"sync"
	"testing"
	"time"
)

func (f *guardFixture) forceLoss(t *testing.T) []WorkerCheckpointBatch {
	t.Helper()
	return f.guard.CheckCoordinatorHealthAt(time.Now().Add(31 * time.Second)).Checkpoints
}

func (f *guardFixture) acknowledge(batchID string) error {
	msg := WorkerAuthMessage{
		ProtocolVersion:       WorkerProtocolVersion,
		MessageKind:           "checkpoint_ack",
		ClusterName:           f.identity.ClusterName,
		CoordinatorID:         f.identity.CoordinatorID,
		CoordinatorInstance:   f.identity.CoordinatorInstance,
		WorkerID:              f.identity.WorkerID,
		WorkerInstance:        f.identity.WorkerInstance,
		KeyID:                 f.key.ID(),
		Generation:            f.generation,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
		ResultID:              batchID,
	}
	proof, _ := SignWorkerMessage(f.key, msg)
	return f.guard.AcknowledgeCheckpoints(WorkerCheckpointAck{
		WorkerFenceIdentity:   f.identity,
		KeyID:                 f.key.ID(),
		Proof:                 proof,
		Generation:            f.generation,
		EstablishmentSequence: f.estSeq,
		HeartbeatSequence:     f.heartbeat,
		BatchID:               batchID,
	})
}

func TestWorkerGuard_LossLatchesAndClearsWriteAuthority(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-loss", "task-loss")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	f.forceLoss(t)
	if err := f.guard.ValidateEstablished(); err != ErrCoordinatorLost {
		t.Fatalf("expected ErrCoordinatorLost, got %v", err)
	}
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != ErrCoordinatorLost {
		t.Fatalf("post-loss acquire: expected ErrCoordinatorLost, got %v", err)
	}
}

func TestWorkerGuard_LossCancelsAllActiveTasks(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	var contexts []context.Context
	for i := 0; i < 3; i++ {
		req := f.task("dispatch-cancel-"+string(rune('a'+i)), "task-cancel-"+string(rune('a'+i)))
		ctx, err := f.guard.AcquireTask(context.Background(), &req)
		if err != nil {
			t.Fatal(err)
		}
		contexts = append(contexts, ctx)
	}
	f.forceLoss(t)
	for i, ctx := range contexts {
		select {
		case <-ctx.Done():
		default:
			t.Fatalf("task %d context was not canceled", i)
		}
	}
	if f.guard.ActiveTaskCount() != 0 {
		t.Fatalf("active tasks = %d, want 0", f.guard.ActiveTaskCount())
	}
}

func TestWorkerGuard_LossCreatesCheckpointForRunningTask(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-running", "task-running")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	if err := f.guard.MarkTaskStarted(req.DispatchID); err != nil {
		t.Fatal(err)
	}
	batches := f.forceLoss(t)
	if len(batches) != 1 || len(batches[0].Checkpoints) != 1 {
		t.Fatalf("checkpoint batches = %#v", batches)
	}
	checkpoint := batches[0].Checkpoints[0]
	if checkpoint.Outcome != WorkerCheckpointUnknown {
		t.Fatalf("checkpoint outcome = %s, want unknown", checkpoint.Outcome)
	}
	if checkpoint.DispatchID != req.DispatchID || checkpoint.Generation != req.FencingToken {
		t.Fatalf("checkpoint binding = %#v", checkpoint)
	}
}

func TestWorkerGuard_CompletedAfterLossBecomesCheckpoint(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-late", "task-late")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	if err := f.guard.MarkTaskStarted(req.DispatchID); err != nil {
		t.Fatal(err)
	}
	f.forceLoss(t)
	result := f.result(req, "result-late")
	result.Success = true
	result.ProviderID = "provider-late"
	result.Proof = f.sign("result", result.DispatchID, result.TaskID, result.OperationID, result.ResourceName, result.Action, result.PayloadSHA256, result.ResultID)
	_, disposition, err := f.guard.CompleteTask(&result)
	if err != ErrObservationPending || disposition != WorkerResultCheckpoints {
		t.Fatalf("post-loss completion = %s, %v", disposition, err)
	}
	batches := f.guard.DrainCheckpoints()
	if len(batches) != 1 || len(batches[0].Checkpoints) != 1 {
		t.Fatalf("checkpoint batches = %#v", batches)
	}
	checkpoint := batches[0].Checkpoints[0]
	if checkpoint.Outcome != WorkerCheckpointCompletedUnreported || checkpoint.ResultID != "result-late" || checkpoint.ProviderID != "provider-late" {
		t.Fatalf("late result checkpoint = %#v", checkpoint)
	}
}

func TestWorkerGuard_PostLossResultRejectedAndQueued(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-post-loss", "task-post-loss")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	f.forceLoss(t)
	result := f.result(req, "result-post-loss")
	result.Success = false
	result.Error = "canceled"
	result.Proof = f.sign("result", result.DispatchID, result.TaskID, result.OperationID, result.ResourceName, result.Action, result.PayloadSHA256, result.ResultID)
	if _, _, err := f.guard.CompleteTask(&result); err != ErrObservationPending {
		t.Fatalf("post-loss result error = %v, want ErrObservationPending", err)
	}
	batches := f.guard.DrainCheckpoints()
	if len(batches) != 1 || batches[0].Checkpoints[0].ResultID != "result-post-loss" {
		t.Fatalf("post-loss result was not queued: %#v", batches)
	}
}

func TestWorkerGuard_CheckpointAckIsIdempotent(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-ack", "task-ack")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	batches := f.forceLoss(t)
	if len(batches) != 1 {
		t.Fatalf("batches = %#v", batches)
	}
	batchID := batches[0].BatchID
	f.generation = 2
	f.estSeq = 2
	f.heartbeat = 2
	est := f.establishRequest(2)
	signEstablish(t, f, &est)
	resp, err := f.guard.Establish(est)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Checkpoints) != 1 {
		t.Fatalf("establish checkpoints = %#v", resp.Checkpoints)
	}
	if err := f.acknowledge(batchID); err != nil {
		t.Fatalf("first ack: %v", err)
	}
	if err := f.acknowledge(batchID); err != nil {
		t.Fatalf("duplicate ack: %v", err)
	}
	if got := f.guard.DrainCheckpoints(); len(got) != 0 {
		t.Fatalf("acked checkpoint remained: %#v", got)
	}
}

func TestWorkerGuard_NewGenerationClearsLossOnlyAfterAuthentication(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	f.forceLoss(t)

	f.generation = 2
	f.estSeq = 2
	bad := f.establishRequest(2)
	bad.Proof = "00"
	if _, err := f.guard.Establish(bad); err == nil {
		t.Fatal("unauthenticated successor cleared loss")
	}
	if err := f.guard.ValidateEstablished(); err != ErrCoordinatorLost {
		t.Fatalf("state changed after rejected establishment: %v", err)
	}

	good := f.establishRequest(2)
	signEstablish(t, f, &good)
	if _, err := f.guard.Establish(good); err != nil {
		t.Fatalf("authenticated successor: %v", err)
	}
	if err := f.guard.ValidateEstablished(); err != nil {
		t.Fatalf("authenticated successor did not clear loss: %v", err)
	}
}

func TestWorkerGuard_OldGenerationHeartbeatAfterNewEstablishmentRejected(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	f.generation = 2
	f.estSeq = 2
	est := f.establishRequest(2)
	signEstablish(t, f, &est)
	if _, err := f.guard.Establish(est); err != nil {
		t.Fatal(err)
	}
	old := WorkerHeartbeatRequest{
		WorkerFenceIdentity:   f.identity,
		KeyID:                 f.key.ID(),
		Generation:            1,
		EstablishmentSequence: 1,
		HeartbeatSequence:     3,
	}
	old.Proof = f.sign("heartbeat", "", "", "", "", "", "", "")
	if _, err := f.guard.Heartbeat(old); err != ErrStaleToken {
		t.Fatalf("old generation heartbeat error = %v, want ErrStaleToken", err)
	}
}

func TestConcurrent_WorkerAcquireHeartbeatReportCancel(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		req := f.task("dispatch-race-"+string(rune('a'+i)), "task-race-"+string(rune('a'+i)))
		wg.Add(4)
		go func() {
			defer wg.Done()
			_, _ = f.guard.AcquireTask(context.Background(), &req)
		}()
		go func() {
			defer wg.Done()
			_ = f.guard.MarkTaskStarted(req.DispatchID)
		}()
		go func() {
			defer wg.Done()
			result := f.result(req, "result-"+req.DispatchID)
			_, _, _ = f.guard.CompleteTask(&result)
		}()
		go func() {
			defer wg.Done()
			f.guard.RecordHeartbeat()
			f.guard.CheckCoordinatorHealth()
			f.guard.ReleaseTask(req.DispatchID)
		}()
	}
	wg.Wait()
}

func TestConcurrent_WorkerGenerationChangeRacingReport(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-generation-race", "task-generation-race")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	result := f.result(req, "result-generation-race")
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _, _ = f.guard.CompleteTask(&result)
	}()
	go func() {
		defer wg.Done()
		<-start
		f.generation = 2
		f.estSeq = 2
		est := f.establishRequest(2)
		signEstablish(t, f, &est)
		_, _ = f.guard.Establish(est)
	}()
	close(start)
	wg.Wait()
	if _, generation := f.guard.CurrentGeneration(); generation != 2 {
		t.Fatalf("generation = %d, want 2", generation)
	}
}

func TestConcurrent_WorkerCoordinatorLossRacingAcquire(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-loss-race", "task-loss-race")
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _ = f.guard.AcquireTask(context.Background(), &req)
	}()
	go func() {
		defer wg.Done()
		<-start
		f.guard.CheckCoordinatorHealthAt(time.Now().Add(31 * time.Second))
	}()
	close(start)
	wg.Wait()
	if err := f.guard.ValidateEstablished(); err != ErrCoordinatorLost {
		t.Fatalf("loss did not latch: %v", err)
	}
}

func TestConcurrent_StaleWorkerCannotOverwriteNewGenerationState(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-stale-race", "task-stale-race")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	result := f.result(req, "result-stale-race")
	f.generation = 2
	f.estSeq = 2
	est := f.establishRequest(2)
	signEstablish(t, f, &est)
	if _, err := f.guard.Establish(est); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.guard.CompleteTask(&result); err != ErrStaleToken {
		t.Fatalf("stale worker result error = %v, want ErrStaleToken", err)
	}
	if id, generation := f.guard.CurrentGeneration(); id != f.identity.CoordinatorID || generation != 2 {
		t.Fatalf("stale result changed generation: %s/%d", id, generation)
	}
}

func TestConcurrent_EstablishmentRacingHeartbeat(t *testing.T) {
	f := newGuardFixture(t)
	est := f.establishRequest(1)
	signEstablish(t, f, &est)
	f.heartbeat = 2
	heartbeat := WorkerHeartbeatRequest{
		WorkerFenceIdentity:   f.identity,
		KeyID:                 f.key.ID(),
		Generation:            1,
		EstablishmentSequence: 1,
		HeartbeatSequence:     2,
	}
	heartbeat.Proof = f.sign("heartbeat", "", "", "", "", "", "", "")
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _ = f.guard.Establish(est)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _ = f.guard.Heartbeat(heartbeat)
	}()
	close(start)
	wg.Wait()
	if err := f.guard.ValidateEstablished(); err != nil {
		t.Fatalf("establishment lost race state: %v", err)
	}
}

func TestConcurrent_CheckpointAckRacingLoss(t *testing.T) {
	f := newGuardFixture(t)
	f.establish(t)
	req := f.task("dispatch-ack-race", "task-ack-race")
	if _, err := f.guard.AcquireTask(context.Background(), &req); err != nil {
		t.Fatal(err)
	}
	batches := f.forceLoss(t)
	if len(batches) != 1 {
		t.Fatalf("batches = %#v", batches)
	}
	f.generation = 2
	f.estSeq = 2
	f.heartbeat = 2
	est := f.establishRequest(2)
	signEstablish(t, f, &est)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _ = f.guard.Establish(est)
	}()
	go func() {
		defer wg.Done()
		<-start
		_ = f.acknowledge(batches[0].BatchID)
	}()
	close(start)
	wg.Wait()
	if err := f.acknowledge(batches[0].BatchID); err != nil {
		t.Fatalf("ack after establishment: %v", err)
	}
}
