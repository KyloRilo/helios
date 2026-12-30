package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"sync"
	"time"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	protoActor "github.com/asynkron/protoactor-go/actor"
	"github.com/google/uuid"
)

const fencedRequestRequired = "fenced worker request required"

type WorkerService struct {
	model.ActorService
	ctx      context.Context
	conf     *model.WorkerConfig
	compCtrl compCtrl.ComputeController
	guard    *infra.WorkerGuard
	keyring  infra.WorkerKeyring
	observer infra.WorkerObserver

	monitorMu   sync.Mutex
	monitorStop context.CancelFunc
}

func (w *WorkerService) Receive(actx protoActor.Context) {
	if response := w.HandleMessage(actx.Message()); response != nil {
		actx.Respond(response)
	}
}

// HandleMessage is the actor message dispatcher. Keeping it independent of
// Proto.Actor context lets ordinary tests prove rejected paths never reach the
// compute controller without opening an actor transport.
func (w *WorkerService) HandleMessage(message interface{}) interface{} {
	switch msg := message.(type) {
	case *protoActor.Started:
		log.Printf("Worker actor started: %s", w.GetServiceName())
	case *protoActor.Stopping:
		log.Printf("Worker actor stopping: %s", w.GetServiceName())
		w.StopLossMonitor()
	case *protoActor.Stopped:
		log.Printf("Worker actor stopped: %s", w.GetServiceName())
	case *pb.BuildImageRequest:
		return &pb.BuildImageResponse{Success: false, Error: fencedRequestRequired}
	case *pb.HealthCheckRequest:
		return &pb.HealthCheckResponse{CheckVal: msg.CheckVal}
	case *pb.CoordinatorEstablishRequest:
		return w.handleEstablish(msg)
	case *pb.CoordinatorHeartbeatRequest:
		return w.handleHeartbeat(msg)
	case *pb.WorkerCheckpointAck:
		return w.handleCheckpointAck(msg)
	case *pb.WorkerBuildImageRequest:
		return w.handleFencedBuild(msg)
	default:
		log.Printf("Worker actor: unhandled message type %T", msg)
	}
	return nil
}

func identityFromProto(coordinator *pb.CoordinatorIdentity, worker *pb.WorkerIdentity) (infra.WorkerFenceIdentity, error) {
	if coordinator == nil || worker == nil {
		return infra.WorkerFenceIdentity{}, infra.ErrUnknownCoordinator
	}
	return infra.WorkerFenceIdentity{
		ClusterName:         coordinator.ClusterName,
		CoordinatorID:       coordinator.CoordinatorId,
		CoordinatorInstance: coordinator.CoordinatorInstance,
		WorkerID:            worker.WorkerId,
		WorkerInstance:      worker.WorkerInstance,
	}, nil
}

func identityToProto(id infra.WorkerFenceIdentity) (*pb.CoordinatorIdentity, *pb.WorkerIdentity) {
	return &pb.CoordinatorIdentity{
			ClusterName:         id.ClusterName,
			CoordinatorId:       id.CoordinatorID,
			CoordinatorInstance: id.CoordinatorInstance,
		}, &pb.WorkerIdentity{
			ClusterName:    id.ClusterName,
			WorkerId:       id.WorkerID,
			WorkerInstance: id.WorkerInstance,
		}
}

func fenceFromProto(fence *pb.WorkerFence) (infra.WorkerFenceIdentity, string, string, uint64, uint64, uint64, string, string, string, string, string, string, string, string) {
	if fence == nil {
		return infra.WorkerFenceIdentity{}, "", "", 0, 0, 0, "", "", "", "", "", "", "", ""
	}
	return infra.WorkerFenceIdentity{}, fence.KeyId, fence.Proof, fence.Generation, fence.EstablishmentSequence,
		fence.HeartbeatSequence, fence.DispatchId, fence.TaskId, fence.OperationId, fence.ResourceName,
		fence.Action, fence.PayloadSha256, fence.ResultId, fence.WorkerInstance
}

