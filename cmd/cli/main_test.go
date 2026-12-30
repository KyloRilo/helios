package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func writePlanTestManifest(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func boundPlanResponse(req *pb.PlanUpdateRequest, hasChanges bool, summary string, actions ...*pb.PlanAction) *pb.PlanUpdateResponse {
	return &pb.PlanUpdateResponse{
		HasChanges:      hasChanges,
		Summary:         summary,
		DesiredRevision: req.DesiredRevision,
		SnapshotSha256:  req.SnapshotSha256,
		Actions:         actions,
	}
}

func TestRunPlanUsesLeaderPlanForChangesLegacyDiffMisses(t *testing.T) {
	current := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image  = "nginx:1.27"
    labels = { tier = "old" }
  }
}
`)
	desired := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image  = "nginx:1.27"
    labels = { tier = "new" }
  }
}
`)

	base := &fakeApplyClient{}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = boundPlanResponse(req, true,
				"create 0, update 1, replace 0, delete 0, noop 0, unknown 0",
				&pb.PlanAction{Name: "api", Op: "update", Reason: "labels changed", Level: 0})
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runPlan([]string{current, desired}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runPlan: %v", err)
	}
	if strings.Contains(output, "No changes detected") || !strings.Contains(output, "update") {
		t.Fatalf("expected leader update plan, got:\n%s", output)
	}
	if len(base.calls) != 1 {
		t.Fatalf("plan must send exactly one request, got %d", len(base.calls))
	}
	req, ok := base.calls[0].(*pb.PlanUpdateRequest)
	if !ok {
		t.Fatalf("request = %T, want PlanUpdateRequest", base.calls[0])
	}
	sent, err := model.UnmarshalDesiredState(req.DesiredState)
	if err != nil {
		t.Fatalf("invalid desired snapshot: %v", err)
	}
	if len(sent.Resources) != 1 || sent.Resources[0].Service.Labels["tier"] != "new" {
		t.Fatalf("preview did not send only the desired snapshot: %#v", sent.Resources)
	}
}

func TestRunPlanSendsSnapshotBoundPlanRequest(t *testing.T) {
	manifest := writePlanTestManifest(t, `variable "tag" {
  default = "default"
}

cluster "prod" {
  service "api" {
    image = "nginx:${var.tag}"
  }
}
`)

	base := &fakeApplyClient{}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = boundPlanResponse(req, false,
				"create 0, update 0, replace 0, delete 0, noop 1, unknown 0",
				&pb.PlanAction{Name: "api", Op: "noop", Level: 0})
		},
	}
	withFakeApply(t, client)

	_, err := captureStdout(t, func() error {
		return runPlan([]string{manifest, manifest}, []string{"tag=override"}, nil)
	})
	if err != nil {
		t.Fatalf("runPlan: %v", err)
	}
	if len(base.calls) != 1 {
		t.Fatalf("expected one plan request, got %d", len(base.calls))
	}
	req, ok := base.calls[0].(*pb.PlanUpdateRequest)
	if !ok {
		t.Fatalf("request = %T, want PlanUpdateRequest", base.calls[0])
	}
	if req.ManifestPath != "" {
		t.Fatalf("plan request must not carry a manifest fallback: %q", req.ManifestPath)
	}
	if len(req.DesiredState) == 0 || req.DesiredRevision == "" || req.SnapshotSha256 == "" {
		t.Fatalf("plan request missing snapshot binding: %#v", req)
	}
	if req.SnapshotSha256 != snapshotDigest(req.DesiredState) {
		t.Fatalf("snapshot digest = %q, want %q", req.SnapshotSha256, snapshotDigest(req.DesiredState))
	}
	desired, err := model.UnmarshalDesiredState(req.DesiredState)
	if err != nil {
		t.Fatalf("invalid snapshot: %v", err)
	}
	if desired.Revision != req.DesiredRevision {
		t.Fatalf("snapshot revision = %q, request = %q", desired.Revision, req.DesiredRevision)
	}
	if desired.ClusterID != model.ClusterID("prod") {
		t.Fatalf("snapshot cluster ID = %q, want prod", desired.ClusterID)
	}
	if len(desired.Resources) != 1 || desired.Resources[0].Service.Image != "nginx:override" {
		t.Fatalf("CLI variable override was lost: %#v", desired.Resources)
	}
	if !base.shutdown {
		t.Fatal("plan client should be shut down")
	}
}

