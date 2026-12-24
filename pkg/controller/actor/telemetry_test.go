package actor

import (
	"errors"
	"net"
	"testing"
)

type inertListener struct {
	closed chan struct{}
}

func newInertListener() *inertListener {
	return &inertListener{closed: make(chan struct{})}
}

func (l *inertListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *inertListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *inertListener) Addr() net.Addr { return inertAddr("127.0.0.1:2222") }

type inertAddr string

func (a inertAddr) Network() string { return "tcp" }
func (a inertAddr) String() string  { return string(a) }

func TestInitOtelNoopDoesNotStartListener(t *testing.T) {
	listenCalls := 0
	telemetry := &TelemetryConfig{
		Mode: TelemetryNoop,
		Listen: func(network, addr string) (net.Listener, error) {
			listenCalls++
			return newInertListener(), nil
		},
	}
	providers, err := initOtel(t.Context(), OtelConfig{
		ServiceName: "test",
		Telemetry:   telemetry,
	})
	if err != nil {
		t.Fatalf("initOtel: %v", err)
	}
	if providers.Listener.Started {
		t.Fatalf("noop telemetry started listener on %s", providers.Listener.Addr)
	}
	if listenCalls != 0 {
		t.Fatalf("noop telemetry attempted %d listener starts", listenCalls)
	}
	if telemetry.Gatherer == nil {
		t.Fatal("noop telemetry did not expose its isolated gatherer")
	}
}

func TestInitOtelReportsAndFailsOnOccupiedMetricsPort(t *testing.T) {
	bindErr := errors.New("address already in use")
	var observed ListenerState
	_, err := initOtel(t.Context(), OtelConfig{
		ServiceName: "test",
		MetricsPort: 2222,
		Telemetry: &TelemetryConfig{
			Listen: func(network, addr string) (net.Listener, error) {
				return nil, bindErr
			},
			ListenerObserver: func(state ListenerState) { observed = state },
		},
	})
	if err == nil {
		t.Fatal("expected occupied metrics port to fail")
	}
	if observed.Started {
		t.Fatal("listener unexpectedly started")
	}
	if !errors.Is(observed.Err, bindErr) {
		t.Fatalf("listener error = %v, want %v", observed.Err, bindErr)
	}
	if observed.Addr != ":2222" {
		t.Fatalf("listener address = %q, want :2222", observed.Addr)
	}
}

func TestInitOtelDefaultStartsListener(t *testing.T) {
	listener := newInertListener()
	defer listener.Close()
	var observed ListenerState
	telemetry := &TelemetryConfig{
		Listen: func(network, addr string) (net.Listener, error) {
			if addr != ":2222" {
				t.Fatalf("listener address = %q, want :2222", addr)
			}
			return listener, nil
		},
		ListenerObserver: func(state ListenerState) { observed = state },
	}
	providers, err := initOtel(t.Context(), OtelConfig{
		ServiceName: "test",
		Telemetry:   telemetry,
	})
	if err != nil {
		t.Fatalf("initOtel: %v", err)
	}
	if !providers.Listener.Started || !observed.Started {
		t.Fatalf("default telemetry did not report a started listener: %+v", providers.Listener)
	}
	if observed.Addr != ":2222" {
		t.Fatalf("listener address = %q, want :2222", observed.Addr)
	}
	if telemetry.Gatherer == nil {
		t.Fatal("default telemetry did not expose its isolated gatherer")
	}
}
