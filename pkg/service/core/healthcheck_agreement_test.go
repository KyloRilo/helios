package core

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	dockerProvider "github.com/KyloRilo/helios/pkg/provider/docker"
)

func TestDockerConsulHealthcheckAgreement(t *testing.T) {
	svc := model.HService{
		Name:     "api",
		Image:    "nginx:alpine",
		Hostname: "api.internal",
		Healthchecks: []model.Healthcheck{
			{
				Name:         "http",
				HTTP:         "http://localhost:8080/health",
				Method:       "GET",
				Interval:     "10s",
				Timeout:      "2s",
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
				Name:      "tcp",
				TCP:       "localhost:9090",
				Interval:  "15s",
				Timeout:   "3s",
				GRPCUseTLS: false,
			},
		},
	}
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "api"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:        svc.Image,
			Healthchecks: []model.HealthcheckSpec{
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
					Name:     "tcp",
					TCP:      "localhost:9090",
					Interval: "15s",
					Timeout:  "3s",
				},
			},
		},
	}
	provider, err := dockerProvider.NewWithController(newTestProvider())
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