func (w *WorkerService) verifyFence(kind string, id infra.WorkerFenceIdentity, fence *pb.WorkerFence, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID string) error {
	if fence == nil {
		return infra.ErrTaskConflict
	}
	if fence.WorkerInstance != id.WorkerInstance || fence.CoordinatorInstance != id.CoordinatorInstance {
		return infra.ErrUnknownCoordinator
	}
	return w.guard.VerifyWorkerFence(kind, id, fence.KeyId, fence.Proof, fence.Generation, fence.EstablishmentSequence,
		fence.HeartbeatSequence, dispatchID, taskID, operationID, resourceName, action, payloadSHA, resultID)
}

func (w *WorkerService) handleEstablish(req *pb.CoordinatorEstablishRequest) *pb.CoordinatorEstablishResponse {
	resp := &pb.CoordinatorEstablishResponse{}
	id, err := identityFromProto(req.Coordinator, req.Worker)
	if err != nil {
		return resp
	}
	if err := w.verifyFence("establish", id, req.Fence, "", "", "", "", "", "", ""); err != nil {
		return resp
	}
	result, err := w.guard.Establish(infra.WorkerEstablishRequest{
		WorkerFenceIdentity:   id,
		KeyID:                 req.Fence.KeyId,
		Proof:                 req.Fence.Proof,
		Generation:            req.Fence.Generation,
		EstablishmentSequence: req.Fence.EstablishmentSequence,
		HeartbeatSequence:     req.Fence.HeartbeatSequence,
	})
	if err != nil {
		return resp
	}
	resp.Coordinator, resp.Worker = identityToProto(result.WorkerFenceIdentity)
	resp.Fence = &pb.WorkerFence{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		KeyId:                 result.KeyID,
		Generation:            result.Generation,
		EstablishmentSequence: result.EstablishmentSequence,
		HeartbeatSequence:     result.HeartbeatSequence,
		WorkerInstance:        result.WorkerInstance,
		CoordinatorInstance:   result.CoordinatorInstance,
	}
	resp.Fence.Proof = w.signFence("establish", result.WorkerFenceIdentity, resp.Fence, "")
	for _, batch := range result.Checkpoints {
		for _, checkpoint := range batch.Checkpoints {
			resp.Checkpoints = append(resp.Checkpoints, checkpointToProto(batch, checkpoint))
		}
	}
	return resp
}

func (w *WorkerService) handleHeartbeat(req *pb.CoordinatorHeartbeatRequest) *pb.CoordinatorHeartbeatResponse {
	resp := &pb.CoordinatorHeartbeatResponse{}
	id, err := identityFromProto(req.Coordinator, req.Worker)
	if err != nil {
		return resp
	}
	if err := w.verifyFence("heartbeat", id, req.Fence, "", "", "", "", "", "", ""); err != nil {
		return resp
	}
	result, err := w.guard.Heartbeat(infra.WorkerHeartbeatRequest{
		WorkerFenceIdentity:   id,
		KeyID:                 req.Fence.KeyId,
		Proof:                 req.Fence.Proof,
		Generation:            req.Fence.Generation,
		EstablishmentSequence: req.Fence.EstablishmentSequence,
		HeartbeatSequence:     req.Fence.HeartbeatSequence,
	})
	if err != nil {
		return resp
	}
	resp.Coordinator, resp.Worker = identityToProto(result.WorkerFenceIdentity)
	resp.Fence = &pb.WorkerFence{
		ProtocolVersion:     infra.WorkerProtocolVersion,
		Generation:          result.Generation,
		HeartbeatSequence:   result.HeartbeatSequence,
		WorkerInstance:      result.WorkerInstance,
		CoordinatorInstance: result.CoordinatorInstance,
	}
	resp.Fence.Proof = w.signFence("heartbeat", result.WorkerFenceIdentity, resp.Fence, "")
	return resp
}

