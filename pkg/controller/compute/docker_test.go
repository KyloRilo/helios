package compute

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
	apiClient "github.com/moby/moby/client"
)

type recordingImageBuilder struct {
	options apiClient.ImageBuildOptions
	body    string
}

func (r *recordingImageBuilder) ImageBuild(_ context.Context, buildContext io.Reader, options apiClient.ImageBuildOptions) (apiClient.ImageBuildResult, error) {
	if buildContext == nil {
		return apiClient.ImageBuildResult{}, context.Canceled
	}
	r.options = options
	body := r.body
	if body == "" {
		body = "build output"
	}
	return apiClient.ImageBuildResult{Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestValidateNodeImageSource(t *testing.T) {
	cases := []struct {
		name    string
		image   string
		context *compute.Context
		want    string
		wantErr bool
	}{
		{name: "image only", image: "nginx:alpine", want: imageSourcePull},
		{name: "context only", context: &compute.Context{Path: ".", File: "Dockerfile"}, want: imageSourceBuild},
		{name: "both", image: "nginx:alpine", context: &compute.Context{Path: ".", File: "Dockerfile"}, wantErr: true},
		{name: "neither", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := compute.NewNode(compute.WithName("app"))
			n.Image = tc.image
			n.Context = tc.context
			mode, err := imageSourceMode(n)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected validation error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
			if mode != tc.want {
				t.Fatalf("mode = %q, want %q", mode, tc.want)
			}
		})
	}
}

func TestBuildImageOptionsIncludesBuildArgsAndTarget(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   ".",
			File:   "Dockerfile.prod",
			Args:   map[string]string{"VERSION": "1.2.3", "TOKEN": "supersecret"},
			Target: "runtime",
		}),
	)
	n.Image = "example:latest"

	opts := buildImageOptions(n)
	if opts.Dockerfile != "Dockerfile.prod" || opts.Target != "runtime" {
		t.Fatalf("build options not preserved: %#v", opts)
	}
	if len(opts.Tags) != 1 || opts.Tags[0] != "example:latest" || !opts.Remove {
		t.Fatalf("unexpected tags/remove options: %#v", opts)
	}
	for key, want := range map[string]string{"VERSION": "1.2.3", "TOKEN": "supersecret"} {
		got := opts.BuildArgs[key]
		if got == nil || *got != want {
			t.Fatalf("build arg %s = %#v, want %q", key, got, want)
		}
	}
	n.Context.Args["VERSION"] = "changed"
	if *opts.BuildArgs["VERSION"] != "1.2.3" {
		t.Fatal("build args must not alias the node context map")
	}

	empty := buildImageOptions(compute.NewNode(
		compute.WithName("empty"),
		compute.WithContext(&compute.Context{Path: ".", File: "Dockerfile"}),
	))
	if len(empty.BuildArgs) != 0 {
		t.Fatalf("expected no build args, got %#v", empty.BuildArgs)
	}
}

func TestBuildImageWithClientUsesOptionsAndDoesNotLeakBuildArgs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const secret = "HELIOS_TEST_SECRET_DO_NOT_LEAK"
	builder := &recordingImageBuilder{body: "daemon output must not be printed"}
	n := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   dir,
			File:   "Dockerfile",
			Args:   map[string]string{"API_TOKEN": secret},
			Target: "runtime",
		}),
	)

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)

	oldStdout, oldStderr := os.Stdout, os.Stderr
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = stdoutW, stderrW
	defer func() {
		os.Stdout, os.Stderr = oldStdout, oldStderr
		stdoutW.Close()
		stderrW.Close()
		stdoutR.Close()
		stderrR.Close()
	}()

	var stdoutBuf, stderrBuf bytes.Buffer
	stdoutDone := make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(&stdoutBuf, stdoutR)
		close(stdoutDone)
	}()
	go func() {
		_, _ = io.Copy(&stderrBuf, stderrR)
		close(stderrDone)
	}()

	if err := buildImageWithClient(t.Context(), builder, n); err != nil {
		t.Fatalf("build: %v", err)
	}
	stdoutW.Close()
	stderrW.Close()
	<-stdoutDone
	<-stderrDone
	os.Stdout, os.Stderr = oldStdout, oldStderr

	if builder.options.Target != "runtime" {
		t.Fatalf("target = %q, want runtime", builder.options.Target)
	}
	if got := builder.options.BuildArgs["API_TOKEN"]; got == nil || *got != secret {
		t.Fatalf("secret build arg not passed: %#v", builder.options.BuildArgs)
	}
	if n.Image != "helios:local" {
		t.Fatalf("build-only image = %q, want helios:local", n.Image)
	}
	for name, output := range map[string]string{
		"log":    logs.String(),
		"stdout": stdoutBuf.String(),
		"stderr": stderrBuf.String(),
	} {
		if strings.Contains(output, secret) {
			t.Fatalf("%s leaked build argument data: %q", name, output)
		}
		if strings.Contains(output, "daemon output must not be printed") {
			t.Fatalf("%s should not contain daemon build output: %q", name, output)
		}
	}
}

