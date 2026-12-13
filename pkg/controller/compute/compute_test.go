package compute

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

type TestCompCtrl struct{ CtrlShim }

func (c TestCompCtrl) createNetwork(_ context.Context, _ string) error     { return nil }
func (c TestCompCtrl) removeNetwork(_ context.Context, _ string) error     { return nil }
func (c TestCompCtrl) connectNetwork(_ context.Context, _, _ string) error { return nil }
func (c TestCompCtrl) buildImage(_ context.Context, _ *compute.Node) error { return nil }
func (c TestCompCtrl) createNode(_ context.Context, _ *compute.Node) (string, error) {
	return "", nil
}
func (c TestCompCtrl) startNode(_ context.Context, _ *compute.Node) error {
	return nil
}
func (c TestCompCtrl) listNodes(_ context.Context) ([]*compute.Node, error) {
	return nil, nil
}
func (c TestCompCtrl) stopNode(_ context.Context, _ *compute.Node) error {
	return nil
}
func (c TestCompCtrl) removeNode(_ context.Context, _ *compute.Node) error {
	return nil
}
func (c TestCompCtrl) waitForExit(_ context.Context, _ *compute.Node) (int64, error) {
	return 0, nil
}

func newTestCtrl(ctx context.Context, stub CtrlShim) (ComputeController, error) {
	return NewComputeController(ctx, ControllerArgs{
		stub: &stub,
	})
}

type CreatePasses struct{ TestCompCtrl }

func (c CreatePasses) createNode(_ context.Context, _ *compute.Node) (string, error) {
	return "test-id", nil
}

func TestCreateNodeSuccess(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), CreatePasses{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	id, err := ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	if id != "test-id" {
		t.Errorf("Expected id to be 'test-id' but got %s", id)
	}

	if n.Id != "test-id" {
		t.Errorf("Expected node ID to be 'test-id' but got %s", n.Id)
	}

	if n.Status != compute.Created {
		t.Errorf("Expected node status to be 'Created' but got %s", n.Status)
	}
}

type CreateFailed struct{ TestCompCtrl }

func (c CreateFailed) createNode(_ context.Context, _ *compute.Node) (string, error) {
	return "", fmt.Errorf("failed to create node")
}

func TestCreateNodeFails(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), CreateFailed{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	id, err := ctrl.CreateNode(t.Context(), n)
	if err == nil {
		t.Errorf("Expected error but got nil")
	}

	if id != "" {
		t.Errorf("Expected id to be empty but got %s", id)
	}

	if n.Id != "" {
		t.Errorf("Expected node ID to be empty but got %s", n.Id)
	}

	if n.Status != compute.Error {
		t.Errorf("Expected node status to be 'Error' but got %s", n.Status)
	}
}

type StartPasses struct{ CreatePasses }

func (c StartPasses) startNode(_ context.Context, _ *compute.Node) error {
	return nil
}