func TestRunPlanRendersLeaderActions(t *testing.T) {
	manifest := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image = "nginx:1.27"
  }
}
`)
	actions := []*pb.PlanAction{
		{Name: "api", Op: "create", Reason: "new resource", Level: 0},
		{Name: "web", Op: "update", Reason: "revision changed", Level: 1},
		{Name: "worker", Op: "replace", Reason: "previous operation failed", Level: 2},
		{Name: "old", Op: "delete", Reason: "resource removed from desired state", Level: 3},
		{Name: "db", Op: "noop", Reason: "", Level: 4},
	}
	const summary = "create 1, update 1, replace 1, delete 1, noop 1, unknown 0"

	base := &fakeApplyClient{}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = boundPlanResponse(req, true, summary, actions...)
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runPlan([]string{manifest, manifest}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runPlan: %v", err)
	}
	if !strings.Contains(output, "Plan: "+summary) {
		t.Fatalf("leader summary missing:\n%s", output)
	}
	if strings.Contains(output, "destroy") {
		t.Fatalf("leader delete vocabulary must not be remapped to destroy:\n%s", output)
	}
	for _, action := range actions {
		line := ""
		for _, candidate := range strings.Split(output, "\n") {
			fields := strings.Fields(candidate)
			if len(fields) >= 3 && fields[1] == action.Name {
				line = candidate
				break
			}
		}
		if line == "" {
			t.Fatalf("action %s missing from output:\n%s", action.Name, output)
		}
		fields := strings.Fields(line)
		wantReason := action.Reason
		if wantReason == "" {
			wantReason = "-"
		}
		if fields[0] != fmt.Sprint(action.Level) || fields[2] != action.Op || strings.Join(fields[3:], " ") != wantReason {
			t.Fatalf("action row = %q, want level=%d op=%s reason=%s", line, action.Level, action.Op, wantReason)
		}
	}
}

func TestRunPlanNoChangesOnlyOnSuccessfulNonMutatingPlan(t *testing.T) {
	manifest := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image = "nginx:1.27"
  }
}
`)

	tests := []struct {
		name        string
		plan        *pb.PlanUpdateResponse
		wantErr     string
		wantNoop    bool
		wantUnknown bool
	}{
		{
			name: "only noop actions",
			plan: &pb.PlanUpdateResponse{
				Summary: "create 0, update 0, replace 0, delete 0, noop 1, unknown 0",
				Actions: []*pb.PlanAction{{Name: "api", Op: "noop", Level: 0}},
			},
			wantNoop: true,
		},
		{
			name: "empty action list",
			plan: &pb.PlanUpdateResponse{
				Summary: "create 0, update 0, replace 0, delete 0, noop 0, unknown 0",
			},
			wantNoop: true,
		},
		{
			name: "unknown is not a successful clean no-op",
			plan: &pb.PlanUpdateResponse{
				Summary: "create 0, update 0, replace 0, delete 0, noop 0, unknown 1",
				Actions: []*pb.PlanAction{{Name: "api", Op: "unknown", Reason: "observation inconclusive", Level: 0}},
			},
			wantUnknown: true,
		},
		{
			name:    "leader error",
			plan:    &pb.PlanUpdateResponse{Error: "leader not ready"},
			wantErr: "leader not ready",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := &fakeApplyClient{}
			client := &recordingApplyClient{
				fake: base,
				onPlan: func(req *pb.PlanUpdateRequest) {
					plan := &pb.PlanUpdateResponse{
						Error:           tc.plan.Error,
						Summary:         tc.plan.Summary,
						DesiredRevision: req.DesiredRevision,
						SnapshotSha256:  req.SnapshotSha256,
						Actions:         tc.plan.Actions,
					}
					base.plan = plan
				},
			}
			withFakeApply(t, client)

			output, err := captureStdout(t, func() error {
				return runPlan([]string{manifest, manifest}, nil, nil)
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected %q error, got %v", tc.wantErr, err)
				}
				if strings.Contains(output, "No changes detected") {
					t.Fatalf("failed plan must not print no-op output:\n%s", output)
				}
				return
			}
			if err != nil {
				t.Fatalf("runPlan: %v", err)
			}
			if tc.wantNoop && !strings.Contains(output, "No changes detected") {
				t.Fatalf("expected no-op output:\n%s", output)
			}
			if !tc.wantNoop && strings.Contains(output, "No changes detected") {
				t.Fatalf("must not print clean no-op output:\n%s", output)
			}
			if tc.wantUnknown && !strings.Contains(output, "unknown") {
				t.Fatalf("unknown action must still be rendered:\n%s", output)
			}
		})
	}
}

