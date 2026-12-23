package secret

import (
	"context"
	"strings"
	"testing"
)

func TestResolverFuncAndPreserveReference(t *testing.T) {
	raw := "vault:secret/data/db#password"
	if PreserveReference(raw) != raw || PreserveReference("plain") != "plain" {
		t.Fatal("PreserveReference must return its input")
	}
	called := false
	resolver := ResolverFunc(func(ctx context.Context, ref Reference) (string, error) {
		called = true
		if ref.Raw != raw {
			t.Fatal("resolver function received wrong reference")
		}
		return "value", nil
	})
	ref, _ := ParseVaultReference(raw)
	value, err := resolver.Resolve(context.Background(), ref)
	if err != nil || value != "value" || !called {
		t.Fatal("ResolverFunc did not delegate")
	}
}

func TestParseVaultReference(t *testing.T) {
	raw := "vault:secret/data/db#password"
	ref, err := ParseVaultReference(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if ref.Raw != raw {
		t.Fatal("raw reference not preserved")
	}
	if ref.Path != "secret/data/db" {
		t.Fatalf("path = %q", ref.Path)
	}
	if ref.Field != "password" {
		t.Fatalf("field = %q", ref.Field)
	}
	if !IsVaultReference(raw) {
		t.Fatal("valid reference not recognized")
	}
}

func TestParseVaultReferenceRejectsMalformedInput(t *testing.T) {
	cases := []string{
		"secret/data/db#password",
		"vault:secret/data/db",
		"vault:#password",
		"vault:secret/data/db#",
		"vault:#",
		"vault:secret/data/db#password#extra",
		"vault: secret/data/db#password",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseVaultReference(raw); err == nil {
				t.Fatal("expected malformed reference error")
			}
			if IsVaultReference(raw) {
				t.Fatal("malformed reference recognized as valid")
			}
		})
	}
}

func TestParseVaultReferenceErrorDoesNotEchoValue(t *testing.T) {
	_, err := ParseVaultReference("vault:" + testSentinel)
	if err == nil {
		t.Fatal("expected error")
	}
	assertNoSecret(t, err.Error(), testSentinel)
	if strings.Contains(err.Error(), "vault:"+testSentinel) {
		t.Fatal("error echoed malformed reference")
	}
}
