package vault

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/internal/testutil/httpfake"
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

func vaultTestClient(t *testing.T, status int, payload any) *http.Client {
	t.Helper()
	return httpfake.Client(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != vaultTokenSentinel {
			t.Error("vault token was not sent")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}))
}

func newVaultTestController(t *testing.T, client *http.Client) *VaultController {
	t.Helper()
	controller, err := NewVaultController("http://vault.test", vaultTokenSentinel, WithHTTPClient(client))
	if err != nil {
		t.Fatalf("new vault controller: %v", err)
	}
	return controller
}

func TestSecretRedaction_VaultResolverResolvesReference(t *testing.T) {
	controller := newVaultTestController(t, vaultTestClient(t, http.StatusOK, map[string]any{
		"data": map[string]any{
			"data": map[string]any{"password": vaultSecretSentinel},
		},
	}))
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
		controller := newVaultTestController(t, vaultTestClient(t, http.StatusOK, map[string]any{
			"data": map[string]any{"data": map[string]any{"other": vaultSecretSentinel}},
		}))
		ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
		_, err := NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected missing field error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
		if !strings.Contains(err.Error(), "secret/data/db") || !strings.Contains(err.Error(), "password") {
			t.Fatal("error must name path and field")
		}
	})

	t.Run("vault error", func(t *testing.T) {
		controller := newVaultTestController(t, vaultTestClient(t, http.StatusForbidden, map[string]any{
			"errors": []string{"permission denied for " + vaultTokenSentinel},
		}))
		ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
		_, err := NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected vault error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
	})

	t.Run("missing path", func(t *testing.T) {
		controller := newVaultTestController(t, vaultTestClient(t, http.StatusOK, map[string]any{}))
		ref, _ := secret.ParseVaultReference("vault:secret/data/missing#password")
		_, err := NewResolver(controller).Resolve(t.Context(), ref)
		if err == nil {
			t.Fatal("expected missing path error")
		}
		assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
	})
}

func TestSecretRedaction_VaultResolverHonorsContext(t *testing.T) {
	controller := newVaultTestController(t, vaultTestClient(t, http.StatusOK, map[string]any{
		"data": map[string]any{"data": map[string]any{"password": vaultSecretSentinel}},
	}))
	ref, _ := secret.ParseVaultReference("vault:secret/data/db#password")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewResolver(controller).Resolve(ctx, ref)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	assertVaultNoSecret(t, err.Error(), vaultSecretSentinel, vaultTokenSentinel)
}