func TestStartNodeSuccess(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StartPasses{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StartNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	if n.Status != compute.Up {
		t.Errorf("Expected node status to be 'Up' but got %s", n.Status)
	}
}

type StartFailed struct{ CreatePasses }

func (c StartFailed) startNode(_ context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to start container")
}

func TestStartNodeFails(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StartFailed{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StartNode(t.Context(), n)
	if err == nil {
		t.Errorf("Expected error but got nil")
	}

	if n.Status != compute.Error {
		t.Errorf("Expected node status to be 'Error' but got %s", n.Status)
	}
}

type StopPasses struct{ StartPasses }

func (c StopPasses) stopNode(_ context.Context, _ *compute.Node) error {
	return nil
}

func TestStopNodeSuccess(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StopPasses{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StartNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StopNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	if n.Status != compute.Down {
		t.Errorf("Expected node status to be 'Down' but got %s", n.Status)
	}
}

type StopFailed struct{ StartPasses }

func (c StopFailed) stopNode(_ context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to stop container")
}

func TestStopNodeFails(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StopFailed{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StartNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.StopNode(t.Context(), n)
	if err == nil {
		t.Errorf("Expected error but got nil")
	}

	if n.Status != compute.Error {
		t.Errorf("Expected node status to be 'Error' but got %s", n.Status)
	}
}

type RemovePasses struct{ CreatePasses }

func TestRemoveNodeSuccess(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), RemovePasses{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.RemoveNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}
}

type RemoveFailed struct{ CreatePasses }

func (c RemoveFailed) removeNode(_ context.Context, _ *compute.Node) error {
	return fmt.Errorf("failed to remove container")
}

func TestRemoveNodeFails(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), RemoveFailed{})
	if err != nil {
		t.Errorf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Errorf("Expected no error but got %s", err)
	}

	err = ctrl.RemoveNode(t.Context(), n)
	if err == nil {
		t.Errorf("Expected error but got nil")
	}

	if n.Status != compute.Error {
		t.Errorf("Expected node status to be 'Error' but got %s", n.Status)
	}
}

func TestIsValidProvider(t *testing.T) {
	valid := []Provider{ProviderDocker, ProviderECR, ProviderGCR}
	for _, p := range valid {
		if !IsValidProvider(p) {
			t.Errorf("expected provider '%s' to be valid", p)
		}
	}

	invalid := []Provider{ProviderTest, "", "random"}
	for _, p := range invalid {
		if IsValidProvider(p) {
			t.Errorf("expected provider '%s' to be invalid", p)
		}
	}
}

func TestIsECR(t *testing.T) {
	if !isECR("123456789.dkr.ecr.us-east-1.amazonaws.com/myrepo:latest") {
		t.Error("expected ECR image to be detected")
	}
	if isECR("nginx:latest") {
		t.Error("expected non-ECR image to not match")
	}
	if isECR("gcr.io/myproject/myimage") {
		t.Error("expected GCR image to not match ECR")
	}
}

func TestIsDockerHub(t *testing.T) {
	if !isDockerHub("nginx:latest") {
		t.Error("expected short name to be DockerHub")
	}
	if !isDockerHub("library/nginx") {
		t.Error("expected library/ prefix to be DockerHub")
	}
	if !isDockerHub("docker.io/myuser/myimage") {
		t.Error("expected docker.io prefix to be DockerHub")
	}
	if isDockerHub("gcr.io/myproject/myimage") {
		t.Error("expected gcr.io to not be DockerHub")
	}
	if isDockerHub("123456789.dkr.ecr.us-east-1.amazonaws.com/myrepo") {
		t.Error("expected ECR to not be DockerHub")
	}
}

func TestGetProvider(t *testing.T) {
	stub := TestCompCtrl{}
	var shim CtrlShim = stub
	ctrl, err := NewComputeController(t.Context(), ControllerArgs{stub: &shim})
	if err != nil {
		t.Fatalf("expected no error but got %v", err)
	}

	if ctrl.GetProvider() != "" {
		t.Errorf("expected empty provider for stub but got '%s'", ctrl.GetProvider())
	}
}

func TestListNodes(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), TestCompCtrl{})
	if err != nil {
		t.Fatalf("expected no error but got %v", err)
	}

	nodes, err := ctrl.ListNodes(t.Context())
	if err != nil {
		t.Errorf("expected no error but got %v", err)
	}
	if nodes != nil {
		t.Errorf("expected nil nodes from stub but got %v", nodes)
	}
}

func TestCreateNodeInvalidStatus(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), CreatePasses{})
	if err != nil {
		t.Fatalf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Fatalf("first create should pass: %v", err)
	}

	_, err = ctrl.CreateNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when creating an already-created node")
	}
}

func TestStartNodeInvalidStatus(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StartPasses{})
	if err != nil {
		t.Fatalf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	err = ctrl.StartNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when starting a Ready node")
	}
}

func TestStopNodeInvalidStatus(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StopPasses{})
	if err != nil {
		t.Fatalf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	err = ctrl.StopNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when stopping a Ready node")
	}
}

func TestRemoveNodeInvalidStatus(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), RemovePasses{})
	if err != nil {
		t.Fatalf("Failed to create ComputeController => %s", err)
	}

	n := compute.NewNode(compute.WithName("test-node"))
	err = ctrl.RemoveNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when removing a Ready node")
	}
}

func TestGetExpectedStatusesDefault(t *testing.T) {
	action := NodeAction("Invalid")
	statuses := action.getExpectedStatuses()
	if statuses != nil {
		t.Errorf("expected nil for unknown action but got %v", statuses)
	}
}

