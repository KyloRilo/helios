package leader

import (
	"errors"
	"net"
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
)

func TestNonStubLeaderReportsInjectedMetricsBindFailure(t *testing.T) {
	bindErr := errors.New("injected metrics bind failure")
	listenCalls := 0

	var observed []actor.ListenerState
	telemetry := &actor.TelemetryConfig{
		Listen: func(network, addr string) (net.Listener, error) {
			listenCalls++
			if network != "tcp" {
				t.Fatalf("listener network = %q, want tcp", network)
			}
			if addr != ":2222" {
				t.Fatalf("listener address = %q, want :2222", addr)
			}
			return nil, bindErr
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
	if err == nil {
		t.Fatal("expected injected metrics bind failure")
	}
	if leader != nil {
		t.Fatalf("failed initialization returned a leader: %+v", leader)
	}
	if listenCalls != 1 {
		t.Fatalf("listener bind attempts = %d, want 1", listenCalls)
	}
	if len(observed) != 1 {
		t.Fatalf("listener observations = %d, want 1: %+v", len(observed), observed)
	}
	if observed[0].Started {
		t.Fatalf("bind failure started a listener: %+v", observed[0])
	}
	if !errors.Is(observed[0].Err, bindErr) {
		t.Fatalf("listener error = %v, want injected bind failure", observed[0].Err)
	}
	if observed[0].Addr != ":2222" {
		t.Fatalf("listener address = %q, want :2222", observed[0].Addr)
	}
	if telemetry.Gatherer == nil {
		t.Fatal("telemetry did not expose its isolated gatherer")
	}
}

func TestNonStubLeaderTelemetryIsListenerFree(t *testing.T) {
	newListener := func() (*actor.TelemetryConfig, *[]actor.ListenerState) {
		var observed []actor.ListenerState
		return &actor.TelemetryConfig{
			Mode: actor.TelemetryNoop,
			Listen: func(network, addr string) (net.Listener, error) {
				return nil, errors.New("unexpected listener bind attempt on " + addr)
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