func (w *WorkerService) handleCheckpointAck(req *pb.WorkerCheckpointAck) *pb.CoordinatorHeartbeatResponse {
	resp := &pb.CoordinatorHeartbeatResponse{}
	id, err := identityFromProto(req.Coordinator, req.Worker)
	if err != nil {
		return resp
	}
	if req.Fence == nil || req.BatchId == "" {
		return resp
	}
	if err := w.verifyFence("checkpoint_ack", id, req.Fence, "", "", "", "", "", "", req.BatchId); err != nil {
		return resp
	}
	if err := w.guard.AcknowledgeCheckpoints(infra.WorkerCheckpointAck{
		WorkerFenceIdentity:   id,
		KeyID:                 req.Fence.KeyId,
		Proof:                 req.Fence.Proof,
		Generation:            req.Fence.Generation,
		EstablishmentSequence: req.Fence.EstablishmentSequence,
		HeartbeatSequence:     req.Fence.HeartbeatSequence,
		BatchID:               req.BatchId,
	}); err != nil {
		return resp
	}
	resp.Coordinator, resp.Worker = identityToProto(id)
	resp.Fence = &pb.WorkerFence{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		KeyId:                 req.Fence.KeyId,
		Generation:            req.Fence.Generation,
		EstablishmentSequence: req.Fence.EstablishmentSequence,
		HeartbeatSequence:     req.Fence.HeartbeatSequence,
		WorkerInstance:        id.WorkerInstance,
		CoordinatorInstance:   id.CoordinatorInstance,
	}
	resp.Fence.Proof = w.signFence("checkpoint_ack", id, resp.Fence, req.BatchId)
	return resp
}

