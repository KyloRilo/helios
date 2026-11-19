package core

import (
	"context"
	"fmt"

	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/asynkron/protoactor-go/actor"
)

type ServiceRegistrar interface {
	RegisterService(reg ServiceRegistration) error
	DeregisterService(serviceID string) error
}

type HealthQuerier interface {
	ServiceHealth(serviceName string) ([]ServiceHealthEntry, error)
}

type ServiceRegistration struct {
	ID           string
	Name         string
	Address      string
	Port         int
	Tags         []string
	Meta         map[string]string
	Healthchecks []ServiceHealthcheck
	Connect      *ConnectConfig
}

type ConnectConfig struct {
	Upstreams []Upstream
}

type Upstream struct {
	DestinationName string
	LocalBindPort   int
}

type ServiceHealthcheck struct {
	Name     string
	Interval string
	Timeout  string

	HTTP   string
	Method string
	TCP    string
	UDP    string
	GRPC   string
	Args   []string

	DockerContainerID string
	Shell             string

	TLSSkipVerify          bool
	GRPCUseTLS             bool
	SuccessBeforePassing   int
	FailuresBeforeCritical int
	DeregisterAfter        string
}

type HealthStatus string

const (
	HealthPassing  HealthStatus = "passing"
	HealthWarning  HealthStatus = "warning"
	HealthCritical HealthStatus = "critical"
)

func (hs HealthStatus) IsHealthy() bool {
	return hs == HealthPassing
}

type ServiceHealthEntry struct {
	ServiceID   string
	ServiceName string
	Status      HealthStatus
}

type CoreService struct {
	model.ActorService
	compCtrl      compCtrl.ComputeController
	conf          *model.HCluster
	stateMgrRef   *actor.PID
	graph         *graph.ClusterGraph
	registrar     ServiceRegistrar
	healthQuerier HealthQuerier
}

func (cs *CoreService) SetRegistrar(r ServiceRegistrar) {
	cs.registrar = r
}

func (cs *CoreService) SetHealthQuerier(q HealthQuerier) {
	cs.healthQuerier = q
}

func (cs *CoreService) SetConfig(conf *model.HCluster) {
	cs.conf = conf
}

func (cs *CoreService) GetConfig() *model.HCluster {
	return cs.conf
}

func (cs *CoreService) SetGraph(g *graph.ClusterGraph) {
	cs.graph = g
}

func (cs *CoreService) GetGraph() *graph.ClusterGraph {
	return cs.graph
}

func (cs *CoreService) GetNodes() []*compute.Node {
	if cs.graph == nil {
		return nil
	}
	return cs.graph.Nodes()
}

func (cs *CoreService) CompCtrl() compCtrl.ComputeController {
	return cs.compCtrl
}

func (cs *CoreService) WaitForNodeExit(ctx context.Context, name string) (int64, error) {
	if cs.graph == nil {
		return -1, fmt.Errorf("no graph set")
	}
	node := cs.graph.Get(name)
	if node == nil {
		return -1, fmt.Errorf("node %s not found", name)
	}
	exitCode, err := cs.compCtrl.WaitForExit(ctx, node)
	if err != nil {
		return exitCode, err
	}
	node.Status = compute.Down
	return exitCode, nil
}

func (cs *CoreService) CreateAndStartNode(ctx context.Context, svc model.HService, networkName string) (*compute.Node, error) {
	node := NodeFromService(svc)
	node.Networks = append(node.Networks, networkName)

	id, err := cs.compCtrl.CreateNode(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", svc.Name, err)
	}
	node.Id = id

	if err := cs.compCtrl.StartNode(ctx, node); err != nil {
		return node, fmt.Errorf("start %s: %w", svc.Name, err)
	}

	cs.registerNode(node)
	return node, nil
}

func (cs *CoreService) ValidateCluster() error {
	if cs.conf == nil {
		return fmt.Errorf("No cluster config provided")
	}

	valid, err := cs.conf.IsValid()
	if err != nil {
		return fmt.Errorf("Error validating cluster config: %s", err)
	}

	if !valid {
		return fmt.Errorf("Cluster config is invalid")
	}

	return nil
}

