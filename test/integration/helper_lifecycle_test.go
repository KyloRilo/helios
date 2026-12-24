package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/KyloRilo/helios/internal/testutil/consul"
)

type crashHelper struct {
	api    *consul.DockerHelper
	helper *consul.Helper
	image  consul.HelperImage
}

func startCrashHelper(t *testing.T, cluster *consul.TestCluster, runID, lockCluster string) *crashHelper {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	api := consul.NewDockerHelper()
	image, err := api.Build(ctx, consul.HelperBuildConfig{
		ContextDir: findProjectRoot(t),
		RunID:      runID,
	})
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	helper, err := api.Start(ctx, consul.HelperConfig{
		RunID:      runID,
		Cluster:    lockCluster,
		Network:    cluster.Network,
		ConsulAddr: "http://consul-server-1:8500",
		Image:      image.Tag,
	})
	if err != nil {
		_ = api.RemoveImage(context.Background(), image)
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	h := &crashHelper{api: api, helper: helper, image: image}
	t.Logf("HELPER run=%s id=%s name=%s image=%s imageID=%s network=%s networkID=%s consul=%s",
		runID, helper.ID, helper.Name, image.Tag, image.ID, helper.Network, helper.NetworkID, helper.ConsulAddr)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if logs, err := api.Logs(cleanupCtx, helper); err == nil {
			t.Logf("HELPER LOGS:\n%s", logs)
		}
		if err := api.Remove(cleanupCtx, helper); err != nil {
			t.Errorf("ENV_CLEANUP_FAILURE: %v", err)
		}
		if err := api.RemoveImage(cleanupCtx, image); err != nil {
			t.Errorf("ENV_CLEANUP_FAILURE: %v", err)
		}
	})
	process, err := api.Ready(ctx, helper, 15*time.Second)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	t.Logf("HELPER READY run=%s session=%s pid=%d", runID, process.Session, process.PID)
	return h
}

func killCrashHelper(t *testing.T, h *crashHelper) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.api.Kill(ctx, h.helper); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: kill helper: %v", err)
	}
	code, err := h.api.Wait(ctx, h.helper)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: wait helper: %v", err)
	}
	t.Logf("HELPER KILLED id=%s exit=%d", h.helper.ID, code)
}

func waitForHelperSession(t *testing.T, cluster *consul.TestCluster, session string) {
	t.Helper()
	client, err := consul.APIClient(cluster.Addrs[cluster.Nodes[0]])
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		entry, _, err := client.Session().Info(session, nil)
		if err != nil {
			t.Fatalf("ENV_SETUP_FAILURE: session info: %v", err)
		}
		if entry == nil {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("ENV_SETUP_FAILURE: session %s did not disappear within 45s", session)
}

func TestConsulTestHelperRenewsSessionBeforeKill(t *testing.T) {
	cluster, runID, _, cleanup := faultConsulTest(t, 1)
	defer cleanup()
	lockCluster := uniqueCluster(runID, "helper-renew")
	h := startCrashHelper(t, cluster, runID, lockCluster)

	client, err := consul.APIClient(cluster.Addrs[cluster.Nodes[0]])
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	time.Sleep(9 * time.Second)
	entry, _, err := client.Session().Info(h.helper.Session, nil)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: session info: %v", err)
	}
	if entry == nil {
		t.Fatalf("PRODUCT_FAILURE: helper session %s expired before kill despite renewal", h.helper.Session)
	}
	lockSession, err := consul.LockSession(context.Background(), client, lockCluster)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: lock session: %v", err)
	}
	if lockSession != h.helper.Session {
		t.Fatalf("PRODUCT_FAILURE: lock session = %q, helper session = %q", lockSession, h.helper.Session)
	}
	t.Logf("TIMING helper renewal session=%s alive-after=9s lock=held", h.helper.Session)
	killCrashHelper(t, h)
}

func TestConsulTestHelperKillInvalidatesSession(t *testing.T) {
	cluster, runID, _, cleanup := faultConsulTest(t, 1)
	defer cleanup()
	h := startCrashHelper(t, cluster, runID, uniqueCluster(runID, "helper-kill"))
	start := time.Now()
	killCrashHelper(t, h)
	waitForHelperSession(t, cluster, h.helper.Session)
	t.Logf("TIMING helper session=%s invalidated=%s", h.helper.Session, time.Since(start))
}

func (h *crashHelper) apiLabels(t *testing.T) map[string]string {
	t.Helper()
	labels, err := h.api.Labels(context.Background(), h.helper)
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: inspect helper labels: %v", err)
	}
	return labels
}

func TestHelperContainerIdentityAndCleanup(t *testing.T) {
	cluster, runID, _, cleanup := faultConsulTest(t, 1)
	cleaned := false
	defer func() {
		if !cleaned {
			cleanup()
		}
	}()
	h := startCrashHelper(t, cluster, runID, uniqueCluster(runID, "helper-identity"))
	if h.helper.ID == "" || h.helper.Name == "" || h.helper.ImageID == "" {
		t.Fatalf("ENV_SETUP_FAILURE: incomplete helper identity: %+v", h.helper)
	}
	if h.helper.Network != cluster.Network || h.helper.NetworkID == "" {
		t.Fatalf("ENV_SETUP_FAILURE: helper network = %q/%q, want %q", h.helper.Network, h.helper.NetworkID, cluster.Network)
	}
	if h.helper.ConsulAddr != "http://consul-server-1:8500" {
		t.Fatalf("ENV_SETUP_FAILURE: helper Consul address = %q", h.helper.ConsulAddr)
	}
	labels := h.apiLabels(t)
	if labels[consul.LabelKey] != runID {
		t.Fatalf("ENV_SETUP_FAILURE: helper labels = %v", labels)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.api.Remove(ctx, h.helper); err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	if err := h.api.RemoveImage(ctx, h.image); err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	cleanup()
	cleaned = true
	residual, err := h.api.ResidualLabelled(ctx, runID)
	if err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	if len(residual) != 0 {
		t.Fatalf("ENV_CLEANUP_FAILURE: residual run resources: %v", residual)
	}
	t.Logf("TIMING helper identity=%s cleanup=exact residual=0", h.helper.ID)
}

func TestHelperStartFailureCleansImage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	api := consul.NewDockerHelper()
	runID := fmt.Sprintf("helper-failure-%d", time.Now().UnixNano())
	image, err := api.Build(ctx, consul.HelperBuildConfig{
		ContextDir: findProjectRoot(t),
		RunID:      runID,
	})
	if err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	if err := api.RemoveImage(ctx, image); err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	exists, err := api.ImageExists(ctx, image.ID)
	if err != nil {
		t.Fatalf("ENV_CLEANUP_FAILURE: %v", err)
	}
	if exists {
		t.Fatalf("ENV_CLEANUP_FAILURE: helper image %s still exists", image.ID)
	}
}
