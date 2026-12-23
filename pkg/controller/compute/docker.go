package compute

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/docker/go-connections/nat"
	"github.com/docker/go-sdk/client"
	"github.com/docker/go-sdk/image"
	"github.com/docker/go-sdk/network"
	"github.com/docker/go-units"
	dockerContainer "github.com/moby/moby/api/types/container"
	dockerNetwork "github.com/moby/moby/api/types/network"

	"github.com/docker/go-sdk/container"
	apiClient "github.com/moby/moby/client"
)

type dockerState string

const (
	dockerRunning dockerState = "running"
	dockerCreated dockerState = "created"
	dockerExited  dockerState = "exited"
	dockerDead    dockerState = "dead"
)

type DockerCtrl struct {
	client    client.SDKClient
	platform  string
	authToken string
}

func buildContextArchive(contextPath string) (*os.File, error) {
	tmp, err := os.CreateTemp("", "helios-build-context-*.tar")
	if err != nil {
		return nil, err
	}

	tw := tar.NewWriter(tmp)
	walkErr := filepath.Walk(contextPath, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(contextPath, path)
		if err != nil {
			return err
		}

		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)

		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}

		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()

		_, err = io.Copy(tw, file)
		return err
	})

	closeErr := tw.Close()
	if walkErr != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, walkErr
	}
	if closeErr != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, closeErr
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}

	return tmp, nil
}

func (d DockerCtrl) createNetwork(ctx context.Context, name string) error {
	_, err := network.New(ctx, network.WithClient(d.client), network.WithName(name))
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return nil
		}
		return fmt.Errorf("create network %s: %w", name, err)
	}
	return nil
}

func (d DockerCtrl) connectNetwork(ctx context.Context, containerNameOrID, networkName string) error {
	_, err := d.client.NetworkConnect(ctx, networkName, apiClient.NetworkConnectOptions{
		Container: containerNameOrID,
	})
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return nil
		}
		return fmt.Errorf("connect %s to network %s: %w", containerNameOrID, networkName, err)
	}
	return nil
}

func (d DockerCtrl) removeNetwork(ctx context.Context, name string) error {
	_, err := d.client.NetworkRemove(ctx, name, apiClient.NetworkRemoveOptions{})
	if err != nil {
		return fmt.Errorf("remove network %s: %w", name, err)
	}
	return nil
}

type imageBuilder interface {
	ImageBuild(ctx context.Context, buildContext io.Reader, options apiClient.ImageBuildOptions) (apiClient.ImageBuildResult, error)
}

const (
	imageSourceBuild = string(compute.ImageSourceBuild)
	imageSourcePull  = string(compute.ImageSourcePull)
)

func validateNodeImageSource(n *compute.Node) error {
	return compute.ValidateImageSource(n.Image, n.Context)
}

func imageSourceMode(n *compute.Node) (string, error) {
	mode, err := compute.ImageSourceModeFor(n.Image, n.Context)
	return string(mode), err
}

func buildImageOptions(n *compute.Node) apiClient.ImageBuildOptions {
	buildArgs := make(map[string]*string, len(n.Context.Args))
	for key, value := range n.Context.Args {
		value := value
		buildArgs[key] = &value
	}
	return apiClient.ImageBuildOptions{
		Dockerfile: n.Context.File,
		Tags:       []string{n.Image},
		BuildArgs:  buildArgs,
		Target:     n.Context.Target,
		Remove:     true,
	}
}

func buildImageWithClient(ctx context.Context, client imageBuilder, n *compute.Node, outputs ...io.Writer) error {
	output := io.Discard
	if len(outputs) > 0 && outputs[0] != nil {
		output = outputs[0]
	}
	if n.Context == nil {
		return fmt.Errorf("build image for %s: node has no build context", n.Name)
	}
	if err := validateNodeImageSource(n); err != nil {
		return fmt.Errorf("build image for %s: %w", n.Name, err)
	}
	if n.Image == "" {
		n.Image = "helios:local"
	}

	buildCtx, err := buildContextArchive(n.Context.Path)
	if err != nil {
		return fmt.Errorf("build image for %s: creating build context: %w", n.Name, err)
	}
	defer buildCtx.Close()
	defer os.Remove(buildCtx.Name())

	resp, err := client.ImageBuild(ctx, buildCtx, buildImageOptions(n))
	if err != nil {
		return fmt.Errorf("build image for %s: %w", n.Name, sanitizeImageBuildError(err, n.Context.Args))
	}
	defer resp.Body.Close()

	if _, err := io.Copy(output, resp.Body); err != nil {
		return fmt.Errorf("build image for %s: reading build output: %w", n.Name, err)
	}

	return nil
}

