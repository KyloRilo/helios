package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/service/core"
	"github.com/asynkron/protoactor-go/cluster"
)

type failingStateStore struct {
	err error
}

func (s *failingStateStore) Save(*model.ClusterState) error { return s.err }
func (s *failingStateStore) Load(string) (*model.ClusterState, error) {
	return nil, s.err
}
func (s *failingStateStore) Remove(string) error { return s.err }
func (s *failingStateStore) Exists(string) (bool, error) {
	return false, s.err
}

func TestTeardownClusterStateJoinsTeardownAndSaveFailures(t *testing.T) {
	tp := infra.NewFakeProvider("docker")
	tp.AddResource(&infra.FakeResource{
		Name:      "db",
		RemoveErr: errors.New("failed to remove container"),
	})
	registry := infra.NewRegistry()
	if err := registry.Register(tp); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	cs := core.NewCoreService(context.Background(), core.CoreArgs{
		Conf: &model.HCluster{
			Name: "prod",
			Services: []model.HService{
				{Name: "db", Image: "postgres:16"},
			},
		},
		Registry: registry,
	})
	cs.SetResourceState(&model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "db"},
				Provider:     "docker",
				ProviderID:   "fake-db",
				ResourceType: "container",
				Status:       model.ResStatusActive,
				Managed:      true,
			},
		},
	})
	state := &model.ClusterState{Cluster: "prod"}
	store := &failingStateStore{err: errors.New("disk full")}

	err := teardownAndPersistClusterState(context.Background(), cs, store, state)
	if err == nil {
		t.Fatal("expected teardown and persistence failures")
	}
	if !strings.Contains(err.Error(), "failed to remove container") {
		t.Fatalf("expected teardown failure, got %v", err)
	}
	if !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected state-save failure, got %v", err)
	}
	if len(state.Nodes) != 1 || state.Nodes[0].Name != "db" {
		t.Fatalf("expected state snapshot to include torn-down node, got %#v", state.Nodes)
	}
}

func TestTeardownClusterStateSuccessfulTeardownSkipsStateSave(t *testing.T) {
	tp := infra.NewFakeProvider("docker")
	registry := infra.NewRegistry()
	if err := registry.Register(tp); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	cs := core.NewCoreService(context.Background(), core.CoreArgs{
		Conf: &model.HCluster{
			Name: "prod",
			Services: []model.HService{
				{Name: "db", Image: "postgres:16"},
			},
		},
		Registry: registry,
	})
	cs.SetResourceState(&model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "db"},
				Provider:     "docker",
				ProviderID:   "fake-db",
				ResourceType: "container",
				Status:       model.ResStatusActive,
				Managed:      true,
			},
		},
	})
	state := &model.ClusterState{Cluster: "prod"}
	store := &failingStateStore{err: errors.New("save must not be called")}

	if err := teardownAndPersistClusterState(context.Background(), cs, store, state); err != nil {
		t.Fatalf("expected teardown to succeed, got %v", err)
	}
	if len(state.Nodes) != 0 {
		t.Fatalf("expected successful teardown not to recreate state, got %#v", state.Nodes)
	}
}

func TestNewCoreServiceProviderInitializationFailure(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, errors.New("docker daemon unavailable")
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err == nil {
		t.Fatal("expected provider initialization to fail")
	}
	if !strings.Contains(err.Error(), "provider registry initialization") ||
		!strings.Contains(err.Error(), "docker daemon unavailable") {
		t.Fatalf("error must identify phase and wrap cause: %v", err)
	}
	if cs.Registry() != nil || cs.Controller() != nil {
		t.Fatal("core service must not be constructed after provider initialization failure")
	}
}

func TestNewCoreServiceRejectsNilRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, nil
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err == nil {
		t.Fatal("expected nil registry to fail")
	}
	if !strings.Contains(err.Error(), "nil registry") {
		t.Fatalf("expected nil registry error, got %v", err)
	}
	if cs.Registry() != nil {
		t.Fatal("core service must not be constructed with a nil registry")
	}
}

