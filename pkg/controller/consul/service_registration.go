package consul

import (
	"fmt"

	"github.com/hashicorp/consul/api"
)

type ServiceRegistration struct {
	ID           string
	Name         string
	Address      string
	Port         int
	Tags         []string
	Meta         map[string]string
	Healthchecks []ServiceHealthcheck
	Connect      *ConnectConfig
}

type ConnectConfig struct {
	Upstreams []Upstream
}

type Upstream struct {
	DestinationName string
	LocalBindPort   int
}

type ServiceHealthcheck struct {
	Name     string
	Interval string
	Timeout  string

	// Check types — set the one that applies.
	HTTP   string
	Method string
	TCP    string
	UDP    string
	GRPC   string
	Args   []string

	// Docker-specific script execution.
	DockerContainerID string
	Shell             string

	// TLS options.
	TLSSkipVerify bool
	GRPCUseTLS    bool

	// Thresholds and deregistration.
	SuccessBeforePassing   int
	FailuresBeforeCritical int
	DeregisterAfter        string
}

func toAgentCheck(hc ServiceHealthcheck) *api.AgentServiceCheck {
	check := &api.AgentServiceCheck{
		Name:                           hc.Name,
		Interval:                       hc.Interval,
		Timeout:                        hc.Timeout,
		HTTP:                           hc.HTTP,
		Method:                         hc.Method,
		TCP:                            hc.TCP,
		UDP:                            hc.UDP,
		GRPC:                           hc.GRPC,
		GRPCUseTLS:                     hc.GRPCUseTLS,
		TLSSkipVerify:                  hc.TLSSkipVerify,
		SuccessBeforePassing:           hc.SuccessBeforePassing,
		FailuresBeforeCritical:         hc.FailuresBeforeCritical,
		DeregisterCriticalServiceAfter: hc.DeregisterAfter,
	}

	if hc.DockerContainerID != "" {
		check.DockerContainerID = hc.DockerContainerID
		check.Shell = hc.Shell
		check.Args = hc.Args
	} else if len(hc.Args) > 0 {
		check.Args = hc.Args
	}

	return check
}

func (c *ConsulController) RegisterService(reg ServiceRegistration) error {
	svc := &api.AgentServiceRegistration{
		ID:      reg.ID,
		Name:    reg.Name,
		Address: reg.Address,
		Port:    reg.Port,
		Tags:    reg.Tags,
		Meta:    reg.Meta,
	}

	if len(reg.Healthchecks) == 1 {
		svc.Check = toAgentCheck(reg.Healthchecks[0])
	} else if len(reg.Healthchecks) > 1 {
		checks := make(api.AgentServiceChecks, len(reg.Healthchecks))
		for i, hc := range reg.Healthchecks {
			checks[i] = toAgentCheck(hc)
		}
		svc.Checks = checks
	}

	if reg.Connect != nil {
		proxy := &api.AgentServiceConnectProxyConfig{
			DestinationServiceName: reg.Name,
		}
		for _, u := range reg.Connect.Upstreams {
			proxy.Upstreams = append(proxy.Upstreams, api.Upstream{
				DestinationName: u.DestinationName,
				LocalBindPort:   u.LocalBindPort,
			})
		}
		svc.Connect = &api.AgentServiceConnect{
			SidecarService: &api.AgentServiceRegistration{
				Proxy: proxy,
			},
		}
	}

	if err := c.client.Agent().ServiceRegister(svc); err != nil {
		return fmt.Errorf("registering service %s: %w", reg.Name, err)
	}
	return nil
}

func (c *ConsulController) DeregisterService(serviceID string) error {
	if err := c.client.Agent().ServiceDeregister(serviceID); err != nil {
		return fmt.Errorf("deregistering service %s: %w", serviceID, err)
	}
	return nil
}

type ServiceHealthEntry struct {
	ServiceID   string
	ServiceName string
	Address     string
	Port        int
	Status      string // "passing", "warning", "critical"
	Output      string
}

func (c *ConsulController) ServiceHealth(serviceName string) ([]ServiceHealthEntry, error) {
	entries, _, err := c.client.Health().Service(serviceName, "", false, nil)
	if err != nil {
		return nil, fmt.Errorf("querying health for %s: %w", serviceName, err)
	}

	result := make([]ServiceHealthEntry, 0, len(entries))
	for _, entry := range entries {
		status := "passing"
		output := ""
		for _, check := range entry.Checks {
			if check.ServiceID == entry.Service.ID {
				status = check.Status
				output = check.Output
				break
			}
		}
		result = append(result, ServiceHealthEntry{
			ServiceID:   entry.Service.ID,
			ServiceName: entry.Service.Service,
			Address:     entry.Service.Address,
			Port:        entry.Service.Port,
			Status:      status,
			Output:      output,
		})
	}
	return result, nil
}