func sanitizeImageBuildError(err error, buildArgs map[string]string) error {
	if err == nil {
		return nil
	}

	message := err.Error()
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		safeURL := sanitizeBuildURL(urlErr.URL, buildArgRedactionCandidates(buildArgs))
		if safeURL != urlErr.URL {
			message = strings.ReplaceAll(message, urlErr.URL, safeURL)
		}
	}

	return &sanitizedBuildError{message: redactBuildErrorText(message, buildArgs)}
}

func sanitizeBuildURL(rawURL string, values []string) string {
	rawURL = replaceRedactionValues(rawURL, values)
	fragment := ""
	if index := strings.IndexByte(rawURL, '#'); index >= 0 {
		fragment = rawURL[index:]
		rawURL = rawURL[:index]
	}

	queryStart := strings.IndexByte(rawURL, '?')
	if queryStart < 0 {
		return rawURL + fragment
	}

	query, trailing := splitRedactedBuildargsDiagnostic(rawURL[queryStart+1:])
	parts := strings.Split(query, "&")
	buildargsIndex := -1
	for index, part := range parts {
		key := part
		if index := strings.IndexByte(key, '='); index >= 0 {
			key = key[:index]
		}
		if strings.EqualFold(key, "buildargs") {
			buildargsIndex = index
			break
		}
	}
	if buildargsIndex < 0 {
		return rawURL + fragment
	}

	kept := append([]string{}, parts[:buildargsIndex]...)
	if post := parts[buildargsIndex+1:]; len(post) > 0 {
		key, _, found := strings.Cut(post[len(post)-1], "=")
		if found && strings.EqualFold(key, "target") {
			kept = append(kept, post[len(post)-1])
		}
	}

	var safeURL bytes.Buffer
	safeURL.WriteString(rawURL[:queryStart])
	if len(kept) > 0 {
		safeURL.WriteByte('?')
		safeURL.WriteString(strings.Join(kept, "&"))
	}
	safeURL.WriteString(trailing)
	return safeURL.String()
}

// splitRedactedBuildargsDiagnostic preserves wrapper text after an unquoted
// URL only when the buildargs value has already been fully replaced. Otherwise
// an ambiguous ": " could be part of an unredacted secret.
func splitRedactedBuildargsDiagnostic(query string) (string, string) {
	parts := strings.Split(query, "&")
	for index, part := range parts {
		key, value, found := strings.Cut(part, "=")
		if !found || !strings.EqualFold(key, "buildargs") || !strings.HasPrefix(value, "[redacted]") {
			continue
		}
		rest := value[len("[redacted]"):]
		if !strings.HasPrefix(rest, ": ") {
			continue
		}

		prefix := append([]string{}, parts[:index]...)
		prefix = append(prefix, part[:len(part)-len(value)]+"[redacted]")
		suffix := rest
		if index+1 < len(parts) {
			suffix += "&" + strings.Join(parts[index+1:], "&")
		}
		return strings.Join(prefix, "&"), suffix
	}
	return query, ""
}

func redactBuildErrorText(message string, buildArgs map[string]string) string {
	values := buildArgRedactionCandidates(buildArgs)

	// Replace complete secret values before looking for the daemon marker so a
	// marker embedded in a secret cannot be mistaken for the real boundary.
	message = replaceRedactionValues(message, values)

	const daemonMarker = "error response from daemon:"
	if index := indexASCIIFold(message, daemonMarker); index >= 0 {
		prefix := redactBuildErrorSegment(message[:index], values)
		body := redactDaemonErrorBody(message[index+len(daemonMarker):], values)
		return prefix + message[index:index+len(daemonMarker)] + body
	}

	return redactBuildErrorSegment(message, values)
}