func buildPayloadSHA256(serviceName, dockerfile, contextPath, target string, buildArgs map[string]string) string {
	keys := make([]string, 0, len(buildArgs))
	for key := range buildArgs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	type payload struct {
		ServiceName string            `json:"service_name"`
		Dockerfile  string            `json:"dockerfile"`
		ContextPath string            `json:"context_path"`
		Target      string            `json:"target"`
		BuildArgs   map[string]string `json:"build_args"`
	}
	data, _ := json.Marshal(payload{ServiceName: serviceName, Dockerfile: dockerfile, ContextPath: contextPath, Target: target, BuildArgs: buildArgs})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (w *WorkerService) handleFencedBuild(req *pb.WorkerBuildImageRequest) *pb.WorkerBuildImageResponse {
	resp := &pb.WorkerBuildImageResponse{}
	id, err := identityFromProto(req.Coordinator, req.Worker)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	resp.Coordinator, resp.Worker = identityToProto(id)
	if req.Fence == nil {
		resp.Error = fencedRequestRequired
		return resp
	}
	payloadSHA := buildPayloadSHA256(req.ServiceName, req.Dockerfile, req.ContextPath, req.Target, req.BuildArgs)
	if req.Fence.PayloadSha256 == "" || req.Fence.PayloadSha256 != payloadSHA {
		resp.Error = "worker payload fingerprint mismatch"
		return resp
	}
	if err := w.verifyFence("task", id, req.Fence, req.Fence.DispatchId, req.Fence.TaskId, req.Fence.OperationId,
		req.Fence.ResourceName, req.Fence.Action, payloadSHA, ""); err != nil {
		resp.Error = err.Error()
		return resp
	}

	taskReq := &infra.TaskRequest{
		TaskID:                req.Fence.TaskId,
		OperationID:           req.Fence.OperationId,
		ClusterName:           id.ClusterName,
		ResourceName:          req.Fence.ResourceName,
		Action:                req.Fence.Action,
		FencingToken:          req.Fence.Generation,
		DispatchID:            req.Fence.DispatchId,
		CoordinatorID:         id.CoordinatorID,
		CoordinatorInstance:   id.CoordinatorInstance,
		WorkerID:              id.WorkerID,
		WorkerInstance:        id.WorkerInstance,
		KeyID:                 req.Fence.KeyId,
		Proof:                 req.Fence.Proof,
		PayloadSHA256:         payloadSHA,
		EstablishmentSequence: req.Fence.EstablishmentSequence,
		HeartbeatSequence:     req.Fence.HeartbeatSequence,
	}
	ctx, err := w.guard.AcquireTask(w.ctx, taskReq)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	if cached, ok := w.guard.CachedResult(taskReq.DispatchID); ok {
		resp.Fence = resultFenceProto(cached, req.Fence)
		resp.Success = cached.Success
		resp.Image = cached.ProviderID
		resp.ProviderId = cached.ProviderID
		resp.Error = cached.Error
		return resp
	}

	if err := w.guard.MarkTaskStarted(taskReq.DispatchID); err != nil {
		resp.Error = err.Error()
		return resp
	}
	node := compute.NewNode(
		compute.WithName(req.ServiceName),
		compute.WithContext(&compute.Context{
			Path:   req.ContextPath,
			File:   req.Dockerfile,
			Args:   req.BuildArgs,
			Target: req.Target,
		}),
	)
	imageTag, buildErr := w.compCtrl.BuildImage(ctx, node)
	result := &infra.TaskResult{
		TaskID:                taskReq.TaskID,
		OperationID:           taskReq.OperationID,
		ClusterName:           taskReq.ClusterName,
		ResourceName:          taskReq.ResourceName,
		Action:                taskReq.Action,
		FencingToken:          taskReq.FencingToken,
		DispatchID:            taskReq.DispatchID,
		ResultID:              uuid.New().String(),
		CoordinatorID:         id.CoordinatorID,
		CoordinatorInstance:   id.CoordinatorInstance,
		WorkerID:              id.WorkerID,
		WorkerInstance:        id.WorkerInstance,
		KeyID:                 taskReq.KeyID,
		PayloadSHA256:         payloadSHA,
		EstablishmentSequence: taskReq.EstablishmentSequence,
		HeartbeatSequence:     taskReq.HeartbeatSequence,
		Success:               buildErr == nil,
		ProviderID:            imageTag,
	}
	if buildErr != nil {
		result.Error = fmt.Sprintf("build %s: %v", req.ServiceName, buildErr)
	}
	result.Proof = w.signResult(id, result)

	stored, disposition, err := w.guard.CompleteTask(result)
	resp.Fence = resultFenceProto(result, req.Fence)
	resp.Success = result.Success
	resp.Image = result.ProviderID
	resp.ProviderId = result.ProviderID
	resp.Error = result.Error
	if err != nil {
		if disposition == infra.WorkerResultCheckpoints || err == infra.ErrObservationPending {
			resp.Success = false
			if resp.Error == "" {
				resp.Error = infra.ErrObservationPending.Error()
			}
			return resp
		}
		resp.Success = false
		if resp.Error == "" {
			resp.Error = err.Error()
		}
		return resp
	}
	if stored != nil {
		resp.Fence = resultFenceProto(stored, req.Fence)
		resp.Success = stored.Success
		resp.Image = stored.ProviderID
		resp.ProviderId = stored.ProviderID
		resp.Error = stored.Error
	}
	return resp
}

func resultFenceProto(result *infra.TaskResult, template *pb.WorkerFence) *pb.WorkerFence {
	fence := &pb.WorkerFence{}
	if template != nil {
		fence = &pb.WorkerFence{
			ProtocolVersion:       template.ProtocolVersion,
			KeyId:                 template.KeyId,
			Generation:            template.Generation,
			EstablishmentSequence: template.EstablishmentSequence,
			HeartbeatSequence:     template.HeartbeatSequence,
			DispatchId:            template.DispatchId,
			TaskId:                template.TaskId,
			OperationId:           template.OperationId,
			ResourceName:          template.ResourceName,
			Action:                template.Action,
			PayloadSha256:         template.PayloadSha256,
			ResultId:              template.ResultId,
			WorkerInstance:        template.WorkerInstance,
			CoordinatorInstance:   template.CoordinatorInstance,
		}
	}
	fence.ProtocolVersion = infra.WorkerProtocolVersion
	fence.Generation = result.FencingToken
	fence.EstablishmentSequence = result.EstablishmentSequence
	fence.HeartbeatSequence = result.HeartbeatSequence
	fence.DispatchId = result.DispatchID
	fence.TaskId = result.TaskID
	fence.OperationId = result.OperationID
	fence.ResourceName = result.ResourceName
	fence.Action = result.Action
	fence.PayloadSha256 = result.PayloadSHA256
	fence.ResultId = result.ResultID
	fence.KeyId = result.KeyID
	fence.Proof = result.Proof
	fence.WorkerInstance = result.WorkerInstance
	fence.CoordinatorInstance = result.CoordinatorInstance
	return fence
}

func (w *WorkerService) signingKeyForID(keyID string) (infra.WorkerCoordinationKey, bool) {
	current := w.keyring.Current
	if keyID == "" || keyID == current.ID() {
		return current, current.ID() != ""
	}
	if w.keyring.Previous != nil && keyID == w.keyring.Previous.ID() {
		return *w.keyring.Previous, true
	}
	return infra.WorkerCoordinationKey{}, false
}

func (w *WorkerService) signFence(kind string, id infra.WorkerFenceIdentity, fence *pb.WorkerFence, resultID string) string {
	if fence == nil {
		return ""
	}
	signingKey, ok := w.signingKeyForID(fence.KeyId)
	if !ok {
		return ""
	}
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           kind,
		ClusterName:           id.ClusterName,
		CoordinatorID:         id.CoordinatorID,
		CoordinatorInstance:   id.CoordinatorInstance,
		WorkerID:              id.WorkerID,
		WorkerInstance:        id.WorkerInstance,
		KeyID:                 fence.KeyId,
		Generation:            fence.Generation,
		EstablishmentSequence: fence.EstablishmentSequence,
		HeartbeatSequence:     fence.HeartbeatSequence,
		ResultID:              resultID,
	}
	proof, _ := infra.SignWorkerMessage(signingKey, msg)
	return proof
}

