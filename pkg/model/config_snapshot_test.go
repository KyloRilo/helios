package model

import (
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