func replaceRedactionValues(message string, values []string) string {
	for _, value := range values {
		message = strings.ReplaceAll(message, value, "[redacted]")
	}
	return message
}

func redactBuildErrorSegment(message string, values []string) string {
	message = replaceRedactionValues(message, values)
	message = sanitizeURLsInText(message, values)
	message = replaceRedactionValues(message, values)
	if index := indexASCIIFold(message, "buildargs="); index >= 0 {
		message = message[:index+len("buildargs=")] + "[redacted]"
	}
	return message
}

func redactDaemonErrorBody(body string, values []string) string {
	body = replaceRedactionValues(body, values)
	body = sanitizeURLsInText(body, values)
	body = replaceRedactionValues(body, values)

	if index := indexASCIIFold(body, "buildargs="); index >= 0 {
		if prefix := body[:index]; !hasEncodedOrStructuredPayload(prefix) {
			return prefix + "[redacted]"
		}
		return redactWholeDaemonBody(body)
	}
	if len(values) > 0 && hasEncodedOrStructuredPayload(body) {
		return redactWholeDaemonBody(body)
	}
	return body
}

func redactWholeDaemonBody(body string) string {
	if strings.TrimSpace(body) == "" {
		return body
	}
	trimmed := strings.TrimLeft(body, " \t\r\n")
	return body[:len(body)-len(trimmed)] + "[redacted]"
}

func hasEncodedOrStructuredPayload(value string) bool {
	for index := 0; index < len(value); index++ {
		switch value[index] {
		case '{', '}', '[', ']', '\\', '"':
			return true
		case '%':
			if index+2 < len(value) && isHexDigit(value[index+1]) && isHexDigit(value[index+2]) {
				return true
			}
		}
	}
	return false
}

