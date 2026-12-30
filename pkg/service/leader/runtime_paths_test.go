package leader

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func TestResolveEnvFilePath(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "relative", env: "test/integration/testdata/local-dev-vault.env", want: "/helios/project/test/integration/testdata/local-dev-vault.env"},
		{name: "absolute", env: "/etc/helios/vault.env", want: "/etc/helios/vault.env"},
		{name: "empty", env: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &model.HService{EnvFile: tt.env}
			resolveEnvFilePath(svc, "/helios/project")
			if svc.EnvFile != tt.want {
				t.Fatalf("EnvFile = %q, want %q", svc.EnvFile, tt.want)
			}
		})
	}
}

func TestEnsureProjectMount(t *testing.T) {
	svc := &model.HService{
		Volumes: map[string]string{
			"/host/config": "/helios/config/config.hcl",
		},
	}

	ensureProjectMount(svc, "/host/project", "/helios/project")

	if got := svc.Volumes["/host/project"]; got != "/helios/project" {
		t.Fatalf("project mount = %q, want /helios/project", got)
	}
	if got := svc.Volumes["/host/config"]; got != "/helios/config/config.hcl" {
		t.Fatalf("existing mount changed to %q", got)
	}
}

func TestEnsureProjectMountDoesNotReplaceExistingHostDirMount(t *testing.T) {
	svc := &model.HService{
		Volumes: map[string]string{
			"/host/project": "/custom/project",
		},
	}

	ensureProjectMount(svc, "/host/project", "/helios/project")

	if got := svc.Volumes["/host/project"]; got != "/custom/project" {
		t.Fatalf("existing host_dir mount replaced with %q", got)
	}
}

func TestNormalizeClusterRuntimePaths(t *testing.T) {
	cluster := model.HCluster{
		Name: "local-dev",
		Services: []model.HService{
			{
				Name:    "helios-1",
				Image:   "helios:local",
				EnvFile: "test/integration/testdata/local-dev-leader.env",
			},
			{
				Name:  "worker",
				Image: "helios:local",
			},
		},
	}

	normalizeClusterRuntimePaths(&cluster, "/host/project", "/helios/project")

	leader := cluster.Services[0]
	if leader.EnvFile != "/helios/project/test/integration/testdata/local-dev-leader.env" {
		t.Fatalf("leader env_file = %q", leader.EnvFile)
	}
	if got := leader.Volumes["/host/project"]; got != "/helios/project" {
		t.Fatalf("leader project mount = %q", got)
	}
	if worker := cluster.Services[1]; len(worker.Volumes) != 0 {
		t.Fatalf("service without env_file gained mounts: %v", worker.Volumes)
	}
}
