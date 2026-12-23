package vault

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/secret"
)

const vaultSecretSentinel = "helios-test-secret-7f3a91"
const vaultTokenSentinel = "helios-test-vault-token-91"

func assertVaultNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}

func vaultTestServer(t *testing.T, status int, payload any) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != vaultTokenSentinel {
			t.Error("vault token was not sent")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSecretRedaction_VaultResolverResolvesReference(t *testing.T) {
	server := vaultTestServer(t, http.StatusOK, map[string]any{
		"data": map[string]any{
			"data": map[string]any{"password": vaultSecretSentinel},
		},
	})
	controller, err := NewVaultController(server.URL, vaultTokenSentinel)
	if err != nil {
		t.Fatalf("new vault controller: %v", err)
	}
	resolver := NewResolver(controller)

	ref, err := secret.ParseVaultReference("vault:secret/data/db#password")
	if err != nil {
		t.Fatalf("parse reference: %v", err)
	}
	value, err := resolver.Resolve(t.Context(), ref)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if value != vaultSecretSentinel {
		t.Fatal("resolver returned wrong value")
	}
}

func TestSecretRedaction_VaultResolverErrorsDoNotLeak(t *testing.T) {
	t.Run("missing field", func(t *testing.T) {
		server := vaultTestServer(t, http.StatusOK, map[string]any{
			"data": map[string]any{"data": map[string]any{"other": vaultSecretSentinel}},
		})
		controller, err := NewVaultController(server.URL, vaultTokenSentinel)
		if err != nil {
			t.Fatalf("new vault controller: %v", err)
		}
		ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
		_, err = NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected missing field error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
		if !strings.Contains(err.Error(), "secret/data/db") || !strings.Contains(err.Error(), "password") {
			t.Fatal("error must name path and field")
		}
	})

	t.Run("vault error", func(t *testing.T) {
		server := vaultTestServer(t, http.StatusForbidden, map[string]any{
			"errors": []string{"permission denied for " + vaultTokenSentinel},
		})
		controller, err := NewVaultController(server.URL, vaultTokenSentinel)
		if err != nil {
			t.Fatalf("new vault controller: %v", err)
		}
		ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
		_, err = NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected vault error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
	})

	t.Run("missing path", func(t *testing.T) {
		server := vaultTestServer(t, http.StatusOK, map[string]any{})
		controller, err := NewVaultController(server.URL, vaultTokenSentinel)
		if err != nil {
			t.Fatalf("new vault controller: %v", err)
		}
		ref, _ := secret.ParseVaultReference("vault:secret/data/missing#password")
		_, err = NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected missing path error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
	})
}

func TestSecretRedaction_VaultResolverHonorsContext(t *testing.T) {
	server := vaultTestServer(t, http.StatusOK, map[string]any{
		"data": map[string]any{"data": map[string]any{"password": vaultSecretSentinel}},
	})
	controller, err := NewVaultController(server.URL, vaultTokenSentinel)
	if err != nil {
		t.Fatalf("new vault controller: %v", err)
	}
	ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = NewResolver(controller).Resolve(ctx, ref)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
}
