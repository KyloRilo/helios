package core

import (
	"context"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	dockerProvider "github.com/KyloRilo/helios/pkg/provider/docker"
)

type agreementTestController struct {
	*testProvider
}

func (agreementTestController) BuildImage(context.Context, *compute.Node) (string, error) {
	return "helios:local", nil
}

func (agreementTestController) CreateNode(context.Context, *compute.Node) (string, error) {
	return "container-123", nil
}

func (agreementTestController) StartNode(context.Context, *compute.Node) error {
	return nil
}

func (agreementTestController) ListNodes(context.Context) ([]*compute.Node, error) {
	return nil, nil
}

func (agreementTestController) StopNode(context.Context, *compute.Node) error {
	return nil
}

func (agreementTestController) RemoveNode(context.Context, *compute.Node) error {
	return nil
}

func (agreementTestController) NodeStatus(context.Context, *compute.Node) (compute.Status, error) {
	return compute.Ready, nil
}

func (agreementTestController) InspectNode(context.Context, *compute.Node) (*compute.Node, error) {
	return &compute.Node{Status: compute.Ready}, nil
}

func TestNodeFromServicePreservesAllHealthchecks(t *testing.T) {
	svc := model.HService{
		Name:  "api",
		Image: "nginx:alpine",
		Healthchecks: []model.Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health"},
			{Name: "cmd", Test: "curl -f localhost"},
			{Name: "script", Args: []string{"/bin/check", "--ready"}},
		},
	}

	node := NodeFromService(svc)
	if len(node.Healthchecks) != len(svc.Healthchecks) {
		t.Fatalf("node lost healthchecks: %#v", node.Healthchecks)
	}
	if node.Healthcheck == nil || node.Healthcheck.Name != "cmd" {
		t.Fatalf("runtime healthcheck = %#v, want cmd", node.Healthcheck)
	}

	svc.Healthchecks[2].Args[0] = "/bin/changed"
	if node.Healthchecks[2].Args[0] != "/bin/check" {
		t.Fatal("node must not alias the source healthcheck args")
	}
}

func TestDockerConsulHealthcheckAgreement(t *testing.T) {
	svc := model.HService{
		Name:     "api",
		Image:    "nginx:alpine",
		Hostname: "api.internal",
		Healthchecks: []model.Healthcheck{
			{
				Name:          "http",
				HTTP:          "http://localhost:8080/health",
				Method:        "GET",
				Interval:      "10s",
				Timeout:       "2s",
				TLSSkipVerify: true,
			},
			{
				Name:        "cmd",
				Test:        "curl -f localhost",
				Interval:    "5s",
				Timeout:     "1s",
				Retries:     3,
				StartPeriod: "2s",
			},
			{
				Name:       "tcp",
				TCP:        "localhost:9090",
				Interval:   "15s",
				Timeout:    "3s",
				GRPCUseTLS: false,
			},
		},
	}
	desired := model.NewDesiredState(model.HCluster{Name: "prod", Services: []model.HService{svc}})
	expanded, err := infra.ExpandServices(desired, infra.NewDefaultExpanderRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded.Resources) != 1 {
		t.Fatalf("expanded resources = %d, want 1", len(expanded.Resources))
	}
	resource := expanded.Resources[0]
	if len(resource.Service.Healthchecks) != 3 {
		t.Fatalf("expanded resource lost healthchecks: %#v", resource.Service.Healthchecks)
	}
	provider, err := dockerProvider.NewWithController(agreementTestController{newTestProvider()})
	if err != nil {
		t.Fatal(err)
	}
	translation, err := provider.Translate(resource)
	if err != nil {
		t.Fatal(err)
	}
	node := translation.Node
	node.Id = "container-123"

	if len(node.Healthchecks) != 3 {
		t.Fatalf("Docker node must retain all healthchecks: %#v", node.Healthchecks)
	}
	runtimeHC, err := compute.RuntimeHealthcheck(node.AllHealthchecks())
	if err != nil {
		t.Fatal(err)
	}
	if runtimeHC == nil || runtimeHC.Name != "cmd" || runtimeHC.Test != "curl -f localhost" ||
		runtimeHC.Interval != "5s" || runtimeHC.Timeout != "1s" || runtimeHC.Retries != 3 ||
		runtimeHC.StartPeriod != "2s" {
		t.Fatalf("Docker runtime selected the wrong healthcheck: %#v", runtimeHC)
	}

	reg := RegistrationFromService(svc, node, "prod")
	if len(reg.Healthchecks) != 3 {
		t.Fatalf("Consul registration must include all healthchecks: %#v", reg.Healthchecks)
	}
	byName := make(map[string]ServiceHealthcheck, len(reg.Healthchecks))
	for _, hc := range reg.Healthchecks {
		byName[hc.Name] = hc
	}
	if hc := byName["http"]; hc.HTTP != "http://localhost:8080/health" || hc.Method != "GET" ||
		hc.Interval != "10s" || hc.Timeout != "2s" || !hc.TLSSkipVerify {
		t.Fatalf("HTTP Consul healthcheck mismatch: %#v", hc)
	}
	if hc := byName["cmd"]; hc.DockerContainerID != "container-123" || hc.Shell != "/bin/sh" ||
		len(hc.Args) != 1 || hc.Args[0] != "curl -f localhost" {
		t.Fatalf("test Consul healthcheck mismatch: %#v", hc)
	}
	if hc := byName["tcp"]; hc.TCP != "localhost:9090" || hc.Interval != "15s" || hc.Timeout != "3s" {
		t.Fatalf("TCP Consul healthcheck mismatch: %#v", hc)
	}
}
