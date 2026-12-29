package model_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func TestLocalDevWorkerKeyProvisioningIsReproducibleAndTestOnly(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(cwd, "..", "..", "bin", "helios", "local-dev.cluster.hcl")
	conf, err := model.ReadManifestFile(manifestPath)
	if err != nil {
		t.Fatalf("read local-dev manifest: %v", err)
	}
	cluster := conf.Clusters[0]

	fixtureDir := filepath.Join(cwd, "..", "..", "test", "integration", "testdata", "local-dev-secrets")
	const mountSource = "test/integration/testdata/local-dev-secrets"
	const mountTarget = "/run/secrets/helios"
	for _, name := range []string{"helios-1", "helios-worker-1"} {
		var svc *model.HService
		for i := range cluster.Services {
			if cluster.Services[i].Name == name {
				svc = &cluster.Services[i]
				break
			}
		}
		if svc == nil {
			t.Fatalf("local-dev service %s not found", name)
		}
		if got := svc.Volumes[mountSource]; got != mountTarget {
			t.Fatalf("%s key mount = %q -> %q, want %q -> %q", name, mountSource, got, mountSource, mountTarget)
		}
		for envName, fileName := range map[string]string{
			"HELIOS_WORKER_COORDINATION_KEY_FILE":          "worker-coordination-key",
			"HELIOS_WORKER_COORDINATION_PREVIOUS_KEY_FILE": "worker-coordination-previous-key",
		} {
			want := mountTarget + "/" + fileName
			if got := svc.Environment[envName]; got != want {
				t.Fatalf("%s %s = %q, want %q", name, envName, got, want)
			}
		}
	}

	t.Setenv("HELIOS_WORKER_COORDINATION_KEY_FILE", filepath.Join(fixtureDir, "worker-coordination-key"))
	t.Setenv("HELIOS_WORKER_COORDINATION_PREVIOUS_KEY_FILE", filepath.Join(fixtureDir, "worker-coordination-previous-key"))
	t.Setenv("HELIOS_WORKER_COORDINATION_KEY", "")
	t.Setenv("HELIOS_WORKER_COORDINATION_PREVIOUS_KEY", "")
	keyring, _, err := infra.ParseWorkerKeyringFromEnv()
	if err != nil {
		t.Fatalf("parse synthetic worker keyring: %v", err)
	}
	if keyring.Current.ID() == "" {
		t.Fatal("synthetic current worker key was not loaded")
	}
	if keyring.Previous == nil || keyring.Previous.ID() == "" {
		t.Fatal("synthetic previous worker key was not loaded")
	}
	if keyring.Current.ID() == keyring.Previous.ID() {
		t.Fatal("synthetic rotation keys must be distinct")
	}
}
