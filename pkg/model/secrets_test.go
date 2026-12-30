package model

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/eval"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/zclconf/go-cty/cty"
)

const (
	modelStringSentinel   = "HELIOS304-MODEL-STRING-2d71f4a9"
	modelMapSentinel      = "HELIOS304-MODEL-MAP-9c4e28b7"
	modelOverrideSentinel = "HELIOS304-MODEL-OVERRIDE-6a19d3f2"
)

func TestSecretParseManifestAndClusterPathsAgree(t *testing.T) {
	manifest := `
variable "db_credentials" {
  sensitive = true
  default   = { username = "user", password = "` + modelMapSentinel + `" }
}

cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.db_credentials
    fields    = ["username", "password"]
  }

  service "api" {
    environment = {
      DB_USER = secret.db.username
      DB_PASS = secret.db.password
    }
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        DB_PASS = secret.db.password
      }
    }
  }
}
`
	m, err := ParseManifest(manifest)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(m.Clusters) != 1 {
		t.Fatalf("clusters = %d", len(m.Clusters))
	}
	cluster := m.Clusters[0]
	if len(cluster.Secrets) != 1 {
		t.Fatalf("secrets = %#v", cluster.Secrets)
	}
	decl := cluster.Secrets[0]
	if decl.Namespace != "apps" || decl.Name != "db" || !decl.HasValue || !decl.ValueSupplied {
		t.Fatalf("declaration = %#v", decl)
	}
	if strings.Join(decl.Fields, ",") != "password,username" {
		t.Fatalf("fields = %#v", decl.Fields)
	}
	if got := cluster.SecretRefs["api"].Environment["DB_USER"]; got.CanonicalIdentity() != "apps/db/default/username" {
		t.Fatalf("DB_USER ref = %#v", got)
	}
	if got := cluster.SecretRefs["api"].BuildArgs["DB_PASS"]; got.CanonicalIdentity() != "apps/db/default/password" {
		t.Fatalf("DB_PASS ref = %#v", got)
	}
	if cluster.Services[0].Environment["DB_USER"] != "secret.db.username" {
		t.Fatalf("env = %#v", cluster.Services[0].Environment)
	}
	if cluster.Services[0].Build.Args["DB_PASS"] != "secret.db.password" {
		t.Fatalf("args = %#v", cluster.Services[0].Build.Args)
	}

	direct, err := ParseClusterConfig(manifest)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	if direct.Name != "prod" || len(direct.Secrets) != 1 {
		t.Fatalf("direct cluster = %#v", direct)
	}
	if direct.SecretRefs["api"].Environment["DB_PASS"].CanonicalIdentity() != "apps/db/default/password" {
		t.Fatalf("direct refs = %#v", direct.SecretRefs)
	}
}

func TestSecretReadClusterConfigFileMatchesParse(t *testing.T) {
	src := `
variable "token" {
  sensitive = true
  default   = "` + modelStringSentinel + `"
}

cluster "prod" {
  secret "npm" {
    field = "token"
    value = var.token
  }
  service "api" {
    image = "example/api:1"
    environment = { NPM_TOKEN = secret.npm.token }
  }
}
`
	path := t.TempDir() + "/config.hcl"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cluster, err := ReadClusterConfigFile(path)
	if err != nil {
		t.Fatalf("ReadClusterConfigFile: %v", err)
	}
	if len(cluster.Secrets) != 1 || cluster.Secrets[0].Name != "npm" {
		t.Fatalf("secrets = %#v", cluster.Secrets)
	}
	if got := cluster.SecretRefs["api"].Environment["NPM_TOKEN"]; got.CanonicalIdentity() != "default/npm/default/token" {
		t.Fatalf("ref = %#v", got)
	}
}