func NodeFromService(svc model.HService) *compute.Node {
	opts := []compute.NodeOption{
		compute.WithName(svc.Name),
		compute.WithCmd(svc.Command),
		compute.WithEntrypoint(svc.Entrypoint),
		compute.WithPorts(svc.Ports),
		compute.WithExpose(svc.Expose),
		compute.WithVolumes(svc.Volumes),
		compute.WithEnv(svc.Environment),
		compute.WithEnvFile(svc.EnvFile),
		compute.WithHostname(svc.Hostname),
		compute.WithWorkingDir(svc.WorkingDir),
		compute.WithUser(svc.User),
		compute.WithLabels(svc.Labels),
		compute.WithDependsOn(svc.DependsOn),
		compute.WithRestart(compute.RestartPolicy(svc.Restart)),
		compute.WithReplicas(svc.Replicas),
		compute.WithNetworks(svc.Networks),
		func() compute.NodeOption {
			switch {
			case svc.Build != nil:
				return compute.WithContext(&compute.Context{
					Path:   svc.Build.Context,
					File:   svc.Build.Dockerfile,
					Args:   svc.Build.Args,
					Target: svc.Build.Target,
				})
			default:
				return compute.WithImage(svc.Image)
			}
		}(),
	}

	for _, hc := range svc.Healthchecks {
		if hc.Test != "" {
			opts = append(opts, compute.WithHealthcheck(&compute.Healthcheck{
				Test:        hc.Test,
				Interval:    hc.Interval,
				Timeout:     hc.Timeout,
				Retries:     hc.Retries,
				StartPeriod: hc.StartPeriod,
			}))
			break
		}
	}

	if svc.Resources != nil {
		opts = append(opts, compute.WithResources(&compute.Resources{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}))
	}

	return compute.NewNode(opts...)
}

func (cs *CoreService) GenGraph(svcs []model.HService) (*graph.ClusterGraph, error) {
	nodes := []*compute.Node{}
	deps := make(map[string][]string, len(svcs))

	for _, svc := range svcs {
		deps[svc.Name] = svc.DependsOn
		nodes = append(nodes, NodeFromService(svc))
	}

	topo, err := graph.New(deps)
	if err != nil {
		return nil, fmt.Errorf("failed to build topology: %w", err)
	}

	cg, err := graph.NewClusterGraph(topo, nodes)
	if err != nil {
		return nil, fmt.Errorf("failed to build cluster graph: %w", err)
	}

	return cg, nil
}

func (cs *CoreService) CreateCluster(ctx context.Context) error {
	failed := make(map[string]string)
	err := cs.ValidateCluster()
	if err != nil {
		return err
	}

	networkName := "helios-" + cs.conf.Name
	if err := cs.compCtrl.CreateNetwork(ctx, networkName); err != nil {
		return fmt.Errorf("failed to create network: %w", err)
	}

	cg, err := cs.GenGraph(cs.conf.Services)
	if err != nil {
		return err
	}

	levels, err := cg.Levels()
	if err != nil {
		return err
	}

	for _, level := range levels {
		for _, n := range level {
			n.Networks = append(n.Networks, networkName)
			var id string
			if id, err = cs.compCtrl.CreateNode(ctx, n); err != nil {
				failed[n.Name] = err.Error()
			}
			n.Id = id
		}
	}

	cs.SetGraph(cg)

	if len(failed) != 0 {
		return fmt.Errorf("The following nodes failed to create => %s", failed)
	}

	return nil
}

func (cs *CoreService) StartCluster(ctx context.Context) error {
	failed := make(map[string]string)
	err := cs.ValidateCluster()
	if err != nil {
		return err
	}

	levels, err := cs.graph.Levels()
	if err != nil {
		return err
	}

	for _, level := range levels {
		for _, n := range level {
			if err := cs.compCtrl.StartNode(ctx, n); err != nil {
				failed[n.Id] = err.Error()
			} else {
				cs.registerNode(n)
			}
		}
	}

	if len(failed) != 0 {
		return fmt.Errorf("The following nodes failed to start => %s", failed)
	}

	return nil
}

