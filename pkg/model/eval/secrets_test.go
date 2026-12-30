package eval

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/zclconf/go-cty/cty"
)

const (
	evalStringSentinel   = "HELIOS304-SYNTHETIC-STRING-7f3a91c2"
	evalMapSentinel      = "HELIOS304-SYNTHETIC-MAP-41bd72e9"
	evalOverrideSentinel = "HELIOS304-SYNTHETIC-OVERRIDE-8c14aa51"
)

func buildSecretTestContext(t *testing.T, src string, overrides ...map[string]cty.Value) (*hcl.EvalContext, hcl.Body, *EvalResult, error) {
	t.Helper()
	result, err := BuildEvalContextStructured([]byte(src), "secret_test.hcl", overrides...)
	if result == nil {
		return nil, nil, nil, err
	}
	return result.Context, result.Remain, result, err
}

func decodeSecretTestBody(t *testing.T, ctx *hcl.EvalContext, body hcl.Body, target interface{}) error {
	t.Helper()
	diags := gohcl.DecodeBody(body, ctx, target)
	if diags.HasErrors() {
		return &hcl.Diagnostic{Severity: hcl.DiagError, Summary: diags.Error(), Detail: diags.Error()}
	}
	return nil
}

func secretValueCapsule(t *testing.T, value cty.Value) SecretRef {
	t.Helper()
	ref, err := SecretRefFromValue(value)
	if err != nil {
		t.Fatalf("expected secret reference, got %v (%v)", value, err)
	}
	return ref
}

func TestSecretNamespaceCapsuleIsolation(t *testing.T) {
	src := `
variable "db_password" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}

secret "db" {
  value = var.db_password
}

direct       = secret.db.value
string_form  = "secret.db.value"
vault_form   = "vault:secret/data/db#password"
marker_form  = "[REDACTED]"
object_form  = { ref = "secret.db.value" }
`
	ctx, body, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("build context: %v", err)
	}

	var out struct {
		Direct     cty.Value         `hcl:"direct"`
		StringForm string            `hcl:"string_form"`
		VaultForm  string            `hcl:"vault_form"`
		MarkerForm string            `hcl:"marker_form"`
		ObjectForm map[string]string `hcl:"object_form"`
		Clusters   []struct {
			Name string `hcl:"name,label"`
		} `hcl:"cluster,block"`
	}
	if err := decodeSecretTestBody(t, ctx, body, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	ref := secretValueCapsule(t, out.Direct)
	if ref.CanonicalIdentity() != "default/db/default/value" {
		t.Fatalf("unexpected identity %q", ref.CanonicalIdentity())
	}
	if !strings.Contains(out.Direct.GoString(), "secret") {
		t.Fatalf("capsule did not expose diagnostic identity: %s", out.Direct.GoString())
	}
	if out.Direct.Type() == cty.String {
		t.Fatal("capsule collapsed to a plain string")
	}
	for name, value := range map[string]string{
		"string": out.StringForm,
		"vault":  out.VaultForm,
		"marker": out.MarkerForm,
		"object": out.ObjectForm["ref"],
	} {
		if _, err := SecretRefFromValue(cty.StringVal(value)); err == nil {
			t.Fatalf("%s literal became a secret reference", name)
		}
	}
	if len(result.SecretInputs) != 1 {
		t.Fatalf("expected one sensitive input, got %d", len(result.SecretInputs))
	}
	input := result.SecretInputs[result.SecretKeyFor("default", "db", "")]
	if input == nil || input.String == nil || *input.String != evalStringSentinel {
		t.Fatalf("string sensitive input not isolated: %#v", input)
	}
	if input.Field != "value" {
		t.Fatalf("default field = %q", input.Field)
	}
}

func TestSecretValueExpressionRejections(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"literal", `value = "` + evalStringSentinel + `"`},
		{"template", `value = "prefix-${var.credentials}"`},
		{"concat", `value = var.credentials + "suffix"`},
		{"function", `value = upper(var.credentials)`},
		{"local", `value = local.credentials`},
		{"object", `value = { token = var.credentials }`},
		{"tuple", `value = [var.credentials]`},
		{"conditional", `value = var.credentials == "" ? var.credentials : var.credentials`},
		{"nonsensitive", `value = var.public`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}