func TestSecretParsePathsRejectSensitiveDirectUse(t *testing.T) {
	cases := []struct {
		name string
		hcl  string
	}{
		{"ordinary env", `
variable "credentials" { sensitive = true default = "` + modelStringSentinel + `" }
cluster "prod" {
  secret "db" { value = var.credentials }
  service "api" { image = "x" environment = { TOKEN = var.credentials } }
}
`},
		{"local", `
variable "credentials" { sensitive = true default = "` + modelStringSentinel + `" }
locals { leaked = var.credentials }
cluster "prod" { secret "db" { value = var.credentials } }
`},
		{"object body", `
variable "credentials" { sensitive = true default = "` + modelStringSentinel + `" }
object "cfg" { body = var.credentials }
cluster "prod" { secret "db" { value = var.credentials } }
`},
		{"literal secret value", `
cluster "prod" { secret "db" { value = "` + modelStringSentinel + `" } }
`},
		{"nonsensitive variable", `
variable "credentials" { default = "` + modelStringSentinel + `" }
cluster "prod" { secret "db" { value = var.credentials } }
`},
		{"disallowed sink", `
variable "credentials" { sensitive = true default = "x" }
cluster "prod" {
  secret "db" { value = var.credentials }
  service "api" { image = secret.db.value }
}
`},
		{"unknown field", `
variable "credentials" { sensitive = true default = "x" }
cluster "prod" {
  secret "db" { value = var.credentials }
  service "api" { image = "x" environment = { TOKEN = secret.db.missing } }
}
`},
		{"cross cluster", `
cluster "prod" {
  secret "db" { fields = ["value"] }
  service "api" { image = "x" environment = { TOKEN = cluster.other.secret.db.value } }
}
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest(tc.hcl)
			if err == nil {
				t.Fatal("expected error")
			}
			assertNoModelSentinel(t, err.Error(), modelStringSentinel, modelMapSentinel)
		})
	}
}

func TestSecretSensitiveInputsAreEphemeral(t *testing.T) {
	manifest := `
variable "db_credentials" {
  sensitive = true
  default   = { username = "user", password = "` + modelMapSentinel + `" }
}
cluster "prod" {
  secret "db" {
    value  = var.db_credentials
    fields = ["username", "password"]
  }
  service "api" {
    image = "example/api:1"
    environment = { DB_PASS = secret.db.password }
  }
}
`
	m, err := ParseManifest(manifest)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	cluster := m.Clusters[0]
	for _, surface := range []struct {
		name string
		data string
	}{
		{"cluster JSON", mustJSON(t, cluster)},
		{"declaration JSON", mustJSON(t, cluster.Secrets)},
		{"revision", ConfigRevision(cluster)},
		{"leader snapshot", string(mustSnapshot(t, cluster))},
		{"desired state", string(mustDesired(t, cluster))},
	} {
		t.Run(surface.name, func(t *testing.T) {
			assertNoModelSentinel(t, surface.data, modelMapSentinel)
		})
	}
}

func TestSecretReferenceOnlyValidOffline(t *testing.T) {
	cluster, err := ParseClusterConfig(`
cluster "prod" {
  secret "existing" {
    namespace = "shared"
    fields    = ["username", "password"]
  }
  service "api" {
    image = "x"
    environment = {
      USER = secret.existing.username
      PASS = secret.existing.password
    }
  }
}
`)
	if err != nil {
		t.Fatalf("reference-only must be valid offline: %v", err)
	}
	if len(cluster.Secrets) != 1 || cluster.Secrets[0].HasValue {
		t.Fatalf("declaration = %#v", cluster.Secrets)
	}
	if got := cluster.SecretRefs["api"].Environment["PASS"]; got.CanonicalIdentity() != "shared/existing/default/password" {
		t.Fatalf("ref = %#v", got)
	}
}

func TestSecretForEachDeterministicMetadata(t *testing.T) {
	cluster, err := ParseClusterConfig(`
variable "specs" {
  default = {
    beta  = "b"
    alpha = "a"
  }
}
variable "tokens" {
  sensitive = true
  default = {
    alpha = "` + modelMapSentinel + `-alpha"
    beta  = "` + modelMapSentinel + `-beta"
  }
}
cluster "prod" {
  secret "tenant" {
    for_each = var.specs
    namespace = "apps"
    field = "token"
    value = var.tokens[each.key]
  }
  service "api" {
    image = "x"
    environment = {
      A = secret.tenant["alpha"].token
      B = secret.tenant["beta"].token
    }
  }
}
`)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	if len(cluster.Secrets) != 2 {
		t.Fatalf("declarations = %#v", cluster.Secrets)
	}
	if cluster.Secrets[0].Name != "tenant-alpha" || cluster.Secrets[1].Name != "tenant-beta" {
		t.Fatalf("order = %#v", cluster.Secrets)
	}
	if got := cluster.SecretRefs["api"].Environment["B"]; got.CanonicalIdentity() != "apps/tenant/beta/token" {
		t.Fatalf("ref = %#v", got)
	}
}

func TestSecretOverridePrecedence(t *testing.T) {
	cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "default-unused"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  service "api" { image = "x" }
}
`, map[string]cty.Value{"credentials": cty.StringVal(modelOverrideSentinel)})
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	if len(cluster.Secrets) != 1 || !cluster.Secrets[0].HasValue {
		t.Fatalf("declarations = %#v", cluster.Secrets)
	}
}

func TestLegacyVaultReferenceAndWarningCompatibility(t *testing.T) {
	cluster, err := ParseClusterConfig(`
cluster "prod" {
  secret "db" { fields = ["password"] }
  service "api" {
    image = "x"
    environment = {
      LEGACY = "vault:secret/data/helios/prod/db#password"
      NAMED  = secret.db.password
    }
  }
}
`)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	if cluster.Services[0].Environment["LEGACY"] != "vault:secret/data/helios/prod/db#password" {
		t.Fatalf("legacy reference changed: %#v", cluster.Services[0].Environment)
	}
	if cluster.Services[0].Environment["NAMED"] != "secret.db.password" {
		t.Fatalf("named reference changed: %#v", cluster.Services[0].Environment)
	}
	if len(cluster.SecretWarnings) != 1 {
		t.Fatalf("warnings = %#v", cluster.SecretWarnings)
	}
	warning := cluster.SecretWarnings[0]
	if warning.Code != "legacy_secret_reference" || warning.Filename == "" || warning.Line == 0 || warning.Column == 0 {
		t.Fatalf("warning = %#v", warning)
	}
	if strings.Contains(warning.Message, "secret/data") {
		t.Fatalf("warning leaked expression or path: %#v", warning)
	}
}

func TestLegacySameCanonicalPathIsAmbiguous(t *testing.T) {
	_, err := ParseClusterConfig(`
cluster "prod" {
  secret "db" {
    namespace = "apps"
    fields = ["password"]
  }
  service "api" {
    image = "x"
    environment = {
      LEGACY = "vault:helios/default/` + ClusterID("prod") + `/apps/db#password"
    }
  }
}
`)
	if err == nil || !strings.Contains(err.Error(), "ambiguous_secret_ownership") {
		t.Fatalf("expected ambiguous_secret_ownership, got %v", err)
	}
}

func TestSecretLiteralStringIsNotReference(t *testing.T) {
	cluster, err := ParseClusterConfig(`
cluster "prod" {
  service "api" {
    image = "x"
    environment = {
      A = "secret.db.value"
      B = "vault:secret/data/db#password"
      C = "[REDACTED]"
    }
  }
}
`)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	env := cluster.Services[0].Environment
	if env["A"] != "secret.db.value" || env["B"] != "vault:secret/data/db#password" || env["C"] != "[REDACTED]" {
		t.Fatalf("plain strings changed: %#v", env)
	}
}

func TestSecretInvalidDeclarationNamesAndFields(t *testing.T) {
	cases := []string{
		`cluster "prod" { secret "Bad" { fields = ["value"] } }`,
		`cluster "prod" { secret "ok" { namespace = "../bad" fields = ["value"] } }`,
		`cluster "prod" { secret "ok" { namespace = upper("x") fields = ["value"] } }`,
		`cluster "prod" { secret "ok" { field = "bad/field" } }`,
		`cluster "prod" { secret "ok" { fields = ["value", "value"] } }`,
		`cluster "prod" { secret "ok" {} }`,
		`cluster "prod" { secret "ok" { fields = [] } }`,
		`cluster "prod" { secret "same" { fields = ["value"] } secret "same" { fields = ["value"] } }`,
		`cluster "prod" { secret "ok" { fields = ["value"] unknown = true } }`,
		`cluster "prod" { secret "ok" { field = "a" fields = ["a"] } }`,
	}
	for _, src := range cases {
		if _, err := ParseClusterConfig(src); err == nil {
			t.Fatalf("expected error for %q", src)
		} else {
			assertNoModelSentinel(t, err.Error(), modelStringSentinel, modelMapSentinel)
		}
	}
}

func TestSecretSnapshotValidateDoesNotRequireSensitiveInputs(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:  "api",
			Image: "x",
			Environment: map[string]string{
				"DB_PASSWORD": "literal",
				"DB_REF":      "vault:secret/data/db#password",
			},
		}},
	}
	snapshot := NewLeaderConfigSnapshot(cluster)
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertNoModelSentinel(t, string(data), "literal")
}

