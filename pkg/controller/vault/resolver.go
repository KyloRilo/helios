package vault

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/secret"
)

// Resolver adapts VaultController to the execution-boundary secret resolver.
type Resolver struct {
	controller *VaultController
	redactor   *secret.Redactor
}

// NewResolver builds a Vault-backed secret resolver.
func NewResolver(controller *VaultController) *Resolver {
	r := &Resolver{controller: controller, redactor: secret.NewRedactor()}
	if controller != nil {
		r.redactor.Add(controller.token)
	}
	return r
}

// Resolve reads a vault reference and returns only the requested field. Errors
// identify the path/field/status without exposing the token or secret payload.
func (r *Resolver) Resolve(ctx context.Context, ref secret.Reference) (string, error) {
	if r == nil || r.controller == nil {
		return "", fmt.Errorf("resolving %s#%s: vault resolver is not configured", ref.Path, ref.Field)
	}
	data, err := r.controller.readSecretContext(ctx, ref.Path)
	if err != nil {
		return "", secret.NewSafeError(fmt.Errorf("resolving %s#%s: %w", ref.Path, ref.Field, err), r.redactor)
	}
	if data == nil {
		return "", fmt.Errorf("resolving %s#%s: secret not found", ref.Path, ref.Field)
	}
	value, ok := data[ref.Field]
	if !ok {
		return "", fmt.Errorf("resolving %s#%s: field not found", ref.Path, ref.Field)
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("resolving %s#%s: field is not a string", ref.Path, ref.Field)
	}
	r.redactor.Add(text)
	r.controller.rememberSecret(text)
	return text, nil
}
