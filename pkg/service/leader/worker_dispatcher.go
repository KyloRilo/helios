package leader

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/google/uuid"
)

const (
	defaultWorkerHeartbeatInterval = 10 * time.Second
	defaultWorkerHeartbeatTimeout  = 30 * time.Second
)

var (
	ErrWorkerNotEstablished = errors.New("worker generation not established")
	ErrWorkerResultRejected = errors.New("worker result rejected")
)

const workerKind = "Worker"

type WorkerDispatcherConfig struct {
	ClusterName           string
	CoordinatorID         string
	CoordinatorInstance   string
	WorkerID              string
	WorkerInstance        string
	Keyring               infra.WorkerKeyring
	Generation            uint64
	EstablishmentSequence uint64
	HeartbeatSequence     uint64
	HeartbeatInterval     time.Duration
	HeartbeatTimeout      time.Duration
	Observer              infra.WorkerObserver
}

type workerDispatchRecord struct {
	lease            infra.OperationLease
	workerInstance   string
	coordInstance    string
	fingerprint      string
	establishmentSeq uint64
	heartbeatSeq     uint64
	request          *pb.WorkerBuildImageRequest
	response         *pb.WorkerBuildImageResponse
}

// WorkerDispatcher owns leader-side generation establishment, heartbeats,
// exact dispatch identity, and post-loss observation handoff.
type WorkerDispatcher struct {
	mu       sync.Mutex
	config   WorkerDispatcherConfig
	client   workerDispatchClient
	observer infra.WorkerObserver
	now      func() time.Time
	guard    *infra.WorkerGuard
	coord    infra.WorkerResultCoordinator
	sink     infra.WorkerResultSink

	dispatches    map[string]*workerDispatchRecord
	established   bool
	establishMu   sync.Mutex
	stopHeartbeat chan struct{}
	heartbeatDone chan struct{}
}

type workerDispatchClient interface {
	Request(identity, kind string, msg interface{}) (interface{}, error)
}

type workerDispatchClientFunc func(identity, kind string, msg interface{}) (interface{}, error)

func (f workerDispatchClientFunc) Request(identity, kind string, msg interface{}) (interface{}, error) {
	return f(identity, kind, msg)
}

func NewWorkerDispatcher(config WorkerDispatcherConfig, client workerDispatchClient, coord infra.WorkerResultCoordinator, observer infra.WorkerObserver) *WorkerDispatcher {
	if config.HeartbeatInterval <= 0 {
		config.HeartbeatInterval = defaultWorkerHeartbeatInterval
	}
	if config.HeartbeatTimeout <= config.HeartbeatInterval {
		config.HeartbeatTimeout = defaultWorkerHeartbeatTimeout
	}
	if observer == nil {
		observer = infra.WorkerObserverFunc(func(string, string, string) {})
	}
	return &WorkerDispatcher{
		config:     config,
		client:     client,
		observer:   observer,
		now:        func() time.Time { return time.Now().UTC() },
		coord:      coord,
		sink:       coord,
		dispatches: make(map[string]*workerDispatchRecord),
	}
}

func (d *WorkerDispatcher) SetResultSink(sink infra.WorkerResultSink) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sink = sink
}

func (d *WorkerDispatcher) SetCoordinator(coord infra.WorkerResultCoordinator) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.coord = coord
	d.sink = coord
}

// ResetEstablishment clears process-local dispatch state when leadership is
// lost. A later promotion must establish the worker again even when the
// fencing generation is unchanged; the worker may have latched coordinator
// loss while heartbeats were stopped.
func (d *WorkerDispatcher) ResetEstablishment() {
	d.establishMu.Lock()
	defer d.establishMu.Unlock()
	d.mu.Lock()
	d.established = false
	d.config.WorkerInstance = ""
	d.dispatches = make(map[string]*workerDispatchRecord)
	d.mu.Unlock()
}

func (d *WorkerDispatcher) Config() WorkerDispatcherConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.config
}