func TestSecretEvalResultJSONHasNoEphemeralPayload(t *testing.T) {
	result, err := eval.BuildEvalContextStructured([]byte(`
variable "credentials" {
  sensitive = true
  default   = "`+modelStringSentinel+`"
}
cluster "prod" {
  secret "db" { value = var.credentials }
}
`), "test.hcl")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertNoModelSentinel(t, string(data), modelStringSentinel)
	if len(result.SecretInputs) != 1 {
		t.Fatalf("ephemeral inputs missing: %#v", result.SecretInputs)
	}
}

func TestSecretAmbiguousOwnershipNormalizesKVv2MountDataPrefix(t *testing.T) {
	clusterID := ClusterID("prod")
	cases := []struct {
		name      string
		namespace string
		path      string
	}{
		{
			name:      "mount and data prefix",
			namespace: "apps",
			path:      "secret/data/helios/default/" + clusterID + "/apps/db",
		},
		{
			name:      "mountless namespace data",
			namespace: "data",
			path:      "helios/default/" + clusterID + "/data/db",
		},
		{
			name:      "namespace data behind mount and data prefix",
			namespace: "data",
			path:      "secret/data/helios/default/" + clusterID + "/data/db",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseClusterConfig(`
cluster "prod" {
  secret "db" {
    namespace = "` + tc.namespace + `"
    fields    = ["password"]
  }
  service "api" {
    image = "x"
    environment = {
      LEGACY = "vault:` + tc.path + `#password"
    }
  }
}
`)
			if err == nil || !strings.Contains(err.Error(), "ambiguous_secret_ownership") {
				t.Fatalf("expected ambiguous_secret_ownership, got %v", err)
			}
		})
	}
}

