package main

import (
	"bytes"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
)

func TestPrintClusterStatusIncludesRetention(t *testing.T) {
	var buf bytes.Buffer
	printClusterStatus(&buf, &pb.ClusterStatusResponse{
		ClusterName: "prod",
		Network:     "helios-prod",
		Ready:       true,
		Nodes:       []*pb.NodeStatus{{Name: "api", Id: "abc123", Status: "UP"}},
		DesiredRetention: &pb.DesiredStateRetentionStatus{
			RetainedRevisions:    5,
			ConfiguredRetention:  3,
			PruneRunsTotal:       2,
			PrunedRevisionsTotal: 4,
			PruneFailuresTotal:   1,
			LastPruneError:       "consul unavailable",
		},
	})
	out := buf.String()
	for _, want := range []string{
		"Desired Revisions: 5 (retention 3)",
		"Prune Runs: 2, Pruned Revisions: 4",
		"Prune Failures: 1",
		"Last Prune Error: consul unavailable",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestPrintClusterStatusWithoutRetention(t *testing.T) {
	var buf bytes.Buffer
	printClusterStatus(&buf, &pb.ClusterStatusResponse{ClusterName: "prod", Network: "helios-prod", Ready: true})
	out := buf.String()
	if strings.Contains(out, "Desired Revisions:") {
		t.Fatalf("unexpected retention output for older leader:\n%s", out)
	}
	if !strings.Contains(out, "Cluster: prod") {
		t.Fatalf("missing cluster output:\n%s", out)
	}
}

func TestPrintClusterStatusShowsNotReady(t *testing.T) {
	var buf bytes.Buffer
	printClusterStatus(&buf, &pb.ClusterStatusResponse{
		Ready:            false,
		ReadinessReason:  "missing desired state",
		ReadinessMessage: "desired state for cluster prod is missing",
	})
	out := buf.String()
	for _, want := range []string{
		"Status: Not Ready",
		"Reason: missing desired state",
		"Message: desired state for cluster prod is missing",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Cluster:") || strings.Contains(out, "Nodes:") {
		t.Fatalf("degraded status must not look like a healthy cluster:\n%s", out)
	}
}
