package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLeaderConfigSnapshotRedactsSensitiveEnvironmentValues(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:  "api",
			Image: "nginx:1.27",
			Environment: map[string]string{
				"LOG_LEVEL":               "info",
				"API_TOKEN":               "literal-token-value",
				"DB_PASSWORD":             "literal-password",
				"VAULT_DEV_ROOT_TOKEN_ID": "literal-root-token",
				"VAULT_REFERENCE":         "vault:secret/data/db#password",
			},
		}},
	}

	snapshot := NewLeaderConfigSnapshot(cluster)
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	serialized := string(data)

	for _, secret := range []string{
		"literal-token-value",
		"literal-password",
		"literal-root-token",
	} {
		if strings.Contains(serialized, secret) {
			t.Fatalf("snapshot persisted literal secret %q: %s", secret, serialized)
		}
	}
	if !strings.Contains(serialized, `"LOG_LEVEL":"`+redactedEnvValue+`"`) {
		t.Fatalf("snapshot did not redact literal environment value: %s", serialized)
	}
	if !strings.Contains(serialized, `"API_TOKEN":"`+redactedEnvValue+`"`) {
		t.Fatalf("snapshot did not redact sensitive environment key: %s", serialized)
	}
	if !strings.Contains(serialized, "vault:secret/data/db#password") {
		t.Fatalf("snapshot lost secret reference: %s", serialized)
	}
	if cluster.Services[0].Environment["API_TOKEN"] != "literal-token-value" {
		t.Fatal("snapshot construction must not mutate the source cluster")
	}

	if err := snapshot.Validate("prod"); err != nil {
		t.Fatalf("redacted snapshot must remain valid: %v", err)
	}
}

func TestLeaderConfigSnapshotNamedReferenceRoundTripValidates(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Secrets: []SecretDeclaration{{
			Name:      "db",
			Namespace: "apps",
			Fields:    []string{"password"},
			Ref:       SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []HService{{
			Name:  "api",
			Image: "nginx:1.27",
			Environment: map[string]string{
				"DB_PASSWORD": "secret.db.password",
				"PUBLIC":      "ok",
			},
			SecretEnvRefs: map[string]SecretRef{
				"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
		}},
	}

	snapshot := NewLeaderConfigSnapshot(cluster)
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	restored, err := UnmarshalLeaderConfigSnapshot(data)
	if err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if err := restored.Validate("prod"); err != nil {
		t.Fatalf("restored named-reference snapshot must validate: %v", err)
	}
	assertModelNoSecret(t, string(data), modelSecretSentinel)
}

func TestLeaderConfigSnapshotNamedReferenceRestoresRefs(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Secrets: []SecretDeclaration{{
			Name:      "db",
			Namespace: "apps",
			Fields:    []string{"password"},
			Ref:       SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []HService{{
			Name:  "api",
			Image: "nginx:1.27",
			Environment: map[string]string{
				"DB_PASSWORD": "secret.db.password",
			},
			SecretEnvRefs: map[string]SecretRef{
				"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
		}},
	}

	data, err := NewLeaderConfigSnapshot(cluster).Marshal()
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	restored, err := UnmarshalLeaderConfigSnapshot(data)
	if err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	ref, ok := restored.Cluster.Services[0].SecretEnvRefs["DB_PASSWORD"]
	if !ok {
		t.Fatal("restored snapshot lost structured secret reference")
	}
	if ref.CanonicalIdentity() != "apps/db/default/password" {
		t.Fatalf("restored ref = %#v", ref)
	}
}

func TestLeaderConfigSnapshotNamedRefsPersistDeclarationsAndBindings(t *testing.T) {
	cluster := helios305NamedCluster()
	cluster.Services[0].Environment["PUBLIC"] = "ok"
	snapshot := NewLeaderConfigSnapshot(cluster)
	if snapshot.SchemaVersion != 2 {
		t.Fatalf("schema = %d, want 2", snapshot.SchemaVersion)
	}
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	serialized := string(data)
	if !strings.Contains(serialized, `"secrets"`) || !strings.Contains(serialized, `"secret_refs"`) {
		t.Fatalf("snapshot omitted explicit secret metadata: %s", serialized)
	}
	assertNoModelSentinel(t, serialized, modelStringSentinel, modelMapSentinel)
	if !strings.Contains(serialized, "secret.db.password") || !strings.Contains(serialized, "secret.db.token") {
		t.Fatalf("snapshot lost structured references: %s", serialized)
	}
	restored, err := UnmarshalLeaderConfigSnapshot(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if restored.Revision != snapshot.Revision {
		t.Fatal("revision changed during round trip")
	}
	if err := restored.Validate("prod"); err != nil {
		t.Fatalf("validate restored: %v", err)
	}
	rebuilt := restored.Cluster
	rebuilt.Secrets = cloneSecretDeclarations(restored.Secrets)
	rebuilt.SecretRefs = cloneServiceSecretRefsMap(restored.SecretRefs)
	if ConfigRevision(rebuilt) != ConfigRevision(cluster) {
		t.Fatal("restored cluster revision does not match original")
	}
}

func TestLeaderConfigSnapshotRejectsNamedRefsInLegacySchema(t *testing.T) {
	cluster := helios305NamedCluster()
	snapshot := NewLeaderConfigSnapshot(cluster)
	snapshot.SchemaVersion = 1
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("marshal accepted named refs in schema 1")
	}

	data, err := NewLeaderConfigSnapshot(cluster).Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["schema_version"] = 1
	downgraded, _ := json.Marshal(raw)
	if _, err := UnmarshalLeaderConfigSnapshot(downgraded); err == nil {
		t.Fatal("unmarshal accepted named refs in schema 1")
	}
}

func TestLeaderConfigSnapshotDirectConstructionCannotBypassValidation(t *testing.T) {
	snapshot := NewLeaderConfigSnapshot(helios305NamedCluster())
	snapshot.Cluster.Services[0].Environment["DB_PASSWORD"] = modelSecretSentinel
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("direct struct construction bypassed ref/value validation")
	} else {
		assertModelNoSecret(t, err.Error(), modelSecretSentinel)
	}
}

func TestLeaderConfigSnapshotDeepCopiesMetadata(t *testing.T) {
	cluster := helios305NamedCluster()
	snapshot := NewLeaderConfigSnapshot(cluster)
	snapshot.Secrets[0].Fields[0] = "changed"
	snapshot.SecretRefs["api"].Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	snapshot.Cluster.Services[0].SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if cluster.Secrets[0].Fields[0] != "password" {
		t.Fatal("snapshot construction shared declaration fields")
	}
	if cluster.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatal("snapshot construction shared aggregate refs")
	}
	if cluster.Services[0].SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("snapshot construction shared service refs")
	}
}