func (cs *CoreService) StopCluster(ctx context.Context) error {
	failed := make(map[string]string)
	err := cs.ValidateCluster()
	if err != nil {
		return err
	}

	levels, err := cs.graph.ReverseLevels()
	if err != nil {
		return err
	}

	for _, level := range levels {
		for _, n := range level {
			if err := cs.compCtrl.StopNode(ctx, n); err != nil {
				failed[n.Id] = err.Error()
			}
		}
	}

	if len(failed) != 0 {
		return fmt.Errorf("The following nodes failed to stop => %s", failed)
	}

	return nil
}

func (cs *CoreService) TeardownCluster(ctx context.Context) error {
	failed := make(map[string]string)
	err := cs.ValidateCluster()
	if err != nil {
		return err
	}

	levels, err := cs.graph.ReverseLevels()
	if err != nil {
		return err
	}

	for _, level := range levels {
		for _, n := range level {
			cs.deregisterNode(n)
			if err := cs.compCtrl.RemoveNode(ctx, n); err != nil {
				failed[n.Id] = err.Error()
			}
		}
	}

	if len(failed) != 0 {
		return fmt.Errorf("Failed to destroy the following nodes => %s", failed)
	}

	networkName := "helios-" + cs.conf.Name
	_ = cs.compCtrl.RemoveNetwork(ctx, networkName)

	return nil
}

func (cs *CoreService) PlanUpdate(desired *model.HCluster) (*graph.Plan, error) {
	if cs.graph == nil {
		return nil, fmt.Errorf("no current graph to diff against")
	}

	targets := make([]graph.DiffTarget, len(desired.Services))
	deps := make(map[string][]string, len(desired.Services))
	for i, svc := range desired.Services {
		targets[i] = graph.DiffTarget{
			Name:       svc.Name,
			Image:      svc.Image,
			Command:    svc.Command,
			Entrypoint: svc.Entrypoint,
			Restart:    compute.RestartPolicy(svc.Restart),
			Replicas:   svc.Replicas,
			DependsOn:  svc.DependsOn,
		}
		deps[svc.Name] = svc.DependsOn
	}

	return graph.Diff(targets, deps, cs.graph)
}

func (cs *CoreService) ApplyPlan(ctx context.Context, plan *graph.Plan, desired *model.HCluster) error {
	if plan == nil || !plan.HasChanges() {
		return nil
	}

	svcMap := make(map[string]model.HService, len(desired.Services))
	for _, svc := range desired.Services {
		svcMap[svc.Name] = svc
	}

	failed := make(map[string]string)
	networkName := "helios-" + cs.conf.Name
	applied := make(map[string]*compute.Node)

	for _, level := range plan.Levels() {
		for _, action := range level {
			var err error
			switch action.Op {
			case graph.OpCreate:
				node, createErr := cs.applyCreate(ctx, svcMap[action.Name], networkName)
				if createErr != nil {
					err = createErr
				} else {
					applied[action.Name] = node
				}
			case graph.OpUpdate:
				node, updateErr := cs.applyUpdate(ctx, action.Node, svcMap[action.Name], networkName)
				if updateErr != nil {
					err = updateErr
				} else {
					applied[action.Name] = node
				}
			case graph.OpDestroy:
				err = cs.applyDestroy(ctx, action.Node)
			case graph.OpNoop:
				continue
			}
			if err != nil {
				failed[action.Name] = err.Error()
			}
		}
	}

	newGraph, err := cs.GenGraph(desired.Services)
	if err != nil {
		return fmt.Errorf("rebuilding graph after apply: %w", err)
	}

	for _, n := range newGraph.Nodes() {
		if created, ok := applied[n.Name]; ok {
			n.Id = created.Id
			n.Status = created.Status
		} else if old := cs.graph.Get(n.Name); old != nil {
			n.Id = old.Id
			n.Status = old.Status
		}
	}

	cs.SetGraph(newGraph)
	cs.conf = desired

	if len(failed) != 0 {
		return fmt.Errorf("the following actions failed => %v", failed)
	}

	return nil
}

