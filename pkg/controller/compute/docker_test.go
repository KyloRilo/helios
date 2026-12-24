package compute

import (
	"bytes"
	"context"
	"encoding/json"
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
	sdkclient "github.com/docker/go-sdk/client"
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

func TestBuildImageWithClientTransportErrorWithDaemonMarkerDoesNotLeak(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		secret string
	}{
		{name: "daemon marker", secret: "prefix Error response from daemon: SECRET_SUFFIX"},
		{name: "buildargs and daemon markers", secret: "buildargs=prefix Error response from daemon: SECRET_SUFFIX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builder := &recordingImageBuilder{err: fmt.Errorf("proxy failed: %s", tc.secret)}
			n := compute.NewNode(
				compute.WithName("app"),
				compute.WithContext(&compute.Context{
					Path:   dir,
					File:   "Dockerfile",
					Args:   map[string]string{"API_TOKEN": tc.secret},
					Target: "runtime",
				}),
			)

			err := buildImageWithClient(t.Context(), builder, n)
			if err == nil {
				t.Fatal("expected build error")
			}
			message := err.Error()
			for _, leaked := range []string{tc.secret, "SECRET_SUFFIX"} {
				if strings.Contains(message, leaked) {
					t.Fatalf("transport error leaked %q: %q", leaked, message)
				}
			}
			for _, want := range []string{"build image for app", "proxy failed:", "[redacted]"} {
				if !strings.Contains(message, want) {
					t.Fatalf("transport error lost %q context: %q", want, message)
				}
			}
		})
	}
}

func TestBuildImageWithClientHTTPErrorDoesNotLeakEncodedBuildArgs(t *testing.T) {
	err := buildImageHTTPError(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}), map[string]string{"API_TOKEN": "HELIOS+TEST/SECRET=USER@example.com"})

	message := err.Error()
	for _, leaked := range []string{"HELIOS+TEST/SECRET=USER@example.com", "buildargs=", "API_TOKEN", "%7B%22API_TOKEN%22"} {
		if strings.Contains(message, leaked) {
			t.Fatalf("build error leaked build argument data %q: %q", leaked, message)
		}
	}
	for _, want := range []string{"build image for app", "500", "target=runtime"} {
		if !strings.Contains(message, want) {
			t.Fatalf("build error lost %q context: %q", want, message)
		}
	}
}

func TestBuildImageWithClientHTTPErrorBodyDoesNotLeakBuildArgs(t *testing.T) {
	secret := "line\nbreak\ttab\rreturn <tag>&value \"quoted\" \\slash"
	jsonEscaped := jsonEscape(t, secret)
	cases := []struct {
		name        string
		contentType string
		body        func(string) string
	}{
		{
			name:        "plain decoded buildargs body",
			contentType: "text/plain",
			body: func(buildargs string) string {
				return "buildargs=" + buildargs
			},
		},
		{
			name:        "JSON daemon error body",
			contentType: "application/json",
			body: func(buildargs string) string {
				encoded, _ := json.Marshal(map[string]string{"message": "buildargs=" + buildargs})
				return string(encoded)
			},
		},
		{
			name:        "encoded query echo body",
			contentType: "text/plain",
			body: func(buildargs string) string {
				return "buildargs=" + url.QueryEscape(buildargs)
			},
		},
		{
			name:        "nested JSON escaped in plain body",
			contentType: "text/plain",
			body: func(buildargs string) string {
				inner, _ := json.Marshal(map[string]string{"buildargs": buildargs})
				outer, _ := json.Marshal(map[string]string{"message": string(inner)})
				return string(outer)
			},
		},
		{
			name:        "nested JSON escaped in JSON body",
			contentType: "application/json",
			body: func(buildargs string) string {
				inner, _ := json.Marshal(map[string]string{"buildargs": buildargs})
				outer, _ := json.Marshal(map[string]string{"message": string(inner)})
				return string(outer)
			},
		},
		{
			name:        "marker-less URL-encoded JSON in plain body",
			contentType: "text/plain",
			body: func(buildargs string) string {
				return url.QueryEscape(buildargs)
			},
		},
		{
			name:        "marker-less URL-encoded JSON in JSON body",
			contentType: "application/json",
			body: func(buildargs string) string {
				encoded, _ := json.Marshal(map[string]string{"message": url.QueryEscape(buildargs)})
				return string(encoded)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requestBody string
			err := buildImageHTTPError(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestBody = r.URL.Query().Get("buildargs")
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, tc.body(requestBody))
			}), map[string]string{"API_TOKEN": secret})
			if requestBody == "" {
				t.Fatal("server did not receive buildargs")
			}

			message := err.Error()
			for _, leaked := range []string{
				secret,
				jsonEscaped,
				url.QueryEscape(secret),
				"line\\nbreak",
				`\u003ctag\u003e`,
				"prefix SECRET_SUFFIX",
				"buildargs=",
			} {
				if strings.Contains(message, leaked) {
					t.Fatalf("build error leaked %q: %q", leaked, message)
				}
			}
			if !strings.Contains(message, "Error response from daemon:") {
				t.Fatalf("build error lost daemon context: %q", message)
			}
		})
	}
}