func (d *WorkerDispatcher) verifyEstablishResponse(resp *pb.CoordinatorEstablishResponse) error {
	if resp == nil || resp.Fence == nil || resp.Coordinator == nil || resp.Worker == nil {
		return fmt.Errorf("%w: incomplete establish response", ErrWorkerResultRejected)
	}
	workerInstance := d.config.WorkerInstance
	if workerInstance == "" {
		workerInstance = resp.Worker.WorkerInstance
	}
	if resp.Coordinator.CoordinatorId != d.config.CoordinatorID ||
		resp.Coordinator.CoordinatorInstance != d.config.CoordinatorInstance ||
		resp.Worker.WorkerId != d.config.WorkerID ||
		resp.Worker.WorkerInstance == "" ||
		resp.Worker.WorkerInstance != workerInstance ||
		resp.Fence.WorkerInstance != workerInstance ||
		resp.Fence.Generation != d.config.Generation ||
		resp.Fence.EstablishmentSequence != d.config.EstablishmentSequence ||
		resp.Fence.HeartbeatSequence > d.config.HeartbeatSequence {
		d.observer.RecordWorkerEvent("establish", "invalid_identity", "rejected")
		return fmt.Errorf("%w: establish response identity/generation mismatch", ErrWorkerResultRejected)
	}
	if resp.Fence.Generation == 0 || resp.Fence.Generation < d.config.Generation {
		d.observer.RecordWorkerEvent("establish", "stale_generation", "rejected")
		return fmt.Errorf("%w: stale establish generation", ErrWorkerResultRejected)
	}
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           d.config.ClusterName,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        workerInstance,
		KeyID:                 resp.Fence.KeyId,
		Generation:            resp.Fence.Generation,
		EstablishmentSequence: resp.Fence.EstablishmentSequence,
		HeartbeatSequence:     resp.Fence.HeartbeatSequence,
	}
	if resp.Fence.KeyId == "" || resp.Fence.Proof == "" {
		d.observer.RecordWorkerEvent("establish", "invalid_proof", "rejected")
		return fmt.Errorf("%w: missing establish proof", ErrWorkerResultRejected)
	}
	if err := infra.VerifyWorkerMessage(d.config.Keyring, msg, resp.Fence.Proof); err != nil {
		d.observer.RecordWorkerEvent("establish", "invalid_proof", "rejected")
		return err
	}
	return nil
}

func (d *WorkerDispatcher) Establish(ctx context.Context) (*pb.CoordinatorEstablishResponse, error) {
	d.establishMu.Lock()
	defer d.establishMu.Unlock()
	return d.establish(ctx)
}

func (d *WorkerDispatcher) establish(ctx context.Context) (*pb.CoordinatorEstablishResponse, error) {
	d.mu.Lock()
	if d.config.Keyring.Current.ID() == "" {
		d.mu.Unlock()
		return nil, infra.ErrInvalidWorkerKey
	}
	d.mu.Unlock()

	workerInstance := d.config.WorkerInstance
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "establish",
		ClusterName:           d.config.ClusterName,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        workerInstance,
		KeyID:                 d.config.Keyring.Current.ID(),
		Generation:            d.config.Generation,
		EstablishmentSequence: d.config.EstablishmentSequence,
		HeartbeatSequence:     d.config.HeartbeatSequence,
	}
	proof, err := infra.SignWorkerMessage(d.config.Keyring.Current, msg)
	if err != nil {
		return nil, err
	}
	resp, err := d.client.Request(d.config.ClusterName, workerKind, &pb.CoordinatorEstablishRequest{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName:         d.config.ClusterName,
			CoordinatorId:       d.config.CoordinatorID,
			CoordinatorInstance: d.config.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName:    d.config.ClusterName,
			WorkerId:       d.config.WorkerID,
			WorkerInstance: d.config.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 d.config.Keyring.Current.ID(),
			Proof:                 proof,
			Generation:            d.config.Generation,
			EstablishmentSequence: d.config.EstablishmentSequence,
			HeartbeatSequence:     d.config.HeartbeatSequence,
			WorkerInstance:        d.config.WorkerInstance,
			CoordinatorInstance:   d.config.CoordinatorInstance,
		},
	})
	if err != nil {
		return nil, err
	}
	establish, ok := resp.(*pb.CoordinatorEstablishResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected establish response type %T", resp)
	}
	if err := d.verifyEstablishResponse(establish); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.established = true
	if d.config.WorkerInstance == "" {
		d.config.WorkerInstance = establish.Worker.WorkerInstance
	}
	d.mu.Unlock()
	d.observer.RecordWorkerEvent("establish", "", "accepted")
	if err := d.recordCheckpointBatches(ctx, establish.Checkpoints); err != nil {
		return nil, err
	}
	return establish, nil
}

func (d *WorkerDispatcher) EnsureEstablished(ctx context.Context) error {
	d.mu.Lock()
	generation := d.config.Generation
	d.mu.Unlock()
	return d.EnsureGeneration(ctx, generation)
}