func isHexDigit(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func buildArgRedactionCandidates(buildArgs map[string]string) []string {
	seen := make(map[string]bool)
	var values []string
	add := func(value string) {
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		values = append(values, value)
	}
	for _, value := range buildArgs {
		if value == "" {
			continue
		}
		add(value)
		add(url.QueryEscape(value))
		add(url.PathEscape(value))
		if encoded, err := json.Marshal(value); err == nil && len(encoded) >= 2 {
			add(string(encoded[1 : len(encoded)-1]))
		}
	}
	sort.Slice(values, func(i, j int) bool {
		if len(values[i]) != len(values[j]) {
			return len(values[i]) > len(values[j])
		}
		return values[i] < values[j]
	})
	return values
}

func sanitizeURLsInText(message string, values []string) string {
	searchFrom := 0
	for searchFrom < len(message) {
		start := -1
		for _, scheme := range []string{"https://", "http://"} {
			index := strings.Index(message[searchFrom:], scheme)
			if index >= 0 && (start < 0 || searchFrom+index < start) {
				start = searchFrom + index
			}
		}
		if start < 0 {
			break
		}

		end := start
		quote := byte(0)
		if start > 0 && (message[start-1] == '"' || message[start-1] == '\'') {
			quote = message[start-1]
		}
		for end < len(message) && message[end] != '\r' && message[end] != '\n' {
			if quote != 0 && message[end] == quote {
				break
			}
			end++
		}
		safeURL := sanitizeBuildURL(message[start:end], values)
		message = message[:start] + safeURL + message[end:]
		searchFrom = start + len(safeURL)
	}
	return message
}

func indexASCIIFold(message, needle string) int {
	return strings.Index(asciiLower(message), asciiLower(needle))
}

func asciiLower(value string) string {
	bytes := []byte(value)
	for i, c := range bytes {
		if c >= 'A' && c <= 'Z' {
			bytes[i] = c + ('a' - 'A')
		}
	}
	return string(bytes)
}

type sanitizedBuildError struct {
	message string
}

func (e *sanitizedBuildError) Error() string { return e.message }
func (e *sanitizedBuildError) Unwrap() error { return nil }

func (d DockerCtrl) buildImage(ctx context.Context, n *compute.Node) error {
	return buildImageWithClient(ctx, d.client, n)
}

func (d DockerCtrl) pullImage(ctx context.Context, n *compute.Node) error {
	_, err := d.client.ImageInspect(ctx, n.Image)
	if err == nil {
		return nil
	}

	if pullErr := image.Pull(ctx, n.Image, image.WithPullClient(d.client)); pullErr != nil {
		return fmt.Errorf("pull image %s for %s: %w", n.Image, n.Name, pullErr)
	}

	return nil
}

func parseCommand(command string) []string {
	if strings.TrimSpace(command) == "" {
		return []string{"sleep", "infinity"}
	}
	return strings.Fields(command)
}

func parsePorts(ports []string) (nat.PortSet, nat.PortMap, error) {
	if len(ports) == 0 {
		return nil, nil, nil
	}

	exposed, bindings, err := nat.ParsePortSpecs(ports)
	if err != nil {
		return nil, nil, err
	}

	return exposed, bindings, nil
}

func (d DockerCtrl) createNode(ctx context.Context, n *compute.Node) (string, error) {
	var ctr *container.Container
	var err error

	mode, err := imageSourceMode(n)
	if err != nil {
		return "", fmt.Errorf("invalid image/build configuration for %s: %w", n.Name, err)
	}
	switch mode {
	case imageSourceBuild:
		if err := d.buildImage(ctx, n); err != nil {
			return "", err
		}
	case imageSourcePull:
		if err := d.pullImage(ctx, n); err != nil {
			return "", err
		}
	}

	opts := []container.ContainerCustomizer{
		container.WithImage(n.Image),
		container.WithImagePlatform("linux/amd64"),
		container.WithClient(d.client),
		container.WithExposedPorts(n.Ports.ToStringArray()...),
		container.WithCmd(parseCommand(n.Cmd)...),
		container.WithEnv(n.Env),
		container.WithName(n.Name),
		container.WithNoStart(),
	}

	if len(n.Networks) > 0 {
		for _, nw := range n.Networks {
			opts = append(opts, container.WithNetworkName([]string{n.Name}, nw))
		}
	} else {
		opts = append(opts, container.WithBridgeNetwork())
	}

	if n.Entrypoint != "" {
		opts = append(opts, container.WithEntrypoint(strings.Fields(n.Entrypoint)...))
	}

	if n.Hostname != "" {
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			cfg.Hostname = n.Hostname
		}))
	}

	if len(n.Volumes) > 0 {
		binds := make([]string, 0, len(n.Volumes))
		for src, dst := range n.Volumes {
			abs, err := filepath.Abs(src)
			if err != nil {
				abs = src
			}
			binds = append(binds, abs+":"+dst)
		}
		opts = append(opts, container.WithAdditionalHostConfigModifier(func(hc *dockerContainer.HostConfig) {
			hc.Binds = append(hc.Binds, binds...)
		}))
	}

	hc, err := dockerHealthcheck(n.AllHealthchecks())
	if err != nil {
		return "", fmt.Errorf("invalid healthcheck for %s: %w", n.Name, err)
	}
	if hc != nil {
		healthConfig, err := buildHealthConfig(hc)
		if err != nil {
			return "", fmt.Errorf("invalid healthcheck for %s: %w", n.Name, err)
		}
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			cfg.Healthcheck = healthConfig
		}))
	}

	if n.WorkingDir != "" {
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			cfg.WorkingDir = n.WorkingDir
		}))
	}

	if n.User != "" {
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			cfg.User = n.User
		}))
	}

	if len(n.Labels) > 0 {
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			cfg.Labels = n.Labels
		}))
	}

	if len(n.Expose) > 0 {
		exposePorts := make(dockerNetwork.PortSet, len(n.Expose))
		for _, p := range n.Expose {
			port, err := dockerNetwork.ParsePort(p + "/tcp")
			if err != nil {
				return "", fmt.Errorf("invalid expose port %q for %s: %w", p, n.Name, err)
			}
			exposePorts[port] = struct{}{}
		}
		opts = append(opts, container.WithConfigModifier(func(cfg *dockerContainer.Config) {
			if cfg.ExposedPorts == nil {
				cfg.ExposedPorts = exposePorts
			} else {
				for k, v := range exposePorts {
					cfg.ExposedPorts[k] = v
				}
			}
		}))
	}

	if n.Restart != "" {
		opts = append(opts, container.WithAdditionalHostConfigModifier(func(hc *dockerContainer.HostConfig) {
			hc.RestartPolicy = parseRestartPolicy(n.Restart)
		}))
	}

	if n.Resources != nil {
		res, err := buildResourceConfig(n.Resources)
		if err != nil {
			return "", fmt.Errorf("invalid resources for %s: %w", n.Name, err)
		}
		opts = append(opts, container.WithAdditionalHostConfigModifier(func(hc *dockerContainer.HostConfig) {
			hc.Resources = res
		}))
	}

	if n.EnvFile != "" {
		envFromFile, err := loadEnvFile(n.EnvFile)
		if err != nil {
			return "", fmt.Errorf("loading env_file for %s: %w", n.Name, err)
		}
		opts = append(opts, container.WithEnv(envFromFile))
	}

	if ctr, err = container.Run(ctx, opts...); err != nil {
		return "", err
	}

	return ctr.ID(), nil
}

