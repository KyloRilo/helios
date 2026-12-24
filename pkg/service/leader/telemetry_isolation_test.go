package leader

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
)

func TestNonStubLeaderTelemetryIsListenerFree(t *testing.T) {
	newListener := func() (*actor.TelemetryConfig, *[]actor.ListenerState) {
		var observed []actor.ListenerState
		return &actor.TelemetryConfig{
			Mode: actor.TelemetryNoop,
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