func TestParseRestartPolicy(t *testing.T) {
	cases := []struct {
		input    compute.RestartPolicy
		expected string
	}{
		{compute.RestartAlways, "always"},
		{compute.RestartUnlessStopped, "unless-stopped"},
		{compute.RestartOnFailure, "on-failure"},
		{compute.RestartNo, "no"},
		{compute.RestartNone, "no"},
		{"bogus", "no"},
	}
	for _, tc := range cases {
		rp := parseRestartPolicy(tc.input)
		if string(rp.Name) != tc.expected {
			t.Errorf("parseRestartPolicy(%q) = %q, want %q", tc.input, rp.Name, tc.expected)
		}
	}
}

func TestBuildResourceConfig(t *testing.T) {
	res := &compute.Resources{
		CPULimit:          "0.5",
		MemoryLimit:       "512m",
		CPUReservation:    "0.25",
		MemoryReservation: "256m",
	}
	dr, err := buildResourceConfig(res)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dr.NanoCPUs != 500000000 {
		t.Errorf("NanoCPUs = %d, want 500000000", dr.NanoCPUs)
	}
	if dr.Memory != 512*1024*1024 {
		t.Errorf("Memory = %d, want %d", dr.Memory, 512*1024*1024)
	}
	if dr.CPUShares != 256 {
		t.Errorf("CPUShares = %d, want 256", dr.CPUShares)
	}
	if dr.MemoryReservation != 256*1024*1024 {
		t.Errorf("MemoryReservation = %d, want %d", dr.MemoryReservation, 256*1024*1024)
	}
}

func TestBuildResourceConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		res  *compute.Resources
	}{
		{"bad cpu_limit", &compute.Resources{CPULimit: "abc"}},
		{"bad memory_limit", &compute.Resources{MemoryLimit: "abc"}},
		{"bad cpu_reservation", &compute.Resources{CPUReservation: "abc"}},
		{"bad memory_reservation", &compute.Resources{MemoryReservation: "abc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildResourceConfig(tc.res)
			if err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestLoadEnvFile(t *testing.T) {
	content := "FOO=bar\n# comment\n\nBAZ=qux\nEMPTY=\nNOEQUALS\n"
	tmp := t.TempDir()
	path := tmp + "/test.env"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	env, err := loadEnvFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if env["FOO"] != "bar" {
		t.Errorf("FOO = %q, want bar", env["FOO"])
	}
	if env["BAZ"] != "qux" {
		t.Errorf("BAZ = %q, want qux", env["BAZ"])
	}
	if v, ok := env["EMPTY"]; !ok || v != "" {
		t.Errorf("EMPTY = %q (ok=%v), want empty string", v, ok)
	}
	if _, ok := env["NOEQUALS"]; ok {
		t.Error("NOEQUALS should be skipped (no = sign)")
	}
}

func TestLoadEnvFileMissing(t *testing.T) {
	_, err := loadEnvFile("/nonexistent/path.env")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestCreateNode_CreateOnlyResource(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), CreatePasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
	)
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Fatalf("create vpc: %v", err)
	}
	if n.Status != compute.Created {
		t.Errorf("expected Created, got %s", n.Status)
	}
}

func TestStartNode_CreateOnlyResource_Rejected(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StartPasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Created),
	)
	err = ctrl.StartNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when starting a create-only resource")
	}
}

func TestStopNode_CreateOnlyResource_Rejected(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StopPasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Up),
	)
	err = ctrl.StopNode(t.Context(), n)
	if err == nil {
		t.Error("expected error when stopping a create-only resource")
	}
}

func TestRemoveNode_CreateOnlyResource(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), RemovePasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Created),
	)
	err = ctrl.RemoveNode(t.Context(), n)
	if err != nil {
		t.Errorf("remove vpc should succeed from Created: %v", err)
	}
	if n.Status != compute.Destroyed {
		t.Errorf("expected Destroyed, got %s", n.Status)
	}
}

func TestRemoveNode_CreateOnlyResource_FromDown_Rejected(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), RemovePasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithStatus(compute.Down),
	)
	err = ctrl.RemoveNode(t.Context(), n)
	if err == nil {
		t.Error("expected error removing create-only resource from Down status")
	}
}

func TestStartNode_Container_StillWorks(t *testing.T) {
	ctrl, err := newTestCtrl(t.Context(), StartPasses{})
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	n := compute.NewNode(compute.WithName("web"))
	_, err = ctrl.CreateNode(t.Context(), n)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	err = ctrl.StartNode(t.Context(), n)
	if err != nil {
		t.Errorf("start container should still work: %v", err)
	}
	if n.Status != compute.Up {
		t.Errorf("expected Up, got %s", n.Status)
	}
}
