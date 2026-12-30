package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDockerfilesBuildFromRepositoryContext(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	requireDocker(t)

	root := findProjectRoot(t)
	runID := fmt.Sprintf("dockerfile-%d-%d", os.Getpid(), time.Now().UnixNano())
	for _, tc := range []struct {
		name       string
		dockerfile string
	}{
		{name: "leader", dockerfile: "leader.Dockerfile"},
		{name: "worker", dockerfile: "worker.Dockerfile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tag := "helios-" + tc.name + "-" + runID
			t.Cleanup(func() {
				_ = exec.Command("docker", "image", "rm", "-f", tag).Run()
			})

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "docker", "build",
				"-f", filepath.Join(root, "bin", "docker", tc.dockerfile),
				"-t", tag,
				root,
			)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("docker build %s: %v\n%s", tc.dockerfile, err, out)
			}
		})
	}
}
