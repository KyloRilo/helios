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

func testTime() (t time.Time) { return time.Unix(1, 0).UTC() }
