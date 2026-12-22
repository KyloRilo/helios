package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/graph"
)

const (
	graphErrMissing = "missing"
	graphErrCycle   = "cycle"
)

func TestRunInfraGraphReportsInvalidGraph(t *testing.T) {
	cases := []struct {
		name     string
		services []model.HService
		want     string
		cycle    bool
	}{
		{
			name: "missing dependency",
			services: []model.HService{
				{Name: "web", Image: "nginx", DependsOn: []string{"missing"}},
			},
			want: graphErrMissing,
		},
		{
			name: "unexpected dependency alongside valid entry",
			services: []model.HService{
				{Name: "api", Image: "api"},
				{Name: "web", Image: "nginx", DependsOn: []string{"api", "ghost"}},
			},
			want: "ghost",
		},
		{
			name: "cyclic dependency",
			services: []model.HService{
				{Name: "api", Image: "api", DependsOn: []string{"web"}},
				{Name: "web", Image: "nginx", DependsOn: []string{"api"}},
			},
			want:  graphErrCycle,
			cycle: true,
		},
	}

	for _, tc := range cases {
		for _, dot := range []bool{false, true} {
			name := tc.name + "/text"
			if dot {
				name = tc.name + "/dot"
			}
			t.Run(name, func(t *testing.T) {
				cluster := &model.HCluster{Name: "prod", Services: tc.services}
				output, err := captureStdout(t, func() error {
					return runInfraGraph(cluster, dot)
				})
				if err == nil {
					t.Fatal("expected invalid infrastructure graph to return an error")
				}
				if !strings.Contains(err.Error(), "infrastructure graph is invalid") {
					t.Fatalf("expected graph error, got: %v", err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error should report %q, got: %v", tc.want, err)
				}
				if tc.cycle {
					var cycleErr *graph.CycleError
					if !errors.As(err, &cycleErr) {
						t.Fatalf("expected typed cycle error, got: %T %v", err, err)
					}
				} else {
					var missingErr *graph.MissingDepError
					if !errors.As(err, &missingErr) {
						t.Fatalf("expected typed missing dependency error, got: %T %v", err, err)
					}
				}
				if output != "" {
					t.Fatalf("invalid graph should not render output before returning an error, got:\n%s", output)
				}
			})
		}
	}
}

func TestRunInfraGraphAcceptsValidGraph(t *testing.T) {
	cluster := &model.HCluster{
		Name: "prod",
		Services: []model.HService{
			{Name: "api", Image: "api"},
			{Name: "web", Image: "nginx", DependsOn: []string{"api", "api"}},
		},
	}

	output, err := captureStdout(t, func() error {
		return runInfraGraph(cluster, false)
	})
	if err != nil {
		t.Fatalf("valid graph should not return an error: %v", err)
	}
	if !strings.Contains(output, "level 1:") || !strings.Contains(output, "web") {
		t.Fatalf("valid graph should render levels, got:\n%s", output)
	}
}
