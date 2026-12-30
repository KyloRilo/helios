package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/asynkron/protoactor-go/cluster"
)

type opsRequestClient struct {
	list     *pb.ListOperationsResponse
	get      *pb.GetOperationResponse
	requests []interface{}
}

func (c *opsRequestClient) Request(_, _ string, msg interface{}, _ ...cluster.GrainCallOption) (interface{}, error) {
	c.requests = append(c.requests, msg)
	switch msg.(type) {
	case *pb.ListOperationsRequest:
		return c.list, nil
	case *pb.GetOperationRequest:
		return c.get, nil
	default:
		return nil, errors.New("unexpected request")
	}
}

func TestRunOpsListPrintsDurableHistory(t *testing.T) {
	client := &opsRequestClient{
		list: &pb.ListOperationsResponse{Operations: []*pb.OperationSummary{
			{
				Id:             "abcdef1234567890",
				ClusterName:    "prod",
				Type:           "apply",
				Status:         "succeeded",
				Revision:       "sha256:abcdef",
				CreatedAt:      "2026-12-23T10:00:00Z",
				TotalTasks:     2,
				SucceededTasks: 2,
			},
			{
				Id:             "1234567890abcdef",
				ClusterName:    "prod",
				Type:           "destroy",
				Status:         "failed",
				Revision:       "",
				CreatedAt:      "2026-12-23T09:00:00Z",
				TotalTasks:     3,
				SucceededTasks: 1,
				FailedTasks:    2,
			},
		}},
	}

	output, err := captureStdout(t, func() error {
		return runOpsList(client, "prod")
	})
	if err != nil {
		t.Fatalf("runOpsList: %v", err)
	}
	for _, want := range []string{"abcdef12", "apply", "succeeded", "2/2", "destroy", "failed", "1/3 (2 failed)", "2026-12-23T10:00:00Z"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q:\n%s", want, output)
		}
	}
	if len(client.requests) != 1 {
		t.Fatalf("requests = %#v", client.requests)
	}
	req, ok := client.requests[0].(*pb.ListOperationsRequest)
	if !ok || req.ClusterName != "prod" {
		t.Fatalf("request = %#v", client.requests[0])
	}
}

func TestRunOpsDetailPrintsTaskProgress(t *testing.T) {
	client := &opsRequestClient{
		get: &pb.GetOperationResponse{Operation: &pb.OperationDetail{
			Id:           "abcdef1234567890",
			ClusterName:  "prod",
			Type:         "apply",
			Status:       "failed",
			Revision:     "sha256:abcdef",
			CreatedAt:    "2026-12-23T10:00:00Z",
			StartedAt:    "2026-12-23T10:00:01Z",
			CompletedAt:  "2026-12-23T10:00:02Z",
			FencingToken: "7",
			Recovery: &pb.RecoveryDetail{
				Action:               "resume",
				Reason:               "leader changed",
				Generation:           8,
				PreviousOperationId:  "dead-leader-op",
				PreviousFencingToken: 7,
				RecoveredAt:          "2026-12-23T10:00:03Z",
			},
			Tasks: []*pb.TaskDetail{
				{
					Id:           "task-web",
					ResourceName: "web",
					Action:       "create",
					Status:       "failed",
					Error:        "image pull failed",
					ProviderId:   "provider-web",
					Attempts:     2,
					StartedAt:    "2026-12-23T10:00:01Z",
					CompletedAt:  "2026-12-23T10:00:02Z",
				},
			},
		}},
	}

	output, err := captureStdout(t, func() error {
		return runOpsDetail(client, "prod", "abcdef1234567890")
	})
	if err != nil {
		t.Fatalf("runOpsDetail: %v", err)
	}
	for _, want := range []string{"abcdef1234567890", "apply", "failed", "Fencing:   7", "Recovery:  resume", "Generation: 8", "Previous:  dead-leader-op/7", "Recovered: 2026-12-23T10:00:03Z", "web", "create", "2", "provider-web", "image pull failed"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q:\n%s", want, output)
		}
	}
	req, ok := client.requests[0].(*pb.GetOperationRequest)
	if !ok || req.OperationId != "abcdef1234567890" {
		t.Fatalf("request = %#v", client.requests[0])
	}
}

type downClient struct {
	resp          *pb.OperationResponse
	err           error
	requests      []interface{}
	clusters      []string
	clientCluster string
	shutdown      bool
}

func (c *downClient) Request(clusterName, _ string, msg interface{}, _ ...cluster.GrainCallOption) (interface{}, error) {
	c.requests = append(c.requests, msg)
	c.clusters = append(c.clusters, clusterName)
	if c.err != nil {
		return nil, c.err
	}
	return c.resp, nil
}

func (c *downClient) Shutdown() { c.shutdown = true }

func writeDownManifest(t *testing.T) string {
	t.Helper()
	return writeNamedDownManifest(t, "prod")
}

