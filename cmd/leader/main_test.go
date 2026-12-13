package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func TestNewLeaderServiceProviderInitializationFailure(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, errors.New("docker daemon unavailable")
	}

	for _, tc := range []struct {
		name string
		conf *model.LeaderConfig
	}{
		{name: "normal", conf: &model.LeaderConfig{Name: "leader-1"}},
		{name: "bootstrap", conf: &model.LeaderConfig{Name: "leader-1", ManifestPath: "/tmp/cluster.hcl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := newLeaderService(context.Background(), tc.conf, nil)
			if err == nil {
				t.Fatal("expected provider initialization to fail")
			}
			if !strings.Contains(err.Error(), "provider registry initialization") ||
				!strings.Contains(err.Error(), "docker daemon unavailable") {
				t.Fatalf("error must identify phase and wrap cause: %v", err)
			}
			if l != nil {
				t.Fatal("leader must not be constructed after provider initialization failure")
			}
		})
	}
}

func TestNewLeaderServiceRejectsNilRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, nil
	}

	l, err := newLeaderService(context.Background(), &model.LeaderConfig{
		Name:         "leader-1",
		ManifestPath: "/tmp/cluster.hcl",
	}, nil)
	if err == nil {
		t.Fatal("expected nil registry to fail")
	}
	if !strings.Contains(err.Error(), "nil registry") {
		t.Fatalf("expected nil registry error, got %v", err)
	}
	if l != nil {
		t.Fatal("leader must not be constructed with a nil registry")
	}
}

func TestNewLeaderServiceBootstrapUsesInitializedRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	registry := infra.NewRegistry()
	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return registry, nil
	}

	l, err := newLeaderService(context.Background(), &model.LeaderConfig{
		Name:         "leader-1",
		ManifestPath: "/tmp/cluster.hcl",
	}, nil)
	if err != nil {
		t.Fatalf("newLeaderService: %v", err)
	}
	if l == nil || l.GetCore() == nil || l.GetCore().Registry() != registry {
		t.Fatal("bootstrap leader did not use the initialized registry")
	}
}
