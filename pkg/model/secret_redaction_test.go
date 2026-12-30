package model

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
)

const modelSecretSentinel = "helios-test-secret-7f3a91"

func assertModelNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}

func TestSecretRedaction_ConfigRejectsLiteralSensitiveValues(t *testing.T) {
	cases := []struct {
		name string
		svc  HService
	}{
		{
			name: "password env",
			svc: HService{
				Name: "app", Image: "nginx",
				Environment: map[string]string{"DB_PASSWORD": modelSecretSentinel},
			},
		},
		{
			name: "token env",
			svc: HService{
				Name: "app", Image: "nginx",
				Environment: map[string]string{"API_TOKEN": modelSecretSentinel},
			},
		},
		{
			name: "aws env",
			svc: HService{
				Name: "app", Image: "nginx",
				Environment: map[string]string{"AWS_SECRET_ACCESS_KEY": modelSecretSentinel},
			},
		},
		{
			name: "build arg",
			svc: HService{
				Name: "app",
				Build: &Build{
					Context: ".", Dockerfile: "Dockerfile",
					Args: map[string]string{"API_KEY": modelSecretSentinel},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := tc.svc.IsValid()
			if ok || err == nil {
				t.Fatal("expected sensitive literal rejection")
			}
			assertModelNoSecret(t, err.Error(), modelSecretSentinel)
			if !strings.Contains(err.Error(), "DB_PASSWORD") && !strings.Contains(err.Error(), "API_TOKEN") &&
				!strings.Contains(err.Error(), "AWS_SECRET_ACCESS_KEY") && !strings.Contains(err.Error(), "API_KEY") {
				t.Fatal("error must identify the sensitive key")
			}
		})
	}
}

func TestSecretRedaction_ConfigAllowsReferencesAndOrdinaryValues(t *testing.T) {
	svc := HService{
		Name:  "app",
		Image: "nginx",
		Environment: map[string]string{
			"APP_ENV":         "prod",
			"DB_PASSWORD_REF": "vault:secret/data/db#password",
			"API_TOKEN":       "vault:secret/data/db#token",
		},
		Build: nil,
	}
	if ok, err := svc.IsValid(); !ok {
		t.Fatalf("valid references should be accepted: %v", err)
	}
}

func TestSecretRedaction_ResourceState(t *testing.T) {
	crs := &ClusterResourceState{
		ClusterID:   "cid",
		ClusterName: "prod",
		Resources: []ResourceState{{
			ID:         ResourceID{Cluster: "prod", Name: "db"},
			Provider:   "docker",
			Status:     ResStatusFailed,
			Outputs:    map[string]string{"password": modelSecretSentinel, "endpoint": "db:5432"},
			ProviderID: "container-1",
			LastObservation: &ObservationSnapshot{
				Status:     ObsFound,
				Health:     HealthUnhealthy,
				Attrs:      map[string]string{"api_token": modelSecretSentinel, "region": "local"},
				Error:      "password=" + modelSecretSentinel,
				ObservedAt: testTime(),
			},
		}},
	}
	crs.Resources[0].SetSecretRedactor(secret.NewRedactor(modelSecretSentinel))
	crs.Resources[0].LastObservation.Error = "observed " + modelSecretSentinel

	direct, err := json.Marshal(crs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assertModelNoSecret(t, string(direct), modelSecretSentinel)

	viaMethod, err := crs.Marshal()
	if err != nil {
		t.Fatalf("marshal method: %v", err)
	}
	assertModelNoSecret(t, string(viaMethod), modelSecretSentinel)
	if crs.Resources[0].Outputs["password"] != modelSecretSentinel {
		t.Fatal("serialization mutated the in-memory resource state")
	}
}

func TestSecretRedaction_InfraPlan(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:  "app",
			Image: "nginx",
			Environment: map[string]string{
				"APP_ENV":     "prod",
				"DB_PASSWORD": modelSecretSentinel,
				"DB_REF":      "vault:secret/data/db#password",
			},
		}},
	}
	desired := NewDesiredState(cluster)
	data, err := json.Marshal(desired)
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	assertModelNoSecret(t, string(data), modelSecretSentinel)
	if !strings.Contains(string(data), "vault:secret/data/db#password") {
		t.Fatal("desired state lost supported reference")
	}
	env := desired.ResourceMap()["app"].Service.Environment
	if env["APP_ENV"] != "prod" {
		t.Fatal("non-sensitive environment was changed")
	}
	if env["DB_PASSWORD"] != "[REDACTED]" {
		t.Fatal("sensitive literal was not redacted")
	}
	if env["DB_REF"] != "vault:secret/data/db#password" {
		t.Fatal("reference was not preserved")
	}
}

