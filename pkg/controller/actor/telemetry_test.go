package actor

import (
	"fmt"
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
	preexisting, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("bind injected metrics port: %v", err)
	}
	t.Cleanup(func() { _ = preexisting.Close() })
	port := preexisting.Addr().(*net.TCPAddr).Port
	addr := fmt.Sprintf(":%d", port)

	listener, err := net.Listen("tcp", addr)
	if err == nil {
		_ = listener.Close()
		t.Fatalf("pre-existing bind on %s was not detected", addr)
	}

	var observed ListenerState
	telemetry := &TelemetryConfig{
		ListenerObserver: func(state ListenerState) { observed = state },
	}
	_, err = initOtel(t.Context(), OtelConfig{
		ServiceName: "test",
		MetricsPort: port,
		Telemetry:   telemetry,
	})
	if err == nil {
		t.Fatal("expected occupied metrics port to fail")
	}
	if observed.Started {
		t.Fatal("listener unexpectedly started")
	}
	if observed.Err == nil {
		t.Fatal("listener error was discarded")
	}
	if observed.Addr != addr {
		t.Fatalf("listener address = %q, want %q", observed.Addr, addr)
	}
	if telemetry.Gatherer == nil {
		t.Fatal("telemetry did not expose its isolated gatherer")
	}
	if err := preexisting.Close(); err != nil {
		t.Fatalf("release pre-existing %s listener: %v", addr, err)
	}
	listener, err = net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("new listener/bind state remains on %s after failed initialization: %v", addr, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("release %s bind probe: %v", addr, err)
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