variable "public" {
  default = "public-value"
}
locals { credentials = var.public }
cluster "prod" {
  secret "db" {
    ` + tc.body + `
  }
}
`
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected invalid secret value expression")
			}
			if strings.Contains(err.Error(), evalStringSentinel) {
				t.Fatalf("error leaked sensitive value: %v", err)
			}
		})
	}
}

func TestSecretValueShapes(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		fields  string
		wantErr bool
	}{
		{"string", `"` + evalStringSentinel + `"`, "", false},
		{"map", `{username = "user", password = "` + evalMapSentinel + `"}`, `fields = ["username", "password"]`, false},
		{"empty string", `""`, "", true},
		{"empty map", `{}`, "", true},
		{"number", `42`, "", true},
		{"bool", `true`, "", true},
		{"null", `null`, "", true},
		{"list", `["a", "b"]`, `fields = ["a"]`, true},
		{"tuple", `["a", 1]`, `fields = ["a"]`, true},
		{"set", `toset(["a"])`, "", true},
		{"object", `{a = {b = "c"}}`, `fields = ["a"]`, true},
		{"empty member", `{a = ""}`, `fields = ["a"]`, true},
		{"field mismatch", `{a = "x", b = "y"}`, `fields = ["a"]`, true},
		{"field and fields", `"x"`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			extra := tc.fields
			if tc.name == "field and fields" {
				extra = "field = \"a\"\n    fields = [\"a\"]"
			}
			src := `
variable "credentials" {
  sensitive = true
  default   = ` + tc.value + `
}
cluster "prod" {
  secret "db" {
    value = var.credentials
    ` + extra + `
  }
}
`
			_, _, _, err := buildSecretTestContext(t, src)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected shape/validation error")
				}
				if strings.Contains(err.Error(), evalMapSentinel) {
					t.Fatalf("error leaked value: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestSensitiveVariableDirectUseRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"local", `locals { leaked = var.credentials }`},
		{"object source", `object "cfg" { source = var.credentials }`},
		{"object body", `object "cfg" { body = var.credentials }`},
		{"dynamic for_each", `cluster "prod" { dynamic "service" { for_each = var.credentials content { image = "nginx" } } }`},
		{"service env", `cluster "prod" { service "app" { image = "nginx" environment = { TOKEN = var.credentials } } }`},
		{"namespace", `cluster "prod" { secret "db" { namespace = var.credentials fields = ["value"] } }`},
		{"field", `cluster "prod" { secret "db" { field = var.credentials fields = [] } }`},
		{"fields", `cluster "prod" { secret "db" { fields = [var.credentials] } }`},
		{"for_each", `cluster "prod" { secret "db" { for_each = [var.credentials] value = var.credentials } }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}
` + tc.body
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected sensitive direct-use rejection")
			}
			if strings.Contains(err.Error(), evalStringSentinel) {
				t.Fatalf("error leaked value: %v", err)
			}
		})
	}
}

func TestSensitiveVariableOverridePrecedence(t *testing.T) {
	src := `
variable "credentials" {
  sensitive = true
  default   = "default-sentinel-do-not-use"
}
cluster "prod" {
  secret "db" {
    value = var.credentials
  }
}
`
	_, _, result, err := buildSecretTestContext(t, src, map[string]cty.Value{
		"credentials": cty.StringVal(evalOverrideSentinel),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	input := result.SecretInputs[result.SecretKeyForCluster("prod", "default", "db", "")]
	if input == nil || input.String == nil || *input.String != evalOverrideSentinel {
		t.Fatalf("override did not win: %#v", input)
	}
}

func TestSecretReferenceOnly(t *testing.T) {
	src := `