func dockerHealthcheck(healthchecks []compute.Healthcheck) (*compute.Healthcheck, error) {
	return compute.RuntimeHealthcheck(healthchecks)
}

func buildHealthConfig(hc *compute.Healthcheck) (*dockerContainer.HealthConfig, error) {
	cfg := &dockerContainer.HealthConfig{
		Retries: hc.Retries,
	}

	if hc.Test != "" {
		cfg.Test = []string{"CMD-SHELL", hc.Test}
	}

	if hc.Interval != "" {
		d, err := time.ParseDuration(hc.Interval)
		if err != nil {
			return nil, fmt.Errorf("interval: %w", err)
		}
		cfg.Interval = d
	}

	if hc.Timeout != "" {
		d, err := time.ParseDuration(hc.Timeout)
		if err != nil {
			return nil, fmt.Errorf("timeout: %w", err)
		}
		cfg.Timeout = d
	}

	if hc.StartPeriod != "" {
		d, err := time.ParseDuration(hc.StartPeriod)
		if err != nil {
			return nil, fmt.Errorf("start_period: %w", err)
		}
		cfg.StartPeriod = d
	}

	return cfg, nil
}

func (d DockerCtrl) startNode(ctx context.Context, n *compute.Node) error {
	var err error
	if _, err = d.client.ContainerStart(ctx, n.Id, apiClient.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("Failed to start node => %s", err)
	}

	return nil
}

func (d DockerCtrl) listNodes(ctx context.Context) ([]*compute.Node, error) {
	var resp apiClient.ContainerListResult
	var err error
	if resp, err = d.client.ContainerList(ctx, apiClient.ContainerListOptions{}); err != nil {
		return nil, fmt.Errorf("Failed to list nodes => %s", err)
	}

	nodes := []*compute.Node{}
	for _, ctr := range resp.Items {
		ports := map[string]string{}
		for _, port := range ctr.Ports {
			ports[fmt.Sprintf("%d", port.PublicPort)] = fmt.Sprintf("%d", port.PrivatePort)
		}

		n := compute.NewNode(
			compute.WithId(ctr.ID),
			compute.WithName(ctr.Names[0]),
			compute.WithCmd(ctr.Command),
			compute.WithPorts(ports),
		)

		nodes = append(nodes, n)
	}

	return nodes, nil
}

func (d DockerCtrl) stopNode(ctx context.Context, n *compute.Node) error {
	var err error
	if _, err = d.client.ContainerStop(ctx, n.Id, apiClient.ContainerStopOptions{}); err != nil {
		return fmt.Errorf("Failed to stop container => %s", err)
	}

	return nil
}

func (d DockerCtrl) removeNode(ctx context.Context, n *compute.Node) error {
	var err error
	if _, err = d.client.ContainerRemove(ctx, n.Id, apiClient.ContainerRemoveOptions{}); err != nil {
		return fmt.Errorf("Failed to remove container => %s", err)
	}

	return nil
}

func (d DockerCtrl) inspectContainer(ctx context.Context, n *compute.Node) (*dockerContainer.InspectResponse, error) {
	resp, err := d.client.ContainerInspect(ctx, n.Id, apiClient.ContainerInspectOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", n.Name, err)
	}
	return &resp.Container, nil
}

