package compute

import (
	"encoding/json"
	"fmt"
)

type HealthcheckProbe struct {
	Name string
	Test string
	HTTP string
	TCP  string
	UDP  string
	GRPC string
	Args []string
}

func (hc Healthcheck) Probe() HealthcheckProbe {
	return HealthcheckProbe{
		Name: hc.Name,
		Test: hc.Test,
		HTTP: hc.HTTP,
		TCP:  hc.TCP,
		UDP:  hc.UDP,
		GRPC: hc.GRPC,
		Args: hc.Args,
	}
}

func ValidateHealthcheckProbes(probes []HealthcheckProbe) error {
	testChecks := 0
	for _, probe := range probes {
		checkTypes := 0
		if probe.Test != "" {
			checkTypes++
			testChecks++
		}
		if probe.HTTP != "" {
			checkTypes++
		}
		if probe.TCP != "" {
			checkTypes++
		}
		if probe.UDP != "" {
			checkTypes++
		}
		if probe.GRPC != "" {
			checkTypes++
		}
		if len(probe.Args) > 0 {
			checkTypes++
		}
		if checkTypes == 0 {
			return fmt.Errorf("healthcheck %q must define a check type", probe.Name)
		}
		if checkTypes > 1 {
			return fmt.Errorf("healthcheck %q must use exactly one check type", probe.Name)
		}
	}
	if testChecks > 1 {
		return fmt.Errorf("only one test healthcheck can be applied to the Docker runtime")
	}
	return nil
}

func ValidateHealthchecks(healthchecks []Healthcheck) error {
	probes := make([]HealthcheckProbe, len(healthchecks))
	for i, hc := range healthchecks {
		probes[i] = hc.Probe()
	}
	return ValidateHealthcheckProbes(probes)
}

func RuntimeHealthcheck(healthchecks []Healthcheck) (*Healthcheck, error) {
	if err := ValidateHealthchecks(healthchecks); err != nil {
		return nil, err
	}
	for i := range healthchecks {
		if healthchecks[i].Test != "" {
			hc := healthchecks[i]
			hc.Args = append([]string(nil), healthchecks[i].Args...)
			return &hc, nil
		}
	}
	return nil, nil
}

func (n *Node) SetHealthchecks(healthchecks []Healthcheck) {
	n.Healthchecks = append([]Healthcheck(nil), healthchecks...)
	for i := range n.Healthchecks {
		n.Healthchecks[i].Args = append([]string(nil), n.Healthchecks[i].Args...)
	}
	n.Healthcheck = nil
	for i := range n.Healthchecks {
		if n.Healthchecks[i].Test != "" {
			n.Healthcheck = &n.Healthchecks[i]
			break
		}
	}
	if n.Healthcheck == nil && len(n.Healthchecks) > 0 {
		n.Healthcheck = &n.Healthchecks[0]
	}
}

func (n *Node) AllHealthchecks() []Healthcheck {
	if len(n.Healthchecks) > 0 {
		return n.Healthchecks
	}
	if n.Healthcheck != nil {
		return []Healthcheck{*n.Healthcheck}
	}
	return nil
}

func (n *Node) MarshalJSON() ([]byte, error) {
	type nodeJSON Node
	return json.Marshal(nodeJSON(*n))
}

func (n *Node) UnmarshalJSON(data []byte) error {
	type nodeAlias Node
	var decoded struct {
		nodeAlias
		Healthcheck  *Healthcheck  `json:"healthcheck,omitempty"`
		Healthchecks []Healthcheck `json:"healthchecks,omitempty"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*n = Node(decoded.nodeAlias)
	n.Healthcheck = decoded.Healthcheck
	n.Healthchecks = decoded.Healthchecks
	if len(n.Healthchecks) == 0 && n.Healthcheck != nil {
		n.Healthchecks = []Healthcheck{*n.Healthcheck}
	}
	n.SetHealthchecks(n.Healthchecks)
	return nil
}