func (w *WorkerService) signResult(id infra.WorkerFenceIdentity, result *infra.TaskResult) string {
	msg := infra.WorkerAuthMessage{
		ProtocolVersion:       infra.WorkerProtocolVersion,
		MessageKind:           "result",
		ClusterName:           result.ClusterName,
		CoordinatorID:         id.CoordinatorID,
		CoordinatorInstance:   id.CoordinatorInstance,
		WorkerID:              id.WorkerID,
		WorkerInstance:        id.WorkerInstance,
		KeyID:                 result.KeyID,
		Generation:            result.FencingToken,
		EstablishmentSequence: result.EstablishmentSequence,
		HeartbeatSequence:     result.HeartbeatSequence,
		DispatchID:            result.DispatchID,
		TaskID:                result.TaskID,
		OperationID:           result.OperationID,
		ResourceName:          result.ResourceName,
		Action:                result.Action,
		PayloadSHA256:         result.PayloadSHA256,
		ResultID:              result.ResultID,
	}
	signingKey, ok := w.signingKeyForID(result.KeyID)
	if !ok {
		return ""
	}
	proof, _ := infra.SignWorkerMessage(signingKey, msg)
	return proof
}

func checkpointToProto(batch infra.WorkerCheckpointBatch, item infra.WorkerCheckpoint) *pb.WorkerCheckpoint {
	checkpoint := &pb.WorkerCheckpoint{
		BatchId:    batch.BatchID,
		Generation: batch.Generation,
		Coordinator: &pb.CoordinatorIdentity{
			ClusterName:         item.ClusterName,
			CoordinatorId:       item.CoordinatorID,
			CoordinatorInstance: item.CoordinatorInstance,
		},
		Worker: &pb.WorkerIdentity{
			ClusterName:    item.ClusterName,
			WorkerId:       item.WorkerID,
			WorkerInstance: item.WorkerInstance,
		},
		DispatchId:   item.DispatchID,
		TaskId:       item.TaskID,
		OperationId:  item.OperationID,
		ResourceName: item.ResourceName,
		Action:       item.Action,
		ResultId:     item.ResultID,
		Outcome:      item.Outcome,
		ProviderId:   item.ProviderID,
		Error:        item.Error,
		Timestamp:    item.Timestamp.Format(time.RFC3339Nano),
	}
	return checkpoint
}

