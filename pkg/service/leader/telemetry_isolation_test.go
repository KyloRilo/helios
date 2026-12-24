package leader

import (
	"fmt"
	"net"
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
)

const defaultMetricsAddr = ":2222"

func TestNonStubLeaderDetectsPreexistingMetricsBind(t *testing.T) {
	preexisting := holdMetricsPort(t)
	t.Cleanup(func() { _ = preexisting.Close() })
	requireMetricsPortBound(t)

	var observed []actor.ListenerState
	telemetry := &actor.TelemetryConfig{
		Mode: actor.TelemetryNoop,
		Listen: func(network, addr string) (net.Listener, error) {
			return nil, fmt.Errorf("unexpected listener bind attempt on %s", addr)
		},
		ListenerObserver: func(state actor.ListenerState) {
			observed = append(observed, state)
		},
	}
	registry := infra.NewRegistry()
	if err := registry.Register(newRecordingProvider("docker")); err != nil {
		t.Fatal(err)
	}
	leader, err := NewLeader(t.Context(), LeaderArgs{
		Conf: &model.LeaderConfig{
			Name:        "leader-1",
			ClusterName: "prod",
			Host:        "127.0.0.1",
			Port:        16330,
		},
		Telemetry: telemetry,
		CoreArgs: core.CoreArgs{
			Registry:   registry,
			Expanders:  infra.NewDefaultExpanderRegistry(),
			StateStore: &leaderHydrationStore{},
		},
	})
	if err != nil {
		t.Fatalf("NewLeader with pre-existing %s bind: %v", defaultMetricsAddr, err)
	}
	if leader == nil {
		t.Fatal("expected leader")
	}
	if len(observed) != 0 {
		t.Fatalf("no-op telemetry attempted listener setup with pre-existing %s bind: %+v", defaultMetricsAddr, observed)
	}
	if state := leader.clusterCtrl.MetricsListenerState(); state.Started || state.Addr != "" || state.Err != nil {
		t.Fatalf("no-op telemetry reached listener setup with pre-existing %s bind: %+v", defaultMetricsAddr, state)
	}

	if err := preexisting.Close(); err != nil {
		t.Fatalf("release pre-existing %s listener: %v", defaultMetricsAddr, err)
	}
	requireMetricsPortAvailable(t)
}

func holdMetricsPort(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", defaultMetricsAddr)
	if err != nil {
		t.Fatalf("pre-existing %s bind detected before normal-leader construction: %v", defaultMetricsAddr, err)
	}
	return listener
}

func requireMetricsPortBound(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", defaultMetricsAddr)
	if err == nil {
		_ = listener.Close()
		t.Fatalf("pre-existing %s listener was not detected", defaultMetricsAddr)
	}
}

func requireMetricsPortAvailable(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", defaultMetricsAddr)
	if err != nil {
		t.Fatalf("new listener/bind state remains on %s after releasing the pre-existing listener: %v", defaultMetricsAddr, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("release %s bind probe: %v", defaultMetricsAddr, err)
	}
}

func TestNonStubLeaderTelemetryIsListenerFree(t *testing.T) {
	newListener := func() (*actor.TelemetryConfig, *[]actor.ListenerState) {
		var observed []actor.ListenerState
		return &actor.TelemetryConfig{
			Mode: actor.TelemetryNoop,
			Listen: func(network, addr string) (net.Listener, error) {
				return nil, fmt.Errorf("unexpected listener bind attempt on %s", addr)
			},
			ListenerObserver: func(state actor.ListenerState) {
				observed = append(observed, state)
			},
		}, &observed
	}

	telemetry, observed := newListener()
	registry := infra.NewRegistry()
	if err := registry.Register(newRecordingProvider("docker")); err != nil {
		t.Fatal(err)
	}
	leader, err := NewLeader(t.Context(), LeaderArgs{
		Conf: &model.LeaderConfig{
			Name:        "leader-1",
			ClusterName: "prod",
			Host:        "127.0.0.1",
			Port:        16330,
		},
		Telemetry: telemetry,
		CoreArgs: core.CoreArgs{
			Registry:   registry,
			Expanders:  infra.NewDefaultExpanderRegistry(),
			StateStore: &leaderHydrationStore{},
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	if leader == nil {
		t.Fatal("expected leader")
	}
	if len(*observed) != 0 {
		t.Fatalf("no-op telemetry attempted listener setup: %+v", *observed)
	}
	if state := leader.clusterCtrl.MetricsListenerState(); state.Started || state.Addr != "" || state.Err != nil {
		t.Fatalf("no-op telemetry reached listener setup: %+v", state)
	}
	if state := leader.clusterCtrl.MetricsListenerState(); state.Started || state.Err != nil {
		t.Fatalf("normal leader metrics listener state = %+v, want inert", state)
	}

	historyTelemetry, historyObserved := newListener()
	history := newDurableHistoryLeaderWithTelemetry(t, genClusterConfig(), newRecordingProvider("docker"), historyTelemetry)
	if history == nil {
		t.Fatal("expected durable history leader")
	}
	if len(*historyObserved) != 0 {
		t.Fatalf("no-op telemetry attempted listener setup: %+v", *historyObserved)
	}
	if state := history.clusterCtrl.MetricsListenerState(); state.Started || state.Addr != "" || state.Err != nil {
		t.Fatalf("no-op telemetry reached listener setup: %+v", state)
	}
	if state := history.clusterCtrl.MetricsListenerState(); state.Started || state.Err != nil {
		t.Fatalf("durable leader metrics listener state = %+v, want inert", state)
	}
	if historyTelemetry.Gatherer == nil {
		t.Fatal("noop telemetry did not expose its isolated gatherer")
	}
}
