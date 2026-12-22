package main

import (
	"context"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func TestNewLeaderServiceThreadsConfiguredRetention(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })
	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return infra.NewRegistry(), nil
	}

	l, err := newLeaderService(context.Background(), &model.LeaderConfig{
		Name:                  "leader-1",
		ManifestPath:          "/tmp/cluster.hcl",
		DesiredStateRetention: 3,
	}, nil)
	if err != nil {
		t.Fatalf("newLeaderService: %v", err)
	}
	if got := l.GetCore().DesiredStateRetentionPolicy().Keep; got != 3 {
		t.Fatalf("core retention = %d, want 3", got)
	}
}

func TestNewLeaderServiceDefaultsRetention(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })
	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return infra.NewRegistry(), nil
	}

	l, err := newLeaderService(context.Background(), &model.LeaderConfig{
		Name:         "leader-1",
		ManifestPath: "/tmp/cluster.hcl",
	}, nil)
	if err != nil {
		t.Fatalf("newLeaderService: %v", err)
	}
	if got := l.GetCore().DesiredStateRetentionPolicy().Keep; got != model.DefaultDesiredStateRetention {
		t.Fatalf("core retention = %d, want default %d", got, model.DefaultDesiredStateRetention)
	}
}
