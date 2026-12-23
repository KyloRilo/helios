package infra

import (
	"fmt"
	"sort"
	"sync"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

// Registry maps resource types to providers. A single registry can serve
// a cluster that uses multiple providers (e.g., Docker for containers,
// AWS for cloud infrastructure).
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
	typeMap   map[compute.ResourceType]Provider
}

func NewRegistry() *Registry {
	return &Registry{
		providers: make(map[string]Provider),
		typeMap:   make(map[compute.ResourceType]Provider),
	}
}

// Register adds a provider. All resource types it supports are mapped.
// Returns an error if any resource type is already claimed by another provider.
func (r *Registry) Register(p Provider) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.providers[p.Name()]; exists {
		return fmt.Errorf("provider %q already registered", p.Name())
	}

	for _, rt := range p.SupportedTypes() {
		if existing, ok := r.typeMap[rt]; ok {
			return fmt.Errorf("resource type %q already claimed by provider %q", rt, existing.Name())
		}
	}

	r.providers[p.Name()] = p
	for _, rt := range p.SupportedTypes() {
		r.typeMap[rt] = p
	}
	return nil
}

// ForType returns the provider that handles the given resource type.
func (r *Registry) ForType(rt compute.ResourceType) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if rt == "" {
		rt = compute.ResContainer
	}
	p, ok := r.typeMap[rt]
	if !ok {
		return nil, fmt.Errorf("no provider registered for resource type %q", rt)
	}
	return p, nil
}

// ForNode returns the provider for a node based on its effective resource type.
func (r *Registry) ForNode(node *compute.Node) (Provider, error) {
	return r.ForType(node.EffectiveType())
}

// Get returns a provider by name.
func (r *Registry) Get(name string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[name]
	return p, ok
}

// Providers returns all registered providers.
func (r *Registry) Providers() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]Provider, 0, len(r.providers))
	for _, p := range r.providers {
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name() < result[j].Name()
	})
	return result
}

// SupportedTypes returns all resource types that have a registered provider.
func (r *Registry) SupportedTypes() []compute.ResourceType {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]compute.ResourceType, 0, len(r.typeMap))
	for rt := range r.typeMap {
		result = append(result, rt)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i] < result[j]
	})
	return result
}

// CapabilityFor returns the capability declaration for a resource type.
// Returns an error if no provider handles that type.
func (r *Registry) CapabilityFor(rt compute.ResourceType) (ResourceCapability, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if rt == "" {
		rt = compute.ResContainer
	}
	p, ok := r.typeMap[rt]
	if !ok {
		return ResourceCapability{}, fmt.Errorf("no provider registered for resource type %q", rt)
	}
	for _, cap := range p.Capabilities() {
		if cap.Type == rt {
			return cap, nil
		}
	}
	return DefaultCapabilities(rt), nil
}

// ValidateNode checks that a node's resource type is supported and returns an
// error if no provider is registered.
func (r *Registry) ValidateNode(node *compute.Node) error {
	_, err := r.ForNode(node)
	if err != nil {
		return fmt.Errorf("validation failed for %q: %w", node.Name, err)
	}
	return nil
}

// ValidateOperation checks that the given operation is supported for a node's
// resource type.
func (r *Registry) ValidateOperation(node *compute.Node, op Operation) error {
	cap, err := r.CapabilityFor(node.EffectiveType())
	if err != nil {
		return fmt.Errorf("validation failed for %q: %w", node.Name, err)
	}
	if !cap.SupportsOp(op) {
		return fmt.Errorf("operation %q not supported for resource type %q", op, node.EffectiveType())
	}
	return nil
}