func TestNewCoreServiceProviderInitializationSuccessUsesRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	registry := infra.NewRegistry()
	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return registry, nil
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err != nil {
		t.Fatalf("newCoreService: %v", err)
	}
	if cs.Registry() != registry {
		t.Fatal("core service did not use the initialized registry")
	}
}

func TestCLIExitsNonZeroOnProviderInitializationFailure(t *testing.T) {
	if os.Getenv("HELIOS_CLI_HELPER") == "1" {
		newProviderRegistry = func(context.Context) (*infra.Registry, error) {
			return nil, errors.New("injected provider failure")
		}
		manifest := filepath.Join(t.TempDir(), "cluster.hcl")
		if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"helios", "up", manifest}
		main()
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestCLIExitsNonZeroOnProviderInitializationFailure")
	cmd.Env = append(os.Environ(), "HELIOS_CLI_HELPER=1")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit, got success; output:\n%s", output)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected exit error, got %T: %v", err, err)
	}
	if exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero exit code; output:\n%s", output)
	}
	if !strings.Contains(string(output), "provider registry initialization") ||
		!strings.Contains(string(output), "injected provider failure") {
		t.Fatalf("expected wrapped provider failure in output:\n%s", output)
	}
}

type fakeApplyClient struct {
	calls    []interface{}
	plan     *pb.PlanUpdateResponse
	apply    *pb.OperationResponse
	shutdown bool
}

func (f *fakeApplyClient) Request(_, _ string, msg interface{}, _ ...cluster.GrainCallOption) (interface{}, error) {
	f.calls = append(f.calls, msg)
	switch msg.(type) {
	case *pb.PlanUpdateRequest:
		return f.plan, nil
	case *pb.ApplyPlanRequest:
		return f.apply, nil
	default:
		return nil, errors.New("unexpected request")
	}
}

func (f *fakeApplyClient) Shutdown() { f.shutdown = true }

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	runErr := fn()
	_ = w.Close()
	data, readErr := io.ReadAll(r)
	_ = r.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), runErr
}

func withFakeApply(t *testing.T, client applyClient) {
	t.Helper()
	origRequire := requireConsulForApply
	origClient := newApplyClient
	t.Cleanup(func() {
		requireConsulForApply = origRequire
		newApplyClient = origClient
	})
	requireConsulForApply = func() (*consul.ConsulController, error) { return nil, nil }
	newApplyClient = func(_ *consul.ConsulController, _ string) (applyClient, error) {
		return client, nil
	}
}

func TestApplyCLIFailsWhenPlanningFails(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	client := &fakeApplyClient{
		plan: &pb.PlanUpdateResponse{
			Error: "this node is not the raft leader",
		},
		apply: &pb.OperationResponse{Success: true},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "not the raft leader") {
		t.Fatalf("expected planning failure, got %v", err)
	}
	if strings.Contains(output, "No changes") || strings.Contains(output, "Applying changes") {
		t.Fatalf("failed plan must not print success/no-op output:\n%s", output)
	}
	if len(client.calls) != 1 {
		t.Fatalf("failed plan must not send apply, got %d calls", len(client.calls))
	}
	if _, ok := client.calls[0].(*pb.PlanUpdateRequest); !ok {
		t.Fatalf("first request = %T, want plan", client.calls[0])
	}
	if !client.shutdown {
		t.Fatal("client should be shut down")
	}
}