func TestSecretRedaction_ConfigErrors(t *testing.T) {
	_, err := ParseClusterConfig(`
		cluster "prod" {
			service "app" {
				image = "nginx"
				environment = {
					DB_PASSWORD = "` + modelSecretSentinel + `"
				}
			}
		}
	`)
	if err == nil {
		t.Fatal("expected validation failure")
	}
	assertModelNoSecret(t, err.Error(), modelSecretSentinel)

	old := os.Stdout
	r, w, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old })

	path := t.TempDir() + string(os.PathSeparator) + "bad.hcl"
	if err := os.WriteFile(path, []byte("cluster \"prod\" {\n service \"app\" {\n DB_PASSWORD = \""+modelSecretSentinel+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, readErr := ReadClusterConfigFile(path)
	_ = w.Close()
	os.Stdout = old
	var output strings.Builder
	_, _ = io.Copy(&output, r)
	_ = r.Close()

	if readErr == nil {
		t.Fatal("expected malformed config error")
	}
	assertModelNoSecret(t, readErr.Error(), modelSecretSentinel)
	assertModelNoSecret(t, output.String(), modelSecretSentinel)
}

func TestSecretRedaction_ConfigRevisionHidesSensitiveLiterals(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:  "app",
			Image: "nginx",
			Environment: map[string]string{
				"DB_PASSWORD": modelSecretSentinel,
				"DB_REF":      "vault:secret/data/db#password",
			},
		}},
	}
	revision := ConfigRevision(cluster)
	assertModelNoSecret(t, revision, modelSecretSentinel)

	clone := cluster
	clone.Services = append([]HService(nil), cluster.Services...)
	clone.Services[0].Environment = map[string]string{
		"DB_REF":      "vault:secret/data/db#password",
		"DB_PASSWORD": modelSecretSentinel,
	}
	if ConfigRevision(clone) != revision {
		t.Fatal("map ordering changed reference-bearing revision")
	}
}

func TestSecretRedaction_CommonAliasesFailClosed(t *testing.T) {
	aliases := []string{"DB_PASS", "DB_PWD", "PRIVATE_KEY", "CREDENTIALS", "AUTH"}
	for _, key := range aliases {
		t.Run(key, func(t *testing.T) {
			svc := HService{
				Name:        "app",
				Image:       "nginx",
				Environment: map[string]string{key: modelSecretSentinel},
			}
			ok, err := svc.IsValid()
			if ok || err == nil {
				t.Fatal("expected sensitive literal rejection")
			}
			assertModelNoSecret(t, err.Error(), modelSecretSentinel)
			if !strings.Contains(err.Error(), key) {
				t.Fatalf("error must identify sensitive key %q", key)
			}

			cluster := HCluster{Name: "prod", Services: []HService{svc}}
			desired := NewDesiredState(cluster)
			data, err := json.Marshal(desired)
			if err != nil {
				t.Fatalf("marshal desired: %v", err)
			}
			assertModelNoSecret(t, string(data), modelSecretSentinel)
			if !strings.Contains(string(data), secret.Marker) {
				t.Fatal("alias literal was not redacted from desired state")
			}
			assertModelNoSecret(t, ConfigRevision(cluster), modelSecretSentinel)
		})
	}
}

func TestSecretRedaction_CommonAliasSlicesAndNestedValues(t *testing.T) {
	ref := "vault:secret/data/db#password"
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:  "app",
			Image: "nginx",
			Build: &Build{
				Context: ".", Dockerfile: "Dockerfile",
				Args: map[string]string{"PRIVATE_KEY": modelSecretSentinel},
			},
		}},
	}
	desired := NewDesiredState(cluster)
	resource := desired.ResourceMap()["app"]
	resource.Properties = map[string]any{
		"password":    []string{modelSecretSentinel, ref},
		"credentials": []any{modelSecretSentinel, map[string]any{"value": modelSecretSentinel}},
		"auth":        []any{modelSecretSentinel},
	}
	desired.Resources[0].Properties = resource.Properties

	data, err := json.Marshal(desired)
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	assertModelNoSecret(t, string(data), modelSecretSentinel)
	if !strings.Contains(string(data), ref) {
		t.Fatal("vault reference under sensitive slice was not preserved")
	}
	if resource.Service.Build.Args["PRIVATE_KEY"] != secret.Marker {
		t.Fatal("alias build arg was not redacted")
	}
}

