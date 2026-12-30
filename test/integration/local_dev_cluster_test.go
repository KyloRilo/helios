package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	apiClient "github.com/moby/moby/client"
	"github.com/zclconf/go-cty/cty"
)

const localDevConsulToken = "00000000-0000-0000-0000-000000000001"

var expectedContainers = []string{
	"vault",
	"otel-collector",
	"consul-1",
	"consul-2",
	"consul-3",
	"helios-1",
	"helios-2",
	"helios-3",
	"helios-worker-1",
	"helios-worker-2",
}

// cleanupContainers also includes the short-lived bootstrap container. It is
// absent from expectedContainers because it exits after handoff instead of
// remaining running like the steady-state workloads.
var cleanupContainers = append([]string{"helios-bootstrap"}, expectedContainers...)

func TestLocalDevClusterLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	projectRoot := findProjectRoot(t)
	cliBin := filepath.Join(projectRoot, "bin", "helios", "helios")
	manifestPath := filepath.Join(projectRoot, "bin", "helios", "local-dev.cluster.hcl")
	bootstrapManifestPath := filepath.Join(projectRoot, "bin", "helios", "bootstrap.cluster.hcl")
	assertLocalDevBootstrapInputs(t, projectRoot)

	// Build the CLI binary.
	t.Log("building CLI binary")
	buildCmd := exec.Command("go", "build", "-o", cliBin, "./cmd/cli/")
	buildCmd.Dir = projectRoot
	buildCmd.Stdout = os.Stdout
	buildCmd.Stderr = os.Stderr
	if err := buildCmd.Run(); err != nil {
		t.Fatalf("failed to build CLI: %v", err)
	}

	t.Setenv("CONSUL_HTTP_TOKEN", localDevConsulToken)

	// Ensure clean state before starting.
	teardownCluster(t, cliBin, manifestPath)
	removeStaleContainers(t)
	removeLocalDevState(t, projectRoot)

	// Register cleanup to always tear down even on failure.
	t.Cleanup(func() {
		t.Log("cleanup: tearing down cluster")
		teardownCluster(t, cliBin, manifestPath)
		removeStaleContainers(t)
		removeLocalDevState(t, projectRoot)
	})

	// helios up
	t.Log("running helios up")
	upCmd := exec.Command(cliBin, "up",
		"-var", "host_dir="+projectRoot,
		"-var", "cluster_manifest="+manifestPath,
		bootstrapManifestPath,
	)
	upCmd.Dir = projectRoot
	upOut, err := upCmd.CombinedOutput()
	t.Logf("helios up output:\n%s", string(upOut))
	if err != nil {
		t.Fatalf("helios up failed: %v", err)
	}

	// Wait for all containers to come up.
	t.Log("waiting for all containers to come up")
	waitForContainers(t, expectedContainers, 5*time.Minute)

	// Run post-startup validators.
	t.Run("AllContainersRunning", validateAllContainersRunning)
	t.Run("ConsulHasLeader", validateConsulLeader)
	t.Run("ConsulServicesRegistered", validateConsulServices)
	t.Run("VaultHealthy", validateVaultHealthy)
	t.Run("BootstrapLeaderAlive", validateBootstrapLeaderAlive)
	t.Run("StateFileExists", func(t *testing.T) { validateStateExists(t, projectRoot) })

	// helios down
	t.Log("running helios down")
	downCmd := exec.Command(cliBin, "down", manifestPath)
	downCmd.Dir = projectRoot
	downOut, err := downCmd.CombinedOutput()
	t.Logf("helios down output:\n%s", string(downOut))
	if err != nil {
		dumpDiagnostics(t)
		t.Errorf("helios down failed: %v", err)
	}

	// Verify teardown.
	t.Run("ContainersRemoved", validateContainersRemoved)
}

func TestLocalDevBootstrapManifestParsesWithoutOverrides(t *testing.T) {
	assertLocalDevBootstrapInputs(t, findProjectRoot(t))
}