cluster "prod" {
  secret "existing" {
    namespace = "shared"
    fields    = ["username", "password"]
  }
  service "app" {
    image = "nginx"
    environment = {
      USERNAME = secret.existing.username
      PASSWORD = secret.existing.password
    }
  }
}
`
	ctx, body, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("reference-only should be valid offline: %v", err)
	}
	if len(result.SecretInputs) != 0 {
		t.Fatalf("reference-only produced sensitive inputs: %#v", result.SecretInputs)
	}
	var out struct {
		Environment map[string]cty.Value `hcl:"environment"`
	}
	// Decode just enough through the cluster path in the model tests; here inspect
	// the manifest-level decode target that preserves capsule values.
	var cluster struct {
		Clusters []struct {
			Name     string `hcl:"name,label"`
			Services []struct {
				Name        string               `hcl:"name,label"`
				Image       string               `hcl:"image,optional"`
				Environment map[string]cty.Value `hcl:"environment,optional"`
			} `hcl:"service,block"`
		} `hcl:"cluster,block"`
	}
	if err := decodeSecretTestBody(t, ctx, body, &cluster); err != nil {
		t.Fatalf("decode: %v", err)
	}
	_ = out
	ref := secretValueCapsule(t, cluster.Clusters[0].Services[0].Environment["PASSWORD"])
	if ref.CanonicalIdentity() != "shared/existing/default/password" {
		t.Fatalf("identity = %q", ref.CanonicalIdentity())
	}
}

func TestSecretDeclarationsAndForEach(t *testing.T) {
	src := `
variable "tenant_specs" {
  default = {
    beta  = { field = "token" }
    alpha = { field = "token" }
  }
}
variable "tenant_tokens" {
  sensitive = true
  default = {
    alpha = "alpha-sentinel"
    beta  = "beta-sentinel"
  }
}
cluster "prod" {
  secret "tenant" {
    for_each  = var.tenant_specs
    namespace = "apps"
    field     = "token"
    value     = var.tenant_tokens[each.key]
  }
}
`
	_, _, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	decls := result.SecretDeclarations()
	if len(decls) != 2 {
		t.Fatalf("expected 2 declarations, got %d: %#v", len(decls), decls)
	}
	if decls[0].Name != "tenant-alpha" || decls[1].Name != "tenant-beta" {
		t.Fatalf("not deterministically sorted: %#v", decls)
	}
	if decls[0].Namespace != "apps" || len(decls[0].Fields) != 1 || decls[0].Fields[0] != "token" {
		t.Fatalf("bad declaration metadata: %#v", decls[0])
	}
}

func TestSecretForEachTypes(t *testing.T) {
	cases := []struct {
		name    string
		forEach string
		value   string
	}{
		{"list", `["alpha", "beta"]`, `var.tokens[each.key]`},
		{"tuple", `["alpha", "beta"]`, `var.tokens[each.key]`},
		{"set", `toset(["alpha", "beta"])`, `var.tokens[each.key]`},
		{"map", `{alpha = "a", beta = "b"}`, `var.tokens[each.key]`},
		{"object", `{alpha = {x = 1}, beta = {x = 2}}`, `var.tokens[each.key]`},
		{"number", `2`, `var.tokens[each.key]`},
		{"list literal index", `["alpha", "beta"]`, `var.tokens[0]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "tokens" {
  sensitive = true
  default = { "0" = "zero", "1" = "one", alpha = "a", beta = "b" }
}
cluster "prod" {
  secret "item" {
    for_each = ` + tc.forEach + `
    field    = "token"
    value    = ` + tc.value + `
  }
}
`
			_, _, result, err := buildSecretTestContext(t, src)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(result.SecretDeclarations()) != 2 {
				t.Fatalf("expected two instances, got %#v", result.SecretDeclarations())
			}
		})
	}
}

func TestSecretForEachFailures(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty", `for_each = []`},
		{"unsupported", `for_each = true`},
		{"invalid map key", `for_each = {"Bad.Key" = 1}`},
		{"duplicate expanded", `for_each = { a = 1 }`},
		{"sensitive identity", `for_each = var.credentials`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" {
  sensitive = true
  default = {a = "x"}
}
variable "namespace" { default = "ns" }
cluster "prod" {
  secret "item" {
    ` + tc.body + `
    fields = ["value"]
  }
  secret "item-a" {
    fields = ["value"]
  }
}
`
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected for_each failure")
			}
			if strings.Contains(err.Error(), evalStringSentinel) {
				t.Fatalf("error leaked value: %v", err)
			}
		})
	}
}

func TestSecretSchemaValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"invalid name", `secret "Bad.Name" { fields = ["value"] }`},
		{"invalid namespace", `secret "ok" { namespace = "../x" fields = ["value"] }`},
		{"expression namespace", `secret "ok" { namespace = upper("x") fields = ["value"] }`},
		{"invalid field", `secret "ok" { field = "bad/field" }`},
		{"invalid fields", `secret "ok" { fields = ["bad/field"] }`},
		{"duplicate fields", `secret "ok" { fields = ["value", "value"] }`},
		{"reference only no fields", `secret "ok" {}`},
		{"reference only empty fields", `secret "ok" { fields = [] }`},
		{"duplicate declaration", "secret \"same\" { fields = [\"value\"] }\n secret \"same\" { fields = [\"value\"] }"},
		{"unknown attribute", `secret "ok" { fields = ["value"] bogus = true }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `cluster "prod" {` + tc.body + `}`
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected schema validation failure")
			}
		})
	}
}

func TestSecretReferenceValidation(t *testing.T) {
	cases := []struct {
		name string
		ref  string
	}{
		{"unknown", `secret.missing.value`},
		{"forward", `secret.later.value`},
		{"wrong field", `secret.db.absent`},
		{"unknown instance", `secret.tenant["missing"].token`},
		{"cross cluster", `cluster.other.secret.db.value`},
		{"malformed extra traversal", `secret.db.value.extra`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" { sensitive = true default = "x" }
cluster "prod" {
  secret "db" {
    value = var.credentials
  }
  secret "later" {
    fields = ["value"]
  }
  secret "tenant" {
    for_each = {alpha = 1}
    fields = ["token"]
  }
  service "app" {
    image = "nginx"
    environment = { REF = ` + tc.ref + ` }
  }
  cluster "other" {
    secret "db" { fields = ["value"] }
  }
}
`
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected reference validation failure")
			}
		})
	}
}

func TestSecretSensitiveInputJSONSurface(t *testing.T) {
	src := `
variable "credentials" {
  sensitive = true
  default   = {username = "user", password = "` + evalMapSentinel + `"}
}
cluster "prod" {
  secret "db" {
    value  = var.credentials
    fields = ["username", "password"]
  }
}
`
	_, _, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	input := result.SecretInputs[result.SecretKeyForCluster("prod", "default", "db", "")]
	if input == nil || input.Map["password"] != evalMapSentinel {
		t.Fatalf("map sensitive input not isolated: %#v", input)
	}
	for name, value := range map[string]string{
		"raw":       evalMapSentinel,
		"base64":    base64.StdEncoding.EncodeToString([]byte(evalMapSentinel)),
		"base64url": base64.RawURLEncoding.EncodeToString([]byte(evalMapSentinel)),
		"urlquery":  url.QueryEscape(evalMapSentinel),
		"urlpath":   url.PathEscape(evalMapSentinel),
	} {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(data), value) {
			t.Fatalf("sensitive input %s leaked in result JSON", name)
		}
	}
}