func TestRunPlanFailsOnRevisionOrDigestMismatch(t *testing.T) {
	manifest := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image = "nginx:1.27"
  }
}
`)

	tests := []struct {
		name    string
		mutate  func(*pb.PlanUpdateResponse)
		wantErr string
	}{
		{
			name:    "missing revision",
			mutate:  func(plan *pb.PlanUpdateResponse) { plan.DesiredRevision = "" },
			wantErr: "did not return a desired revision",
		},
		{
			name:    "mismatched revision",
			mutate:  func(plan *pb.PlanUpdateResponse) { plan.DesiredRevision = "sha256:stale" },
			wantErr: "planning revision mismatch",
		},
		{
			name:    "missing digest",
			mutate:  func(plan *pb.PlanUpdateResponse) { plan.SnapshotSha256 = "" },
			wantErr: "did not return a snapshot digest",
		},
		{
			name:    "mismatched digest",
			mutate:  func(plan *pb.PlanUpdateResponse) { plan.SnapshotSha256 = strings.Repeat("0", 64) },
			wantErr: "planning snapshot mismatch",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := &fakeApplyClient{}
			client := &recordingApplyClient{
				fake: base,
				onPlan: func(req *pb.PlanUpdateRequest) {
					plan := boundPlanResponse(req, true,
						"create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
						&pb.PlanAction{Name: "api", Op: "create", Reason: "new resource", Level: 0})
					tc.mutate(plan)
					base.plan = plan
				},
			}
			withFakeApply(t, client)

			output, err := captureStdout(t, func() error {
				return runPlan([]string{manifest, manifest}, nil, nil)
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
			if strings.Contains(output, "No changes detected") || strings.Contains(output, "Plan:") {
				t.Fatalf("failed plan must not render success output:\n%s", output)
			}
			if len(base.calls) != 1 {
				t.Fatalf("failed plan must not send apply, got %d calls", len(base.calls))
			}
		})
	}
}

func TestRunPlanRejectsDifferentCurrentCluster(t *testing.T) {
	current := writePlanTestManifest(t, `cluster "other" {
  service "api" {
    image = "nginx:1.27"
  }
}
`)
	desired := writePlanTestManifest(t, `cluster "prod" {
  service "api" {
    image = "nginx:1.27"
  }
}
`)
	client := &fakeApplyClient{}
	withFakeApply(t, client)

	_, err := captureStdout(t, func() error {
		return runPlan([]string{current, desired}, nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "cluster") {
		t.Fatalf("expected current/desired cluster mismatch error, got %v", err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("mismatched current cluster must not reach leader, got %d calls", len(client.calls))
	}
}

func TestCLIPlanAndApplyNamedSecretSnapshotEndToEnd(t *testing.T) {
	manifest := helios305CLIManifest(t, "HELIOS305-ENV-7f3a91", "HELIOS305-BUILD-9c4e28")

	var planReq *pb.PlanUpdateRequest
	var applyReq *pb.ApplyPlanRequest
	base := &fakeApplyClient{apply: &pb.OperationResponse{Success: true}}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			planReq = req
			base.plan = boundPlanResponse(req, true,
				"create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				&pb.PlanAction{Name: "api", Op: "create", Reason: "new resource", Level: 0})
		},
		onApply: func(req *pb.ApplyPlanRequest) {
			applyReq = req
			base.apply.DesiredRevision = req.DesiredRevision
			base.apply.SnapshotSha256 = req.SnapshotSha256
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runApply: %v", err)
	}
	assertCLINoSecretForms(t, output, "HELIOS305-ENV-7f3a91", "HELIOS305-BUILD-9c4e28")
	if planReq == nil || applyReq == nil {
		t.Fatalf("missing plan/apply requests: %#v / %#v", planReq, applyReq)
	}
	if string(planReq.DesiredState) != string(applyReq.DesiredState) ||
		planReq.DesiredRevision != applyReq.DesiredRevision ||
		planReq.SnapshotSha256 != applyReq.SnapshotSha256 {
		t.Fatal("plan and apply did not share the exact snapshot")
	}
	if planReq.SnapshotSha256 != snapshotDigest(planReq.DesiredState) {
		t.Fatal("snapshot digest is not bound to the exact bytes")
	}
	if !strings.Contains(output, "Applying changes") || !strings.Contains(output, "updated successfully") {
		t.Fatalf("expected apply success output:\n%s", output)
	}
}

func TestPlanAndApplyShareSnapshotAndPlanRendering(t *testing.T) {
	manifest := writePlanTestManifest(t, `variable "tag" {
  default = "default"
}

