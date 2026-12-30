package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/internal/testutil/consul"
	"github.com/KyloRilo/helios/pkg/model"
)

const (
	metricsRunPrefix    = "helios-metrics-"
	metricsLeaderImage  = "helios-leader-metrics"
	metricsConsulName   = "metrics-consul"
	metricsLeaderName   = "metrics-leader"
	metricsCurlName     = "metrics-curl"
	metricsMgmtToken    = "00000000-0000-0000-0000-000000000001"
	metricsConsulImage  = "hashicorp/consul:1.20"
	metricsCurlImage    = "curlimages/curl:8.11.1"
	metricsConfigName   = "metrics.hcl"
	metricsServerConfig = "config.json"
	metricsLabel        = "helios-metrics"
)

type metricsContainer struct {
	ID   string
	Name string
}

type metricsImage struct {
	Tag string
	ID  string
}

type metricsSmoke struct {
	t           *testing.T
	runID       string
	networkName string
	networkID   string
	consul      metricsContainer
	leader      metricsContainer
	curl        metricsContainer
	leaderImage metricsImage
	baseImages  []metricsImage
	basePulled  map[string]bool
	baseDir     string
	redactor    *strings.Replacer
	cleaned     bool
}

func TestContainerizedLeaderServesMetricsWithProductionDefaults(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	requireDocker(t)
	m := &metricsSmoke{
		t:          t,
		runID:      fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano()),
		baseDir:    t.TempDir(),
		basePulled: make(map[string]bool),
		redactor: strings.NewReplacer(
			metricsMgmtToken, "[REDACTED]",
		),
	}
	m.networkName = metricsRunPrefix + m.runID
	m.leaderImage.Tag = fmt.Sprintf("%s:%s", metricsLeaderImage, m.runID)
	t.Cleanup(m.cleanup)

	m.writeConfigs()
	m.createNetwork()
	m.buildLeaderImage()
	m.recordBaseImages()
	m.startConsul()
	m.startLeader()
	m.scrape()
}

func requireDocker(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := consul.DockerAvailable(ctx); err != nil {
		t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
}

func (m *metricsSmoke) command(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	text := m.redactor.Replace(string(out))
	if err != nil {
		redactedArgs := m.redactor.Replace(strings.Join(args, " "))
		return text, fmt.Errorf("docker %s: %w: %s", redactedArgs, err, text)
	}
	return text, nil
}

func (m *metricsSmoke) must(ctx context.Context, args ...string) string {
	m.t.Helper()
	out, err := m.command(ctx, args...)
	if err != nil {
		m.t.Fatalf("ENV_SETUP_FAILURE: %v", err)
	}
	return strings.TrimSpace(out)
}

func (m *metricsSmoke) writeConfigs() {
	m.t.Helper()
	leaderConfig := fmt.Sprintf(`name = %q
cluster_name = %q
host = %q
port = 6331
node_id = %q
raft_dir = %q
raft_bind = %q
raft_peers = {}
`, metricsLeaderName, "metrics-smoke", metricsLeaderName, "1", "/tmp/helios-raft/1", metricsLeaderName+":6330")
	if err := os.WriteFile(filepath.Join(m.baseDir, metricsConfigName), []byte(leaderConfig), 0o600); err != nil {
		m.t.Fatalf("ENV_SETUP_FAILURE: write leader config: %v", err)
	}
	parsed, err := model.ParseLeaderConfig(leaderConfig)
	if err != nil {
		m.t.Fatalf("ENV_SETUP_FAILURE: validate leader config: %v", err)
	}
	if ok, err := parsed.IsValid(); !ok {
		m.t.Fatalf("ENV_SETUP_FAILURE: invalid leader config: %v", err)
	}
	if parsed.ManifestPath != "" || parsed.VaultAddr != "" || parsed.OTLPEndpoint != "" {
		m.t.Fatalf("ENV_SETUP_FAILURE: metrics smoke config must leave manifest, Vault, and OTLP empty")
	}
	consulConfig := fmt.Sprintf(`{
  "datacenter": "dc1",
  "node_name": "consul-server-1",
  "server": true,
  "client_addr": "0.0.0.0",
  "bind_addr": "0.0.0.0",
  "retry_join": [],
  "acl": {
    "enabled": true,
    "default_policy": "deny",
    "tokens": {
      "initial_management": %q
    }
  }
}`, metricsMgmtToken)
	if err := os.WriteFile(filepath.Join(m.baseDir, metricsServerConfig), []byte(consulConfig), 0o644); err != nil {
		m.t.Fatalf("ENV_SETUP_FAILURE: write Consul config: %v", err)
	}
}

func TestMetricsSmokeConsulConfigIsReadableByNonRoot(t *testing.T) {
	m := &metricsSmoke{
		t:       t,
		baseDir: t.TempDir(),
	}
	m.writeConfigs()

	info, err := os.Stat(filepath.Join(m.baseDir, metricsServerConfig))
	if err != nil {
		t.Fatalf("stat Consul config: %v", err)
	}
	if info.Mode().Perm()&0o004 == 0 {
		t.Fatalf("Consul config mode = %04o; non-root container user needs read access", info.Mode().Perm())
	}
}

func (m *metricsSmoke) createNetwork() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := m.must(ctx, "network", "create",
		"--driver", "bridge",
		"--label", metricsLabel+"="+m.runID,
		m.networkName,
	)
	m.networkID = strings.TrimSpace(out)
	if m.networkID == "" {
		m.t.Fatal("ENV_SETUP_FAILURE: docker network create returned no ID")
	}
	m.t.Logf("METRICS network=%s id=%s", m.networkName, m.networkID)
}

