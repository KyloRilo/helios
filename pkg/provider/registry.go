package provider

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/infra"
	dockerprovider "github.com/KyloRilo/helios/pkg/provider/docker"
)

// NewRegistry builds a registry from the supplied providers.
func NewRegistry(providers ...infra.Provider) (*infra.Registry, error) {
	reg := infra.NewRegistry()
	for _, p := range providers {
		if p == nil {
			return nil, fmt.Errorf("cannot register a nil provider")
		}
		if err := reg.Register(p); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// RegistryFactory constructs the production provider registry. Composition
// roots depend on this seam so initialization failures can be tested without
// requiring a live Docker daemon.
type RegistryFactory func(ctx context.Context) (*infra.Registry, error)

// NewRegistryFromFactory invokes a RegistryFactory and guarantees a non-nil
// registry on success. A nil factory or a nil registry is treated as an
// initialization failure so composition roots fail closed.
func NewRegistryFromFactory(ctx context.Context, factory RegistryFactory) (*infra.Registry, error) {
	if factory == nil {
		return nil, fmt.Errorf("provider registry initialization: nil factory")
	}
	registry, err := factory(ctx)
	if err != nil {
		return nil, fmt.Errorf("provider registry initialization: %w", err)
	}
	if registry == nil {
		return nil, fmt.Errorf("provider registry initialization: factory returned nil registry")
	}
	return registry, nil
}

// NewDefaultRegistry builds the production provider set for the current
// Helios deployment. Docker is required for container workloads.
func NewDefaultRegistry(ctx context.Context) (*infra.Registry, error) {
	docker, err := dockerprovider.New(ctx)
	if err != nil {
		return nil, err
	}
	return NewRegistry(docker)
}

// NewDefaultExpanderRegistry returns the built-in service expanders for the
// providers registered by NewDefaultRegistry. AWS is opt-in until its provider
// is explicitly configured.
func NewDefaultExpanderRegistry() *infra.ExpanderRegistry {
	reg := infra.NewExpanderRegistry()
	_ = reg.Register(infra.NewDockerExpander())
	return reg
}
