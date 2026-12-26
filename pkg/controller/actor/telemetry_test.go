package actor

import (
	"errors"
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

func TestInitOtelReportsInjectedBindFailure(t *testing.T) {
	const port = 23456
	wantAddr := fmt.Sprintf(":%d", port)
	bindErr := errors.New("injected metrics bind failure")
	listenCalls := 0

	var observed ListenerState
	telemetry := &TelemetryConfig{
		Listen: func(network, addr string) (net.Listener, error) {
			listenCalls++
			if network != "tcp" {
				t.Fatalf("listener network = %q, want tcp", network)
			}
			if addr != wantAddr {
				t.Fatalf("listener address = %q, want %q", addr, wantAddr)
			}
			return nil, bindErr
		},
		ListenerObserver: func(state ListenerState) { observed = state },
	}
	providers, err := initOtel(t.Context(), OtelConfig{
		ServiceName: "test",
		MetricsPort: port,
		Telemetry:   telemetry,
	})
	if err == nil {
		t.Fatal("expected injected metrics bind failure")
	}
	if providers != nil {
		t.Fatalf("failed initialization returned providers: %+v", providers)
	}
	if listenCalls != 1 {
		t.Fatalf("listener bind attempts = %d, want 1", listenCalls)
	}
	if observed.Started {
		t.Fatal("bind failure started a listener")
	}
	if !errors.Is(observed.Err, bindErr) {
		t.Fatalf("listener error = %v, want injected bind failure", observed.Err)
	}
	if observed.Addr != wantAddr {
		t.Fatalf("listener address = %q, want %q", observed.Addr, wantAddr)
	}
	if telemetry.Gatherer == nil {
		t.Fatal("telemetry did not expose its isolated gatherer")
	}
}

func TestInitOtelDefaultStartsListener(t *testing.T) {
	listener := newInertListener()
	defer listener.Close()
	var observed ListenerState
	telemetry := &TelemetryConfig{
		Listen: func(network, addr string) (net.Listener, error) {
			if network != "tcp" {
				t.Fatalf("listener network = %q, want tcp", network)
			}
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