func TestApplyCLINoChangesOnlyAfterSuccessfulPlan(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var planReq *pb.PlanUpdateRequest
	client := &fakeApplyClient{
		plan: &pb.PlanUpdateResponse{
			HasChanges: false,
			Summary:    "create 0, update 0, replace 0, delete 0, noop 1, unknown 0",
		},
		apply: &pb.OperationResponse{Success: true},
	}
	client.plan.DesiredRevision = ""
	// Populate revision and snapshot hash from the request at call time.
	clientWithHook := &hookApplyClient{fake: client, onPlan: func(req *pb.PlanUpdateRequest) {
		planReq = req
		client.plan.DesiredRevision = req.DesiredRevision
		client.plan.SnapshotSha256 = req.SnapshotSha256
	}}
	withFakeApply(t, clientWithHook)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runApply: %v", err)
	}
	if !strings.Contains(output, "No changes detected. Cluster is up to date.") {
		t.Fatalf("expected no-op output:\n%s", output)
	}
	if len(client.calls) != 1 {
		t.Fatalf("no-op must not send apply, got %d calls", len(client.calls))
	}
	if planReq == nil || planReq.DesiredRevision == "" || planReq.SnapshotSha256 == "" {
		t.Fatalf("plan request missing snapshot binding: %#v", planReq)
	}
	if _, err := model.UnmarshalDesiredState(planReq.DesiredState); err != nil {
		t.Fatalf("plan request snapshot is invalid: %v", err)
	}
}

type hookApplyClient struct {
	fake   *fakeApplyClient
	onPlan func(*pb.PlanUpdateRequest)
}

func (h *hookApplyClient) Request(identity, kind string, msg interface{}, opts ...cluster.GrainCallOption) (interface{}, error) {
	if req, ok := msg.(*pb.PlanUpdateRequest); ok && h.onPlan != nil {
		h.onPlan(req)
	}
	return h.fake.Request(identity, kind, msg, opts...)
}

func (h *hookApplyClient) Shutdown() { h.fake.Shutdown() }