func (d *WorkerDispatcher) EstablishGeneration(ctx context.Context, generation, establishmentSeq, heartbeatSeq uint64) error {
	d.establishMu.Lock()
	defer d.establishMu.Unlock()

	d.mu.Lock()
	if d.established && generation <= d.config.Generation {
		d.mu.Unlock()
		return nil
	}
	d.config.Generation = generation
	d.config.EstablishmentSequence = establishmentSeq
	d.config.HeartbeatSequence = heartbeatSeq
	d.established = false
	d.config.WorkerInstance = ""
	d.dispatches = make(map[string]*workerDispatchRecord)
	d.mu.Unlock()
	_, err := d.establish(ctx)
	return err
}

// EnsureGeneration establishes the exact generation needed by a newly
// submitted operation. Concurrent lifecycle and dispatch paths serialize on
// establishMu; a generation that is already current and established is a
// no-op, while older generations may never replace a newer one.
func (d *WorkerDispatcher) EnsureGeneration(ctx context.Context, generation uint64) error {
	d.establishMu.Lock()
	defer d.establishMu.Unlock()

	d.mu.Lock()
	if generation < d.config.Generation {
		current := d.config.Generation
		d.mu.Unlock()
		return fmt.Errorf("%w: worker generation %d exceeds operation generation %d", infra.ErrStaleFencingToken, current, generation)
	}
	if generation > d.config.Generation {
		d.config.Generation = generation
		d.config.EstablishmentSequence++
		if d.config.EstablishmentSequence == 0 {
			d.config.EstablishmentSequence = 1
		}
		d.config.HeartbeatSequence = 1
		d.established = false
		d.config.WorkerInstance = ""
		d.dispatches = make(map[string]*workerDispatchRecord)
	}
	if d.config.EstablishmentSequence == 0 {
		d.config.EstablishmentSequence = 1
	}
	if d.config.HeartbeatSequence == 0 {
		d.config.HeartbeatSequence = 1
	}
	if d.established {
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	_, err := d.establish(ctx)
	return err
}

func (d *WorkerDispatcher) recordCheckpointBatches(ctx context.Context, checkpoints []*pb.WorkerCheckpoint) error {
	if len(checkpoints) == 0 {
		return nil
	}
	if d.coord == nil {
		return ErrWorkerNotEstablished
	}
	byBatch := make(map[string][]*pb.WorkerCheckpoint)
	for _, checkpoint := range checkpoints {
		if checkpoint == nil {
			continue
		}
		byBatch[checkpoint.BatchId] = append(byBatch[checkpoint.BatchId], checkpoint)
	}
	for batchID, items := range byBatch {
		fullyObserved := true
		for _, item := range items {
			if item == nil || item.OperationId == "" || item.ResultId == "" {
				// A canceled or unknown checkpoint has no result ID until a
				// late result arrives. It cannot be written as a durable
				// observation yet, so the batch must remain pending rather
				// than being acknowledged and deleted by the worker.
				fullyObserved = false
				continue
			}
			observation := infra.WorkerResultObservation{
				ObservationID:       item.ResultId,
				ResultID:            item.ResultId,
				BatchID:             batchID,
				ClusterName:         d.config.ClusterName,
				CoordinatorID:       item.GetCoordinator().GetCoordinatorId(),
				CoordinatorInstance: item.GetCoordinator().GetCoordinatorInstance(),
				WorkerID:            item.GetWorker().GetWorkerId(),
				WorkerInstance:      item.GetWorker().GetWorkerInstance(),
				Generation:          item.Generation,
				DispatchID:          item.DispatchId,
				TaskID:              item.TaskId,
				OperationID:         item.OperationId,
				ResourceName:        item.ResourceName,
				Action:              item.Action,
				Outcome:             item.Outcome,
				ProviderID:          item.ProviderId,
				Error:               item.Error,
			}
			if observedAt, err := time.Parse(time.RFC3339Nano, item.Timestamp); err == nil {
				observation.ObservedAt = observedAt
			}
			if err := d.coord.RecordWorkerObservation(ctx, observation); err != nil {
				return err
			}
			d.observer.RecordWorkerEvent("observation", "", "recorded")
		}
		if !fullyObserved {
			continue
		}
		if err := d.ackCheckpointBatch(ctx, batchID); err != nil {
			return err
		}
	}
	return nil
}

func (d *WorkerDispatcher) ackCheckpointBatch(ctx context.Context, batchID string) error {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "checkpoint_ack",
		ClusterName:           d.config.ClusterName,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        d.config.WorkerInstance,
		KeyID:                 d.config.Keyring.Current.ID(),
		Generation:            d.config.Generation,
		EstablishmentSequence: d.config.EstablishmentSequence,
		HeartbeatSequence:     d.config.HeartbeatSequence,
		ResultID:              batchID,
	}
	proof, err := infra.SignWorkerMessage(d.config.Keyring.Current, msg)
	if err != nil {
		return err
	}
	resp, err := d.client.Request(d.config.ClusterName, workerKind, &pb.WorkerCheckpointAck{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName:         d.config.ClusterName,
			CoordinatorId:       d.config.CoordinatorID,
			CoordinatorInstance: d.config.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName:    d.config.ClusterName,
			WorkerId:       d.config.WorkerID,
			WorkerInstance: d.config.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 d.config.Keyring.Current.ID(),
			Proof:                 proof,
			Generation:            d.config.Generation,
			EstablishmentSequence: d.config.EstablishmentSequence,
			HeartbeatSequence:     d.config.HeartbeatSequence,
			WorkerInstance:        d.config.WorkerInstance,
			CoordinatorInstance:   d.config.CoordinatorInstance,
		},
		BatchId: batchID,
	})
	if err != nil {
		return err
	}
	ack, ok := resp.(*pb.CoordinatorHeartbeatResponse)
	if !ok || ack == nil || ack.Fence == nil {
		return fmt.Errorf("unexpected checkpoint ack response %T", resp)
	}
	return nil
}

