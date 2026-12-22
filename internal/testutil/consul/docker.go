package consul

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	// LabelKey marks containers and networks owned by this test suite.
	LabelKey = "helios-consul-fault"
	// ConsulImageEnv overrides the Consul server image.
	ConsulImageEnv = "HELIOS_CONSUL_TEST_IMAGE"
	// DefaultConsulImage is the release-evidence topology image.
	DefaultConsulImage = "hashicorp/consul:1.20"
)

func dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", args...)
}

func DockerAvailable(ctx context.Context) error {
	if err := dockerCommand(ctx, "version", "--format", "{{.Server.Version}}").Run(); err != nil {
		return fmt.Errorf("docker daemon unavailable: %w", err)
	}
	return nil
}

func ConsulImage() string {
	if image := strings.TrimSpace(os.Getenv(ConsulImageEnv)); image != "" {
		return image
	}
	return DefaultConsulImage
}

type TestCluster struct {
	RunID   string
	Image   string
	Network string
	Nodes   []string
	Addrs   map[string]string

	imageDigest string
}

func StartCluster(ctx context.Context, runID string, nodes int) (*TestCluster, error) {
	if nodes < 1 {
		nodes = 1
	}
	image := ConsulImage()
	if err := dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}}", image).Run(); err != nil {
		if out, pullErr := dockerCommand(ctx, "pull", image).CombinedOutput(); pullErr != nil {
			return nil, fmt.Errorf("pull %s: %w: %s", image, pullErr, out)
		}
	}
	digest := ""
	if out, err := dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}} {{if .RepoDigests}}{{index .RepoDigests 0}}{{end}}", image).CombinedOutput(); err == nil {
		digest = strings.TrimSpace(string(out))
	}

	cluster := &TestCluster{
		RunID:       runID,
		Image:       image,
		Network:     "helios-consul-" + runID,
		Addrs:       make(map[string]string),
		imageDigest: digest,
	}

	if out, err := dockerCommand(ctx, "network", "create",
		"--driver", "bridge",
		"--label", LabelKey+"="+runID,
		cluster.Network).CombinedOutput(); err != nil {
		cluster.Cleanup(context.Background())
		return nil, fmt.Errorf("create network: %w: %s", err, out)
	}

	expect := strconv.Itoa(nodes)
	suffix := runID
	if len(suffix) > 16 {
		suffix = suffix[len(suffix)-16:]
	}
	for i := 0; i < nodes; i++ {
		name := fmt.Sprintf("helios-consul-%s-%d", suffix, i+1)
		nodeName := fmt.Sprintf("hc-%s-%d", suffix, i+1)
		cluster.Nodes = append(cluster.Nodes, name)
		args := []string{
			"run", "-d",
			"--name", name,
			"--network", cluster.Network,
			"--network-alias", fmt.Sprintf("consul-server-%d", i+1),
			"--label", LabelKey + "=" + runID,
			"-p", "127.0.0.1::8500",
			image,
			"agent", "-server",
			"-datacenter=dc1",
			"-node=" + nodeName,
			"-client=0.0.0.0",
			"-bind=0.0.0.0",
			"-bootstrap-expect=" + expect,
			"-ui=false",
			"-log-level=warn",
		}
		for j := 0; j < nodes; j++ {
			args = append(args, "-retry-join="+fmt.Sprintf("consul-server-%d", j+1))
		}
		out, err := dockerCommand(ctx, args...).CombinedOutput()
		if err != nil {
			cluster.Cleanup(context.Background())
			return nil, fmt.Errorf("start %s: %w: %s", name, err, out)
		}
		addr, err := hostPort(ctx, name, "8500/tcp")
		if err != nil {
			cluster.Cleanup(context.Background())
			return nil, err
		}
		cluster.Addrs[name] = "http://" + addr
	}

	waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := cluster.waitLeader(waitCtx); err != nil {
		cluster.Cleanup(context.Background())
		return nil, err
	}
	return cluster, nil
}

func hostPort(ctx context.Context, container, port string) (string, error) {
	out, err := dockerCommand(ctx, "port", container, port).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker port %s %s: %w: %s", container, port, err, out)
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	if line == "" {
		return "", fmt.Errorf("docker port %s %s returned no address", container, port)
	}
	return line, nil
}

func (c *TestCluster) ImageIdentity() string {
	if c.imageDigest == "" {
		return c.Image
	}
	return c.Image + " " + c.imageDigest
}