func TestApplyCLIUsesSameSnapshotForPlanAndApply(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`variable "tag" {
  default = "default"
}

cluster "prod" {
  service "api" {
    image = "nginx:${var.tag}"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var planReq *pb.PlanUpdateRequest
	var applyReq *pb.ApplyPlanRequest
	base := &fakeApplyClient{apply: &pb.OperationResponse{Success: true}}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			planReq = req
			base.plan = &pb.PlanUpdateResponse{
				HasChanges:      true,
				Summary:         "create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				DesiredRevision: req.DesiredRevision,
				SnapshotSha256:  req.SnapshotSha256,
			}
		},
		onApply: func(req *pb.ApplyPlanRequest) {
			applyReq = req
			base.apply.DesiredRevision = req.DesiredRevision
			base.apply.SnapshotSha256 = req.SnapshotSha256
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, []string{"tag=override"}, nil)
	})
	if err != nil {
		t.Fatalf("runApply: %v", err)
	}
	if planReq == nil || applyReq == nil {
		t.Fatalf("expected both plan and apply requests, got %#v / %#v", planReq, applyReq)
	}
	if planReq.DesiredRevision != applyReq.DesiredRevision || planReq.SnapshotSha256 != applyReq.SnapshotSha256 {
		t.Fatalf("plan/apply binding differs: %q/%q vs %q/%q",
			planReq.DesiredRevision, planReq.SnapshotSha256, applyReq.DesiredRevision, applyReq.SnapshotSha256)
	}
	// An older leader ignores snapshot fields and falls back to ManifestPath.
	// Keep it empty so mixed-version plan/apply fails closed instead.
	if planReq.ManifestPath != "" || applyReq.ManifestPath != "" {
		t.Fatalf("snapshot-bound requests must not carry a manifest fallback: %q / %q", planReq.ManifestPath, applyReq.ManifestPath)
	}
	if string(planReq.DesiredState) != string(applyReq.DesiredState) {
		t.Fatal("apply did not reuse the exact planned snapshot")
	}
	desired, err := model.UnmarshalDesiredState(planReq.DesiredState)
	if err != nil {
		t.Fatal(err)
	}
	if len(desired.Resources) != 1 || desired.Resources[0].Service.Image != "nginx:override" {
		t.Fatalf("CLI variable override was lost: %#v", desired.Resources)
	}
	if desired.Revision != planReq.DesiredRevision {
		t.Fatalf("snapshot revision = %q, request = %q", desired.Revision, planReq.DesiredRevision)
	}
	if planReq.SnapshotSha256 != snapshotDigest(planReq.DesiredState) {
		t.Fatalf("snapshot digest = %q", planReq.SnapshotSha256)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(planReq.DesiredState, &raw); err != nil {
		t.Fatalf("snapshot is not JSON: %v", err)
	}
	if !strings.Contains(output, "Applying changes") || !strings.Contains(output, "updated successfully") {
		t.Fatalf("expected apply output:\n%s", output)
	}
}

type recordingApplyClient struct {
	fake    *fakeApplyClient
	onPlan  func(*pb.PlanUpdateRequest)
	onApply func(*pb.ApplyPlanRequest)
}

func (r *recordingApplyClient) Request(identity, kind string, msg interface{}, opts ...cluster.GrainCallOption) (interface{}, error) {
	switch req := msg.(type) {
	case *pb.PlanUpdateRequest:
		if r.onPlan != nil {
			r.onPlan(req)
		}
	case *pb.ApplyPlanRequest:
		if r.onApply != nil {
			r.onApply(req)
		}
	}
	return r.fake.Request(identity, kind, msg, opts...)
}

func (r *recordingApplyClient) Shutdown() { r.fake.Shutdown() }

func TestValidateApplyResponse(t *testing.T) {
	const revision = "sha256:reviewed"
	const digest = "0123456789abcdef"

	tests := []struct {
		name    string
		resp    *pb.OperationResponse
		wantErr string
	}{
		{
			name:    "legacy leader without binding fields",
			resp:    &pb.OperationResponse{Success: true},
			wantErr: "leader did not confirm the applied desired revision",
		},
		{
			name: "matching applied snapshot",
			resp: &pb.OperationResponse{
				Success:         true,
				DesiredRevision: revision,
				SnapshotSha256:  digest,
			},
		},
		{
			name: "revision mismatch",
			resp: &pb.OperationResponse{
				Success:         true,
				DesiredRevision: "sha256:other",
				SnapshotSha256:  digest,
			},
			wantErr: "apply revision mismatch",
		},
		{
			name: "digest mismatch",
			resp: &pb.OperationResponse{
				Success:         true,
				DesiredRevision: revision,
				SnapshotSha256:  "fedcba9876543210",
			},
			wantErr: "apply snapshot mismatch",
		},
		{
			name: "missing applied revision",
			resp: &pb.OperationResponse{
				Success:        true,
				SnapshotSha256: digest,
			},
			wantErr: "leader did not confirm the applied desired revision",
		},
		{
			name: "missing applied digest",
			resp: &pb.OperationResponse{
				Success:         true,
				DesiredRevision: revision,
			},
			wantErr: "did not return an applied snapshot digest",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateApplyResponse(tc.resp, revision, digest)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestApplyCLIFailsWhenLeaderOmitsSnapshotBinding(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	// An older leader ignores snapshot fields and reports legacy success after
	// applying its own manifest. The CLI must not report that as success.
	base := &fakeApplyClient{apply: &pb.OperationResponse{Success: true}}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = &pb.PlanUpdateResponse{
				HasChanges:      true,
				Summary:         "create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				DesiredRevision: req.DesiredRevision,
				SnapshotSha256:  req.SnapshotSha256,
			}
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "leader did not confirm the applied desired revision") {
		t.Fatalf("expected unconfirmed snapshot error, got %v", err)
	}
	if strings.Contains(output, "updated successfully") {
		t.Fatalf("must not report success without snapshot confirmation:\n%s", output)
	}
}

func TestApplyCLIReturnsErrorWhenAppliedSnapshotDiffers(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	base := &fakeApplyClient{
		apply: &pb.OperationResponse{
			Success:         true,
			DesiredRevision: "sha256:not-the-reviewed-revision",
			SnapshotSha256:  strings.Repeat("0", 64),
		},
	}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = &pb.PlanUpdateResponse{
				HasChanges:      true,
				Summary:         "create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				DesiredRevision: req.DesiredRevision,
				SnapshotSha256:  req.SnapshotSha256,
			}
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "apply revision mismatch") {
		t.Fatalf("expected applied revision mismatch, got %v", err)
	}
	if strings.Contains(output, "updated successfully") {
		t.Fatalf("must not report success when applied snapshot differs:\n%s", output)
	}
}
