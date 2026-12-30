package main

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	apiClient "github.com/moby/moby/client"
)

const (
	cliBindHostEnv       = "HELIOS_CLI_BIND_HOST"
	cliAdvertisedHostEnv = "HELIOS_CLI_ADVERTISED_HOST"
	cliDockerNetworkEnv  = "HELIOS_CLI_DOCKER_NETWORK"
)

type cliClientEndpoint struct {
	BindHost       string
	BindPort       int
	AdvertisedHost string
}

type dockerNetworkInspector interface {
	NetworkInspect(ctx context.Context, network string, options apiClient.NetworkInspectOptions) (apiClient.NetworkInspectResult, error)
	Close() error
}

type dockerNetworkInspectorFactory func() (dockerNetworkInspector, error)
type interfaceAddrsFunc func() ([]net.Addr, error)
type portReserveFunc func(host string) (int, error)

func newDockerNetworkInspector() (dockerNetworkInspector, error) {
	return apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
}

// resolveCLIClientEndpoint selects the local listener and the address the CLI
// advertises to leader containers. Explicit environment configuration wins.
// Otherwise the cluster's Docker network gateway is used when it is reachable
// from the host; VM-backed Docker engines use host.docker.internal.
func resolveCLIClientEndpoint(
	ctx context.Context,
	networkCluster string,
	getenv func(string) string,
	newInspector dockerNetworkInspectorFactory,
	interfaceAddrs interfaceAddrsFunc,
	reservePort portReserveFunc,
) (cliClientEndpoint, error) {
	explicitBind := strings.TrimSpace(getenv(cliBindHostEnv))
	advertised := strings.TrimSpace(getenv(cliAdvertisedHostEnv))
	if advertised != "" {
		host, port, err := parseAdvertisedEndpoint(advertised)
		if err != nil {
			return cliClientEndpoint{}, fmt.Errorf("invalid %s: %w", cliAdvertisedHostEnv, err)
		}
		bindHost := explicitBind
		if bindHost == "" {
			bindHost = "0.0.0.0"
		}
		if port == 0 {
			port, err = reservePort(bindHost)
			if err != nil {
				return cliClientEndpoint{}, err
			}
		}
		return cliClientEndpoint{
			BindHost:       bindHost,
			BindPort:       port,
			AdvertisedHost: net.JoinHostPort(host, strconv.Itoa(port)),
		}, nil
	}

	bindHost := explicitBind
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	endpoint := cliClientEndpoint{BindHost: bindHost}

	networkName := strings.TrimSpace(getenv(cliDockerNetworkEnv))
	if networkName == "" {
		networkName = "helios-" + networkCluster
	}

	inspector, err := newInspector()
	if err != nil {
		return endpoint, nil
	}
	defer inspector.Close()

	inspectCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	result, err := inspector.NetworkInspect(inspectCtx, networkName, apiClient.NetworkInspectOptions{})
	if err != nil {
		return endpoint, nil
	}

	gateway := networkGateway(result)
	if gateway == "" {
		return endpoint, nil
	}

	var advertisedHost string
	switch {
	case hasLocalIP(interfaceAddrs, gateway):
		// The Docker bridge gateway is on this host, so containers can reach
		// a listener bound to that address.
		advertisedHost = gateway
		if explicitBind == "" {
			bindHost = gateway
		}
	default:
		// VM-backed Docker engines (including Docker Desktop) expose the
		// host through this alias instead of the bridge gateway.
		advertisedHost = "host.docker.internal"
		if explicitBind == "" {
			bindHost = "0.0.0.0"
		}
	}

	port, err := reservePort(bindHost)
	if err != nil {
		return cliClientEndpoint{}, err
	}
	return cliClientEndpoint{
		BindHost:       bindHost,
		BindPort:       port,
		AdvertisedHost: net.JoinHostPort(advertisedHost, strconv.Itoa(port)),
	}, nil
}

func parseAdvertisedEndpoint(advertised string) (string, int, error) {
	if advertised == "" {
		return "", 0, fmt.Errorf("must not be empty")
	}
	if strings.ContainsAny(advertised, " \t\r\n") {
		return "", 0, fmt.Errorf("must not contain whitespace")
	}

	if host, port, err := net.SplitHostPort(advertised); err == nil {
		if host == "" {
			return "", 0, fmt.Errorf("host must not be empty")
		}
		value, err := parsePort(port)
		if err != nil {
			return "", 0, err
		}
		return host, value, nil
	}

	if strings.Contains(advertised, ":") && net.ParseIP(advertised) == nil {
		return "", 0, fmt.Errorf("must be a host or host:port")
	}
	return advertised, 0, nil
}

func parsePort(port string) (int, error) {
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > 65535 {
		return 0, fmt.Errorf("invalid port %q", port)
	}
	return value, nil
}

func reserveCLIPort(host string) (int, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, fmt.Errorf("reserving CLI listener address %s: %w", host, err)
	}
	defer listener.Close()
	_, rawPort, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return 0, fmt.Errorf("reading reserved CLI listener port: %w", err)
	}
	return parsePort(rawPort)
}

func networkGateway(result apiClient.NetworkInspectResult) string {
	for _, config := range result.Network.IPAM.Config {
		if !config.Gateway.IsValid() || !config.Gateway.Is4() {
			continue
		}
		gateway := config.Gateway.String()
		if ip := net.ParseIP(gateway); ip != nil && !ip.IsUnspecified() {
			return gateway
		}
	}
	return ""
}

func hasLocalIP(interfaceAddrs interfaceAddrsFunc, want string) bool {
	if interfaceAddrs == nil {
		return false
	}
	addrs, err := interfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var ip net.IP
		switch value := addr.(type) {
		case *net.IPNet:
			ip = value.IP
		case *net.IPAddr:
			ip = value.IP
		}
		if ip != nil && ip.String() == want {
			return true
		}
	}
	return false
}