func TestLegacyPathWithEmbeddedCanonicalRootIsNotAmbiguous(t *testing.T) {
	path := "secret/data/foo/data/helios/default/" + ClusterID("prod") + "/apps/db"
	_, err := ParseClusterConfig(`
cluster "prod" {
  secret "db" {
    namespace = "apps"
    fields    = ["password"]
  }
  service "api" {
    image = "x"
    environment = {
      LEGACY = "vault:` + path + `#password"
    }
  }
}
`)
	if err != nil {
		t.Fatalf("legacy path with embedded canonical-looking directory must not be rewritten: %v", err)
	}
}

func TestSecretSyntaxRejectedOutsideClusterScope(t *testing.T) {
	leader := `
name  = "leader"
host  = "127.0.0.1"
port  = 2222
secret "db" {
  fields = ["value"]
}
vault_token = secret.db.value
`
	if _, err := ParseLeaderConfig(leader); err == nil {
		t.Fatal("leader config accepted cluster-scoped secret syntax")
	}

	worker := `
name        = "worker"
project_dir = "secret.db.value"
secret "db" {
  fields = ["value"]
}
`
	if _, err := ParseWorkerConfig(worker); err == nil {
		t.Fatal("worker config accepted cluster-scoped secret syntax")
	}

	manifest := `
secret "orphan" {
  fields = ["value"]
}
`
	if _, err := ParseManifest(manifest); err == nil {
		t.Fatal("manifest accepted secret declaration with no cluster")
	}
}

func TestDynamicSecretEnvReferenceWithEachBinds(t *testing.T) {
	cluster, err := ParseClusterConfig(`
variable "names" {
  default = ["api"]
}
cluster "prod" {
  secret "db" {
    fields = ["value"]
  }
  dynamic "service" {
    for_each = var.names
    labels   = [each.value]
    content {
      image = "nginx"
      environment = {
        NAME  = each.value
        TOKEN = secret.db.value
      }
    }
  }
}
`)
	if err != nil {
		t.Fatalf("dynamic env secret reference with each must bind: %v", err)
	}
	if len(cluster.Services) != 1 {
		t.Fatalf("services = %#v", cluster.Services)
	}
	refs := cluster.Services[0].SecretEnvRefs
	if got := refs["TOKEN"].CanonicalIdentity(); got != "default/db/default/value" {
		t.Fatalf("dynamic structured ref = %q", got)
	}
}

func TestDynamicSecretEnvReferenceWithEachIndexBinds(t *testing.T) {
	cluster, err := ParseClusterConfig(`
variable "tenants" {
  default = { alpha = "a", beta = "b" }
}
cluster "prod" {
  secret "tenant" {
    for_each = var.tenants
    fields    = ["token"]
  }
  dynamic "service" {
    for_each = var.tenants
    labels   = [each.key]
    content {
      image = "nginx"
      environment = {
        TOKEN = secret.tenant[each.key].token
      }
    }
  }
}
`)
	if err != nil {
		t.Fatalf("dynamic each.key secret reference must bind: %v", err)
	}
	for _, service := range cluster.Services {
		ref, ok := service.SecretEnvRefs["TOKEN"]
		if !ok {
			t.Fatalf("service %q lost structured reference", service.Name)
		}
		if ref.Name != "tenant" || ref.Instance != service.Name || ref.Field != "token" {
			t.Fatalf("service %q ref = %#v", service.Name, ref)
		}
	}
}