func dockerNodeStatus(name string, state *dockerContainer.State) (compute.Status, error) {
	if state == nil {
		return compute.Error, fmt.Errorf("no state for %s", name)
	}

	switch dockerState(state.Status) {
	case dockerRunning:
		if state.Health != nil && state.Health.Status == dockerContainer.Unhealthy {
			return compute.Error, nil
		}
		return compute.Up, nil
	case dockerCreated:
		return compute.Created, nil
	case dockerExited, dockerDead:
		return compute.Down, nil
	default:
		return compute.Error, nil
	}
}

func (d DockerCtrl) inspectNode(ctx context.Context, n *compute.Node) (*compute.Node, error) {
	container, err := d.inspectContainer(ctx, n)
	if err != nil {
		return nil, err
	}

	status, err := dockerNodeStatus(n.Name, container.State)
	if err != nil {
		return nil, err
	}

	inspected := &compute.Node{
		Name:         n.Name,
		Id:           n.Id,
		Scope:        n.Scope,
		ResourceType: n.ResourceType,
		Status:       status,
	}
	if container.Config != nil {
		inspected.Image = container.Config.Image
	}
	return inspected, nil
}

func (d DockerCtrl) nodeStatus(ctx context.Context, n *compute.Node) (compute.Status, error) {
	container, err := d.inspectContainer(ctx, n)
	if err != nil {
		return compute.Error, err
	}
	return dockerNodeStatus(n.Name, container.State)
}

func (d DockerCtrl) waitForExit(ctx context.Context, n *compute.Node) (int64, error) {
	result := d.client.ContainerWait(ctx, n.Id, apiClient.ContainerWaitOptions{
		Condition: dockerContainer.WaitConditionNotRunning,
	})

	select {
	case err := <-result.Error:
		return -1, fmt.Errorf("waiting for container %s: %w", n.Name, err)
	case resp := <-result.Result:
		return resp.StatusCode, nil
	}
}

func parseRestartPolicy(policy compute.RestartPolicy) dockerContainer.RestartPolicy {
	switch policy {
	case compute.RestartAlways:
		return dockerContainer.RestartPolicy{Name: dockerContainer.RestartPolicyAlways}
	case compute.RestartUnlessStopped:
		return dockerContainer.RestartPolicy{Name: dockerContainer.RestartPolicyUnlessStopped}
	case compute.RestartOnFailure:
		return dockerContainer.RestartPolicy{Name: dockerContainer.RestartPolicyOnFailure}
	default:
		return dockerContainer.RestartPolicy{Name: dockerContainer.RestartPolicyDisabled}
	}
}

func buildResourceConfig(res *compute.Resources) (dockerContainer.Resources, error) {
	var dr dockerContainer.Resources

	if res.MemoryLimit != "" {
		mem, err := units.RAMInBytes(res.MemoryLimit)
		if err != nil {
			return dr, fmt.Errorf("memory_limit: %w", err)
		}
		dr.Memory = mem
	}

	if res.MemoryReservation != "" {
		mem, err := units.RAMInBytes(res.MemoryReservation)
		if err != nil {
			return dr, fmt.Errorf("memory_reservation: %w", err)
		}
		dr.MemoryReservation = mem
	}

	if res.CPULimit != "" {
		cpus, err := strconv.ParseFloat(res.CPULimit, 64)
		if err != nil {
			return dr, fmt.Errorf("cpu_limit: %w", err)
		}
		dr.NanoCPUs = int64(cpus * 1e9)
	}

	if res.CPUReservation != "" {
		cpus, err := strconv.ParseFloat(res.CPUReservation, 64)
		if err != nil {
			return dr, fmt.Errorf("cpu_reservation: %w", err)
		}
		dr.CPUShares = int64(cpus * 1024)
	}

	return dr, nil
}

func loadEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	env := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		env[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return env, scanner.Err()
}

func newDockerCtrl(ctx context.Context) (CtrlShim, error) {
	client, err := client.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("Unable to create docker client => %s", err)
	}
	ctrl := DockerCtrl{
		client: client,
	}

	return ctrl, nil
}