func (w *WorkerService) StartLossMonitor(interval time.Duration) {
	w.monitorMu.Lock()
	defer w.monitorMu.Unlock()
	if w.monitorStop != nil || w.guard == nil {
		return
	}
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ctx, cancel := context.WithCancel(w.ctx)
	w.monitorStop = cancel
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w.guard.CheckCoordinatorHealth()
			}
		}
	}()
}

func (w *WorkerService) StopLossMonitor() {
	w.monitorMu.Lock()
	defer w.monitorMu.Unlock()
	if w.monitorStop != nil {
		w.monitorStop()
		w.monitorStop = nil
	}
}

func (w *WorkerService) SetInstanceID(instance string) {
	if w.guard != nil {
		_ = w.guard.SetWorkerInstance(instance)
	}
}

func GenServiceMap(w *WorkerService) func() []model.ActorService {
	return func() []model.ActorService {
		return []model.ActorService{w}
	}
}

type WorkerArgs struct {
	Conf                  *model.WorkerConfig
	Stub                  *compCtrl.ComputeController
	Guard                 *infra.WorkerGuard
	Keyring               infra.WorkerKeyring
	AllowedCoordinatorIDs []string
	WorkerInstanceID      string
	HeartbeatInterval     time.Duration
	HeartbeatTimeout      time.Duration
	EnableLossMonitor     bool
	Observer              infra.WorkerObserver
	Clock                 func() time.Time
}

func NewWorker(ctx context.Context, args WorkerArgs) (*WorkerService, error) {
	var ctrl compCtrl.ComputeController
	if args.Stub != nil {
		ctrl = *args.Stub
	} else {
		var err error
		ctrl, err = compCtrl.NewComputeController(ctx, compCtrl.ControllerArgs{})
		if err != nil {
			return nil, fmt.Errorf("worker: compute controller: %w", err)
		}
	}

	observer := args.Observer
	if observer == nil {
		observer = infra.WorkerObserverFunc(func(string, string, string) {})
	}
	keyring := args.Keyring
	if keyring.Current.ID() == "" {
		if envKeyring, _, err := infra.ParseWorkerKeyringFromEnv(); err != nil {
			return nil, fmt.Errorf("worker coordination key: %w", err)
		} else {
			keyring = envKeyring
		}
	}
	allowed := args.AllowedCoordinatorIDs
	if len(allowed) == 0 {
		allowed = infra.AllowedCoordinatorIDsFromEnv(os.Getenv("HELIOS_WORKER_ALLOWED_COORDINATORS"))
	}
	guard := args.Guard
	if guard == nil {
		opts := []infra.WorkerGuardOption{
			infra.WithWorkerKeyring(keyring),
			infra.WithAllowedCoordinators(allowed...),
			infra.WithWorkerObserver(observer),
		}
		if args.Conf != nil {
			clusterName := args.Conf.ClusterName
			if clusterName == "" {
				clusterName = "helios"
			}
			opts = append(opts, infra.WithWorkerIdentity(clusterName, args.Conf.Name, args.WorkerInstanceID))
		}
		if args.HeartbeatTimeout > 0 {
			opts = append(opts, infra.WithHeartbeatTimeout(args.HeartbeatTimeout))
		}
		if args.HeartbeatInterval > 0 {
			opts = append(opts, infra.WithHeartbeatInterval(args.HeartbeatInterval))
		}
		if args.Clock != nil {
			opts = append(opts, infra.WithWorkerClock(args.Clock))
		}
		guard = infra.NewWorkerGuard(opts...)
	}
	if args.WorkerInstanceID != "" {
		_ = guard.SetWorkerInstance(args.WorkerInstanceID)
	}

	return &WorkerService{
		ActorService: model.NewBaseActorService("Worker"),
		ctx:          ctx,
		conf:         args.Conf,
		compCtrl:     ctrl,
		guard:        guard,
		keyring:      keyring,
		observer:     observer,
	}, nil
}
