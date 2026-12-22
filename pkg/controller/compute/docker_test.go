package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	err     error
}

func (r *recordingImageBuilder) ImageBuild(_ context.Context, buildContext io.Reader, options apiClient.ImageBuildOptions) (apiClient.ImageBuildResult, error) {
	if buildContext == nil {
		return apiClient.ImageBuildResult{}, context.Canceled
	}
	r.options = options
	if r.err != nil {
		return apiClient.ImageBuildResult{}, r.err
	}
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

	var output bytes.Buffer
	if err := buildImageWithClient(t.Context(), builder, n, &output); err != nil {
		t.Fatalf("build: %v", err)
	}

	if builder.options.Target != "runtime" {
		t.Fatalf("target = %q, want runtime", builder.options.Target)
	}
	if got := builder.options.BuildArgs["API_TOKEN"]; got == nil || *got != secret {
		t.Fatalf("secret build arg not passed: %#v", builder.options.BuildArgs)
	}
	if n.Image != "helios:local" {
		t.Fatalf("build-only image = %q, want helios:local", n.Image)
	}
	if strings.Contains(output.String(), secret) {
		t.Fatalf("build output leaked build argument data: %q", output.String())
	}
	if output.String() != "daemon output must not be printed" {
		t.Fatalf("build output writer did not receive daemon output: %q", output.String())
	}

	defaultNode := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   dir,
			File:   "Dockerfile",
			Args:   map[string]string{"API_TOKEN": secret},
			Target: "runtime",
		}),
	)
	builder.body = "unused"
	if err := buildImageWithClient(t.Context(), builder, defaultNode); err != nil {
		t.Fatalf("default build: %v", err)
	}
}

func TestBuildImageWithClientErrorDoesNotLeakBuildArgs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const secret = "HELIOS_TEST_SECRET_DO_NOT_LEAK"
	rawURL := "http://docker.example/v1.51/build?buildargs=" + url.QueryEscape(`{"API_TOKEN":"`+secret+`"}`) + "&target=runtime"
	builder := &recordingImageBuilder{err: &url.Error{Op: "Post", URL: rawURL, Err: errors.New("connection refused")}}
	n := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   dir,
			File:   "Dockerfile",
			Args:   map[string]string{"API_TOKEN": secret},
			Target: "runtime",
		}),
	)

	var output bytes.Buffer
	err := buildImageWithClient(t.Context(), builder, n, &output)
	if err == nil {
		t.Fatal("expected build error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("build error leaked build argument data: %q", err)
	}
	if !strings.Contains(err.Error(), "build image for app") || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("build error lost context: %q", err)
	}
}

func TestBuildImageWithClientHTTPErrorDoesNotLeakEncodedBuildArgs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client, err := apiClient.New(
		apiClient.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		apiClient.WithHTTPClient(server.Client()),
		apiClient.WithVersion("1.51"),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const secret = "HELIOS+TEST/SECRET=USER@example.com"
	n := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   dir,
			File:   "Dockerfile",
			Args:   map[string]string{"API_TOKEN": secret},
			Target: "runtime",
		}),
	)

	err = buildImageWithClient(t.Context(), client, n)
	if err == nil {
		t.Fatal("expected build error")
	}
	message := err.Error()
	rawBuildargs := `{"API_TOKEN":"` + secret + `"}`
	encodedSecret := url.QueryEscape(secret)
	encodedBuildargs := url.QueryEscape(rawBuildargs)
	for _, leaked := range []string{secret, encodedSecret, rawBuildargs, encodedBuildargs} {
		if strings.Contains(message, leaked) {
			t.Fatalf("build error leaked build argument data %q: %q", leaked, message)
		}
	}
	if !strings.Contains(message, "buildargs=[redacted]") {
		t.Fatalf("build error did not redact the buildargs query value: %q", message)
	}
	for _, want := range []string{"build image for app", "500", "target=runtime"} {
		if !strings.Contains(message, want) {
			t.Fatalf("build error lost %q context: %q", want, message)
		}
	}
}

