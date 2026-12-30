package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/network"
	apiClient "github.com/moby/moby/client"
)

type fakeNetworkInspector struct {
	result apiClient.NetworkInspectResult
	err    error
	seen   string
	closed bool
}

func (f *fakeNetworkInspector) NetworkInspect(_ context.Context, name string, _ apiClient.NetworkInspectOptions) (apiClient.NetworkInspectResult, error) {
	f.seen = name
	return f.result, f.err
}

func (f *fakeNetworkInspector) Close() error {
	f.closed = true
	return nil
}

func testAddrs(ips ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		addrs := make([]net.Addr, 0, len(ips))
		for _, ip := range ips {
			addrs = append(addrs, &net.IPNet{IP: net.ParseIP(ip), Mask: net.CIDRMask(24, 32)})
		}
		return addrs, nil
	}
}

func inspectWithGateway(gateway string) apiClient.NetworkInspectResult {
	result := apiClient.NetworkInspectResult{}
	if gateway != "" {
		result.Network.IPAM.Config = []network.IPAMConfig{{Gateway: netip.MustParseAddr(gateway)}}
	}
	return result
}

func envFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func noInspector() (dockerNetworkInspector, error) {
	return nil, errors.New("docker unavailable")
}

func reserveTestPort(host string) (int, error) {
	return 17000, nil
}

func TestResolveCLIClientEndpointUsesExplicitAdvertisedAddress(t *testing.T) {
	reserveCalls := 0
	reserve := func(host string) (int, error) {
		reserveCalls++
		if host != "0.0.0.0" {
			t.Fatalf("reserve host = %q", host)
		}
		return 16000, nil
	}
	env := envFrom(map[string]string{
		cliAdvertisedHostEnv: "192.168.65.2",
	})
	endpoint, err := resolveCLIClientEndpoint(context.Background(), "local-dev", env, noInspector, nil, reserve)
	if err != nil {
		t.Fatalf("resolveCLIClientEndpoint: %v", err)
	}
	if reserveCalls != 1 {
		t.Fatalf("reserve calls = %d, want 1", reserveCalls)
	}
	if endpoint.BindHost != "0.0.0.0" {
		t.Fatalf("bind host = %q, want 0.0.0.0", endpoint.BindHost)
	}
	if endpoint.BindPort != 16000 {
		t.Fatalf("bind port = %d, want 16000", endpoint.BindPort)
	}
	if endpoint.AdvertisedHost != "192.168.65.2:16000" {
		t.Fatalf("advertised = %q", endpoint.AdvertisedHost)
	}
}

func TestResolveCLIClientEndpointCompletesExplicitHostPort(t *testing.T) {
	env := envFrom(map[string]string{
		cliAdvertisedHostEnv: "host.docker.internal",
		cliBindHostEnv:       "127.0.0.1",
	})
	endpoint, err := resolveCLIClientEndpoint(context.Background(), "local-dev", env, noInspector, nil, reserveTestPort)
	if err != nil {
		t.Fatalf("resolveCLIClientEndpoint: %v", err)
	}
	if endpoint.AdvertisedHost != "host.docker.internal:17000" {
		t.Fatalf("advertised = %q", endpoint.AdvertisedHost)
	}
	if endpoint.BindHost != "127.0.0.1" || endpoint.BindPort != 17000 {
		t.Fatalf("bind = %s:%d", endpoint.BindHost, endpoint.BindPort)
	}
}

func TestResolveCLIClientEndpointRejectsMalformedAdvertisement(t *testing.T) {
	for _, value := range []string{"host:not-a-port", "host:12345:extra", "bad host", ":1234"} {
		t.Run(value, func(t *testing.T) {
			env := envFrom(map[string]string{cliAdvertisedHostEnv: value})
			if _, err := resolveCLIClientEndpoint(context.Background(), "local-dev", env, noInspector, nil, reserveTestPort); err == nil {
				t.Fatalf("expected malformed %q to fail", value)
			}
		})
	}
}

func TestResolveCLIClientEndpointUsesLocalDockerGateway(t *testing.T) {
	inspector := &fakeNetworkInspector{result: inspectWithGateway("127.0.0.1")}
	env := envFrom(map[string]string{})
	endpoint, err := resolveCLIClientEndpoint(context.Background(), "local-dev", env, func() (dockerNetworkInspector, error) {
		return inspector, nil
	}, testAddrs("127.0.0.1"), func(host string) (int, error) {
		if host != "127.0.0.1" {
			t.Fatalf("reserve host = %q", host)
		}
		return 18000, nil
	})
	if err != nil {
		t.Fatalf("resolveCLIClientEndpoint: %v", err)
	}
	if !inspector.closed {
		t.Fatal("docker client was not closed")
	}
	if inspector.seen != "helios-local-dev" {
		t.Fatalf("network = %q", inspector.seen)
	}
	if endpoint.BindHost != "127.0.0.1" {
		t.Fatalf("bind host = %q, want gateway", endpoint.BindHost)
	}
	if endpoint.BindPort != 18000 {
		t.Fatalf("bind port = %d, want 18000", endpoint.BindPort)
	}
	if endpoint.AdvertisedHost != "127.0.0.1:18000" {
		t.Fatalf("advertised = %q", endpoint.AdvertisedHost)
	}
}