func (d *WorkerDispatcher) Build(ctx context.Context, args ...interface{}) (*pb.WorkerBuildImageResponse, error) {
	var lease *infra.OperationLease
	var req *pb.WorkerBuildImageRequest
	for _, arg := range args {
		switch value := arg.(type) {
		case *pb.WorkerBuildImageRequest:
			req = value
		case pb.WorkerBuildImageRequest:
			copy := &pb.WorkerBuildImageRequest{
				ServiceName: value.ServiceName,
				Dockerfile:  value.Dockerfile,
				ContextPath: value.ContextPath,
				Target:      value.Target,
				BuildArgs:   value.BuildArgs,
				Coordinator: value.Coordinator,
				Worker:      value.Worker,
				Fence:       value.Fence,
			}
			req = copy
		case infra.OperationLease:
			copy := value
			lease = &copy
		case *infra.OperationLease:
			lease = value
		}
	}
	if req == nil {
		return nil, ErrWorkerResultRejected
	}
	if d.coord == nil || d.sink == nil {
		return nil, ErrWorkerNotEstablished
	}
	if err := d.EnsureEstablished(ctx); err != nil {
		return nil, err
	}
	if lease != nil && lease.OperationID != "" {
		if validator, ok := d.coord.(infra.WorkerLeaseValidator); ok {
			if err := validator.ValidateWorkerLease(ctx, *lease); err != nil {
				d.observer.RecordWorkerEvent("dispatch", "stale_generation", "rejected")
				return nil, err
			}
		}
		if req.Fence == nil || req.Fence.OperationId != lease.OperationID || req.Fence.Generation != lease.FencingToken {
			d.observer.RecordWorkerEvent("dispatch", "invalid_identity", "rejected")
			return nil, ErrWorkerResultRejected
		}
		if err := d.coord.DispatchWorkerTask(ctx, infra.WorkerDispatchRequest{
			ClusterName:           lease.ClusterName,
			OperationID:           lease.OperationID,
			TaskID:                req.Fence.TaskId,
			ResourceName:          req.Fence.ResourceName,
			Action:                req.Fence.Action,
			DispatchID:            req.Fence.DispatchId,
			Generation:            lease.FencingToken,
			CoordinatorID:         d.config.CoordinatorID,
			CoordinatorInstance:   d.config.CoordinatorInstance,
			WorkerID:              d.config.WorkerID,
			WorkerInstance:        d.config.WorkerInstance,
			PayloadSHA256:         req.Fence.PayloadSha256,
			EstablishmentSequence: d.config.EstablishmentSequence,
			HeartbeatSequence:     d.config.HeartbeatSequence,
		}); err != nil {
			d.observer.RecordWorkerEvent("dispatch", "stale_generation", "rejected")
			return nil, err
		}
	}
	d.mu.Lock()
	record := &workerDispatchRecord{
		workerInstance:   d.config.WorkerInstance,
		coordInstance:    d.config.CoordinatorInstance,
		establishmentSeq: d.config.EstablishmentSequence,
		heartbeatSeq:     d.config.HeartbeatSequence,
		request:          req,
	}
	d.mu.Unlock()

	resp, err := d.client.Request(d.config.ClusterName, workerKind, req)
	if err != nil {
		return nil, err
	}
	result, ok := resp.(*pb.WorkerBuildImageResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected build response type %T", resp)
	}
	if err := d.verifyBuildResponse(req, result); err != nil {
		d.observer.RecordWorkerEvent("result", "invalid_identity", "rejected")
		return nil, err
	}
	d.mu.Lock()
	record.response = result
	d.dispatches[result.Fence.DispatchId] = record
	d.mu.Unlock()
	if !result.Success {
		return result, fmt.Errorf("%w: %s", ErrWorkerResultRejected, result.Error)
	}
	taskResult := d.taskResultFromResponse(req, result)
	if err := d.sink.ApplyWorkerTaskResult(ctx, taskResult); err != nil {
		return nil, err
	}
	d.observer.RecordWorkerEvent("result", "", "accepted")
	return result, nil
}

