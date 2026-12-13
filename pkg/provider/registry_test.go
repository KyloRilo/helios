package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
)

func TestNewRegistryFromFactoryNilFactory(t *testing.T) {
	_, err := NewRegistryFromFactory(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "no registry factory configured") {
		t.Fatalf("expected descriptive nil factory error, got %v", err)
	}
}

func TestNewRegistryFromFactoryNilRegistry(t *testing.T) {
	_, err := NewRegistryFromFactory(context.Background(), func(context.Context) (*infra.Registry, error) {
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "nil registry without error") {
		t.Fatalf("expected descriptive nil registry error, got %v", err)
	}
}

func TestNewRegistryFromFactoryRedactsSecretsFromMessage(t *testing.T) {
	sentinel := errors.New("provider failed")
	_, err := NewRegistryFromFactory(context.Background(), func(context.Context) (*infra.Registry, error) {
		return nil, fmt.Errorf("config token=\"two word secret\" password: hunter2 aws_access_key_id=AKIA1234567890ABCDEF: %w", sentinel)
	})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, leaked := range []string{"two word secret", "hunter2", "AKIA1234567890ABCDEF"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("error leaked %q: %s", leaked, msg)
		}
	}
	if !strings.Contains(msg, "[REDACTED]") {
		t.Fatalf("expected redacted marker in %q", msg)
	}
	if !errors.Is(err, sentinel) {
		t.Fatal("sanitized error must preserve errors.Is/errors.As through unwrap")
	}
}
