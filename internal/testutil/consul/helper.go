package consul

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	controller "github.com/KyloRilo/helios/pkg/controller/consul"
)

const (
	HelperAddrEnv    = "HELIOS_CONSUL_HELPER_ADDR"
	HelperClusterEnv = "HELIOS_CONSUL_HELPER_CLUSTER"

	HelperImageRepository = "helios-consul-crash-helper"
	HelperDockerfile      = "test/integration/Dockerfile.consul-test-helper"
	HelperContainerPrefix = "helios-consul-helper-"
)

type HelperProcess struct {
	Cluster string `json:"cluster"`
	Session string `json:"session"`
	PID     int    `json:"pid"`
}

func ValidateHelperEnv(addr, cluster string) error {
	addr = strings.TrimSpace(addr)
	cluster = strings.TrimSpace(cluster)
	if addr == "" {
		return fmt.Errorf("%s is required", HelperAddrEnv)
	}
	parsed, err := url.Parse(addr)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%s must be an http(s) URL, got %q", HelperAddrEnv, addr)
	}
	if cluster == "" {
		return fmt.Errorf("%s is required", HelperClusterEnv)
	}
	return nil
}

func RunHelperProcess() int {
	addr := os.Getenv(HelperAddrEnv)
	cluster := os.Getenv(HelperClusterEnv)
	if err := ValidateHelperEnv(addr, cluster); err != nil {
		fmt.Fprintf(os.Stderr, "invalid helper configuration: %v\n", err)
		return 2
	}
	ctrl, err := controller.NewConsulControllerWithAddr(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper controller: %v\n", err)
		return 2
	}
	lease, err := ctrl.AcquireBootstrapLock(context.Background(), cluster, "crash-helper")
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper acquire: %v\n", err)
		return 3
	}
	out, _ := json.Marshal(HelperProcess{
		Cluster: cluster,
		Session: lease.SessionID(),
		PID:     os.Getpid(),
	})
	fmt.Println(string(out))
	_ = os.Stdout.Sync()
	select {}
}

type HelperBuildConfig struct {
	ContextDir string
	Dockerfile string
	Target     string
	Tag        string
	RunID      string
}

type HelperImage struct {
	Tag    string
	ID     string
	Digest string
}

type HelperConfig struct {
	RunID      string
	Cluster    string
	Network    string
	ConsulAddr string
	Image      string
	Container  string
	Labels     map[string]string
	Timeout    time.Duration
}

type Helper struct {
	ID         string
	Name       string
	RunID      string
	ImageID    string
	Network    string
	NetworkID  string
	ConsulAddr string
	Cluster    string
	Session    string
	PID        int
}

type HelperAPI interface {
	Build(ctx context.Context, cfg HelperBuildConfig) (HelperImage, error)
	Start(ctx context.Context, cfg HelperConfig) (*Helper, error)
	Ready(ctx context.Context, h *Helper, timeout time.Duration) (HelperProcess, error)
	Logs(ctx context.Context, h *Helper) ([]byte, error)
	Kill(ctx context.Context, h *Helper) error
	Wait(ctx context.Context, h *Helper) (int, error)
	Remove(ctx context.Context, h *Helper) error
}

type commandRunner func(ctx context.Context, dir string, args ...string) ([]byte, error)

type DockerHelper struct {
	run commandRunner
}

func NewDockerHelper() *DockerHelper {
	return &DockerHelper{run: runDockerCommand}
}

func newDockerHelperWithRunner(run commandRunner) *DockerHelper {
	return &DockerHelper{run: run}
}

