package main

import (
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestRunInfraGraphReportsInvalidGraph(t *testing.T) {
	cluster := &model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "web", Image: "nginx", DependsOn: []string{"missing"}},
		},
	}

	output, err := captureStdout(t, func() error {
		return runInfraGraph(cluster, false)
	})
	if err == nil {
		t.Fatal("expected invalid infrastructure graph to return an error")
	}
	if !strings.Contains(output, "missing") {
		t.Fatalf("rendered graph should report missing dependency, got:\n%s", output)
	}
}
