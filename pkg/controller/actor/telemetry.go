package actor

import (
	"net"

	"github.com/prometheus/client_golang/prometheus"
)

// TelemetryMode selects the telemetry implementation used by an actor system.
// The zero value preserves the production metrics listener on :2222.
type TelemetryMode string

const (
	TelemetryDefault TelemetryMode = ""
	TelemetryNoop    TelemetryMode = "noop"
)

// ListenerState reports what happened when telemetry tried to start its
// Prometheus HTTP listener. Addr and Err describe the bind attempt. A
// Stopped event is reported if the serving loop exits after a successful
// start, so callers can distinguish a live listener from a dead one.
type ListenerState struct {
	Started bool
	Addr    string
	Err     error
}

// ListenFunc creates the metrics listener. It is injectable so tests can
// exercise bind failures without opening a host socket.
type ListenFunc func(network, addr string) (net.Listener, error)

// TelemetryConfig is an explicit telemetry/listener seam. Tests use
// TelemetryNoop to avoid any process-wide listener or registry state.
type TelemetryConfig struct {
	Mode             TelemetryMode
	ListenerObserver func(ListenerState)
	Listen           ListenFunc
	Registerer       prometheus.Registerer
	Gatherer         prometheus.Gatherer
}

func (c *TelemetryConfig) listenerObserver(state ListenerState) {
	if c != nil && c.ListenerObserver != nil {
		c.ListenerObserver(state)
	}
}

func (c *TelemetryConfig) listen(addr string) (net.Listener, error) {
	if c != nil && c.Listen != nil {
		return c.Listen("tcp", addr)
	}
	return net.Listen("tcp", addr)
}

func (c *TelemetryConfig) prometheus() (prometheus.Registerer, prometheus.Gatherer) {
	registerer := c.Registerer
	gatherer := c.Gatherer
	if registerer == nil {
		if r, ok := gatherer.(prometheus.Registerer); ok {
			registerer = r
		}
	}
	if registerer == nil {
		registerer = prometheus.NewRegistry()
	}
	if gatherer == nil {
		if g, ok := registerer.(prometheus.Gatherer); ok {
			gatherer = g
		} else {
			gatherer = prometheus.NewRegistry()
		}
	}
	c.Registerer = registerer
	c.Gatherer = gatherer
	return registerer, gatherer
}
