package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
)

func helios305CoreDesired(t *testing.T, sentinel string) *model.DesiredState {
	t.Helper()
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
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
	return model.NewDesiredState(*cluster)
}

func assertCore305SnapshotMetadata(t *testing.T, snapshot *model.LeaderConfigSnapshot, sentinel string) {
	t.Helper()
	if snapshot == nil {
		t.Fatal("missing leader config snapshot")
	}
	if len(snapshot.Secrets) != 1 || snapshot.Secrets[0].Name != "db" {
		t.Fatalf("snapshot declarations = %#v", snapshot.Secrets)
	}
	if snapshot.SecretRefs["api"].Environment["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("snapshot env refs = %#v", snapshot.SecretRefs)
	}
	if snapshot.SecretRefs["api"].BuildArgs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("snapshot build refs = %#v", snapshot.SecretRefs)
	}
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	serialized := string(data)
	assertCoreNoSecret(t, serialized, sentinel)
	if !strings.Contains(serialized, `"secrets"`) || !strings.Contains(serialized, `"secret_refs"`) {
		t.Fatalf("snapshot omitted explicit metadata: %s", serialized)
	}
	for _, form := range []string{
		"HELIOS305-ENV-7f3a91",
		"SEVMSLDMzMDVFTlYtN2YzYTkx",
		"SEVMSLDMzMDVFTlYtN2YzYTkx",
		"HELIOS305%2DENV%2D7f3a91",
	} {
		if form != "" && strings.Contains(serialized, form) {
			t.Fatalf("snapshot contains encoded sentinel %q", form)
		}
	}
}

func TestCorePersistLeaderConfigSnapshotForDesiredKeepsSecretMetadata(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	desired := helios305CoreDesired(t, sentinel)
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)

	if err := svc.PersistLeaderConfigSnapshotForDesired(desired); err != nil {
		t.Fatalf("PersistLeaderConfigSnapshotForDesired: %v", err)
	}
	assertCore305SnapshotMetadata(t, store.config, sentinel)
	if len(svc.conf.Secrets) != 1 || svc.conf.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatalf("in-memory config lost metadata: %#v %#v", svc.conf.Secrets, svc.conf.SecretRefs)
	}
	if model.ConfigRevision(*svc.conf) != desired.Revision {
		t.Fatal("in-memory config revision does not match desired")
	}
}

func TestCorePersistLeaderConfigHandoffKeepsSecretMetadata(t *testing.T) {
	const sentinel = "HELIOS305-BUILD-9c4e28"
	desired := helios305CoreDesired(t, sentinel)
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)

	if err := svc.PersistLeaderConfigHandoff(desired, store); err != nil {
		t.Fatalf("PersistLeaderConfigHandoff: %v", err)
	}
	assertCore305SnapshotMetadata(t, store.config, sentinel)
	if svc.conf.Secrets[0].Namespace != "apps" {
		t.Fatal("handoff config lost declarations")
	}
}

func TestCoreSetLeaderConfigForDesiredKeepsSecretMetadataWithoutSharing(t *testing.T) {
	desired := helios305CoreDesired(t, "HELIOS305-MAP-2d71f4")
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)
	svc.setLeaderConfigForDesired(desired)

	svc.conf.Secrets[0].Fields[0] = "changed"
	svc.conf.SecretRefs["api"].Environment["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	svc.conf.Services[0].SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Secrets[0].Fields[0] != "value" {
		t.Fatal("handoff shared declaration fields with desired")
	}
	if desired.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatal("handoff shared aggregate refs with desired")
	}
	if desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("handoff shared service refs with desired")
	}
}

func TestMergeRuntimeConfigRestoresSecretMetadataFromDesired(t *testing.T) {
	desired := helios305CoreDesired(t, "HELIOS305-ENV-7f3a91")
	stored := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:  "api",
			Image: "example/api:1",
			Environment: map[string]string{
				"DB_PASSWORD": "[REDACTED]",
			},
		}},
	}
	effective := mergeRuntimeConfig(stored, desired)
	if len(effective.Secrets) != 1 || effective.Secrets[0].Name != "db" {
		t.Fatalf("merged declarations = %#v", effective.Secrets)
	}
	if effective.SecretRefs["api"].BuildArgs["BUILD_TOKEN"].Name != "db" {
		t.Fatalf("merged aggregate refs = %#v", effective.SecretRefs)
	}
	svc := effective.Services[0]
	if svc.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatalf("merged service env refs = %#v", svc.SecretEnvRefs)
	}
	if svc.Build == nil || svc.Build.SecretBuildArgRefs["BUILD_TOKEN"].Name != "db" {
		t.Fatalf("merged service build refs = %#v", svc.SecretBuildArgRefs)
	}
	if model.ConfigRevision(effective) != desired.Revision {
		t.Fatal("merged config revision does not match desired")
	}
	data, err := json.Marshal(effective)
	if err != nil {
		t.Fatalf("marshal merged config: %v", err)
	}
	assertCoreNoSecret(t, string(data), "HELIOS305-ENV-7f3a91")
}