func TestSecretRevisionBindsReferenceIdentity(t *testing.T) {
	parse := func(t *testing.T, ref string) *HCluster {
		t.Helper()
		cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + modelStringSentinel + `"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  secret "other" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    image = "x"
    environment = {
      DB_PASSWORD = ` + ref + `
    }
  }
}
`)
		if err != nil {
			t.Fatalf("parse %s: %v", ref, err)
		}
		return cluster
	}

	baseline := parse(t, "secret.db.value")
	other := parse(t, "secret.other.value")
	if ConfigRevision(*baseline) == ConfigRevision(*other) {
		t.Fatal("config revision did not change with secret reference identity")
	}
	if NewDesiredState(*baseline).Revision == NewDesiredState(*other).Revision {
		t.Fatal("desired revision did not change with secret reference identity")
	}
}

func TestSecretRevisionBindsDeclarationFieldSetAndNamespace(t *testing.T) {
	parse := func(t *testing.T, namespace, field string) *HCluster {
		t.Helper()
		cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + modelStringSentinel + `"
}
cluster "prod" {
  secret "db" {
    namespace = "` + namespace + `"
    field     = "` + field + `"
    value     = var.credentials
  }
  service "api" {
    image = "x"
    environment = {
      DB_PASSWORD = secret.db.` + field + `
    }
  }
}
`)
		if err != nil {
			t.Fatalf("parse %s/%s: %v", namespace, field, err)
		}
		return cluster
	}

	baseline := parse(t, "apps", "value")
	if ConfigRevision(*baseline) == ConfigRevision(*parse(t, "other", "value")) {
		t.Fatal("declaration namespace change did not alter revision")
	}
	if ConfigRevision(*baseline) == ConfigRevision(*parse(t, "apps", "token")) {
		t.Fatal("declaration field change did not alter revision")
	}
}

func helios305Declaration() SecretDeclaration {
	return SecretDeclaration{
		Name:          "db",
		Namespace:     "apps",
		Fields:        []string{"password", "token"},
		HasValue:      true,
		ValueSupplied: true,
		Key:           "db",
		Ref:           SecretRef{Namespace: "apps", Name: "db", Field: "value"},
		References: []SecretRef{
			{Namespace: "apps", Name: "db", Field: "password"},
			{Namespace: "apps", Name: "db", Field: "token"},
		},
	}
}

