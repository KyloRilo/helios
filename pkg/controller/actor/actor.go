package actor

import (
	"context"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	consulCtrl "github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/asynkron/protoactor-go/actor"
	"github.com/asynkron/protoactor-go/actor/middleware/opentracing"
	"github.com/asynkron/protoactor-go/cluster"
	"github.com/asynkron/protoactor-go/cluster/clusterproviders/consul"
	"github.com/asynkron/protoactor-go/cluster/identitylookup/disthash"
	"github.com/asynkron/protoactor-go/remote"
	"go.opentelemetry.io/otel/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type ClusterConfig struct {
	Consul       *consulCtrl.ConsulController
	Host         string
	Port         int
	Name         string
	MetricsPort  int
	OTLPEndpoint string
	Telemetry    *TelemetryConfig
	SrvcGens     func() []model.ActorService
}

type runMode int

const (
	runModeUnstarted runMode = iota
	runModeMember
	runModeClient
)

type ActorSysController struct {
	id             cluster.IdentityLookup
	ctx            *actor.RootContext
	cluster        *cluster.Cluster
	tracerProvider *sdktrace.TracerProvider
	meterProvider  metric.MeterProvider
	listener       ListenerState
	mode           runMode
	advertisedHost string
	advertisedPort int
}

// MetricsListenerState reports whether actor construction started the
// Prometheus metrics listener. A zero value means no listener was attempted
// (the telemetry no-op path) or construction did not reach telemetry setup.
func (cc *ActorSysController) MetricsListenerState() ListenerState {
	if cc == nil {
		return ListenerState{}
	}
	return cc.listener
}

// MeterProvider returns the OTel meter provider created for this actor system.
// It is nil for client-only controllers and may be used to wire application
// instruments to the same Prometheus/OTLP pipeline as Proto.Actor.
func (cc *ActorSysController) MeterProvider() metric.MeterProvider {
	if cc == nil {
		return nil
	}
	return cc.meterProvider
}

// AdvertisedAddress returns the address other cluster members use to reach
// this client. It is empty until an advertised host is configured.
func (cc *ActorSysController) AdvertisedAddress() string {
	if cc == nil || cc.advertisedHost == "" {
		return ""
	}
	return net.JoinHostPort(cc.advertisedHost, strconv.Itoa(cc.advertisedPort))
}

func (cc *ActorSysController) Shutdown() {
	if cc.tracerProvider != nil {
		_ = cc.tracerProvider.Shutdown(context.Background())
	}

	if cc.mode == runModeClient {
		cc.shutdownClient()
		return
	}
	cc.cluster.Shutdown(true)
}

func (cc *ActorSysController) shutdownClient() {
	if cc.cluster == nil {
		return
	}
	// Do not call cluster.Shutdown: it touches the Gossiper that StartClient
	// never starts. Do not call ClusterProvider.Shutdown either: its Consul
	// monitor goroutine races with the provider's shutdown flag, and client
	// callers exit immediately after this method. Member shutdown keeps the
	// full graceful cluster shutdown path.
	if cc.cluster.IdentityLookup != nil {
		cc.cluster.IdentityLookup.Shutdown()
	}
	if cc.cluster.Remote != nil {
		cc.cluster.Remote.Shutdown(true)
	}
	cc.cluster.ActorSystem.Shutdown()
}

func (cc *ActorSysController) Start() {
	cc.cluster.StartMember()
	cc.mode = runModeMember
}

func (cc *ActorSysController) StartClient() {
	cc.cluster.StartClient()
	cc.mode = runModeClient
}

func (cc ActorSysController) Request(identity, kind string, msg interface{}, opts ...cluster.GrainCallOption) (interface{}, error) {
	return cc.cluster.Request(identity, kind, msg, opts...)
}

func (cc ActorSysController) LogClusterEvents() {
	cc.cluster.ActorSystem.EventStream.Subscribe(func(evt interface{}) {
		switch e := evt.(type) {
		case *cluster.MemberJoinedEvent:
			log.Printf("Node joined: %s (%s)", e.Name(), e.Host)
			log.Printf("Member Kids: %v", e.GetKinds())
		case *cluster.MemberLeftEvent:
			log.Printf("Node left: %s", e.Name())
		}
	})
}