func TestDockerHealthcheckUsesRuntimeTestCheck(t *testing.T) {
	hcs := []compute.Healthcheck{
		{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
		{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Timeout: "2s", StartPeriod: "1s", Retries: 3},
		{Name: "tcp", TCP: "localhost:9090"},
	}

	hc, err := dockerHealthcheck(hcs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cfg, err := buildHealthConfig(hc)
	if err != nil {
		t.Fatalf("build health config: %v", err)
	}
	if len(cfg.Test) != 2 || cfg.Test[0] != "CMD-SHELL" || cfg.Test[1] != "curl -f localhost" {
		t.Fatalf("unexpected healthcheck test: %#v", cfg.Test)
	}
	if cfg.Interval.String() != "5s" || cfg.Timeout.String() != "2s" || cfg.StartPeriod.String() != "1s" || cfg.Retries != 3 {
		t.Fatalf("healthcheck fields not converted: %#v", cfg)
	}

	if hc, err := dockerHealthcheck([]compute.Healthcheck{{Name: "http", HTTP: "http://localhost:8080/health"}}); err != nil || hc != nil {
		t.Fatalf("Consul-only healthchecks should not configure Docker: %#v, %v", hc, err)
	}
	invalid, err := dockerHealthcheck([]compute.Healthcheck{{Name: "bad", Test: "true", Interval: "not-a-duration"}})
	if err != nil {
		t.Fatalf("selection should not parse durations: %v", err)
	}
	if _, err := buildHealthConfig(invalid); err == nil {
		t.Fatal("expected invalid duration error")
	}
}

func TestDockerHealthcheckRejectsMultipleRuntimeChecks(t *testing.T) {
	_, err := dockerHealthcheck([]compute.Healthcheck{
		{Name: "cmd-a", Test: "curl localhost"},
		{Name: "cmd-b", Test: "wget localhost"},
	})
	if err == nil {
		t.Fatal("expected multiple test healthchecks to be rejected")
	}

	if _, err := dockerHealthcheck([]compute.Healthcheck{
		{Name: "cmd", Test: "curl localhost"},
		{Name: "http", HTTP: "http://localhost:8080/health"},
	}); err != nil {
		t.Fatalf("test plus HTTP healthchecks should be supported: %v", err)
	}
}

func TestParseCommandDefaultsToSleep(t *testing.T) {
	cmd := parseCommand("   ")
	if len(cmd) != 2 || cmd[0] != "sleep" || cmd[1] != "infinity" {
		t.Fatalf("unexpected default command: %v", cmd)
	}
}

func TestParseCommandSplitsCommand(t *testing.T) {
	cmd := parseCommand("echo hello")
	if len(cmd) != 2 || cmd[0] != "echo" || cmd[1] != "hello" {
		t.Fatalf("unexpected command: %v", cmd)
	}
}

func TestParsePorts(t *testing.T) {
	exposed, bindings, err := parsePorts([]string{"8080:80", "127.0.0.1:8443:443/tcp"})
	if err != nil {
		t.Fatalf("expected no parse error, got %v", err)
	}
	if len(exposed) != 2 {
		t.Fatalf("expected 2 exposed ports, got %d", len(exposed))
	}
	if len(bindings) != 2 {
		t.Fatalf("expected 2 port bindings, got %d", len(bindings))
	}
}

func TestParsePortsRejectsInvalidSpec(t *testing.T) {
	_, _, err := parsePorts([]string{"abc"})
	if err == nil {
		t.Fatal("expected parse error for invalid port spec")
	}
}