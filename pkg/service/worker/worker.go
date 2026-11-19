package worker

import (
	"context"
	"fmt"
	"log"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	protoActor "github.com/asynkron/protoactor-go/actor"
)

type WorkerService struct {
	model.ActorService
	ctx      context.Context
	conf     *model.WorkerConfig
	compCtrl compCtrl.ComputeController
}

func (w *WorkerService) Receive(actx protoActor.Context) {
	switch msg := actx.Message().(type) {
	case *protoActor.Started:
		log.Printf("Worker actor started: %s", w.GetServiceName())
	case *protoActor.Stopping:
		log.Printf("Worker actor stopping: %s", w.GetServiceName())
	case *protoActor.Stopped:
		log.Printf("Worker actor stopped: %s", w.GetServiceName())

	case *pb.BuildImageRequest:
		actx.Respond(w.handleBuild(msg))
	case *pb.HealthCheckRequest:
		actx.Respond(&pb.HealthCheckResponse{CheckVal: msg.CheckVal})

	default:
		log.Printf("Worker actor: unhandled message type %T", msg)
	}
}

func (w *WorkerService) handleBuild(req *pb.BuildImageRequest) *pb.BuildImageResponse {
	node := compute.NewNode(
		compute.WithName(req.ServiceName),
		compute.WithContext(&compute.Context{
			Path:   req.ContextPath,
			File:   req.Dockerfile,
			Args:   req.BuildArgs,
			Target: req.Target,
		}),
	)

	imageTag, err := w.compCtrl.BuildImage(w.ctx, node)
	if err != nil {
		return &pb.BuildImageResponse{
			Success: false,
			Error:   fmt.Sprintf("build %s: %v", req.ServiceName, err),
		}
	}

	log.Printf("worker: built image %s for service %s", imageTag, req.ServiceName)
	return &pb.BuildImageResponse{
		Success: true,
		Image:   imageTag,
	}
}

func GenServiceMap(w *WorkerService) func() []model.ActorService {
	return func() []model.ActorService {
		return []model.ActorService{w}
	}
}

type WorkerArgs struct {
	Conf *model.WorkerConfig
	Stub *compCtrl.ComputeController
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

	return &WorkerService{
		ActorService: model.NewBaseActorService("Worker"),
		ctx:          ctx,
		conf:         args.Conf,
		compCtrl:     ctrl,
	}, nil
}
