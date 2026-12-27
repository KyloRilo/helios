package vault

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/KyloRilo/helios/pkg/secret"
	vaultapi "github.com/hashicorp/vault/api"
)

type VaultController struct {
	client   *vaultapi.Client
	addr     string
	token    string
	redactor *secret.Redactor
}

type VaultControllerOption func(*vaultapi.Config)

func WithHTTPClient(client *http.Client) VaultControllerOption {
	return func(cfg *vaultapi.Config) {
		if client != nil {
			cfg.HttpClient = client
		}
	}
}

func NewVaultController(addr, token string, opts ...VaultControllerOption) (*VaultController, error) {
	cfg := vaultapi.DefaultConfig()
	if addr != "" {
		cfg.Address = addr
	} else if envAddr := os.Getenv("VAULT_ADDR"); envAddr != "" {
		cfg.Address = envAddr
	}
	for _, opt := range opts {
		opt(cfg)
	}

	client, err := vaultapi.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating vault client: %w", err)
	}

	resolvedToken := token
	if resolvedToken != "" {
		client.SetToken(resolvedToken)
	} else if envToken := os.Getenv("VAULT_TOKEN"); envToken != "" {
		resolvedToken = envToken
		client.SetToken(envToken)
	}

	return &VaultController{
		client:   client,
		addr:     cfg.Address,
		token:    resolvedToken,
		redactor: secret.NewRedactor(resolvedToken),
	}, nil
}

// Redactor exposes the controller's accumulated token and resolved values so
// callers can sanitize Vault-related diagnostics consistently.
func (v *VaultController) Redactor() *secret.Redactor {
	if v == nil || v.redactor == nil {
		return secret.NewRedactor()
	}
	return v.redactor
}

func (v *VaultController) rememberSecret(value string) {
	if v != nil && v.redactor != nil && value != "" {
		v.redactor.Add(value)
	}
}

func (v *VaultController) IsAvailable() bool {
	health, err := v.client.Sys().Health()
	if err != nil {
		return false
	}
	return health.Initialized && !health.Sealed
}

func (v *VaultController) ReadSecret(path string) (map[string]interface{}, error) {
	return v.readSecretContext(context.Background(), path)
}

func (v *VaultController) readSecretContext(ctx context.Context, path string) (map[string]interface{}, error) {
	response, err := v.client.Logical().ReadWithContext(ctx, path)
	if err != nil {
		return nil, secret.NewSafeError(fmt.Errorf("reading secret %s: %w", path, sanitizeVaultError(err)), v.Redactor())
	}
	if response == nil {
		return nil, nil
	}
	if data, ok := response.Data["data"].(map[string]interface{}); ok {
		return data, nil
	}
	return response.Data, nil
}

func (v *VaultController) WriteSecret(path string, data map[string]interface{}) error {
	payload := map[string]interface{}{"data": data}
	_, err := v.client.Logical().Write(path, payload)
	if err != nil {
		return secret.NewSafeError(fmt.Errorf("writing secret %s: %w", path, sanitizeVaultError(err)), v.Redactor())
	}
	return nil
}

// sanitizeVaultError removes Vault response payloads from errors. Vault
// returns response errors containing the server-provided error strings, which
// can echo request data or secret material.
func sanitizeVaultError(err error) error {
	if err == nil {
		return nil
	}
	var responseErr *vaultapi.ResponseError
	if errors.As(err, &responseErr) {
		return fmt.Errorf("vault request failed with status %d", responseErr.StatusCode)
	}
	return err
}