func (c *TestCluster) waitLeader(ctx context.Context) error {
	client := &http.Client{Timeout: 3 * time.Second}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		var errs []string
		for _, node := range c.Nodes {
			resp, err := client.Get(c.Addrs[node] + "/v1/status/leader")
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			var leader string
			decodeErr := json.NewDecoder(resp.Body).Decode(&leader)
			resp.Body.Close()
			if decodeErr == nil && leader != "" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			if len(errs) > 0 {
				return fmt.Errorf("consul leader not available: %w (%s)", ctx.Err(), strings.Join(errs, "; "))
			}
			return fmt.Errorf("consul leader not available: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (c *TestCluster) LeaderName(ctx context.Context) (string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	for _, node := range c.Nodes {
		resp, err := client.Get(c.Addrs[node] + "/v1/status/leader")
		if err != nil {
			continue
		}
		var leader string
		err = json.NewDecoder(resp.Body).Decode(&leader)
		resp.Body.Close()
		if err != nil || leader == "" {
			continue
		}
		return c.nodeNameForLeader(ctx, client, leader), nil
	}
	return "", fmt.Errorf("no consul leader found")
}

func (c *TestCluster) nodeNameForLeader(ctx context.Context, client *http.Client, leader string) string {
	leaderHost := strings.Trim(strings.Split(leader, ":")[0], "\x00")
	for _, node := range c.Nodes {
		nodeName := "hc-" + strings.TrimPrefix(node, "helios-consul-")
		if node == leaderHost || nodeName == leaderHost {
			return node
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Addrs[node]+"/v1/agent/self", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var self struct {
			Member struct {
				Name string
				Addr string
			}
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&self)
		resp.Body.Close()
		if decodeErr == nil && (self.Member.Addr == leaderHost || self.Member.Name == leaderHost) {
			return node
		}
	}
	return leaderHost
}

func (c *TestCluster) StopNode(ctx context.Context, name string) error {
	out, err := dockerCommand(ctx, "stop", "--time", "1", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("stop %s: %w: %s", name, err, out)
	}
	return nil
}

func (c *TestCluster) StartNode(ctx context.Context, name string) error {
	out, err := dockerCommand(ctx, "start", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("start %s: %w: %s", name, err, out)
	}
	return nil
}

func (c *TestCluster) DestroySession(ctx context.Context, node, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.Addrs[node]+"/v1/session/destroy/"+id, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("destroy session: %s", resp.Status)
	}
	return nil
}

func (c *TestCluster) Cleanup(ctx context.Context) error {
	var errs []string
	for _, node := range c.Nodes {
		out, err := dockerCommand(ctx, "rm", "-f", node).CombinedOutput()
		if err != nil {
			errs = append(errs, fmt.Sprintf("remove %s: %v: %s", node, err, out))
		}
	}
	if c.Network != "" {
		out, err := dockerCommand(ctx, "network", "rm", c.Network).CombinedOutput()
		if err != nil && !strings.Contains(string(out), "not found") {
			errs = append(errs, fmt.Sprintf("remove network %s: %v: %s", c.Network, err, out))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (c *TestCluster) WaitForLeader(ctx context.Context) error {
	return c.waitLeader(ctx)
}

func (c *TestCluster) WaitForLeaderChange(ctx context.Context, previous string) (string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		for _, node := range c.Nodes {
			resp, err := client.Get(c.Addrs[node] + "/v1/status/leader")
			if err != nil {
				continue
			}
			var leader string
			decodeErr := json.NewDecoder(resp.Body).Decode(&leader)
			resp.Body.Close()
			if decodeErr == nil && leader != "" && leader != previous {
				nodeName := c.nodeNameForLeader(ctx, client, leader)
				if nodeName != previous {
					return nodeName, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("new consul leader not available: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// CleanupLabelled removes only resources carrying this suite's label and the
// exact run ID, never ambient containers or networks.
func CleanupLabelled(ctx context.Context, runID string) error {
	var errs []string
	out, err := dockerCommand(ctx, "ps", "-aq", "--filter", "label="+LabelKey+"="+runID).CombinedOutput()
	if err == nil {
		for _, id := range strings.Fields(string(out)) {
			if out, err := dockerCommand(ctx, "rm", "-f", id).CombinedOutput(); err != nil {
				errs = append(errs, fmt.Sprintf("remove container %s: %v: %s", id, err, out))
			}
		}
	} else {
		errs = append(errs, fmt.Sprintf("list labelled containers: %v: %s", err, out))
	}
	out, err = dockerCommand(ctx, "network", "ls", "-q", "--filter", "label="+LabelKey+"="+runID).CombinedOutput()
	if err == nil {
		for _, id := range strings.Fields(string(out)) {
			if out, err := dockerCommand(ctx, "network", "rm", id).CombinedOutput(); err != nil {
				errs = append(errs, fmt.Sprintf("remove network %s: %v: %s", id, err, out))
			}
		}
	} else {
		errs = append(errs, fmt.Sprintf("list labelled networks: %v: %s", err, out))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