func (m *metricsSmoke) buildLeaderImage() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	root := findProjectRoot(m.t)
	m.must(ctx, "build",
		"--label", metricsLabel+"="+m.runID,
		"-f", filepath.Join(root, "bin", "docker", "leader.Dockerfile"),
		"-t", m.leaderImage.Tag,
		root,
	)
	m.leaderImage.ID = m.must(ctx, "image", "inspect", "--format", "{{.Id}}", m.leaderImage.Tag)
	m.t.Logf("METRICS leader image=%s id=%s", m.leaderImage.Tag, m.leaderImage.ID)
}

func (m *metricsSmoke) recordBaseImages() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	for _, image := range []string{metricsConsulImage, metricsCurlImage} {
		id, err := m.command(ctx, "image", "inspect", "--format", "{{.Id}}", image)
		if err != nil {
			m.must(ctx, "pull", image)
			id = m.must(ctx, "image", "inspect", "--format", "{{.Id}}", image)
			m.basePulled[image] = true
		}
		m.baseImages = append(m.baseImages, metricsImage{Tag: image, ID: strings.TrimSpace(id)})
		m.t.Logf("METRICS base image=%s id=%s", image, strings.TrimSpace(id))
	}
}

func (m *metricsSmoke) startConsul() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	m.consul.Name = fmt.Sprintf("%s-%s", metricsConsulName, m.runID)
	m.consul.ID = m.must(ctx, "run", "-d",
		"--name", m.consul.Name,
		"--network", m.networkName,
		"--network-alias", "consul-server-1",
		"--label", metricsLabel+"="+m.runID,
		"--mount", fmt.Sprintf("type=bind,source=%s,target=/consul/config/%s,readonly", filepath.Join(m.baseDir, metricsServerConfig), metricsServerConfig),
		metricsConsulImage,
		"agent", "-server", "-bootstrap-expect=1",
		"-node=consul-server-1",
		"-client=0.0.0.0",
		"-bind=0.0.0.0",
		"-config-file=/consul/config/"+metricsServerConfig,
	)
	m.t.Logf("METRICS consul id=%s", m.consul.ID)
	m.waitConsulLeader(ctx)
}

func (m *metricsSmoke) waitConsulLeader(ctx context.Context) {
	m.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		out, err := m.command(ctx, "exec", m.consul.ID,
			"consul", "operator", "raft", "list-peers",
			"-token="+metricsMgmtToken,
		)
		if err == nil && strings.Contains(out, "leader") {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	logs, _ := m.command(context.Background(), "logs", m.consul.ID)
	m.t.Fatalf("ENV_SETUP_FAILURE: Consul did not elect a leader; logs:\n%s", logs)
}

func (m *metricsSmoke) startLeader() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	m.leader.Name = fmt.Sprintf("%s-%s", metricsLeaderName, m.runID)
	m.leader.ID = m.must(ctx, "run", "-d",
		"--name", m.leader.Name,
		"--hostname", metricsLeaderName,
		"--network", m.networkName,
		"--network-alias", metricsLeaderName,
		"--label", metricsLabel+"="+m.runID,
		"--mount", fmt.Sprintf("type=bind,source=%s,target=/helios/config/%s,readonly", filepath.Join(m.baseDir, metricsConfigName), metricsConfigName),
		"--mount", "type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock",
		"-e", "CONSUL_RETRY_JOIN=consul-server-1",
		"-e", "CONSUL_NODE_NAME=metrics-leader",
		"-e", "CONSUL_HTTP_TOKEN="+metricsMgmtToken,
		"-e", "VAULT_ADDR=",
		m.leaderImage.Tag,
		"--config", "/helios/config/"+metricsConfigName,
	)
	m.t.Logf("METRICS leader id=%s", m.leader.ID)
}