func assertLocalDevBootstrapInputs(t *testing.T, projectRoot string) {
	t.Helper()
	manifestPath := filepath.Join(projectRoot, "bin", "helios", "local-dev.cluster.hcl")
	bootstrapManifestPath := filepath.Join(projectRoot, "bin", "helios", "bootstrap.cluster.hcl")

	bootstrap, err := model.ReadManifestFile(bootstrapManifestPath, map[string]cty.Value{
		"host_dir":         cty.StringVal(projectRoot),
		"cluster_manifest": cty.StringVal(manifestPath),
	})
	if err != nil {
		t.Fatalf("read bootstrap manifest: %v", err)
	}
	if len(bootstrap.Clusters) != 1 || len(bootstrap.Clusters[0].Services) != 1 {
		t.Fatalf("bootstrap manifest must define one bootstrap service")
	}
	service := bootstrap.Clusters[0].Services[0]
	if service.EnvFile != "test/integration/testdata/local-dev-bootstrap.env" {
		t.Errorf("bootstrap env_file=%q, want synthetic local-dev fixture", service.EnvFile)
	}
	if service.Volumes[manifestPath] != "/helios/manifest/cluster.hcl" {
		t.Errorf("bootstrap manifest mount=%q, want /helios/manifest/cluster.hcl", service.Volumes[manifestPath])
	}

	manifest, err := model.ReadManifestFile(manifestPath)
	if err != nil {
		t.Fatalf("bootstrap leader no-overrides read of local-dev manifest: %v", err)
	}
	if len(manifest.Clusters) != 1 {
		t.Fatalf("expected 1 cluster but got %d", len(manifest.Clusters))
	}
	if ok, err := manifest.Clusters[0].IsValid(); !ok {
		t.Fatalf("local-dev cluster must be valid without variable overrides: %v", err)
	}
}

func findProjectRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find project root (no go.mod)")
		}
		dir = parent
	}
}

func teardownCluster(t *testing.T, cliBin, manifestPath string) {
	t.Helper()
	cmd := exec.Command(cliBin, "down", manifestPath)
	cmd.Dir = filepath.Dir(manifestPath)
	_ = cmd.Run()
}

func removeLocalDevState(t *testing.T, projectRoot string) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(projectRoot, ".helios"),
		filepath.Join(projectRoot, "bin", "helios", ".helios"),
		filepath.Join(projectRoot, "test", "integration", ".helios"),
	} {
		if err := os.RemoveAll(dir); err != nil {
			t.Logf("cleanup: remove state dir %s: %v", dir, err)
		}
	}
}

func removeStaleContainers(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	cli, err := apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
	if err != nil {
		t.Logf("cleanup: docker client: %v", err)
		return
	}
	defer cli.Close()

	containers, err := cli.ContainerList(ctx, apiClient.ContainerListOptions{All: true})
	if err != nil {
		t.Logf("cleanup: list containers: %v", err)
		return
	}
	for _, c := range containers.Items {
		for _, name := range c.Names {
			clean := strings.TrimPrefix(name, "/")
			for _, expected := range cleanupContainers {
				if clean == expected {
					t.Logf("cleanup: removing stale container %s", clean)
					_, _ = cli.ContainerRemove(ctx, c.ID, apiClient.ContainerRemoveOptions{Force: true})
				}
			}
		}
	}
}

