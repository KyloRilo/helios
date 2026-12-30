package actor

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// splitAdvertisedHost validates an advertised host or host:port endpoint and
// returns its host and port. When the port is omitted, bindPort is used (and
// may be zero, meaning the caller will choose the listener port).
func splitAdvertisedHost(advertised string, bindPort int) (string, int, error) {
	advertised = strings.TrimSpace(advertised)
	if advertised == "" {
		return "", 0, fmt.Errorf("advertised client address must not be empty")
	}

	if host, rawPort, err := net.SplitHostPort(advertised); err == nil {
		if host == "" {
			return "", 0, fmt.Errorf("advertised client address %q has an empty host", advertised)
		}
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("invalid advertised client port in %q", advertised)
		}
		return host, port, nil
	}

	if strings.Contains(advertised, ":") && net.ParseIP(advertised) == nil {
		return "", 0, fmt.Errorf("invalid advertised client address %q", advertised)
	}
	if bindPort < 0 || bindPort > 65535 {
		return "", 0, fmt.Errorf("invalid bind port %d", bindPort)
	}
	return advertised, bindPort, nil
}
