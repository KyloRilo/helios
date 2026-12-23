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