func waitForContainers(t *testing.T, names []string, timeout time.Duration) {
	t.Helper()
	ctx := context.Background()
	cli, err := apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		containers, err := cli.ContainerList(ctx, apiClient.ContainerListOptions{})
		if err != nil {
			t.Logf("list containers: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}

		running := make(map[string]bool)
		for _, c := range containers.Items {
			for _, name := range c.Names {
				running[strings.TrimPrefix(name, "/")] = true
			}
		}

		allUp := true
		var missing []string
		for _, name := range names {
			if !running[name] {
				allUp = false
				missing = append(missing, name)
			}
		}

		if allUp {
			t.Logf("all %d containers are running", len(names))
			return
		}

		t.Logf("waiting: %d/%d up (missing: %s)", len(names)-len(missing), len(names), strings.Join(missing, ", "))
		time.Sleep(10 * time.Second)
	}

	t.Fatalf("timed out waiting for containers after %s", timeout)
}

func validateAllContainersRunning(t *testing.T) {
	ctx := context.Background()
	cli, err := apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	containers, err := cli.ContainerList(ctx, apiClient.ContainerListOptions{})
	if err != nil {
		t.Fatalf("list containers: %v", err)
	}

	running := make(map[string]string)
	for _, c := range containers.Items {
		for _, name := range c.Names {
			running[strings.TrimPrefix(name, "/")] = string(c.State)
		}
	}

	for _, name := range expectedContainers {
		state, ok := running[name]
		if !ok {
			t.Errorf("container %s not found", name)
		} else if state != "running" {
			t.Errorf("container %s state=%s, want running", name, state)
		}
	}
}

func validateConsulLeader(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://localhost:8500/v1/status/leader")
	if err != nil {
		t.Fatalf("consul leader request: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("consul leader status=%d, body=%s", resp.StatusCode, body)
	}
	leader := strings.Trim(string(body), "\" \n")
	if leader == "" {
		t.Fatal("consul has no leader elected")
	}
	t.Logf("consul leader: %s", leader)
}

func validateConsulServices(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest("GET", "http://localhost:8500/v1/catalog/services", nil)
	req.Header.Set("X-Consul-Token", "00000000-0000-0000-0000-000000000001")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("consul services request: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("consul services status=%d, body=%s", resp.StatusCode, body)
	}

	var services map[string][]string
	if err := json.Unmarshal(body, &services); err != nil {
		t.Fatalf("parsing consul services: %v", err)
	}

	t.Logf("consul services: %v", mapKeys(services))

	// At minimum, the leader should have registered itself.
	if _, ok := services["helios"]; !ok {
		t.Error("helios leader not registered in consul catalog")
	}
}

func validateVaultHealthy(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://localhost:8200/v1/sys/health")
	if err != nil {
		t.Fatalf("vault health request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("vault health status=%d, body=%s", resp.StatusCode, body)
	}
	t.Log("vault is healthy")
}

func validateBootstrapLeaderAlive(t *testing.T) {
	ctx := context.Background()
	cli, err := apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	resp, err := cli.ContainerInspect(ctx, "helios-1", apiClient.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect bootstrap leader: %v", err)
	}

	if resp.Container.State == nil {
		t.Fatal("bootstrap leader has no state")
	}
	if resp.Container.State.Status != "running" {
		t.Errorf("bootstrap leader status=%s, want running", resp.Container.State.Status)
		if resp.Container.State.ExitCode != 0 {
			t.Errorf("exit code: %d", resp.Container.State.ExitCode)
		}
	}

	// Check it hasn't been restarting repeatedly.
	if resp.Container.RestartCount > 2 {
		t.Errorf("bootstrap leader restarted %d times", resp.Container.RestartCount)
	}
	t.Logf("bootstrap leader: running, restarts=%d", resp.Container.RestartCount)
}

func validateStateExists(t *testing.T, projectRoot string) {
	fileStore := model.NewFileStateStore()
	state, loadErr := fileStore.Load("local-dev")
	if loadErr == nil {
		t.Logf("state: cluster=%s, nodes=%d", state.Cluster, len(state.Nodes))
		if state.Cluster != "local-dev" {
			t.Errorf("state cluster=%s, want local-dev", state.Cluster)
		}
		return
	}

	// State might be in consul KV (migrated during bootstrap).
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest("GET", "http://localhost:8500/v1/kv/helios/clusters/local-dev/state", nil)
	req.Header.Set("X-Consul-Token", "00000000-0000-0000-0000-000000000001")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("consul KV state check failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 200 {
		t.Log("cluster state found in consul KV")
	} else if resp.StatusCode == 404 {
		t.Error("no cluster state found in file or consul KV")
	} else {
		body, _ := io.ReadAll(resp.Body)
		t.Errorf("consul KV state check: status=%d, body=%s", resp.StatusCode, body)
	}
}

func validateContainersRemoved(t *testing.T) {
	ctx := context.Background()
	cli, err := apiClient.New(apiClient.FromEnv, apiClient.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	defer cli.Close()

	// Give docker a moment to finish removing containers.
	time.Sleep(5 * time.Second)

	containers, err := cli.ContainerList(ctx, apiClient.ContainerListOptions{All: true})
	if err != nil {
		t.Fatalf("list containers: %v", err)
	}

	for _, c := range containers.Items {
		for _, name := range c.Names {
			clean := strings.TrimPrefix(name, "/")
			for _, expected := range cleanupContainers {
				if clean == expected {
					t.Errorf("container %s still exists after teardown (state=%s)", clean, string(c.State))
				}
			}
		}
	}
}

func mapKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// logContainerOutput dumps recent logs from a container for debugging test failures.
func logContainerOutput(t *testing.T, containerName string) {
	t.Helper()
	out, err := exec.Command("docker", "logs", "--tail", "50", containerName).CombinedOutput()
	if err != nil {
		t.Logf("could not get logs for %s: %v", containerName, err)
		return
	}
	t.Logf("=== logs: %s ===\n%s", containerName, string(out))
}

// dumpDiagnostics collects container logs for all expected containers.
// Call this in test failure paths to aid debugging.
func dumpDiagnostics(t *testing.T) {
	t.Helper()
	fmt.Println("=== DIAGNOSTICS ===")
	for _, name := range expectedContainers {
		logContainerOutput(t, name)
	}
}