func TestSanitizeImageBuildErrorCases(t *testing.T) {
	secret := "pa,ss;word+/=@"

	cases := []struct {
		name        string
		message     string
		args        map[string]string
		leaked      []string
		wantContext []string
	}{
		{
			name:        "unicode prefix before lowercase marker",
			message:     "İ建 BUILDARGS=" + url.QueryEscape(`{"API_TOKEN":"`+secret+`"}`) + "&target=runtime",
			args:        map[string]string{"API_TOKEN": secret},
			leaked:      []string{secret, url.QueryEscape(secret), `{"API_TOKEN":"` + secret + `"}`},
			wantContext: []string{"BUILDARGS=[redacted]", "target=runtime"},
		},
		{
			name:        "comma inside query payload",
			message:     "buildargs=%7B%22API_TOKEN%22%3A%22pa%2Css%3Bword%2B%2F%3D%40%22%2C%22OTHER%22%3A%22value%22%7D&target=runtime",
			args:        map[string]string{"API_TOKEN": secret},
			leaked:      []string{secret, url.QueryEscape(secret), "value"},
			wantContext: []string{"buildargs=[redacted]", "target=runtime"},
		},
		{
			name:        "semicolon inside query payload",
			message:     "buildargs=prefix;still-secret&target=runtime",
			args:        map[string]string{"API_TOKEN": "still-secret"},
			leaked:      []string{"still-secret"},
			wantContext: []string{"buildargs=[redacted]", "target=runtime"},
		},
		{
			name:        "raw JSON escaped value",
			message:     `Error: {"API_TOKEN":"pa,\"ss;word+/=@"}`,
			args:        map[string]string{"API_TOKEN": `pa,"ss;word+/=@`},
			leaked:      []string{`pa,"ss;word+/=@`},
			wantContext: []string{"Error:", "[redacted]"},
		},
		{
			name:        "marker inside value",
			message:     `buildargs={"API_TOKEN":"prefix buildargs=[redacted] suffix"}&target=runtime`,
			args:        map[string]string{"API_TOKEN": "prefix buildargs=[redacted] suffix"},
			leaked:      []string{"prefix buildargs=[redacted] suffix"},
			wantContext: []string{"buildargs=[redacted]", "target=runtime"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sanitized := sanitizeImageBuildError(errors.New(tc.message), tc.args)
			if strings.Contains(sanitized.Error(), tc.message) {
				t.Fatalf("sanitized error preserved original message: %q", sanitized.Error())
			}
			for _, leaked := range tc.leaked {
				if strings.Contains(sanitized.Error(), leaked) {
					t.Fatalf("sanitized error leaked %q: %q", leaked, sanitized.Error())
				}
			}
			for _, want := range tc.wantContext {
				if !strings.Contains(sanitized.Error(), want) {
					t.Fatalf("sanitized error lost %q context: %q", want, sanitized.Error())
				}
			}
		})
	}
}

func TestSanitizedBuildErrorDoesNotExposeUnsanitizedChain(t *testing.T) {
	secret := "HELIOS+TEST/SECRET=USER@example.com"
	cause := &url.Error{
		Op:  "Post",
		URL: "http://docker.example/v1.51/build?buildargs=" + url.QueryEscape(`{"API_TOKEN":"`+secret+`"}`) + "&target=runtime",
		Err: errors.New("connection refused"),
	}
	sanitized := sanitizeImageBuildError(cause, map[string]string{"API_TOKEN": secret})
	if strings.Contains(fmt.Sprintf("%+v", sanitized), secret) {
		t.Fatalf("formatted sanitized error leaked secret: %+v", sanitized)
	}
	if errors.Unwrap(sanitized) != nil {
		t.Fatalf("sanitized error must not expose unsanitized unwrap chain: %v", errors.Unwrap(sanitized))
	}
	var urlErr *url.Error
	if errors.As(sanitized, &urlErr) {
		t.Fatalf("sanitized error must not expose unsanitized URL error: %#v", urlErr)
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