func TestBuildImageWithClientHTTPWhitespaceBodyDoesNotLeakSuffix(t *testing.T) {
	const secret = "prefix SECRET_SUFFIX"
	err := buildImageHTTPError(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "buildargs="+r.URL.Query().Get("buildargs"))
	}), map[string]string{"API_TOKEN": secret})

	message := err.Error()
	for _, leaked := range []string{"prefix", "SECRET_SUFFIX", "target=runtime", "buildargs="} {
		if strings.Contains(message, leaked) {
			t.Fatalf("build error leaked %q: %q", leaked, message)
		}
	}
	if !strings.Contains(message, "Error response from daemon:") {
		t.Fatalf("build error lost daemon context: %q", message)
	}
}

func buildImageHTTPError(t *testing.T, handler http.Handler, buildArgs map[string]string) error {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := apiClient.New(
		apiClient.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		apiClient.WithHTTPClient(server.Client()),
		apiClient.WithVersion("1.51"),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	n := compute.NewNode(
		compute.WithName("app"),
		compute.WithContext(&compute.Context{
			Path:   dir,
			File:   "Dockerfile",
			Args:   buildArgs,
			Target: "runtime",
		}),
	)

	err = buildImageWithClient(t.Context(), client, n)
	if err == nil {
		t.Fatal("expected build error")
	}
	return err
}

func jsonEscape(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) < 2 {
		t.Fatalf("unexpected JSON encoding %q", encoded)
	}
	return string(encoded[1 : len(encoded)-1])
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
			wantContext: []string{"BUILDARGS=[redacted]"},
		},
		{
			name:        "comma inside query payload",
			message:     "buildargs=%7B%22API_TOKEN%22%3A%22pa%2Css%3Bword%2B%2F%3D%40%22%2C%22OTHER%22%3A%22value%22%7D&target=runtime",
			args:        map[string]string{"OTHER": "value"},
			leaked:      []string{secret, url.QueryEscape(secret), "value"},
			wantContext: []string{"buildargs=[redacted]"},
		},
		{
			name:        "semicolon inside query payload",
			message:     "buildargs=prefix;still-secret&target=runtime",
			args:        map[string]string{"API_TOKEN": "still-secret"},
			leaked:      []string{"still-secret"},
			wantContext: []string{"buildargs=[redacted]"},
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
			leaked:      []string{"prefix buildargs=[redacted] suffix", "suffix", "target=runtime"},
			wantContext: []string{"buildargs=[redacted]"},
		},
		{
			name:        "empty buildargs object",
			message:     `buildargs={&target=runtime`,
			args:        map[string]string{"API_TOKEN": ""},
			leaked:      []string{"{", "target=runtime"},
			wantContext: []string{"buildargs=[redacted]"},
		},
		{
			name:        "whitespace suffix",
			message:     `buildargs=prefix SECRET_SUFFIX&target=runtime`,
			args:        map[string]string{"API_TOKEN": "prefix SECRET_SUFFIX"},
			leaked:      []string{"prefix", "SECRET_SUFFIX", "target=runtime"},
			wantContext: []string{"buildargs=[redacted]"},
		},
		{
			name:        "URL query with raw ampersand",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix&SECRET_SUFFIX&target=runtime": connection refused`,
			args:        map[string]string{"UNRELATED": "value"},
			leaked:      []string{"SECRET_SUFFIX", "prefix&SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with encoded ampersand",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix%26SECRET_SUFFIX&target=runtime": connection refused`,
			args:        map[string]string{"UNRELATED": "value"},
			leaked:      []string{"SECRET_SUFFIX", "prefix%26SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with raw ampersand after target",
			message:     `Post "http://docker.example/v1.51/build?target=runtime&buildargs=prefix&SECRET_SUFFIX": connection refused`,
			args:        map[string]string{"UNRELATED": "value"},
			leaked:      []string{"SECRET_SUFFIX", "prefix&SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with encoded ampersand after target",
			message:     `Post "http://docker.example/v1.51/build?target=runtime&buildargs=prefix%26SECRET_SUFFIX": connection refused`,
			args:        map[string]string{"UNRELATED": "value"},
			leaked:      []string{"SECRET_SUFFIX", "prefix%26SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with raw comma",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix,SECRET_SUFFIX&target=runtime": connection refused`,
			args:        map[string]string{"API_TOKEN": "prefix,SECRET_SUFFIX"},
			leaked:      []string{"SECRET_SUFFIX", "prefix,SECRET_SUFFIX"},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with raw semicolon",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix;SECRET_SUFFIX&target=runtime": connection refused`,
			args:        map[string]string{"API_TOKEN": "prefix;SECRET_SUFFIX"},
			leaked:      []string{"SECRET_SUFFIX", "prefix;SECRET_SUFFIX"},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with raw whitespace",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix SECRET_SUFFIX&target=runtime": connection refused`,
			args:        map[string]string{"API_TOKEN": "prefix SECRET_SUFFIX"},
			leaked:      []string{"SECRET_SUFFIX", "prefix SECRET_SUFFIX"},
			wantContext: []string{"Post", "http://docker.example/v1.51/build?target=runtime", "connection refused"},
		},
		{
			name:        "URL query with buildargs as only parameter",
			message:     `Post "http://docker.example/v1.51/build?buildargs=prefix,SECRET_SUFFIX": connection refused`,
			args:        map[string]string{"API_TOKEN": "prefix,SECRET_SUFFIX"},
			leaked:      []string{"SECRET_SUFFIX", "prefix,SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", `"http://docker.example/v1.51/build": connection refused`},
		},
		{
			name:        "URL query with buildargs as last parameter",
			message:     `Post "http://docker.example/v1.51/build?target=runtime&buildargs=prefix,SECRET_SUFFIX": connection refused`,
			args:        map[string]string{"API_TOKEN": "prefix,SECRET_SUFFIX"},
			leaked:      []string{"SECRET_SUFFIX", "prefix,SECRET_SUFFIX", "buildargs="},
			wantContext: []string{"Post", `"http://docker.example/v1.51/build?target=runtime": connection refused`},
		},
		{
			name:        "build arg key word in unrelated message",
			message:     `image pull failed: manifest unknown`,
			args:        map[string]string{"pull": "latest"},
			leaked:      nil,
			wantContext: []string{"image pull failed: manifest unknown"},
		},
		{
			name:        "build arg key word in safe daemon body",
			message:     `Error response from daemon: image pull failed: manifest unknown`,
			args:        map[string]string{"pull": "latest"},
			leaked:      nil,
			wantContext: []string{"Error response from daemon: image pull failed: manifest unknown"},
		},
		{
			name:        "JSON escaped value before daemon marker",
			message:     `request {"API_TOKEN":"` + jsonEscape(t, secret) + `"} failed: Error response from daemon: details`,
			args:        map[string]string{"API_TOKEN": secret},
			leaked:      []string{secret, jsonEscape(t, secret)},
			wantContext: []string{"request", "Error response from daemon:", "details"},
		},
		{
			name:        "daemon marker inside build argument",
			message:     `Error response from daemon: buildargs={"API_TOKEN":"prefix Error response from daemon: SECRET_SUFFIX"}`,
			args:        map[string]string{"API_TOKEN": "prefix Error response from daemon: SECRET_SUFFIX"},
			leaked:      []string{"prefix Error response from daemon: SECRET_SUFFIX", "SECRET_SUFFIX"},
			wantContext: []string{"Error response from daemon:", "[redacted]"},
		},
		{
			name:        "daemon marker and buildargs marker inside build argument",
			message:     `Error response from daemon: buildargs={"API_TOKEN":"buildargs=prefix Error response from daemon: SECRET_SUFFIX"}`,
			args:        map[string]string{"API_TOKEN": "buildargs=prefix Error response from daemon: SECRET_SUFFIX"},
			leaked:      []string{"buildargs=prefix Error response from daemon: SECRET_SUFFIX", "SECRET_SUFFIX", "prefix"},
			wantContext: []string{"Error response from daemon:", "[redacted]"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sanitized := sanitizeImageBuildError(errors.New(tc.message), tc.args)
			if len(tc.leaked) > 0 && strings.Contains(sanitized.Error(), tc.message) {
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

func TestSanitizeImageBuildErrorURLPayloadStopsBeforeSuffix(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
	}{
		{name: "comma", payload: "prefix,SECRET_SUFFIX"},
		{name: "semicolon", payload: "prefix;SECRET_SUFFIX"},
		{name: "whitespace", payload: "prefix SECRET_SUFFIX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rawURL := "http://docker.example/v1.51/build?buildargs=" + tc.payload + "&target=runtime"
			cause := &url.Error{Op: "Post", URL: rawURL, Err: errors.New("connection refused")}
			sanitized := sanitizeImageBuildError(
				fmt.Errorf("error during connect: %w", cause),
				map[string]string{"UNRELATED": "value"},
			)

			message := sanitized.Error()
			for _, leaked := range []string{"SECRET_SUFFIX", tc.payload, "buildargs="} {
				if strings.Contains(message, leaked) {
					t.Fatalf("sanitized error leaked %q: %q", leaked, message)
				}
			}
			for _, want := range []string{
				"error during connect:",
				"Post",
				"http://docker.example/v1.51/build?target=runtime",
				"connection refused",
			} {
				if !strings.Contains(message, want) {
					t.Fatalf("sanitized error lost %q context: %q", want, message)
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
		Err: errors.New("error during connect: connection refused"),
	}
	sanitized := sanitizeImageBuildError(fmt.Errorf("rpc context: %w", cause), map[string]string{"API_TOKEN": secret})
	if strings.Contains(fmt.Sprintf("%+v", sanitized), secret) {
		t.Fatalf("formatted sanitized error leaked secret: %+v", sanitized)
	}
	for _, want := range []string{"rpc context:", "Post", "error during connect: connection refused", "target=runtime"} {
		if !strings.Contains(sanitized.Error(), want) {
			t.Fatalf("sanitized error lost %q context: %q", want, sanitized.Error())
		}
	}
	if errors.Unwrap(sanitized) != nil {
		t.Fatalf("sanitized error must not expose unsanitized unwrap chain: %v", errors.Unwrap(sanitized))
	}
	var urlErr *url.Error
	if errors.As(sanitized, &urlErr) {
		t.Fatalf("sanitized error must not expose unsanitized URL error: %#v", urlErr)
	}
}

func TestBuildImageWithClientHTTPErrorPreservesSafeDaemonDiagnostics(t *testing.T) {
	err := buildImageHTTPError(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Cannot locate specified Dockerfile: Dockerfile.missing"})
	}), map[string]string{"pull": "latest"})

	message := err.Error()
	for _, want := range []string{
		"build image for app",
		"Error response from daemon:",
		"Cannot locate specified Dockerfile: Dockerfile.missing",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("build error lost %q context: %q", want, message)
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

func newInspectTestDockerCtrl(t *testing.T, handler http.Handler) DockerCtrl {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	api, err := apiClient.New(
		apiClient.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		apiClient.WithHTTPClient(server.Client()),
		apiClient.WithVersion("1.51"),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = api.Close() })

	sdk, err := sdkclient.New(t.Context(),
		sdkclient.WithDockerAPI(api),
		sdkclient.WithHealthCheck(func(context.Context) func(sdkclient.SDKClient) error {
			return func(sdkclient.SDKClient) error { return nil }
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return DockerCtrl{client: sdk}
}

func TestDockerCtrlInspectNodeUsesConfiguredImage(t *testing.T) {
	const secret = "test-secret-do-not-leak"
	ctrl := newInspectTestDockerCtrl(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/containers/abc/json") {
			t.Errorf("unexpected Docker API request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"not found"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"Id":"abc",
			"Image":"sha256:must-not-be-used",
			"State":{"Status":"running","Health":{"Status":"healthy"}},
			"Config":{"Image":"nginx:1.25","Env":["PUBLIC=value","API_TOKEN=`+secret+`"]},
			"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}]}}
		}`)
	}))
	node := compute.NewNode(
		compute.WithId("abc"),
		compute.WithName("api"),
		compute.WithScope("app"),
		compute.WithResourceType(compute.ResContainer),
		compute.WithStatus(compute.Error),
	)

	inspected, err := ctrl.inspectNode(t.Context(), node)
	if err != nil {
		t.Fatal(err)
	}
	if inspected.Name != node.Name || inspected.Id != node.Id || inspected.Scope != node.Scope || inspected.ResourceType != node.ResourceType {
		t.Fatalf("identity not preserved: %#v", inspected)
	}
	if inspected.Status != compute.Up {
		t.Fatalf("status = %q, want %q", inspected.Status, compute.Up)
	}
	if inspected.Image != "nginx:1.25" {
		t.Fatalf("image = %q, want configured image nginx:1.25", inspected.Image)
	}
	if inspected.Image == "sha256:must-not-be-used" {
		t.Fatal("used top-level image ID instead of configured image")
	}
	if len(inspected.Env) != 0 {
		t.Fatalf("env must not be copied from inspect response: %#v", inspected.Env)
	}
	if len(inspected.Ports) != 0 {
		t.Fatalf("ports must not be copied from inspect response: %#v", inspected.Ports)
	}
	if formatted := fmt.Sprintf("%#v", inspected); strings.Contains(formatted, secret) {
		t.Fatalf("secret leaked in inspected node: %s", formatted)
	}
}

func TestDockerCtrlInspectNodeAndNodeStatusParity(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantStatus compute.Status
		wantErr    string
	}{
		{
			name:       "running healthy",
			body:       `{"State":{"Status":"running","Health":{"Status":"healthy"}},"Config":{"Image":"nginx:1.25"}}`,
			wantStatus: compute.Up,
		},
		{
			name:       "running unhealthy",
			body:       `{"State":{"Status":"running","Health":{"Status":"unhealthy"}},"Config":{"Image":"nginx:1.25"}}`,
			wantStatus: compute.Error,
		},
		{
			name:       "created",
			body:       `{"State":{"Status":"created"},"Config":{"Image":"nginx:1.25"}}`,
			wantStatus: compute.Created,
		},
		{
			name:       "exited",
			body:       `{"State":{"Status":"exited"},"Config":{"Image":"nginx:1.25"}}`,
			wantStatus: compute.Down,
		},
		{
			name:       "dead",
			body:       `{"State":{"Status":"dead"},"Config":{"Image":"nginx:1.25"}}`,
			wantStatus: compute.Down,
		},
		{
			name:    "nil state",
			body:    `{"State":null,"Config":{"Image":"nginx:1.25"}}`,
			wantErr: "no state for api",
		},
		{
			name:    "api error",
			body:    `{"message":"daemon unavailable"}`,
			wantErr: "inspect api:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status := http.StatusOK
			if tc.name == "api error" {
				status = http.StatusInternalServerError
			}
			ctrl := newInspectTestDockerCtrl(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, tc.body)
			}))
			node := compute.NewNode(compute.WithId("abc"), compute.WithName("api"))

			inspected, inspectErr := ctrl.inspectNode(t.Context(), node)
			gotStatus, statusErr := ctrl.nodeStatus(t.Context(), node)
			if tc.wantErr != "" {
				if inspectErr == nil || !strings.Contains(inspectErr.Error(), tc.wantErr) {
					t.Fatalf("InspectNode error = %v, want containing %q", inspectErr, tc.wantErr)
				}
				if statusErr == nil || !strings.Contains(statusErr.Error(), tc.wantErr) {
					t.Fatalf("NodeStatus error = %v, want containing %q", statusErr, tc.wantErr)
				}
				if inspected != nil {
					t.Fatalf("InspectNode on error = %#v, want nil", inspected)
				}
				if gotStatus != compute.Error {
					t.Fatalf("NodeStatus status = %q, want %q", gotStatus, compute.Error)
				}
				return
			}
			if inspectErr != nil {
				t.Fatalf("InspectNode: %v", inspectErr)
			}
			if statusErr != nil {
				t.Fatalf("NodeStatus: %v", statusErr)
			}
			if inspected.Status != tc.wantStatus || gotStatus != tc.wantStatus {
				t.Fatalf("status parity: InspectNode=%q NodeStatus=%q, want %q", inspected.Status, gotStatus, tc.wantStatus)
			}
			if inspected.Status != gotStatus {
				t.Fatalf("status mismatch: InspectNode=%q NodeStatus=%q", inspected.Status, gotStatus)
			}
		})
	}
}

func TestCreateNodeComposesVolumeRestartAndResourceHostConfig(t *testing.T) {
	type createRequest struct {
		HostConfig struct {
			Binds         []string `json:"Binds"`
			RestartPolicy struct {
				Name string `json:"Name"`
			} `json:"RestartPolicy"`
			Memory int64 `json:"Memory"`
		} `json:"HostConfig"`
	}

	var got createRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = io.WriteString(w, `{"Id":"sha256:helios-local","RepoTags":["helios:local"]}`)
		case strings.Contains(r.URL.Path, "/images/create"):
			_, _ = io.WriteString(w, "{}")
		case strings.Contains(r.URL.Path, "/networks/"):
			_, _ = io.WriteString(w, `{"Name":"bridge","Id":"bridge-id"}`)
		case strings.Contains(r.URL.Path, "/containers/create"):
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode create request: %v", err)
			}
			_, _ = io.WriteString(w, `{"Id":"0123456789abcdef","Warnings":[]}`)
		default:
			t.Errorf("unexpected Docker API request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"not found"}`)
		}
	}))
	t.Cleanup(server.Close)

	api, err := apiClient.New(
		apiClient.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")),
		apiClient.WithHTTPClient(server.Client()),
		apiClient.WithVersion("1.51"),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = api.Close() })

	sdk, err := sdkclient.New(t.Context(),
		sdkclient.WithDockerAPI(api),
		sdkclient.WithHealthCheck(func(context.Context) func(sdkclient.SDKClient) error {
			return func(sdkclient.SDKClient) error { return nil }
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	ctrl := DockerCtrl{client: sdk}
	node := compute.NewNode(
		compute.WithName("helios-worker-1"),
		compute.WithImage("helios:local"),
		compute.WithVolumes(map[string]string{
			t.TempDir(): "/helios/config/config.hcl",
		}),
		compute.WithRestart(compute.RestartAlways),
		compute.WithResources(&compute.Resources{MemoryLimit: "512m"}),
	)
	if _, err := ctrl.createNode(t.Context(), node); err != nil {
		t.Fatalf("createNode: %v", err)
	}

	if len(got.HostConfig.Binds) != 1 || !strings.HasSuffix(got.HostConfig.Binds[0], ":/helios/config/config.hcl") {
		t.Fatalf("volume bind missing from create request: %#v", got.HostConfig.Binds)
	}
	if got.HostConfig.RestartPolicy.Name != "always" {
		t.Fatalf("restart policy = %q, want always", got.HostConfig.RestartPolicy.Name)
	}
	if got.HostConfig.Memory == 0 {
		t.Fatal("resource limits missing from create request")
	}
}