func helios305NamedCluster() HCluster {
	return HCluster{
		Name:    "prod",
		Secrets: []SecretDeclaration{helios305Declaration()},
		Services: []HService{{
			Name: "api",
			Environment: map[string]string{
				"DB_PASSWORD": "secret.db.password",
			},
			SecretEnvRefs: map[string]SecretRef{
				"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
			SecretBuildArgRefs: map[string]SecretRef{
				"BUILD_TOKEN": {Namespace: "apps", Name: "db", Field: "token"},
			},
			Build: &Build{
				Context:    ".",
				Dockerfile: "Dockerfile",
				Args:       map[string]string{"BUILD_TOKEN": "secret.db.token"},
				SecretBuildArgRefs: map[string]SecretRef{
					"BUILD_TOKEN": {Namespace: "apps", Name: "db", Field: "token"},
				},
			},
		}},
		SecretRefs: map[string]ServiceSecretRefs{
			"api": {
				Environment: map[string]SecretRef{
					"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
				},
				BuildArgs: map[string]SecretRef{
					"BUILD_TOKEN": {Namespace: "apps", Name: "db", Field: "token"},
				},
			},
		},
	}
}

func TestSecretPersistenceValidationRejectsMalformedReferences(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	cases := []struct {
		name   string
		mutate func(*HCluster)
	}{
		{"declaration name", func(c *HCluster) { c.Secrets[0].Name = "Bad" }},
		{"declaration namespace", func(c *HCluster) { c.Secrets[0].Namespace = "../bad" }},
		{"declaration field", func(c *HCluster) { c.Secrets[0].Fields[0] = "bad/field" }},
		{"ref references mismatch", func(c *HCluster) { c.Secrets[0].References[0].Name = "other" }},
		{"instance index mismatch", func(c *HCluster) {
			c.Secrets[0].Name = "tenant-alpha"
			c.Secrets[0].Key = "alpha"
			c.Secrets[0].Instance = "alpha"
			c.Secrets[0].Ref = SecretRef{Namespace: "apps", Name: "tenant", Instance: "alpha", Field: "token", InstanceIsIndex: true}
			c.Secrets[0].References = []SecretRef{{Namespace: "apps", Name: "tenant", Instance: "alpha", Field: "password", InstanceIsIndex: true}}
			c.Secrets[0].Fields = []string{"password"}
		}},
		{"undeclared service ref", func(c *HCluster) {
			ref := SecretRef{Namespace: "apps", Name: "missing", Field: "password"}
			c.Services[0].SecretEnvRefs["DB_PASSWORD"] = ref
			c.Services[0].Environment["DB_PASSWORD"] = ref.ReferenceName()
		}},
		{"ref map value mismatch", func(c *HCluster) {
			c.Services[0].Environment["DB_PASSWORD"] = "secret.db.token"
		}},
		{"literal under ref map", func(c *HCluster) {
			c.Services[0].Environment["DB_PASSWORD"] = sentinel
		}},
		{"direct marker", func(c *HCluster) {
			c.Services[0].Environment["DB_PASSWORD"] = secret.Marker
		}},
		{"malformed vault", func(c *HCluster) {
			c.Services[0].Environment["DB_PASSWORD"] = "vault:broken"
		}},
		{"malformed named", func(c *HCluster) {
			delete(c.Services[0].SecretEnvRefs, "DB_PASSWORD")
			c.Services[0].Environment["DB_PASSWORD"] = "secret.db.password"
		}},
		{"empty sensitive value", func(c *HCluster) {
			delete(c.Services[0].SecretEnvRefs, "DB_PASSWORD")
			c.Services[0].Environment["DB_PASSWORD"] = ""
		}},
		{"missing ref map string", func(c *HCluster) {
			delete(c.Services[0].Environment, "DB_PASSWORD")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cluster := helios305NamedCluster()
			tc.mutate(&cluster)
			_, err := NewDesiredState(cluster).Marshal()
			if err == nil {
				t.Fatal("expected validation failure")
			}
			assertNoModelSentinel(t, err.Error(), sentinel)
		})
	}
}

func TestSecretPersistenceRejectsNamedRefsInLegacySchema(t *testing.T) {
	cluster := helios305NamedCluster()
	desired := NewDesiredState(cluster)
	desired.SchemaVersion = 1
	if _, err := desired.Marshal(); err == nil {
		t.Fatal("marshal accepted named refs in schema 1")
	}

	data, err := NewDesiredState(cluster).Marshal()
	if err != nil {
		t.Fatalf("marshal schema 2: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["schema_version"] = 1
	downgraded, _ := json.Marshal(raw)
	if _, err := UnmarshalDesiredState(downgraded); err == nil {
		t.Fatal("unmarshal accepted named refs in schema 1")
	}
}

func TestSecretPersistenceRejectsUnknownRefJSON(t *testing.T) {
	raw := []byte(`{"schema_version":2,"cluster_id":"x","cluster_name":"prod","revision":"rev1","resources":[{"id":{"cluster":"prod","name":"api"},"provider":"docker","service":{"image":"x","environment":{"DB_PASSWORD":"secret.db.password"},"secret_env_refs":{"DB_PASSWORD":{}}}}]}`)
	if _, err := UnmarshalDesiredState(raw); err == nil {
		t.Fatal("unmarshal accepted an empty ref object")
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(data)
}

func mustSnapshot(t *testing.T, cluster HCluster) []byte {
	t.Helper()
	snapshot := NewLeaderConfigSnapshot(cluster)
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return data
}

func mustDesired(t *testing.T, cluster HCluster) []byte {
	t.Helper()
	data, err := NewDesiredState(cluster).Marshal()
	if err != nil {
		t.Fatalf("desired: %v", err)
	}
	return data
}

func assertNoModelSentinel(t *testing.T, text string, sentinels ...string) {
	t.Helper()
	forms := map[string]bool{}
	for _, sentinel := range sentinels {
		if sentinel == "" {
			continue
		}
		forms[sentinel] = true
		forms[base64.StdEncoding.EncodeToString([]byte(sentinel))] = true
		forms[base64.RawURLEncoding.EncodeToString([]byte(sentinel))] = true
		forms[url.QueryEscape(sentinel)] = true
		forms[url.PathEscape(sentinel)] = true
	}
	for form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Fatal("secret leaked")
		}
	}
}
