package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	syntheticConsulToken = "00000000-0000-0000-0000-000000000001"
	syntheticVaultToken  = "helios-root-token"
)

func entrypointPath(t *testing.T, name string) string {
	t.Helper()
	root := findProjectRoot(t)
	return filepath.Join(root, "bin", "docker", name)
}

func readEntrypoint(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(entrypointPath(t, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(content)
}

func TestEntrypointsRequireExternalConsulToken(t *testing.T) {
	for _, name := range []string{"leader-entrypoint.sh", "worker-entrypoint.sh"} {
		t.Run(name, func(t *testing.T) {
			body := readEntrypoint(t, name)
			for _, literal := range []string{
				`CONSUL_MGMT_TOKEN="` + syntheticConsulToken + `"`,
				`CONSUL_HTTP_TOKEN="` + syntheticConsulToken + `"`,
				`CONSUL_HTTP_TOKEN="$CONSUL_MGMT_TOKEN"`,
				`export CONSUL_HTTP_TOKEN=`,
			} {
				if strings.Contains(body, literal) {
					t.Errorf("%s must not overwrite or hardcode consul token with %q", name, literal)
				}
			}
			if strings.Contains(body, syntheticVaultToken) {
				t.Errorf("%s must not contain synthetic vault token %q", name, syntheticVaultToken)
			}
			if !strings.Contains(body, `"${CONSUL_HTTP_TOKEN:?CONSUL_HTTP_TOKEN must be set}"`) {
				t.Errorf("%s must require CONSUL_HTTP_TOKEN", name)
			}
			if !strings.Contains(body, `tr -d '[:space:]'`) {
				t.Errorf("%s must reject whitespace-only CONSUL_HTTP_TOKEN", name)
			}
			if !strings.Contains(body, `CONSUL_MGMT_TOKEN="$CONSUL_HTTP_TOKEN"`) {
				t.Errorf("%s must source the management token from CONSUL_HTTP_TOKEN", name)
			}
		})
	}
}

func TestLeaderEntrypointBootstrapsConsulAndVaultFromEnvironment(t *testing.T) {
	body := readEntrypoint(t, "leader-entrypoint.sh")
	for _, required := range []string{
		`"agent": "${CONSUL_MGMT_TOKEN}"`,
		`consul members -token="$CONSUL_MGMT_TOKEN"`,
		`-H "X-Vault-Token: ${VAULT_TOKEN}"`,
		`-d "{\"data\":{\"management_token\":\"${CONSUL_MGMT_TOKEN}\"}}"`,
	} {
		if !strings.Contains(body, required) {
			t.Errorf("leader-entrypoint.sh missing ACL/bootstrap expression %q", required)
		}
	}
}

func TestWorkerEntrypointBootstrapsConsulFromEnvironment(t *testing.T) {
	body := readEntrypoint(t, "worker-entrypoint.sh")
	for _, required := range []string{
		`"agent": "${CONSUL_MGMT_TOKEN}"`,
		`consul members -token="$CONSUL_MGMT_TOKEN"`,
	} {
		if !strings.Contains(body, required) {
			t.Errorf("worker-entrypoint.sh missing ACL/bootstrap expression %q", required)
		}
	}
}

func TestEntrypointSyntax(t *testing.T) {
	requireShell(t)
	for _, name := range []string{"leader-entrypoint.sh", "worker-entrypoint.sh"} {
		t.Run(name, func(t *testing.T) {
			output, err := runShell(t, "bash -n '"+shellPath(t, entrypointPath(t, name))+"'")
			if err != nil {
				t.Fatalf("bash -n %s: %v\n%s", name, err, output)
			}
		})
	}
}

func TestEntrypointRuntimePreservesExternalConsulToken(t *testing.T) {
	requireShell(t)
	for _, tc := range []struct {
		entrypoint string
		executable string
	}{
		{entrypoint: "leader-entrypoint.sh", executable: "leader"},
		{entrypoint: "worker-entrypoint.sh", executable: "worker"},
	} {
		t.Run(tc.entrypoint, func(t *testing.T) {
			binDir := t.TempDir()
			logFile := filepath.Join(t.TempDir(), "inherited-token")
			dataDir := t.TempDir()
			writeFakeExecutable(t, binDir, "consul", "exit 0\n")
			writeFakeExecutable(t, binDir, tc.executable, "printf '%s' \"$CONSUL_HTTP_TOKEN\" > \"$TOKEN_OUT\"\n")
			entrypoint := isolatedEntrypoint(t, tc.entrypoint, dataDir)
			command := fmt.Sprintf(
				"cd '%s' && CONSUL_RETRY_JOIN=consul-server-1 CONSUL_HTTP_TOKEN='%s' TOKEN_OUT='%s' PATH='%s':/usr/bin:/bin bash '%s'",
				shellPath(t, binDir), syntheticConsulToken, shellPath(t, logFile), shellPath(t, binDir), shellPath(t, entrypoint),
			)
			output, err := runShell(t, command)
			if err != nil {
				t.Fatalf("entrypoint execution: %v\n%s", err, output)
			}
			data, err := os.ReadFile(logFile)
			if err != nil {
				t.Fatalf("read captured token: %v", err)
			}
			if string(data) != syntheticConsulToken {
				t.Errorf("inherited CONSUL_HTTP_TOKEN %q, want external value", string(data))
			}
			aclConfig, err := os.ReadFile(filepath.Join(dataDir, "acl.json"))
			if err != nil {
				t.Fatalf("read generated ACL config: %v", err)
			}
			if !strings.Contains(string(aclConfig), `"agent": "`+syntheticConsulToken+`"`) {
				t.Errorf("ACL agent token did not use CONSUL_HTTP_TOKEN:\n%s", aclConfig)
			}
		})
	}
}

func TestLeaderEntrypointVaultBootstrapUsesEnvironmentTokens(t *testing.T) {
	requireShell(t)
	binDir := t.TempDir()
	curlLog := filepath.Join(t.TempDir(), "curl.args")
	dataDir := t.TempDir()
	writeFakeExecutable(t, binDir, "consul", "exit 0\n")
	writeFakeExecutable(t, binDir, "curl", "printf '%s\\n' \"$@\" > \"$CURL_OUT\"\n")
	writeFakeExecutable(t, binDir, "leader", "exit 0\n")
	entrypoint := isolatedEntrypoint(t, "leader-entrypoint.sh", dataDir)
	command := fmt.Sprintf(
		"cd '%s' && CONSUL_RETRY_JOIN=consul-server-1 VAULT_ADDR=http://vault:8200 VAULT_TOKEN='%s' CONSUL_HTTP_TOKEN='%s' CURL_OUT='%s' PATH='%s':/usr/bin:/bin bash '%s'",
		shellPath(t, binDir), syntheticVaultToken, syntheticConsulToken, shellPath(t, curlLog), shellPath(t, binDir), shellPath(t, entrypoint),
	)
	output, err := runShell(t, command)
	if err != nil {
		t.Fatalf("entrypoint execution: %v\n%s", err, output)
	}
	data, err := os.ReadFile(curlLog)
	if err != nil {
		t.Fatalf("read captured curl args: %v", err)
	}
	text := string(data)
	for _, expected := range []string{
		"X-Vault-Token: " + syntheticVaultToken,
		`{"data":{"management_token":"` + syntheticConsulToken + `"}}`,
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("vault bootstrap request missing %q:\n%s", expected, text)
		}
	}
}

func TestEntrypointsRequireConsulTokenAtRuntime(t *testing.T) {
	requireShell(t)
	cases := []struct {
		name        string
		token       string
		unset       bool
		wantMessage string
	}{
		{name: "unset", unset: true, wantMessage: "CONSUL_HTTP_TOKEN must be set"},
		{name: "empty", token: "", wantMessage: "CONSUL_HTTP_TOKEN must be set"},
		{name: "spaces", token: "   ", wantMessage: "CONSUL_HTTP_TOKEN must not be empty or whitespace-only"},
		{name: "mixed whitespace", token: "\t  \n", wantMessage: "CONSUL_HTTP_TOKEN must not be empty or whitespace-only"},
	}
	for _, name := range []string{"leader-entrypoint.sh", "worker-entrypoint.sh"} {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				binDir := t.TempDir()
				dataDir := t.TempDir()
				writeFakeExecutable(t, binDir, "consul", "exit 0\n")
				writeFakeExecutable(t, binDir, "leader", "exit 0\n")
				writeFakeExecutable(t, binDir, "worker", "exit 0\n")
				entrypoint := isolatedEntrypoint(t, name, dataDir)
				tokenEnv := fmt.Sprintf("CONSUL_HTTP_TOKEN='%s'", tc.token)
				if tc.unset {
					tokenEnv = ""
				}
				command := fmt.Sprintf(
					"env -u CONSUL_HTTP_TOKEN %s CONSUL_RETRY_JOIN=consul-server-1 PATH='%s':/usr/bin:/bin bash '%s'",
					tokenEnv, shellPath(t, binDir), shellPath(t, entrypoint),
				)
				output, err := runShell(t, command)
				if err == nil {
					t.Fatalf("entrypoint should fail for %s CONSUL_HTTP_TOKEN; output:\n%s", tc.name, output)
				}
				if !strings.Contains(string(output), tc.wantMessage) {
					t.Errorf("entrypoint error %q does not explain invalid CONSUL_HTTP_TOKEN", output)
				}
				if _, statErr := os.Stat(filepath.Join(dataDir, "acl.json")); !os.IsNotExist(statErr) {
					t.Errorf("entrypoint wrote ACL config before rejecting %s token", tc.name)
				}
			})
		}
	}
}

func requireShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("wsl"); err != nil {
			t.Skip("WSL unavailable")
		}
		return
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
}

func runShell(t *testing.T, command string) ([]byte, error) {
	t.Helper()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("wsl", "-d", "Ubuntu", "--", "bash", "-lc", command)
	} else {
		cmd = exec.Command("bash", "-lc", command)
	}
	return cmd.CombinedOutput()
}

func shellPath(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}
	if runtime.GOOS != "windows" {
		return filepath.ToSlash(abs)
	}
	volume := filepath.VolumeName(abs)
	if volume == "" {
		t.Fatalf("windows path has no volume: %s", abs)
	}
	drive := strings.ToLower(strings.TrimSuffix(volume, ":"))
	rest := strings.TrimPrefix(abs, volume)
	return "/mnt/" + drive + filepath.ToSlash(rest)
}

func writeFakeExecutable(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
}

func isolatedEntrypoint(t *testing.T, name, dataDir string) string {
	t.Helper()
	body := readEntrypoint(t, name)
	body = strings.ReplaceAll(body, "/consul/data", dataDir)
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write isolated %s: %v", name, err)
	}
	return path
}