func (m *metricsSmoke) scrape() {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	m.curl.Name = fmt.Sprintf("%s-%s", metricsCurlName, m.runID)
	m.curl.ID = m.must(ctx, "create",
		"--name", m.curl.Name,
		"--network", m.networkName,
		"--label", metricsLabel+"="+m.runID,
		metricsCurlImage,
		"-sS", "-o", "/tmp/metrics.out", "-w", "%{http_code}", "http://metrics-leader:2222/",
	)
	deadline := time.Now().Add(120 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		out, err := m.command(ctx, "start", "-a", m.curl.ID)
		last = out
		if err == nil && strings.Contains(out, "200") {
			mustCopy := m.must(ctx, "cp", m.curl.ID+":/tmp/metrics.out", filepath.Join(m.baseDir, "metrics.out"))
			_ = mustCopy
			data, readErr := os.ReadFile(filepath.Join(m.baseDir, "metrics.out"))
			if readErr != nil {
				m.t.Fatalf("ENV_SETUP_FAILURE: read metrics scrape: %v", readErr)
			}
			text := m.redactor.Replace(string(data))
			if strings.TrimSpace(text) == "" {
				m.t.Fatal("PRODUCT_FAILURE: metrics scrape was empty")
			}
			if !strings.Contains(text, "target_info") || !strings.Contains(text, `service_name="metrics-smoke"`) {
				m.t.Fatalf("PRODUCT_FAILURE: scrape missing target_info for metrics-smoke:\n%s", text)
			}
			m.t.Logf("METRICS scrape=200 target_info service_name=metrics-smoke bytes=%d", len(text))
			return
		}
		time.Sleep(time.Second)
	}
	leaderLogs, _ := m.command(context.Background(), "logs", m.leader.ID)
	consulLogs, _ := m.command(context.Background(), "logs", m.consul.ID)
	m.t.Fatalf("ENV_SETUP_FAILURE: metrics scrape did not succeed; last=%q leader logs:\n%s\nconsul logs:\n%s", last, leaderLogs, consulLogs)
}

func (m *metricsSmoke) cleanup() {
	if m == nil || m.t == nil || m.cleaned {
		return
	}
	m.cleaned = true
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var errs []string
	if m.leader.ID != "" {
		if logs, err := m.command(ctx, "logs", m.leader.ID); err == nil {
			m.t.Logf("METRICS leader logs:\n%s", logs)
		}
	}
	if m.consul.ID != "" {
		if logs, err := m.command(ctx, "logs", m.consul.ID); err == nil {
			m.t.Logf("METRICS consul logs:\n%s", logs)
		}
	}
	if m.curl.ID != "" {
		if logs, err := m.command(ctx, "logs", m.curl.ID); err == nil {
			m.t.Logf("METRICS curl logs:\n%s", logs)
		}
	}
	for _, container := range []metricsContainer{m.curl, m.leader, m.consul} {
		if container.ID == "" {
			continue
		}
		if _, err := m.command(ctx, "rm", "-f", container.ID); err != nil {
			errs = append(errs, err.Error())
		}
		if out, err := m.command(ctx, "inspect", "--format", "{{.Id}}", container.ID); err == nil || !strings.Contains(strings.ToLower(out), "no such") {
			errs = append(errs, fmt.Sprintf("container %s still exists", container.ID))
		}
	}
	if m.networkID != "" {
		if out, err := m.command(ctx, "network", "rm", m.networkID); err != nil && !strings.Contains(strings.ToLower(out), "not found") {
			errs = append(errs, err.Error())
		}
		if out, err := m.command(ctx, "network", "inspect", "--format", "{{.Id}}", m.networkID); err == nil || !strings.Contains(strings.ToLower(out), "not found") {
			errs = append(errs, fmt.Sprintf("network %s still exists", m.networkID))
		}
	}
	if m.leaderImage.ID != "" {
		if _, err := m.command(ctx, "image", "rm", m.leaderImage.ID); err != nil {
			errs = append(errs, err.Error())
		}
		if out, err := m.command(ctx, "image", "inspect", "--format", "{{.Id}}", m.leaderImage.ID); err == nil || !strings.Contains(strings.ToLower(out), "no such") {
			errs = append(errs, fmt.Sprintf("image %s still exists", m.leaderImage.ID))
		}
	}
	for _, image := range m.baseImages {
		m.t.Logf("METRICS base image id=%s retained=%t", image.ID, !m.basePulled[image.Tag])
		if m.basePulled[image.Tag] {
			if _, err := m.command(ctx, "image", "rm", image.ID); err != nil {
				errs = append(errs, err.Error())
			}
			if out, err := m.command(ctx, "image", "inspect", "--format", "{{.Id}}", image.ID); err == nil || !strings.Contains(strings.ToLower(out), "no such") {
				errs = append(errs, fmt.Sprintf("image %s still exists", image.ID))
			}
		}
	}
	residual, err := m.command(ctx, "ps", "-aq", "--filter", "label="+metricsLabel+"="+m.runID)
	if err != nil {
		errs = append(errs, err.Error())
	} else if strings.TrimSpace(residual) != "" {
		errs = append(errs, "residual containers: "+residual)
	}
	networks, err := m.command(ctx, "network", "ls", "-q", "--filter", "label="+metricsLabel+"="+m.runID)
	if err != nil {
		errs = append(errs, err.Error())
	} else if strings.TrimSpace(networks) != "" {
		errs = append(errs, "residual networks: "+networks)
	}
	images, err := m.command(ctx, "images", "-q", "--filter", "label="+metricsLabel+"="+m.runID)
	if err != nil {
		errs = append(errs, err.Error())
	} else if strings.TrimSpace(images) != "" {
		errs = append(errs, "residual images: "+images)
	}
	if len(errs) > 0 {
		m.t.Errorf("ENV_CLEANUP_FAILURE: %s", strings.Join(errs, "; "))
	}
	m.t.Logf("METRICS cleanup=exact run=%s", m.runID)
}
