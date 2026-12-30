package leader

import (
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func helios305LeaderCluster(t *testing.T) *model.HCluster {
	t.Helper()
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS305-ENV-7f3a91"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        BUILD_TOKEN = secret.db.value
      }
    }
    environment = {
      DB_PASSWORD = secret.db.value
    }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cluster
}

func TestLeaderNamedSecretSnapshotPreservesDeclarationsAndRevision(t *testing.T) {
	cluster := helios305LeaderCluster(t)
	desired := model.NewDesiredState(*cluster)
	data, err := desired.Marshal()
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	if strings.Contains(string(data), "HELIOS305-ENV-7f3a91") {
		t.Fatal("desired state persisted sensitive value")
	}
	restored, err := model.UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("unmarshal desired: %v", err)
	}
	if err := validateDesiredSnapshot(restored); err != nil {
		t.Fatalf("validate desired: %v", err)
	}

	snapshot := model.NewLeaderConfigSnapshot(restored.ToHCluster(), restored.Revision)
	configData, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal config snapshot: %v", err)
	}
	assertLeaderNoSecret(t, string(configData), "HELIOS305-ENV-7f3a91")
	configRestored, err := model.UnmarshalLeaderConfigSnapshot(configData)
	if err != nil {
		t.Fatalf("unmarshal config snapshot: %v", err)
	}
	if err := configRestored.Validate("prod"); err != nil {
		t.Fatalf("validate config snapshot: %v", err)
	}
	rebuilt := configRestored.Cluster
	rebuilt.Secrets = append([]model.SecretDeclaration(nil), configRestored.Secrets...)
	rebuilt.SecretRefs = map[string]model.ServiceSecretRefs{}
	for name, refs := range configRestored.SecretRefs {
		rebuilt.SecretRefs[name] = refs
	}
	if model.ConfigRevision(rebuilt) != desired.Revision {
		t.Fatal("restored leader config revision does not match desired")
	}
	if rebuilt.Services[0].SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("restored env ref missing")
	}
	if rebuilt.Services[0].Build.SecretBuildArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("restored build ref missing")
	}
}