func TestSecretRedaction_PropertyContainerShapesPersistRedacted(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{
			name: "map of string slices",
			value: func(value string) any {
				return map[string][]string{"items": {value}}
			},
		},
		{
			name: "slice of maps",
			value: func(value string) any {
				return []map[string]any{{"value": value}}
			},
		},
		{
			name: "map of string maps",
			value: func(value string) any {
				return map[string]map[string]string{"inner": {"value": value}}
			},
		},
		{
			name: "combinations through any slice",
			value: func(value string) any {
				return []any{
					map[string][]string{"items": {value}},
					[]map[string]any{{"value": value}},
					map[string]map[string]string{"inner": {"value": value}},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource := DesiredResource{
				ID:         ResourceID{Cluster: "prod", Name: "app"},
				Provider:   "docker",
				Properties: map[string]any{"credentials": tc.value(modelSecretSentinel)},
			}
			desired := &DesiredState{
				SchemaVersion: 1,
				ClusterName:   "prod",
				Resources:     []DesiredResource{resource},
			}

			data, err := json.Marshal(desired)
			if err != nil {
				t.Fatalf("marshal desired: %v", err)
			}
			assertModelNoSecret(t, string(data), modelSecretSentinel)
			if !strings.Contains(string(data), secret.Marker) {
				t.Fatalf("expected marker in %s", data)
			}

			copyData, err := json.Marshal(resource.RedactedCopy())
			if err != nil {
				t.Fatalf("marshal redacted copy: %v", err)
			}
			assertModelNoSecret(t, string(copyData), modelSecretSentinel)
		})
	}
}

func TestSecretRedaction_RecordObservationKeepsLiveProviderID(t *testing.T) {
	rs := NewResourceState(ResourceID{Cluster: "prod", Name: "db"}, "docker", "container", "rev1")
	rs.SetSecretRedactor(secret.NewRedactor(modelSecretSentinel))
	providerID := "provider-" + modelSecretSentinel

	rs.RecordObservation(&ObservedResource{
		Status:     ObsFound,
		Health:     HealthHealthy,
		ProviderID: providerID,
		Attrs:      map[string]string{"token": modelSecretSentinel},
		ObservedAt: testTime(),
	})

	if rs.ProviderID != providerID {
		t.Fatalf("live provider ID was mutated: %q", rs.ProviderID)
	}
	data, err := json.Marshal(rs)
	if err != nil {
		t.Fatalf("marshal resource state: %v", err)
	}
	assertModelNoSecret(t, string(data), modelSecretSentinel)
	if !strings.Contains(string(data), "provider-"+secret.Marker) {
		t.Fatalf("serialized provider ID was not redacted: %s", data)
	}
}

func TestSecretRedaction_NamedReferencesPreserveValidatedRefs(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Secrets: []SecretDeclaration{{
			Name:      "db",
			Namespace: "apps",
			Fields:    []string{"password"},
			Ref:       SecretRef{Namespace: "apps", Name: "db", Field: "password"},
		}},
		Services: []HService{{
			Name:  "app",
			Image: "nginx",
			Environment: map[string]string{
				"DB_PASSWORD_REF": "secret.db.password",
			},
			SecretEnvRefs: map[string]SecretRef{
				"DB_PASSWORD_REF": {Namespace: "apps", Name: "db", Field: "password"},
			},
		}},
	}
	desired := NewDesiredState(cluster)
	data, err := json.Marshal(desired)
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	assertModelNoSecret(t, string(data), modelSecretSentinel)
	if !strings.Contains(string(data), "secret.db.password") {
		t.Fatal("validated reference was not preserved")
	}
	if env := desired.ResourceMap()["app"].Service.Environment; env["DB_PASSWORD_REF"] != "secret.db.password" {
		t.Fatal("validated named reference was not preserved")
	}
}

func helios305FailClosedDesired(t *testing.T) *DesiredState {
	t.Helper()
	cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS305-ENV-7f3a91"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    fields    = ["password", "token"]
  }
  service "api" {
    image = "example/api:1"
    environment = {
      DB_PASSWORD = secret.db.password
      PUBLIC      = "ok"
    }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return NewDesiredState(*cluster)
}

func helios305BuildDesired(t *testing.T) *DesiredState {
	t.Helper()
	cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS305-BUILD-9c4e28"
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
      args       = { API_TOKEN = secret.db.value }
    }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return NewDesiredState(*cluster)
}