func (ac ActorSysController) LogMembers() {
	for {
		for _, member := range ac.cluster.MemberList.Members().Members() {
			log.Printf("Discovered member: %s", member.Id)
			log.Printf("Member Host: %s (%s)", member.Host, member.Address())
			log.Printf("Member Kinds: %v", member.GetKinds())
		}
		time.Sleep(15 * time.Second)
	}
}

// ClientConfig is the minimal config needed to connect to the cluster as a client.
type ClientConfig struct {
	Consul *consulCtrl.ConsulController
	Name   string
	Host   string
	Port   int
	// AdvertisedHost is the host other members should use to reach this client.
	// It may include a port; otherwise the listener port is used.
	AdvertisedHost string
}

// NewActorClientController creates a cluster client that can send messages to
// actor grains but does not host any grains itself.
func NewActorClientController(cfg *ClientConfig) (*ActorSysController, error) {
	id := disthash.New()

	advertisedHost := strings.TrimSpace(cfg.AdvertisedHost)
	var advertisedPort int
	if advertisedHost != "" {
		host, port, err := splitAdvertisedHost(advertisedHost, cfg.Port)
		if err != nil {
			return nil, err
		}
		advertisedHost = host
		advertisedPort = port
	}

	port := cfg.Port
	if advertisedHost == "" {
		config := remote.Configure(cfg.Host, port)
		prvdr, err := consul.NewWithConfig(cfg.Consul.ClusterProviderConfig())
		if err != nil {
			return nil, fmt.Errorf("creating consul cluster provider: %w", err)
		}
		sys := actor.NewActorSystem()
		clusterConf := cluster.Configure(cfg.Name, prvdr, id, config)
		c := cluster.New(sys, clusterConf)
		return &ActorSysController{ctx: sys.Root, id: id, cluster: c}, nil
	}

	if port == 0 {
		port = advertisedPort
	}
	if port == 0 {
		return nil, fmt.Errorf("advertised client address requires a listener port")
	}
	if advertisedPort != 0 && advertisedPort != port {
		return nil, fmt.Errorf("advertised port %d does not match listener port %d", advertisedPort, port)
	}

	config := remote.Configure(cfg.Host, port, remote.WithAdvertisedHost(net.JoinHostPort(advertisedHost, strconv.Itoa(port))))
	prvdr, err := consul.NewWithConfig(cfg.Consul.ClusterProviderConfig())
	if err != nil {
		return nil, fmt.Errorf("creating consul cluster provider: %w", err)
	}

	sys := actor.NewActorSystem()
	clusterConf := cluster.Configure(cfg.Name, prvdr, id, config)
	c := cluster.New(sys, clusterConf)

	return &ActorSysController{
		ctx:            sys.Root,
		id:             id,
		cluster:        c,
		advertisedHost: advertisedHost,
		advertisedPort: port,
	}, nil
}

func NewActorSysController(cfg *ClusterConfig) (*ActorSysController, error) {
	id := disthash.New()

	config := remote.Configure(cfg.Host, cfg.Port)
	prvdr, err := consul.NewWithConfig(cfg.Consul.ClusterProviderConfig())
	if err != nil {
		return nil, fmt.Errorf("creating consul cluster provider: %w", err)
	}

	metricsPort := cfg.MetricsPort
	if metricsPort == 0 {
		metricsPort = 2222
	}

	otelCfg := OtelConfig{
		ServiceName:  cfg.Name,
		OTLPEndpoint: cfg.OTLPEndpoint,
		MetricsPort:  metricsPort,
		Telemetry:    cfg.Telemetry,
	}
	providers, err := initOtel(context.Background(), otelCfg)
	if err != nil {
		return nil, fmt.Errorf("otel init: %w", err)
	}

	sys := actor.NewActorSystem(actor.WithMetricProviders(providers.MeterProvider))

	kinds := []*cluster.Kind{}
	for _, srvc := range cfg.SrvcGens() {
		props := actor.PropsFromProducer(func() actor.Actor {
			return srvc
		}, actor.WithSpawnMiddleware(opentracing.TracingMiddleware()))

		kinds = append(kinds, cluster.NewKind(srvc.GetServiceName(), props))
	}

	clusterConf := cluster.Configure(cfg.Name, prvdr, id, config, cluster.WithKinds(kinds...))
	c := cluster.New(sys, clusterConf)
	return &ActorSysController{
		ctx:            sys.Root,
		id:             id,
		cluster:        c,
		tracerProvider: providers.TracerProvider,
		meterProvider:  providers.MeterProvider,
		listener:       providers.Listener,
	}, nil
}
