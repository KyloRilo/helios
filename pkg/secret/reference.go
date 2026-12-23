package secret

import (
	"context"
	"fmt"
	"strings"
)

const vaultReferencePrefix = "vault:"

// Reference is a supported secret reference. Raw is preserved verbatim for
// durable state; Path and Field are used only by execution-time resolvers.
type Reference struct {
	Raw   string
	Path  string
	Field string
}

// Resolver resolves a secret reference at the execution boundary.
type Resolver interface {
	Resolve(ctx context.Context, ref Reference) (string, error)
}

// ResolverFunc adapts a function into a Resolver.
type ResolverFunc func(context.Context, Reference) (string, error)

func (f ResolverFunc) Resolve(ctx context.Context, ref Reference) (string, error) {
	return f(ctx, ref)
}

// ParseVaultReference parses vault:<path>#<field>. It never returns an error
// containing the raw input so malformed values cannot leak through diagnostics.
func ParseVaultReference(raw string) (Reference, error) {
	if !strings.HasPrefix(raw, vaultReferencePrefix) {
		return Reference{}, fmt.Errorf("secret reference must use %s<path>#<field>", vaultReferencePrefix)
	}
	body := strings.TrimPrefix(raw, vaultReferencePrefix)
	if body == "" || strings.ContainsAny(body, " \t\r\n") {
		return Reference{}, fmt.Errorf("invalid vault reference")
	}
	path, field, ok := strings.Cut(body, "#")
	if !ok || path == "" || field == "" || strings.Contains(field, "#") {
		return Reference{}, fmt.Errorf("invalid vault reference")
	}
	return Reference{Raw: raw, Path: path, Field: field}, nil
}

// IsVaultReference reports whether raw is a fully valid supported reference.
func IsVaultReference(raw string) bool {
	_, err := ParseVaultReference(raw)
	return err == nil
}

// PreserveReference returns the raw reference when value is a valid vault
// reference, otherwise it returns the value unchanged.
func PreserveReference(value string) string {
	return value
}