func TestResolveCLIClientEndpointUsesDockerDesktopAlias(t *testing.T) {
	inspector := &fakeNetworkInspector{result: inspectWithGateway("192.168.65.1")}
	env := envFrom(map[string]string{cliDockerNetworkEnv: "custom-network"})
	endpoint, err := resolveCLIClientEndpoint(context.Background(), "local-dev", env, func() (dockerNetworkInspector, error) {
		return inspector, nil
	}, testAddrs("127.0.0.1", "192.168.1.20"), func(host string) (int, error) {
		if host != "0.0.0.0" {
			t.Fatalf("reserve host = %q", host)
		}
		return 19000, nil
	})
	if err != nil {
		t.Fatalf("resolveCLIClientEndpoint: %v", err)
	}
	if inspector.seen != "custom-network" {
		t.Fatalf("network = %q", inspector.seen)
	}
	if endpoint.BindHost != "0.0.0.0" {
		t.Fatalf("bind host = %q, want 0.0.0.0", endpoint.BindHost)
	}
	if endpoint.BindPort != 19000 {
		t.Fatalf("bind port = %d, want 19000", endpoint.BindPort)
	}
	if endpoint.AdvertisedHost != "host.docker.internal:19000" {
		t.Fatalf("advertised host = %q", endpoint.AdvertisedHost)
	}
}

func TestResolveCLIClientEndpointFallsBackToLoopback(t *testing.T) {
	tests := []struct {
		name      string
		inspector dockerNetworkInspectorFactory
	}{
		{name: "docker unavailable", inspector: noInspector},
		{name: "network inspect fails", inspector: func() (dockerNetworkInspector, error) {
			return &fakeNetworkInspector{err: errors.New("not found")}, nil
		}},
		{name: "network has no gateway", inspector: func() (dockerNetworkInspector, error) {
			return &fakeNetworkInspector{result: inspectWithGateway("")}, nil
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, err := resolveCLIClientEndpoint(context.Background(), "local-dev", envFrom(nil), tc.inspector, nil, reserveTestPort)
			if err != nil {
				t.Fatalf("resolveCLIClientEndpoint: %v", err)
			}
			if endpoint.BindHost != "127.0.0.1" || endpoint.BindPort != 0 {
				t.Fatalf("bind = %s:%d", endpoint.BindHost, endpoint.BindPort)
			}
			if endpoint.AdvertisedHost != "" {
				t.Fatalf("advertised = %q, want empty", endpoint.AdvertisedHost)
			}
		})
	}
}

func TestNetworkGatewaySkipsInvalidAndIPv6Entries(t *testing.T) {
	result := apiClient.NetworkInspectResult{}
	result.Network.IPAM.Config = []network.IPAMConfig{
		{},
		{Gateway: netip.MustParseAddr("2001:db8::1")},
		{Gateway: netip.MustParseAddr("172.20.0.1")},
	}
	if got := networkGateway(result); got != "172.20.0.1" {
		t.Fatalf("gateway = %q", got)
	}
	if got := networkGateway(apiClient.NetworkInspectResult{}); got != "" {
		t.Fatalf("empty gateway = %q", got)
	}
}

func TestParseAdvertisedEndpoint(t *testing.T) {
	tests := []struct {
		value    string
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{value: "example.internal", wantHost: "example.internal"},
		{value: "192.168.1.2", wantHost: "192.168.1.2"},
		{value: "example.internal:9000", wantHost: "example.internal", wantPort: 9000},
		{value: "[fd00::1]:9000", wantHost: "fd00::1", wantPort: 9000},
		{value: "fd00::1", wantHost: "fd00::1"},
		{value: "", wantErr: true},
		{value: "host:0", wantErr: true},
		{value: "host:70000", wantErr: true},
		{value: "host:", wantErr: true},
		{value: ":9000", wantErr: true},
		{value: "bad host", wantErr: true},
		{value: "host:9000:10000", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			host, port, err := parseAdvertisedEndpoint(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseAdvertisedEndpoint(%q): %v", tc.value, err)
			}
			if host != tc.wantHost || port != tc.wantPort {
				t.Fatalf("host=%q port=%d, want %q %d", host, port, tc.wantHost, tc.wantPort)
			}
		})
	}
}

func TestParseAdvertisedEndpointRejectsWhitespace(t *testing.T) {
	for _, value := range []string{"host name", "host\tname", "host\nname"} {
		_, _, err := parseAdvertisedEndpoint(value)
		if err == nil || !strings.Contains(err.Error(), "whitespace") {
			t.Fatalf("parseAdvertisedEndpoint(%q) error = %v", value, err)
		}
	}
}
