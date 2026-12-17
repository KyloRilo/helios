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
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{name: "unquoted assignment", input: "token=topsecret", secret: "topsecret"},
		{name: "colon assignment", input: "password: hunter2", secret: "hunter2"},
		{name: "quoted assignment", input: `token="two word secret"`, secret: "two word secret"},
		{name: "case insensitive key", input: "API_KEY=apikey", secret: "apikey"},
		{name: "aws access key id", input: "AKIA1234567890ABCDEF", secret: "AKIA1234567890ABCDEF"},
		{name: "json double quoted", input: `{"password":"json secret"}`, secret: "json secret"},
		{name: "json single quoted", input: `{'token':'json token'}`, secret: "json token"},
		{name: "json aws access key", input: `{"aws_access_key_id":"AKIA1234567890ABCDEF"}`, secret: "AKIA1234567890ABCDEF"},
		{name: "json secret access key", input: `{"secret_access_key":"json aws secret"}`, secret: "json aws secret"},
		{name: "json aws secret access key", input: `{"aws_secret_access_key":"json aws secret"}`, secret: "json aws secret"},
		{name: "json aws session token", input: `{"aws_session_token":"json aws token"}`, secret: "json aws token"},
		{name: "json gcp api key", input: `{"gcp_api_key":"json gcp key"}`, secret: "json gcp key"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sentinel := errors.New("provider failed")
			_, err := NewRegistryFromFactory(context.Background(), func(context.Context) (*infra.Registry, error) {
				return nil, fmt.Errorf("config %s: %w", tc.input, sentinel)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			msg := err.Error()
			if strings.Contains(msg, tc.secret) {
				t.Fatalf("error leaked %q: %s", tc.secret, msg)
			}
			if !strings.Contains(msg, "[REDACTED]") {
				t.Fatalf("expected redacted marker in %q", msg)
			}
			if !errors.Is(err, sentinel) {
				t.Fatal("sanitized error must preserve errors.Is/errors.As through unwrap")
			}
		})
	}
}