func writeNamedDownManifest(t *testing.T, clusterName string) string {
	t.Helper()
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "`+clusterName+`" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func withFakeDown(t *testing.T, client applyClient, requireErr error) *bool {
	t.Helper()
	origRequire := requireConsulForDown
	origClient := newDownClient
	origLeaderCluster := leaderClusterForDown
	clientCalled := false
	t.Cleanup(func() {
		requireConsulForDown = origRequire
		newDownClient = origClient
		leaderClusterForDown = origLeaderCluster
	})
	requireConsulForDown = func() (*consul.ConsulController, error) {
		if requireErr != nil {
			return nil, requireErr
		}
		return nil, nil
	}
	newDownClient = func(_ *consul.ConsulController, clusterName, _ string) (applyClient, error) {
		clientCalled = true
		if dc, ok := client.(*downClient); ok {
			dc.clientCluster = clusterName
		}
		return client, nil
	}
	leaderClusterForDown = func(_ *consul.ConsulController, clusterName string) (string, error) {
		return clusterName, nil
	}
	return &clientCalled
}

func TestDownUsesLeaderTeardown(t *testing.T) {
	client := &downClient{resp: &pb.OperationResponse{Success: true}}
	called := withFakeDown(t, client, nil)

	output, err := captureStdout(t, func() error {
		return runDown([]string{writeDownManifest(t)}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runDown: %v", err)
	}
	if !*called {
		t.Fatal("runDown did not connect to the leader")
	}
	if len(client.requests) != 1 {
		t.Fatalf("requests = %#v", client.requests)
	}
	if _, ok := client.requests[0].(*pb.TeardownClusterRequest); !ok {
		t.Fatalf("request = %T, want TeardownClusterRequest", client.requests[0])
	}
	if !client.shutdown {
		t.Fatal("leader client was not shut down")
	}
	if !strings.Contains(output, `Cluster "prod" is down`) {
		t.Fatalf("output = %q", output)
	}
}

func TestDownFailsClosedWhenLeaderUnavailable(t *testing.T) {
	client := &downClient{resp: &pb.OperationResponse{Success: true}}
	called := withFakeDown(t, client, errors.New("consul unreachable"))

	_, err := captureStdout(t, func() error {
		return runDown([]string{writeDownManifest(t)}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "consul unreachable") {
		t.Fatalf("error = %v", err)
	}
	if *called {
		t.Fatal("runDown constructed a leader client after discovery failed")
	}
	if len(client.requests) != 0 {
		t.Fatalf("runDown sent requests without a leader: %#v", client.requests)
	}
}

func TestDownReturnsLeaderTeardownFailure(t *testing.T) {
	client := &downClient{resp: &pb.OperationResponse{Success: false, Error: "persistence unavailable"}}
	withFakeDown(t, client, nil)

	_, err := captureStdout(t, func() error {
		return runDown([]string{writeDownManifest(t)}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "persistence unavailable") {
		t.Fatalf("error = %v", err)
	}
}

func TestDownUsesCoordinatorForClientAndManifestForRequest(t *testing.T) {
	client := &downClient{resp: &pb.OperationResponse{Success: true}}
	origRequire := requireConsulForDown
	origClient := newDownClient
	origLeaderCluster := leaderClusterForDown
	t.Cleanup(func() {
		requireConsulForDown = origRequire
		newDownClient = origClient
		leaderClusterForDown = origLeaderCluster
	})
	requireConsulForDown = func() (*consul.ConsulController, error) { return nil, nil }
	leaderClusterForDown = func(_ *consul.ConsulController, clusterName string) (string, error) {
		if clusterName != "local-dev" {
			t.Fatalf("manifest cluster = %q, want local-dev", clusterName)
		}
		return "helios", nil
	}
	var clientCluster string
	newDownClient = func(_ *consul.ConsulController, clusterName, _ string) (applyClient, error) {
		clientCluster = clusterName
		return client, nil
	}

	if _, err := captureStdout(t, func() error {
		return runDown([]string{writeNamedDownManifest(t, "local-dev")}, nil, nil)
	}); err != nil {
		t.Fatalf("runDown: %v", err)
	}
	if clientCluster != "helios" {
		t.Fatalf("client cluster = %q, want helios", clientCluster)
	}
	if len(client.clusters) != 1 || client.clusters[0] != "local-dev" {
		t.Fatalf("request grain identities = %#v, want [local-dev]", client.clusters)
	}
}

func TestResolveLeaderClusterUsesRegisteredCoordinator(t *testing.T) {
	services := map[string][]string{
		"consul": {},
		"helios": {"Leader", "Worker"},
	}
	got, err := resolveLeaderCluster("local-dev", services)
	if err != nil {
		t.Fatalf("resolveLeaderCluster: %v", err)
	}
	if got != "helios" {
		t.Fatalf("cluster = %q, want helios", got)
	}
}

func TestResolveLeaderClusterPrefersManifestNamedCoordinator(t *testing.T) {
	services := map[string][]string{
		"prod":   {"Leader"},
		"helios": {"Leader"},
	}
	got, err := resolveLeaderCluster("prod", services)
	if err != nil {
		t.Fatalf("resolveLeaderCluster: %v", err)
	}
	if got != "prod" {
		t.Fatalf("cluster = %q, want prod", got)
	}
}

func TestResolveLeaderClusterRejectsAmbiguousCoordinators(t *testing.T) {
	services := map[string][]string{
		"helios": {"Leader"},
		"prod":   {"Leader"},
	}
	if _, err := resolveLeaderCluster("local-dev", services); err == nil {
		t.Fatal("expected ambiguity error, got nil")
	}
}

func TestResolveLeaderClusterFallsBackToManifestName(t *testing.T) {
	got, err := resolveLeaderCluster("local-dev", map[string][]string{"consul": {}})
	if err != nil {
		t.Fatalf("resolveLeaderCluster: %v", err)
	}
	if got != "local-dev" {
		t.Fatalf("cluster = %q, want local-dev", got)
	}
}
