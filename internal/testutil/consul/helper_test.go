package consul

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateHelperEnv(t *testing.T) {
	if err := ValidateHelperEnv("", "cluster"); err == nil || !strings.Contains(err.Error(), HelperAddrEnv) {
		t.Fatalf("missing address error = %v", err)
	}
	if err := ValidateHelperEnv("127.0.0.1:8500", "cluster"); err == nil || !strings.Contains(err.Error(), HelperAddrEnv) {
		t.Fatalf("invalid address error = %v", err)
	}
	if err := ValidateHelperEnv("ftp://consul-server-1:8500", "cluster"); err == nil || !strings.Contains(err.Error(), HelperAddrEnv) {
		t.Fatalf("unsupported scheme error = %v", err)
	}
	if err := ValidateHelperEnv("http://consul-server-1:8500", ""); err == nil || !strings.Contains(err.Error(), HelperClusterEnv) {
		t.Fatalf("missing cluster error = %v", err)
	}
	if err := ValidateHelperEnv("http://consul-server-1:8500", "cluster"); err != nil {
		t.Fatalf("valid helper environment rejected: %v", err)
	}
}

func TestParseHelperHandshake(t *testing.T) {
	process, ok := parseHelperHandshake([]byte("consul log line\n" + `{"cluster":"test-cluster","session":"session-123","pid":42}` + "\n"))
	if !ok {
		t.Fatal("valid handshake was not parsed")
	}
	if process.Cluster != "test-cluster" || process.Session != "session-123" || process.PID != 42 {
		t.Fatalf("handshake = %+v", process)
	}

	invalid := [][]byte{
		[]byte(""),
		[]byte("not-json\n"),
		[]byte(`{"cluster":"test","session":"","pid":42}`),
		[]byte(`{"cluster":"test","session":"abc","pid":0}`),
	}
	for _, logs := range invalid {
		if _, ok := parseHelperHandshake(logs); ok {
			t.Fatalf("invalid handshake accepted: %q", logs)
		}
	}
}

type fakeDocker struct {
	t      *testing.T
	log    []string
	routes map[string]fakeDockerResult
}

type fakeDockerResult struct {
	stdout string
	stderr string
	exit   int
}

func newFakeDocker(t *testing.T) *fakeDocker {
	t.Helper()
	return &fakeDocker{t: t, routes: make(map[string]fakeDockerResult)}
}

func (f *fakeDocker) runner(ctx context.Context, dir string, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	f.log = append(f.log, key)
	result, ok := f.routes[key]
	if !ok {
		for prefix, candidate := range f.routes {
			if strings.HasPrefix(key, prefix) {
				result = candidate
				ok = true
				break
			}
		}
	}
	if !ok {
		result = fakeDockerResult{exit: 1, stderr: "unexpected docker call: " + key}
	}
	if result.exit != 0 {
		return []byte(result.stdout + result.stderr), errors.New(result.stderr)
	}
	return []byte(result.stdout), nil
}

func (f *fakeDocker) handle(prefix, stdout string) {
	f.routes[prefix] = fakeDockerResult{stdout: stdout}
}

func (f *fakeDocker) handleExit(prefix string, exit int, stderr string) {
	f.routes[prefix] = fakeDockerResult{exit: exit, stderr: stderr}
}

func TestDockerHelperStartRejectsInvalidConfigBeforeDocker(t *testing.T) {
	calls := 0
	helper := newDockerHelperWithRunner(func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		calls++
		return nil, nil
	})
	if _, err := helper.Start(t.Context(), HelperConfig{}); err == nil {
		t.Fatal("expected invalid helper config to fail")
	}
	if calls != 0 {
		t.Fatalf("docker was invoked for invalid config %d times", calls)
	}
}

func TestDockerHelperReadyParsesHandshake(t *testing.T) {
	docker := newFakeDocker(t)
	docker.handle("logs helper-id", `{"cluster":"test-cluster","session":"session-123","pid":42}`+"\n")
	helper := newDockerHelperWithRunner(docker.runner)
	h := &Helper{ID: "helper-id", Cluster: "test-cluster"}
	process, err := helper.Ready(t.Context(), h, time.Second)
	if err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if process.Session != "session-123" || h.Session != "session-123" || h.PID != 42 {
		t.Fatalf("process=%+v helper=%+v", process, h)
	}
}

func TestDockerHelperLifecycleUsesDocker(t *testing.T) {
	docker := newFakeDocker(t)
	docker.handle("run -d", "helper-id\n")
	docker.handle("inspect --format {{.Image}} helper-id", "image-id\n")
	docker.handle("network inspect", "network-id\n")
	docker.handle("inspect --format {{json .NetworkSettings.Networks}} helper-id", `{"network-name":{"NetworkID":"network-id"}}`)
	docker.handle("logs helper-id", "log output\n")
	docker.handle("kill helper-id", "helper-id\n")
	docker.handle("wait helper-id", "137\n")
	docker.handle("rm -f helper-id", "helper-id\n")
	docker.handle("container inspect --format {{.Id}} helper-id", "")

	helper := newDockerHelperWithRunner(docker.runner)
	h, err := helper.Start(t.Context(), HelperConfig{
		RunID:      "run-1",
		Cluster:    "test-cluster",
		Network:    "network-name",
		ConsulAddr: "http://consul-server-1:8500",
		Image:      "helper-image",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if h.ID != "helper-id" || h.NetworkID != "network-id" {
		t.Fatalf("helper = %+v", h)
	}
	if _, err := helper.Logs(t.Context(), h); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if err := helper.Kill(t.Context(), h); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if code, err := helper.Wait(t.Context(), h); err != nil || code != 137 {
		t.Fatalf("Wait = %d, %v", code, err)
	}
	if err := helper.Remove(t.Context(), h); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	joined := strings.Join(docker.log, "\n")
	for _, want := range []string{"run -d", "--network network-name", "HELIOS_CONSUL_HELPER_ADDR=http://consul-server-1:8500", "kill helper-id", "wait helper-id", "rm -f helper-id"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("commands missing %q:\n%s", want, joined)
		}
	}
}