func runDockerCommand(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := dockerCommand(ctx, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

func (d *DockerHelper) output(ctx context.Context, args ...string) ([]byte, error) {
	return d.outputAt(ctx, "", args...)
}

func (d *DockerHelper) outputAt(ctx context.Context, dir string, args ...string) ([]byte, error) {
	var out []byte
	var err error
	if d != nil && d.run != nil {
		out, err = d.run(ctx, dir, args...)
	} else {
		out, err = runDockerCommand(ctx, dir, args...)
	}
	if err != nil {
		return out, fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return out, nil
}

func (d *DockerHelper) Build(ctx context.Context, cfg HelperBuildConfig) (HelperImage, error) {
	if strings.TrimSpace(cfg.RunID) == "" {
		return HelperImage{}, fmt.Errorf("helper build run ID is required")
	}
	if cfg.ContextDir == "" {
		cfg.ContextDir = "."
	}
	if cfg.Dockerfile == "" {
		cfg.Dockerfile = HelperDockerfile
	}
	if cfg.Tag == "" {
		cfg.Tag = fmt.Sprintf("%s:%s", HelperImageRepository, cfg.RunID)
	}
	dockerfile := cfg.Dockerfile
	if !filepath.IsAbs(dockerfile) {
		dockerfile = filepath.Join(cfg.ContextDir, dockerfile)
	}
	if rel, err := filepath.Rel(cfg.ContextDir, dockerfile); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		dockerfile = rel
	}
	args := []string{
		"build",
		"--label", LabelKey + "=" + cfg.RunID,
		"-f", dockerfile,
	}
	if cfg.Target != "" {
		args = append(args, "--target", cfg.Target)
	}
	args = append(args, "-t", cfg.Tag, ".")
	if out, err := d.outputAt(ctx, cfg.ContextDir, args...); err != nil {
		return HelperImage{}, fmt.Errorf("build helper image: %w: %s", err, out)
	}
	id, err := d.output(ctx, "image", "inspect", "--format", "{{.Id}}", cfg.Tag)
	if err != nil {
		return HelperImage{}, err
	}
	digest := ""
	if inspected, inspectErr := d.output(ctx, "image", "inspect", "--format", "{{if .RepoDigests}}{{index .RepoDigests 0}}{{end}}", cfg.Tag); inspectErr == nil {
		digest = strings.TrimSpace(string(inspected))
	}
	return HelperImage{
		Tag:    cfg.Tag,
		ID:     strings.TrimSpace(string(id)),
		Digest: digest,
	}, nil
}

func helperName(runID string) string {
	suffix := runID
	if len(suffix) > 32 {
		suffix = suffix[len(suffix)-32:]
	}
	return HelperContainerPrefix + suffix
}

func (d *DockerHelper) Start(ctx context.Context, cfg HelperConfig) (*Helper, error) {
	if err := ValidateHelperEnv(cfg.ConsulAddr, cfg.Cluster); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.RunID) == "" {
		return nil, fmt.Errorf("helper run ID is required")
	}
	if strings.TrimSpace(cfg.Network) == "" {
		return nil, fmt.Errorf("helper network is required")
	}
	if strings.TrimSpace(cfg.Image) == "" {
		return nil, fmt.Errorf("helper image is required")
	}
	if cfg.Container == "" {
		cfg.Container = helperName(cfg.RunID)
	}
	labels := map[string]string{LabelKey: cfg.RunID}
	for key, value := range cfg.Labels {
		labels[key] = value
	}
	args := []string{
		"run", "-d",
		"--name", cfg.Container,
		"--network", cfg.Network,
		"-e", HelperAddrEnv + "=" + cfg.ConsulAddr,
		"-e", HelperClusterEnv + "=" + cfg.Cluster,
	}
	for key, value := range labels {
		args = append(args, "--label", key+"="+value)
	}
	args = append(args, cfg.Image)
	out, err := d.output(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("start helper: %w", err)
	}
	id := strings.TrimSpace(string(out))
	helper := &Helper{
		ID:         id,
		Name:       cfg.Container,
		RunID:      cfg.RunID,
		Network:    cfg.Network,
		ConsulAddr: cfg.ConsulAddr,
		Cluster:    cfg.Cluster,
	}
	cleanupFailedStart := func(cause error) (*Helper, error) {
		if removeErr := d.Remove(ctx, helper); removeErr != nil {
			return nil, errors.Join(cause, removeErr)
		}
		return nil, cause
	}
	imageID, err := d.output(ctx, "inspect", "--format", "{{.Image}}", id)
	if err != nil {
		return cleanupFailedStart(err)
	}
	networkID, err := d.networkID(ctx, cfg.Network)
	if err != nil {
		return cleanupFailedStart(err)
	}
	networks, err := d.containerNetworks(ctx, id)
	if err != nil {
		return cleanupFailedStart(err)
	}
	if len(networks) != 1 || networks[cfg.Network] == "" {
		return cleanupFailedStart(fmt.Errorf("helper network membership = %v, want only %s", networks, cfg.Network))
	}
	return &Helper{
		ID:         id,
		Name:       cfg.Container,
		RunID:      cfg.RunID,
		ImageID:    strings.TrimSpace(string(imageID)),
		Network:    cfg.Network,
		NetworkID:  networkID,
		ConsulAddr: cfg.ConsulAddr,
		Cluster:    cfg.Cluster,
	}, nil
}

func (d *DockerHelper) Ready(ctx context.Context, h *Helper, timeout time.Duration) (HelperProcess, error) {
	if h == nil || h.ID == "" {
		return HelperProcess{}, fmt.Errorf("helper identity is required")
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastLogs []byte
	for time.Now().Before(deadline) {
		logs, err := d.Logs(ctx, h)
		if err != nil {
			return HelperProcess{}, err
		}
		lastLogs = logs
		if process, ok := parseHelperHandshake(logs); ok {
			if process.Cluster != "" && process.Cluster != h.Cluster {
				return HelperProcess{}, helperFailure(h, "handshake cluster %q, want %q", process.Cluster, h.Cluster)
			}
			h.Session = process.Session
			h.PID = process.PID
			return process, nil
		}
		running, err := d.running(ctx, h.ID)
		if err != nil {
			return HelperProcess{}, err
		}
		if !running {
			return HelperProcess{}, helperFailure(h, "container exited before handshake; logs:\n%s", logs)
		}
		select {
		case <-ctx.Done():
			return HelperProcess{}, fmt.Errorf("helper readiness: %w; logs:\n%s", ctx.Err(), lastLogs)
		case <-time.After(250 * time.Millisecond):
		}
	}
	return HelperProcess{}, helperFailure(h, "timed out waiting for handshake after %s; logs:\n%s", timeout, lastLogs)
}

func parseHelperHandshake(logs []byte) (HelperProcess, bool) {
	for _, line := range bytes.Split(logs, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var process HelperProcess
		if err := json.Unmarshal(line, &process); err != nil {
			continue
		}
		if process.Session == "" || process.PID <= 0 {
			continue
		}
		return process, true
	}
	return HelperProcess{}, false
}

func helperFailure(h *Helper, format string, args ...interface{}) error {
	prefix := "ENV_SETUP_FAILURE"
	if h != nil && h.ID != "" {
		prefix += fmt.Sprintf(" helper=%s", h.ID)
	}
	return fmt.Errorf("%s: %s", prefix, fmt.Sprintf(format, args...))
}

func (d *DockerHelper) Logs(ctx context.Context, h *Helper) ([]byte, error) {
	if h == nil || h.ID == "" {
		return nil, fmt.Errorf("helper identity is required")
	}
	return d.output(ctx, "logs", h.ID)
}

func (d *DockerHelper) running(ctx context.Context, id string) (bool, error) {
	out, err := d.output(ctx, "inspect", "--format", "{{.State.Running}}", id)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

func (d *DockerHelper) containerNetworks(ctx context.Context, id string) (map[string]string, error) {
	out, err := d.output(ctx, "inspect", "--format", "{{json .NetworkSettings.Networks}}", id)
	if err != nil {
		return nil, err
	}
	var networks map[string]struct {
		NetworkID string `json:"NetworkID"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &networks); err != nil {
		return nil, fmt.Errorf("parse helper networks: %w", err)
	}
	result := make(map[string]string, len(networks))
	for name, network := range networks {
		result[name] = network.NetworkID
	}
	return result, nil
}

func (d *DockerHelper) networkID(ctx context.Context, name string) (string, error) {
	out, err := d.output(ctx, "network", "inspect", "--format", "{{.Id}}", name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (d *DockerHelper) Kill(ctx context.Context, h *Helper) error {
	if h == nil || h.ID == "" {
		return fmt.Errorf("helper identity is required")
	}
	_, err := d.output(ctx, "kill", h.ID)
	return err
}

func (d *DockerHelper) Wait(ctx context.Context, h *Helper) (int, error) {
	if h == nil || h.ID == "" {
		return -1, fmt.Errorf("helper identity is required")
	}
	out, err := d.output(ctx, "wait", h.ID)
	if err != nil {
		return -1, err
	}
	code := 0
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &code); err != nil {
		return -1, fmt.Errorf("parse docker wait %q: %w", strings.TrimSpace(string(out)), err)
	}
	return code, nil
}

func (d *DockerHelper) Remove(ctx context.Context, h *Helper) error {
	if h == nil || h.ID == "" {
		return nil
	}
	out, err := d.output(ctx, "rm", "-f", h.ID)
	if err != nil && !strings.Contains(strings.ToLower(string(out)), "no such") {
		return fmt.Errorf("remove helper %s: %w", h.ID, err)
	}
	exists, err := d.containerExists(ctx, h.ID)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("helper container %s still exists after removal", h.ID)
	}
	return nil
}

func (d *DockerHelper) containerExists(ctx context.Context, id string) (bool, error) {
	out, err := d.output(ctx, "container", "inspect", "--format", "{{.Id}}", id)
	if err == nil {
		return strings.TrimSpace(string(out)) != "", nil
	}
	text := strings.ToLower(string(out))
	if strings.Contains(text, "no such") || strings.Contains(text, "not found") {
		return false, nil
	}
	return false, err
}

func (d *DockerHelper) RemoveImage(ctx context.Context, image HelperImage) error {
	if strings.TrimSpace(image.ID) == "" {
		return nil
	}
	out, err := d.output(ctx, "image", "rm", image.ID)
	if err != nil && !strings.Contains(strings.ToLower(string(out)), "no such") {
		return fmt.Errorf("remove helper image %s: %w", image.ID, err)
	}
	return nil
}

func (d *DockerHelper) ImageExists(ctx context.Context, id string) (bool, error) {
	out, err := d.output(ctx, "image", "inspect", "--format", "{{.Id}}", id)
	if err == nil {
		return strings.TrimSpace(string(out)) != "", nil
	}
	text := strings.ToLower(string(out))
	if strings.Contains(text, "no such") || strings.Contains(text, "not found") {
		return false, nil
	}
	return false, err
}

func (d *DockerHelper) ResidualLabelled(ctx context.Context, runID string) ([]string, error) {
	var residual []string
	out, err := d.output(ctx, "ps", "-aq", "--filter", "label="+LabelKey+"="+runID)
	if err != nil {
		return nil, err
	}
	for _, id := range strings.Fields(string(out)) {
		residual = append(residual, "container:"+id)
	}
	out, err = d.output(ctx, "network", "ls", "-q", "--filter", "label="+LabelKey+"="+runID)
	if err != nil {
		return nil, err
	}
	for _, id := range strings.Fields(string(out)) {
		residual = append(residual, "network:"+id)
	}
	out, err = d.output(ctx, "images", "-q", "--filter", "label="+LabelKey+"="+runID)
	if err != nil {
		return nil, err
	}
	for _, id := range strings.Fields(string(out)) {
		residual = append(residual, "image:"+id)
	}
	return residual, nil
}

var _ HelperAPI = (*DockerHelper)(nil)

func (d *DockerHelper) Labels(ctx context.Context, h *Helper) (map[string]string, error) {
	if h == nil || h.ID == "" {
		return nil, fmt.Errorf("helper identity is required")
	}
	out, err := d.output(ctx, "inspect", "--format", "{{json .Config.Labels}}", h.ID)
	if err != nil {
		return nil, err
	}
	labels := make(map[string]string)
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &labels); err != nil {
		return nil, fmt.Errorf("parse helper labels: %w", err)
	}
	return labels, nil
}