func (d *WorkerDispatcher) verifyBuildResponse(req *pb.WorkerBuildImageRequest, resp *pb.WorkerBuildImageResponse) error {
	if req == nil || req.Fence == nil || resp == nil || resp.Fence == nil || resp.Coordinator == nil || resp.Worker == nil {
		return ErrWorkerResultRejected
	}
	fence := resp.Fence
	if fence.DispatchId != req.Fence.DispatchId || fence.TaskId != req.Fence.TaskId ||
		fence.OperationId != req.Fence.OperationId || fence.ResourceName != req.Fence.ResourceName ||
		fence.Action != req.Fence.Action || fence.Generation != req.Fence.Generation ||
		fence.PayloadSha256 != req.Fence.PayloadSha256 || fence.ResultId == "" {
		d.observer.RecordWorkerEvent("result", "invalid_identity", "rejected")
		return ErrWorkerResultRejected
	}
	if fence.WorkerInstance != d.config.WorkerInstance || fence.CoordinatorInstance != d.config.CoordinatorInstance {
		d.observer.RecordWorkerEvent("result", "invalid_identity", "rejected")
		return ErrWorkerResultRejected
	}
	if fence.HeartbeatSequence > d.config.HeartbeatSequence {
		d.observer.RecordWorkerEvent("result", "invalid_sequence", "rejected")
		return ErrWorkerResultRejected
	}
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "result",
		ClusterName:           d.config.ClusterName,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        d.config.WorkerInstance,
		KeyID:                 fence.KeyId,
		Generation:            fence.Generation,
		EstablishmentSequence: fence.EstablishmentSequence,
		HeartbeatSequence:     fence.HeartbeatSequence,
		DispatchID:            fence.DispatchId,
		TaskID:                fence.TaskId,
		OperationID:           fence.OperationId,
		ResourceName:          fence.ResourceName,
		Action:                fence.Action,
		PayloadSHA256:         fence.PayloadSha256,
		ResultID:              fence.ResultId,
	}
	if err := infra.VerifyWorkerMessage(d.config.Keyring, msg, fence.Proof); err != nil {
		d.observer.RecordWorkerEvent("result", "invalid_proof", "rejected")
		return err
	}
	return nil
}

func (d *WorkerDispatcher) taskResultFromResponse(req *pb.WorkerBuildImageRequest, resp *pb.WorkerBuildImageResponse) infra.WorkerTaskResult {
	fence := resp.Fence
	return infra.WorkerTaskResult{
		DispatchID:            fence.DispatchId,
		ResultID:              fence.ResultId,
		TaskID:                fence.TaskId,
		OperationID:           fence.OperationId,
		ResourceName:          fence.ResourceName,
		Action:                fence.Action,
		Generation:            fence.Generation,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        fence.WorkerInstance,
		Success:               resp.Success,
		ProviderID:            resp.ProviderId,
		Error:                 resp.Error,
		PayloadSHA256:         fence.PayloadSha256,
		EstablishmentSequence: fence.EstablishmentSequence,
		HeartbeatSequence:     fence.HeartbeatSequence,
	}
}

