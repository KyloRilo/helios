package vault

import (
	"fmt"
	"os"

	vaultapi "github.com/hashicorp/vault/api"
)

type VaultController struct {
	client *vaultapi.Client
	addr   string
}

func NewVaultController(addr, token string) (*VaultController, error) {
	cfg := vaultapi.DefaultConfig()
	if addr != "" {
		cfg.Address = addr
	} else if envAddr := os.Getenv("VAULT_ADDR"); envAddr != "" {
		cfg.Address = envAddr
	}

	client, err := vaultapi.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating vault client: %w", err)
	}

	if token != "" {
		client.SetToken(token)
	} else if envToken := os.Getenv("VAULT_TOKEN"); envToken != "" {
		client.SetToken(envToken)
	}

	return &VaultController{
		client: client,
		addr:   cfg.Address,
	}, nil
}

func (v *VaultController) IsAvailable() bool {
	health, err := v.client.Sys().Health()
	if err != nil {
		return false
	}
	return health.Initialized && !health.Sealed
}

func (v *VaultController) ReadSecret(path string) (map[string]interface{}, error) {
	secret, err := v.client.Logical().Read(path)
	if err != nil {
		return nil, fmt.Errorf("reading secret %s: %w", path, err)
	}
	if secret == nil {
		return nil, nil
	}
	if data, ok := secret.Data["data"].(map[string]interface{}); ok {
		return data, nil
	}
	return secret.Data, nil
}

func (v *VaultController) WriteSecret(path string, data map[string]interface{}) error {
	payload := map[string]interface{}{"data": data}
	_, err := v.client.Logical().Write(path, payload)
	if err != nil {
		return fmt.Errorf("writing secret %s: %w", path, err)
	}
	return nil
}