func RegistrationFromService(svc model.HService, node *compute.Node, clusterName string) ServiceRegistration {
	reg := ServiceRegistration{
		ID:      node.Id,
		Name:    svc.Name,
		Address: svc.Hostname,
		Tags:    []string{"helios"},
		Meta:    map[string]string{"cluster": clusterName},
	}

	for _, hc := range svc.Healthchecks {
		shc := ServiceHealthcheck{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			GRPCUseTLS:             hc.GRPCUseTLS,
			TLSSkipVerify:          hc.TLSSkipVerify,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		}
		if hc.Test != "" {
			shc.DockerContainerID = node.Id
			shc.Shell = "/bin/sh"
			shc.Args = []string{hc.Test}
		} else if len(hc.Args) > 0 {
			shc.Args = hc.Args
		}
		reg.Healthchecks = append(reg.Healthchecks, shc)
	}

	return reg
}

func (cs *CoreService) registerNode(node *compute.Node) {
	if cs.registrar == nil || node.Id == "" {
		return
	}

	svc := cs.findService(node.Name)
	if svc == nil {
		return
	}

	reg := RegistrationFromService(*svc, node, cs.conf.Name)
	_ = cs.registrar.RegisterService(reg)
}

func (cs *CoreService) findService(name string) *model.HService {
	if cs.conf == nil {
		return nil
	}
	for i := range cs.conf.Services {
		if cs.conf.Services[i].Name == name {
			return &cs.conf.Services[i]
		}
	}
	return nil
}

func (cs *CoreService) deregisterNode(node *compute.Node) {
	if cs.registrar == nil || node.Id == "" {
		return
	}
	_ = cs.registrar.DeregisterService(node.Id)
}

func (cs *CoreService) applyCreate(ctx context.Context, svc model.HService, network string) (*compute.Node, error) {
	node := NodeFromService(svc)
	node.Networks = append(node.Networks, network)

	id, err := cs.compCtrl.CreateNode(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", svc.Name, err)
	}
	node.Id = id

	if err := cs.compCtrl.StartNode(ctx, node); err != nil {
		return node, fmt.Errorf("start %s: %w", svc.Name, err)
	}

	cs.registerNode(node)
	return node, nil
}

func (cs *CoreService) applyUpdate(ctx context.Context, old *compute.Node, svc model.HService, network string) (*compute.Node, error) {
	cs.deregisterNode(old)

	if old.Status == compute.Up {
		if err := cs.compCtrl.StopNode(ctx, old); err != nil {
			return nil, fmt.Errorf("stop %s for update: %w", old.Name, err)
		}
	}

	if old.Status == compute.Created || old.Status == compute.Down {
		if err := cs.compCtrl.RemoveNode(ctx, old); err != nil {
			return nil, fmt.Errorf("remove %s for update: %w", old.Name, err)
		}
	}

	return cs.applyCreate(ctx, svc, network)
}

func (cs *CoreService) applyDestroy(ctx context.Context, node *compute.Node) error {
	cs.deregisterNode(node)

	if node.Status == compute.Up {
		if err := cs.compCtrl.StopNode(ctx, node); err != nil {
			return fmt.Errorf("stop %s: %w", node.Name, err)
		}
	}

	if node.Status == compute.Created || node.Status == compute.Down {
		if err := cs.compCtrl.RemoveNode(ctx, node); err != nil {
			return fmt.Errorf("remove %s: %w", node.Name, err)
		}
	}

	return nil
}

func (cs CoreService) Receive(actx actor.Context) {
	switch actx.Message().(type) {
	case *actor.Started:
		fmt.Println("Started Core ActorService")
	}
}

type CoreArgs struct {
	Stub       *compCtrl.ComputeController
	Conf       *model.HCluster
	ScalerArgs compCtrl.ControllerArgs
	Registrar  ServiceRegistrar
}

func NewCoreService(ctx context.Context, args CoreArgs) CoreService {
	var ctrl compCtrl.ComputeController
	if args.Stub != nil {
		ctrl = *args.Stub
	} else {
		var err error
		ctrl, err = compCtrl.NewComputeController(ctx, args.ScalerArgs)
		if err != nil {
			panic(err)
		}
	}

	return CoreService{
		ActorService: model.NewBaseActorService("Core"),
		conf:         args.Conf,
		compCtrl:     ctrl,
		registrar:    args.Registrar,
	}
}