func TestSecretFailClosed_ProgrammaticDesiredState(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*DesiredState)
	}{
		{"literal env", func(ds *DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "HELIOS305-ENV-7f3a91"
		}},
		{"redacted marker env", func(ds *DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = secret.Marker
		}},
		{"malformed vault env", func(ds *DesiredState) {
			delete(ds.Resources[0].Service.SecretEnvRefs, "DB_PASSWORD")
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "vault:broken"
		}},
		{"named-looking env without ref", func(ds *DesiredState) {
			delete(ds.Resources[0].Service.SecretEnvRefs, "DB_PASSWORD")
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "secret.db.password"
		}},
		{"ref map value mismatch", func(ds *DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "secret.db.token"
		}},
		{"undeclared ref", func(ds *DesiredState) {
			ds.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "missing", Field: "password"}
		}},
		{"ref map without string", func(ds *DesiredState) {
			delete(ds.Resources[0].Service.Environment, "DB_PASSWORD")
		}},
		{"string without ref map", func(ds *DesiredState) {
			delete(ds.Resources[0].Service.SecretEnvRefs, "DB_PASSWORD")
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "secret.db.password"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := helios305FailClosedDesired(t)
			tc.mutate(ds)
			if err := ds.Validate(); err == nil {
				t.Fatal("Validate accepted invalid secret state")
			}
			if _, err := ds.Marshal(); err == nil {
				t.Fatal("Marshal accepted invalid secret state")
			}
			if _, err := json.Marshal(ds); err == nil {
				t.Fatal("direct MarshalJSON accepted invalid secret state")
			}
		})
	}
}

func TestSecretFailClosed_BuildAndSnapshot(t *testing.T) {
	ds := helios305BuildDesired(t)
	ds.Resources[0].Service.Build.Args["API_TOKEN"] = "HELIOS305-BUILD-9c4e28"
	if _, err := ds.Marshal(); err == nil {
		t.Fatal("marshal accepted build literal")
	}
	assertModelNoSecret(t, errString(ds.Marshal()), "HELIOS305-BUILD-9c4e28")

	snapshot := NewLeaderConfigSnapshot(ds.ToHCluster(), ds.Revision)
	snapshot.Cluster.Services[0].Build.Args["API_TOKEN"] = "HELIOS305-BUILD-9c4e28"
	if err := snapshot.Validate("prod"); err == nil {
		t.Fatal("Validate accepted directly constructed literal snapshot")
	}
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("Marshal accepted directly constructed literal snapshot")
	} else {
		assertModelNoSecret(t, err.Error(), "HELIOS305-BUILD-9c4e28")
	}
}

func TestSecretFailClosed_DecodedDesiredState(t *testing.T) {
	ds := helios305FailClosedDesired(t)
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal valid desired: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	resources := raw["resources"].([]any)
	service := resources[0].(map[string]any)["service"].(map[string]any)
	env := service["environment"].(map[string]any)
	env["DB_PASSWORD"] = "HELIOS305-ENV-7f3a91"
	mutated, _ := json.Marshal(raw)
	if _, err := UnmarshalDesiredState(mutated); err == nil {
		t.Fatal("unmarshal accepted literal env")
	} else {
		assertModelNoSecret(t, err.Error(), "HELIOS305-ENV-7f3a91")
	}

	raw["resources"] = resources
	service = resources[0].(map[string]any)["service"].(map[string]any)
	service["secret_env_refs"] = map[string]any{"DB_PASSWORD": map[string]any{}}
	mutated, _ = json.Marshal(raw)
	if _, err := UnmarshalDesiredState(mutated); err == nil {
		t.Fatal("unmarshal accepted empty ref object")
	}
}

func TestSecretFailClosed_ProviderPropertyContainers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"marker map", map[string]any{"password": map[string]any{"value": secret.Marker}}},
		{"malformed vault slice", map[string]any{"credentials": []any{map[string]any{"value": "vault:broken"}}}},
		{"named-looking map", map[string]any{"auth": map[string]string{"value": "secret.db.password"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := helios305FailClosedDesired(t)
			ds.Resources[0].Properties = tc.value.(map[string]any)
			if err := ds.Validate(); err == nil {
				t.Fatal("Validate accepted invalid provider properties")
			}
			if _, err := ds.Marshal(); err == nil {
				t.Fatal("Marshal accepted invalid provider properties")
			}
		})
	}

	ds := helios305FailClosedDesired(t)
	ds.Resources[0].Properties = map[string]any{
		"credentials": []any{"HELIOS305-MAP-2d71f4", map[string]any{"value": "HELIOS305-MAP-2d71f4"}},
	}
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("literal nested properties should be defensively redacted: %v", err)
	}
	assertModelNoSecret(t, string(data), "HELIOS305-MAP-2d71f4")
}

func errString(value []byte, err error) string {
	if err != nil {
		return err.Error()
	}
	return string(value)
}

func testTime() (t time.Time) { return time.Unix(1, 0).UTC() }
