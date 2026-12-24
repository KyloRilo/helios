package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/internal/testutil/consul"
)

func TestConsulTestHelperRequiresConfig(t *testing.T) {
	bin := buildHelperBinary(t)

	cases := []struct {
		name string
		env  []string
		want string
	}{
		{
			name: "missing address",
			env:  []string{consul.HelperClusterEnv + "=cluster"},
			want: consul.HelperAddrEnv,
		},
		{
			name: "invalid address",
			env:  []string{consul.HelperAddrEnv + "=127.0.0.1:8500", consul.HelperClusterEnv + "=cluster"},
			want: consul.HelperAddrEnv,
		},
		{
			name: "missing cluster",
			env:  []string{consul.HelperAddrEnv + "=http://consul-server-1:8500"},
			want: consul.HelperClusterEnv,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin)
			cmd.Env = append(os.Environ(), tc.env...)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("helper unexpectedly succeeded: %s", out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("helper output = %q, want mention of %s", out, tc.want)
			}
		})
	}
}

func buildHelperBinary(t *testing.T) string {
	t.Helper()
	bin := t.TempDir() + string(os.PathSeparator) + "consul-test-helper.exe"
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Env = os.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v: %s", err, out)
	}
	return bin
}
