package compute

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNode_MultipleHealthchecksJSONRoundTrip(t *testing.T) {
	original := NewNode(
		WithName("api"),
		WithHealthchecks([]Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
			{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Retries: 3},
		}),
	)

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if !reflect.DeepEqual(restored.Healthchecks, original.Healthchecks) {
		t.Fatalf("healthchecks not preserved: got %#v, want %#v", restored.Healthchecks, original.Healthchecks)
	}
	if restored.Healthcheck == nil || restored.Healthcheck.Name != "cmd" {
		t.Fatalf("legacy healthcheck should expose the Docker test check: %#v", restored.Healthcheck)
	}
}

func TestNode_LegacyHealthcheckJSONCompatibility(t *testing.T) {
	var restored Node
	if err := json.Unmarshal([]byte(`{"name":"api","status":"READY","healthcheck":{"test":"curl localhost","interval":"10s"}}`), &restored); err != nil {
		t.Fatalf("unmarshal legacy healthcheck: %v", err)
	}
	if restored.Healthcheck == nil || restored.Healthcheck.Test != "curl localhost" {
		t.Fatalf("legacy healthcheck not preserved: %#v", restored.Healthcheck)
	}
	if len(restored.Healthchecks) != 1 || restored.Healthchecks[0].Test != "curl localhost" {
		t.Fatalf("legacy healthcheck should populate plural field: %#v", restored.Healthchecks)
	}
}

func TestNodeHealthcheckOptionsAndJSONCompatibility(t *testing.T) {
	cmd := &Healthcheck{Name: "cmd", Test: "curl -f localhost"}
	http := Healthcheck{Name: "http", HTTP: "http://localhost:8080/health"}
	tcp := Healthcheck{Name: "tcp", TCP: "localhost:9090"}

	t.Run("plural then singular", func(t *testing.T) {
		n := NewNode(WithHealthchecks([]Healthcheck{http, *cmd}), WithHealthcheck(&tcp))
		if len(n.Healthchecks) != 1 || n.Healthchecks[0].Name != "tcp" {
			t.Fatalf("last option should replace plural checks: %#v", n.Healthchecks)
		}
		if n.Healthcheck == nil || n.Healthcheck.Name != "tcp" {
			t.Fatalf("last option should set legacy check: %#v", n.Healthcheck)
		}
	})

	t.Run("singular then plural", func(t *testing.T) {
		n := NewNode(WithHealthcheck(cmd), WithHealthchecks([]Healthcheck{http, *cmd}))
		if len(n.Healthchecks) != 2 || n.Healthcheck == nil || n.Healthcheck.Name != "cmd" {
			t.Fatalf("plural option should preserve checks and select Test: %#v %#v", n.Healthchecks, n.Healthcheck)
		}
	})

	t.Run("option copies input", func(t *testing.T) {
		checks := []Healthcheck{http, *cmd}
		n := NewNode(WithHealthchecks(checks))
		checks[0].HTTP = "http://changed"
		if n.Healthchecks[0].HTTP != "http://localhost:8080/health" {
			t.Fatal("node must not alias the caller's healthcheck slice")
		}
	})

	t.Run("option copies healthcheck args", func(t *testing.T) {
		checks := []Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health"},
			{Name: "cmd", Test: "curl -f localhost", Args: []string{"--retry", "3"}},
		}
		n := NewNode(WithHealthchecks(checks))
		checks[1].Args[0] = "--changed"
		if n.Healthchecks[1].Args[0] != "--retry" {
			t.Fatal("node must not alias the caller's healthcheck args")
		}
	})

	t.Run("option copies healthcheck args", func(t *testing.T) {
		checks := []Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health"},
			{Name: "cmd", Test: "curl -f localhost", Args: []string{"--retry", "3"}},
		}
		n := NewNode(WithHealthchecks(checks))
		checks[1].Args[0] = "--changed"
		if n.Healthchecks[1].Args[0] != "--retry" {
			t.Fatal("node must not alias the caller's healthcheck args")
		}
	})

	t.Run("legacy option preserves pointer contract", func(t *testing.T) {
		n := NewNode(WithHealthcheck(cmd))
		if n.Healthcheck != cmd || len(n.Healthchecks) != 1 || n.Healthchecks[0].Test != cmd.Test {
			t.Fatalf("legacy option should retain pointer and mirror plural state: %#v %#v", n.Healthcheck, n.Healthchecks)
		}
	})
}

func TestRuntimeHealthcheck(t *testing.T) {
	hcs := []Healthcheck{
		{Name: "http", HTTP: "http://localhost:8080/health"},
		{Name: "cmd", Test: "curl -f localhost", Interval: "10s"},
	}
	hc, err := RuntimeHealthcheck(hcs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hc == nil || hc.Name != "cmd" {
		t.Fatalf("expected cmd healthcheck, got %#v", hc)
	}
	hc.Test = "changed"
	if hcs[1].Test != "curl -f localhost" {
		t.Fatal("runtime healthcheck must not alias the caller's slice")
	}

	hc, err = RuntimeHealthcheck([]Healthcheck{{Name: "http", HTTP: "http://localhost:8080/health"}})
	if err != nil || hc != nil {
		t.Fatalf("Consul-only checks should produce no Docker healthcheck: %#v, %v", hc, err)
	}
}

func TestValidateHealthcheckProbesSupportedCombinations(t *testing.T) {
	cases := []struct {
		name    string
		hcs     []Healthcheck
		wantErr string
	}{
		{name: "test only", hcs: []Healthcheck{{Name: "cmd", Test: "true"}}},
		{name: "test plus consul", hcs: []Healthcheck{
			{Name: "cmd", Test: "true"},
			{Name: "http", HTTP: "http://localhost"},
			{Name: "tcp", TCP: "localhost:9090"},
		}},
		{name: "consul only", hcs: []Healthcheck{
			{Name: "http", HTTP: "http://localhost"},
			{Name: "udp", UDP: "localhost:9091"},
			{Name: "grpc", GRPC: "localhost:9092"},
		}},
		{name: "two test", hcs: []Healthcheck{
			{Name: "cmd-a", Test: "true"},
			{Name: "cmd-b", Test: "false"},
		}, wantErr: "only one test healthcheck"},
		{name: "mixed type", hcs: []Healthcheck{
			{Name: "bad", Test: "true", HTTP: "http://localhost"},
		}, wantErr: "exactly one check type"},
		{name: "no type", hcs: []Healthcheck{{Name: "empty"}}, wantErr: "must define a check type"},
		{name: "args is a script check", hcs: []Healthcheck{{Name: "script", Args: []string{"/bin/check", "--ready"}}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateHealthchecks(tc.hcs)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if tc.wantErr != "" {
				return
			}
			probes := make([]HealthcheckProbe, len(tc.hcs))
			for i, hc := range tc.hcs {
				probes[i] = hc.Probe()
			}
			if err := ValidateHealthcheckProbes(probes); err != nil {
				t.Fatalf("probe validation disagreed with healthcheck validation: %v", err)
			}
		})
	}
}

func TestValidateHealthcheckProbesRejectsInvalidCombinations(t *testing.T) {
	if err := ValidateHealthcheckProbes([]HealthcheckProbe{{Name: "mixed", Test: "true", HTTP: "http://localhost"}}); err == nil {
		t.Fatal("expected mixed check types to be rejected")
	}
	if err := ValidateHealthcheckProbes([]HealthcheckProbe{{Name: "empty"}}); err == nil {
		t.Fatal("expected empty check type to be rejected")
	}
}