cluster "prod" {
  service "api" {
    image = "nginx:${var.tag}"
  }
}
`)

	base := &fakeApplyClient{apply: &pb.OperationResponse{Success: true}}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = boundPlanResponse(req, true,
				"create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				&pb.PlanAction{Name: "api", Op: "create", Reason: "new resource", Level: 0})
		},
		onApply: func(req *pb.ApplyPlanRequest) {
			base.apply.DesiredRevision = req.DesiredRevision
			base.apply.SnapshotSha256 = req.SnapshotSha256
		},
	}
	withFakeApply(t, client)

	planOutput, err := captureStdout(t, func() error {
		return runPlan([]string{manifest, manifest}, []string{"tag=override"}, nil)
	})
	if err != nil {
		t.Fatalf("runPlan: %v", err)
	}
	if len(base.calls) != 1 {
		t.Fatalf("plan calls = %d, want 1", len(base.calls))
	}
	planReq, ok := base.calls[0].(*pb.PlanUpdateRequest)
	if !ok {
		t.Fatalf("plan request = %T", base.calls[0])
	}

	base.calls = nil
	applyOutput, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, []string{"tag=override"}, nil)
	})
	if err != nil {
		t.Fatalf("runApply: %v", err)
	}
	if len(base.calls) != 2 {
		t.Fatalf("apply calls = %d, want plan and apply", len(base.calls))
	}
	applyPlanReq, ok := base.calls[0].(*pb.PlanUpdateRequest)
	if !ok {
		t.Fatalf("apply plan request = %T", base.calls[0])
	}
	applyReq, ok := base.calls[1].(*pb.ApplyPlanRequest)
	if !ok {
		t.Fatalf("apply request = %T", base.calls[1])
	}
	if string(planReq.DesiredState) != string(applyPlanReq.DesiredState) ||
		planReq.DesiredRevision != applyPlanReq.DesiredRevision ||
		planReq.SnapshotSha256 != applyPlanReq.SnapshotSha256 {
		t.Fatalf("plan and apply planning bindings differ:\nplan: %#v\napply: %#v", planReq, applyPlanReq)
	}
	if string(planReq.DesiredState) != string(applyReq.DesiredState) ||
		planReq.DesiredRevision != applyReq.DesiredRevision ||
		planReq.SnapshotSha256 != applyReq.SnapshotSha256 {
		t.Fatalf("plan preview and apply requests differ:\npreview: %#v\napply: %#v", planReq, applyReq)
	}
	if !strings.HasPrefix(applyOutput, planOutput) {
		t.Fatalf("apply did not render the same plan as preview:\npreview:\n%s\napply:\n%s", planOutput, applyOutput)
	}
}