func TestSensitiveVariableIndirectAccessRejected(t *testing.T) {
	cases := []struct {
		name string
		expr string
	}{
		{"bracket", `var["credentials"]`},
		{"dynamic bracket", `var[var.key]`},
		{"lookup", `lookup(var, "credentials", "")`},
		{"whole object", `jsonencode(var)`},
		{"fresh whole object", `jsonencode(var) == "" ? "" : ""`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}
variable "key" {
  default = "credentials"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  service "app" {
    image       = "nginx"
    environment = { DATA = ` + tc.expr + ` }
  }
}
`
			_, _, _, err := buildSecretTestContext(t, src)
			if err == nil {
				t.Fatal("expected indirect sensitive access to be rejected")
			}
			if strings.Contains(err.Error(), evalStringSentinel) {
				t.Fatalf("error leaked sensitive value: %v", err)
			}
		})
	}
}

func TestSensitiveVariableDynamicForEachRejected(t *testing.T) {
	src := `
variable "credentials" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  dynamic "service" {
    for_each = [var["credentials"]]
    content {
      image = "nginx"
    }
  }
}
`
	assertEvalErrorWithoutPanic(t, src)
}

func TestDynamicSecretReferencesRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			"for_each list",
			`for_each = [secret.db.value]
     content { image = "nginx" }`,
		},
		{
			"bare for_each",
			`for_each = secret.db.value
     content { image = "nginx" }`,
		},
		{
			"content sink",
			`for_each = [secret.db.value]
     content { image = each.value }`,
		},
		{
			"labels list",
			`for_each = ["app"]
     labels   = [secret.db.value]
     content { image = "nginx" }`,
		},
		{
			"labels scalar",
			`for_each = ["app"]
     labels   = secret.db.value
     content { image = "nginx" }`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
variable "credentials" {
  sensitive = true
  default   = "` + evalStringSentinel + `"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  dynamic "service" {
    ` + tc.body + `
  }
}
`
			assertEvalErrorWithoutPanic(t, src)
		})
	}
}

func assertEvalErrorWithoutPanic(t *testing.T, src string) {
	t.Helper()
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("evaluation panicked: %v", recovered)
		}
	}()
	_, _, _, err := buildSecretTestContext(t, src)
	if err == nil {
		t.Fatal("expected dynamic secret reference rejection")
	}
	if strings.Contains(err.Error(), evalStringSentinel) {
		t.Fatalf("error leaked sensitive value: %v", err)
	}
}

func TestSecretInputsAreClusterScoped(t *testing.T) {
	src := `
variable "one_value" {
  sensitive = true
  default   = "` + evalStringSentinel + `-one"
}
variable "two_value" {
  sensitive = true
  default   = "` + evalStringSentinel + `-two"
}
cluster "one" {
  secret "db" { value = var.one_value }
}
cluster "two" {
  secret "db" { value = var.two_value }
}
`
	_, _, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.SecretInputs) != 2 {
		t.Fatalf("expected one input per cluster, got %#v", result.SecretInputs)
	}
	one := result.SecretInputs["one/default/db/default"]
	two := result.SecretInputs["two/default/db/default"]
	if one == nil || one.String == nil || *one.String != evalStringSentinel+"-one" {
		t.Fatalf("cluster one input = %#v", one)
	}
	if two == nil || two.String == nil || *two.String != evalStringSentinel+"-two" {
		t.Fatalf("cluster two input = %#v", two)
	}
}