func (d *WorkerDispatcher) ObserveLateResult(ctx context.Context, result infra.WorkerTaskResult) error {
	observation := infra.WorkerResultObservation{
		ObservationID:       result.ResultID,
		ResultID:            result.ResultID,
		ClusterName:         d.config.ClusterName,
		CoordinatorID:       result.CoordinatorID,
		CoordinatorInstance: result.CoordinatorInstance,
		WorkerID:            result.WorkerID,
		WorkerInstance:      result.WorkerInstance,
		Generation:          result.Generation,
		DispatchID:          result.DispatchID,
		TaskID:              result.TaskID,
		OperationID:         result.OperationID,
		ResourceName:        result.ResourceName,
		Action:              result.Action,
		Outcome:             infra.WorkerCheckpointCompletedUnreported,
		ProviderID:          result.ProviderID,
		Error:               result.Error,
		ObservedAt:          d.now(),
	}
	if result.Success {
		observation.Outcome = infra.WorkerCheckpointCompletedUnreported
	} else {
		observation.Outcome = infra.WorkerCheckpointUnknown
	}
	redactor := secret.NewRedactor(result.ProviderID, result.Error)
	observation.ProviderID = redactor.Redact(result.ProviderID)
	observation.Error = redactor.Redact(result.Error)
	if err := d.coord.RecordWorkerObservation(ctx, observation); err != nil {
		return err
	}
	d.observer.RecordWorkerEvent("observation", "", "recorded")
	return nil
}

func (d *WorkerDispatcher) StartHeartbeat(ctx context.Context, isLeader func() bool) {
	d.mu.Lock()
	if d.stopHeartbeat != nil {
		d.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	d.stopHeartbeat = stop
	d.heartbeatDone = done
	d.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(d.config.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				if isLeader != nil && !isLeader() {
					d.StopHeartbeat()
					return
				}
				d.mu.Lock()
				established := d.established
				d.config.HeartbeatSequence++
				seq := d.config.HeartbeatSequence
				d.mu.Unlock()
				if !established {
					continue
				}
				d.sendHeartbeat(ctx, seq)
			}
		}
	}()
}

func (d *WorkerDispatcher) sendHeartbeat(ctx context.Context, seq uint64) {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "heartbeat",
		ClusterName:           d.config.ClusterName,
		CoordinatorID:         d.config.CoordinatorID,
		CoordinatorInstance:   d.config.CoordinatorInstance,
		WorkerID:              d.config.WorkerID,
		WorkerInstance:        d.config.WorkerInstance,
		KeyID:                 d.config.Keyring.Current.ID(),
		Generation:            d.config.Generation,
		EstablishmentSequence: d.config.EstablishmentSequence,
		HeartbeatSequence:     seq,
	}
	proof, err := infra.SignWorkerMessage(d.config.Keyring.Current, msg)
	if err != nil {
		return
	}
	resp, err := d.client.Request(d.config.ClusterName, workerKind, &pb.CoordinatorHeartbeatRequest{
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName:         d.config.ClusterName,
			CoordinatorId:       d.config.CoordinatorID,
			CoordinatorInstance: d.config.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName:    d.config.ClusterName,
			WorkerId:       d.config.WorkerID,
			WorkerInstance: d.config.WorkerInstance,
		},
		Fence: &pb.WorkerFence{
			ProtocolVersion:       infra.WorkerProtocolVersion,
			KeyId:                 d.config.Keyring.Current.ID(),
			Proof:                 proof,
			Generation:            d.config.Generation,
			EstablishmentSequence: d.config.EstablishmentSequence,
			HeartbeatSequence:     seq,
			WorkerInstance:        d.config.WorkerInstance,
			CoordinatorInstance:   d.config.CoordinatorInstance,
		},
	})
	if err != nil {
		d.observer.RecordWorkerEvent("heartbeat", "lost", "rejected")
		return
	}
	heartbeat, ok := resp.(*pb.CoordinatorHeartbeatResponse)
	if !ok || heartbeat == nil || heartbeat.Fence == nil || heartbeat.Fence.Generation != d.config.Generation ||
		heartbeat.Fence.HeartbeatSequence != seq {
		d.observer.RecordWorkerEvent("heartbeat", "invalid_identity", "rejected")
		return
	}
	d.observer.RecordWorkerEvent("heartbeat", "", "accepted")
}

func (d *WorkerDispatcher) StopHeartbeat() {
	d.mu.Lock()
	stop := d.stopHeartbeat
	done := d.heartbeatDone
	d.stopHeartbeat = nil
	d.heartbeatDone = nil
	d.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	if done != nil {
		<-done
	}
}

func (d *WorkerDispatcher) NextDispatchID() string {
	return uuid.New().String()
}
