package leader

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/internal/testutil/httpfake"
	"github.com/KyloRilo/helios/pkg/controller/vault"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/KyloRilo/helios/pkg/service/core"
)

const leaderSecretSentinel = "helios-test-secret-7f3a91"
const leaderVaultTokenSentinel = "helios-test-vault-token-91"

func TestSecretRedaction_LeaderInstallsVaultResolver(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sys/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"initialized":true,"sealed":false}`))
	})
	mux.HandleFunc("/v1/secret/data/helios/consul", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != leaderVaultTokenSentinel {
			t.Error("consul token request did not use vault token")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"data": map[string]any{
					"management_token": "consul-management-token",
					"password":         leaderSecretSentinel,
				},
			},
		})
	})
	vc, err := vault.NewVaultController(
		"http://vault.test",
		leaderVaultTokenSentinel,
		vault.WithHTTPClient(httpfake.Client(mux)),
	)
	if err != nil {
		t.Fatalf("new vault controller: %v", err)
	}
	if !vc.IsAvailable() {
		t.Fatal("fake vault should be available")
	}
	data, err := vc.ReadSecret("secret/data/helios/consul")
	if err != nil {
		t.Fatalf("read consul token: %v", err)
	}
	if data["management_token"] != "consul-management-token" {
		t.Fatal("existing consul token path changed behavior")
	}

	reg := infra.NewRegistry()
	cs := core.NewCoreService(t.Context(), core.CoreArgs{Registry: reg})
	leader := &LeaderService{conf: &model.LeaderConfig{VaultToken: leaderVaultTokenSentinel}, core: &cs}
	leader.installVaultController(vc)
	if leader.vault != vc {
		t.Fatal("leader did not retain vault controller")
	}
	resolver := leader.core.SecretResolver()
	if resolver == nil {
		t.Fatal("core has no secret resolver")
	}
	ref := mustLeaderReference(t, "vault:secret/data/helios/consul#password")
	value, err := resolver.Resolve(t.Context(), ref)
	if err != nil {
		t.Fatalf("resolve through leader-installed resolver: %v", err)
	}
	if value != leaderSecretSentinel {
		t.Fatal("resolver returned wrong value")
	}
}

func TestSecretRedaction_LeaderVaultErrorsDoNotLeakToken(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	leader := &LeaderService{
		conf: &model.LeaderConfig{VaultToken: leaderVaultTokenSentinel},
		core: &core.CoreService{},
	}
	vc, err := vault.NewVaultController("http://vault.invalid", leaderVaultTokenSentinel)
	if err != nil {
		t.Fatalf("new vault controller: %v", err)
	}
	leader.vault = vc
	err = leader.vaultError("reading consul token", fmt.Errorf("vault returned %s", leaderVaultTokenSentinel))
	if err == nil {
		t.Fatal("expected error")
	}
	log.Printf("leader: vault error: %v", err)
	assertLeaderNoSecret(t, err.Error(), leaderVaultTokenSentinel)
	assertLeaderNoSecret(t, logs.String(), leaderVaultTokenSentinel)
}

func TestSecretRedaction_LeaderHydrationStateReferencesOnly(t *testing.T) {
	cluster := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:  "app",
			Image: "nginx",
			Environment: map[string]string{
				"APP_ENV":     "prod",
				"DB_PASSWORD": "vault:secret/data/db#password",
			},
		}},
	}
	desired := model.NewDesiredState(cluster)
	config := model.NewLeaderConfigSnapshot(cluster, desired.Revision)
	for name, value := range map[string]any{
		"desired": desired,
		"config":  config,
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		assertLeaderNoSecret(t, string(data), leaderSecretSentinel)
		if !strings.Contains(string(data), "vault:secret/data/db#password") {
			t.Fatalf("%s lost vault reference", name)
		}
	}
}

func mustLeaderReference(t *testing.T, raw string) (ref secretReference) {
	t.Helper()
	parsed, err := secret.ParseVaultReference(raw)
	if err != nil {
		t.Fatalf("parse reference: %v", err)
	}
	return secretReference(parsed)
}

type secretReference = secret.Reference

func assertLeaderNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	assertLeaderNoSecretForms(t, text, secrets...)
}

func assertLeaderNoSecretForms(t *testing.T, text string, secrets ...string) {
	t.Helper()
	forms := map[string]bool{}
	for _, value := range secrets {
		if value == "" {
			continue
		}
		forms[value] = true
		forms[base64.StdEncoding.EncodeToString([]byte(value))] = true
		forms[base64.RawURLEncoding.EncodeToString([]byte(value))] = true
		forms[url.QueryEscape(value)] = true
		forms[url.PathEscape(value)] = true
		encoded, _ := json.Marshal(value)
		forms[string(encoded)] = true
		forms[strings.Trim(string(encoded), `"`)] = true
	}
	for form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Fatalf("secret leaked in form %q", form)
		}
	}
}