func TestSecretForEachMetadataSupportsEach(t *testing.T) {
	src := `
variable "specs" {
  default = {
    alpha = { namespace = "apps", field = "token" }
    beta  = { namespace = "shared", field = "password" }
  }
}
variable "tokens" {
  sensitive = true
  default = {
    alpha = "alpha-sentinel"
    beta  = "beta-sentinel"
  }
}
cluster "prod" {
  secret "tenant" {
    for_each  = var.specs
    namespace = each.value.namespace
    field     = each.value.field
    value     = var.tokens[each.key]
  }
  secret "meta" {
    for_each  = var.specs
    namespace = each.value.namespace
    fields    = [each.value.field]
  }
}
`
	_, _, result, err := buildSecretTestContext(t, src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	declarations := result.DeclarationsFor("prod")
	byName := map[string]SecretDeclaration{}
	for _, decl := range declarations {
		byName[decl.Name] = decl
	}
	for name, namespace := range map[string]string{"tenant-alpha": "apps", "tenant-beta": "shared", "meta-alpha": "apps", "meta-beta": "shared"} {
		decl, ok := byName[name]
		if !ok {
			t.Fatalf("missing declaration %q: %#v", name, declarations)
		}
		if decl.Namespace != namespace {
			t.Fatalf("%s namespace = %q, want %q", name, decl.Namespace, namespace)
		}
	}
	if got := byName["tenant-alpha"].Fields; len(got) != 1 || got[0] != "token" {
		t.Fatalf("tenant-alpha fields = %#v", got)
	}
	if got := byName["meta-beta"].Fields; len(got) != 1 || got[0] != "password" {
		t.Fatalf("meta-beta fields = %#v", got)
	}
}

func TestSecretFieldNamesMatchReferenceSyntax(t *testing.T) {
	t.Run("hyphenated field reference", func(t *testing.T) {
		src := `
cluster "prod" {
  secret "api" {
    fields = ["api-token"]
  }
  service "app" {
    image       = "nginx"
    environment = { TOKEN = secret.api.api-token }
  }
}
`
		if _, _, _, err := buildSecretTestContext(t, src); err != nil {
			t.Fatalf("hyphenated field should be referenceable: %v", err)
		}
	})

	t.Run("dotted field reference", func(t *testing.T) {
		src := `
cluster "prod" {
  secret "db" {
    fields = ["db.password"]
  }
  service "app" {
    image       = "nginx"
    environment = { TOKEN = secret.db.db.password }
  }
}
`
		if _, _, _, err := buildSecretTestContext(t, src); err != nil {
			t.Fatalf("dotted field should be referenceable with traversal: %v", err)
		}
	})

	t.Run("dotted field bracket reference", func(t *testing.T) {
		src := `
cluster "prod" {
  secret "db" {
    fields = ["db.password"]
  }
  service "app" {
    image       = "nginx"
    environment = { TOKEN = secret.db["db.password"] }
  }
}
`
		if _, _, _, err := buildSecretTestContext(t, src); err != nil {
			t.Fatalf("dotted field should be referenceable with bracket syntax: %v", err)
		}
	})
}

func TestDynamicSecretForwardReferenceWithEachRejected(t *testing.T) {
	src := `
variable "specs" {
  default = { app = "example" }
}
cluster "prod" {
  dynamic "service" {
    for_each = var.specs
    labels   = [each.key]
    content {
      image = "nginx"
      environment = {
        NAME = each.key
        REF  = secret.later.value
      }
    }
  }
  secret "later" {
    fields = ["value"]
  }
}
`
	_, _, _, err := buildSecretTestContext(t, src)
	if err == nil {
		t.Fatal("expected dynamic forward secret reference rejection")
	}
	if !strings.Contains(err.Error(), "forward secret reference") {
		t.Fatalf("expected forward-reference error, got %v", err)
	}
}

func TestDynamicSecretEachIndexedForwardReferenceRejected(t *testing.T) {
	src := `
variable "specs" {
  default = { app = "example" }
}
cluster "prod" {
  dynamic "service" {
    for_each = var.specs
    labels   = [each.key]
    content {
      image = "nginx"
      environment = {
        TOKEN = secret.later[each.key].token
      }
    }
  }
  secret "later" {
    for_each = var.specs
    fields   = ["token"]
  }
}
`
	_, _, _, err := buildSecretTestContext(t, src)
	if err == nil {
		t.Fatal("expected dynamic each-indexed forward reference rejection")
	}
	if !strings.Contains(err.Error(), "forward secret reference") {
		t.Fatalf("expected forward-reference error, got %v", err)
	}
}

func TestSecretForwardReferenceRejected(t *testing.T) {
	src := `
variable "credentials" {
  sensitive = true
  default   = "x"
}
cluster "prod" {
  secret "db" { value = var.credentials }
  service "app" {
    image       = "nginx"
    environment = { REF = secret.later.value }
  }
  secret "later" {
    fields = ["value"]
  }
}
`
	_, _, _, err := buildSecretTestContext(t, src)
	if err == nil {
		t.Fatal("expected forward-reference rejection")
	}
	if !strings.Contains(err.Error(), "forward secret reference") {
		t.Fatalf("expected forward-reference error, got %v", err)
	}
}
