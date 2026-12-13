package infra

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// Operation represents a lifecycle operation on a resource.
type Operation string

const (
	OpCreate  Operation = "create"
	OpStart   Operation = "start"
	OpStop    Operation = "stop"
	OpRemove  Operation = "remove"
	OpInspect Operation = "inspect"
)

// ResourceCapability describes the operations a provider supports for a resource type.
type ResourceCapability struct {
	Type       compute.ResourceType
	Operations []Operation
}

func (rc ResourceCapability) SupportsOp(op Operation) bool {
	for _, o := range rc.Operations {
		if o == op {
			return true
		}
	}
	return false
}

// DefaultCapabilities returns standard capabilities based on a resource type's
// lifecycle category. Full-lifecycle types get all operations; create/destroy-only
// types omit start and stop.
func DefaultCapabilities(rt compute.ResourceType) ResourceCapability {
	if rt.IsStartable() {
		return ResourceCapability{
			Type:       rt,
			Operations: []Operation{OpCreate, OpStart, OpStop, OpRemove, OpInspect},
		}
	}
	return ResourceCapability{
		Type:       rt,
		Operations: []Operation{OpCreate, OpRemove, OpInspect},
	}
}

// Provider is the generalized interface for infrastructure backends.
// Each provider implements lifecycle operations for its supported resource types.
// This evolves the existing CtrlShim interface to support multiple resource types
// and observation.
type Provider interface {
	// Name returns the provider identifier (e.g., "docker", "aws", "gcp").
	Name() string

	// SupportedTypes returns the resource types this provider can manage.
	SupportedTypes() []compute.ResourceType

	// Supports returns true if the provider handles the given resource type.
	Supports(rt compute.ResourceType) bool

	// Capabilities returns the lifecycle operations supported per resource type.
	Capabilities() []ResourceCapability

	// Create provisions a new resource and returns its provider-generated ID.
	Create(ctx context.Context, node *compute.Node) (string, error)

	// Start activates a previously created resource. Returns an error for
	// non-startable resource types.
	Start(ctx context.Context, node *compute.Node) error

	// Stop deactivates a running resource. Returns an error for
	// non-startable resource types.
	Stop(ctx context.Context, node *compute.Node) error

	// Remove destroys a resource.
	Remove(ctx context.Context, node *compute.Node) error

	// Inspect queries the provider for the current state of a resource,
	// returning an observation. This is the foundation for drift detection
	// and reconciliation.
	Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error)

	// List returns all resources of a given type known to the provider.
	List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error)
}

// CreateStartBehavior is an optional interface for providers whose Create
// operation already starts a resource, making a separate Start call invalid.
type CreateStartBehavior interface {
	StartsOnCreate(resourceType compute.ResourceType) bool
}

// RequiresStartAfterCreate reports whether a resource needs a separate Start
// call after Create. It defaults to true for startable resources unless the
// provider implements CreateStartBehavior and opts out. A missing provider is
// an error, never a reason to skip the start.
func RequiresStartAfterCreate(registry *Registry, rt compute.ResourceType) (bool, error) {
	if !rt.IsStartable() {
		return false, nil
	}
	if registry == nil {
		return false, fmt.Errorf("no provider registry configured for resource type %q", rt)
	}
	provider, err := registry.ForType(rt)
	if err != nil {
		return false, err
	}
	behavior, ok := provider.(CreateStartBehavior)
	return !ok || !behavior.StartsOnCreate(rt), nil
}

// Builder is an optional interface for providers that support image/artifact builds.
type Builder interface {
	Build(ctx context.Context, node *compute.Node) error
}

// Waiter is an optional interface for providers that support waiting for
// resource exit (e.g., container exit codes).
type Waiter interface {
	WaitForExit(ctx context.Context, node *compute.Node) (int64, error)
}

// NetworkManager is an optional interface for providers that support
// network operations beyond the resource lifecycle (e.g., connecting
// a container to a network).
type NetworkManager interface {
	CreateNetwork(ctx context.Context, name string) error
	RemoveNetwork(ctx context.Context, name string) error
	ConnectNetwork(ctx context.Context, resourceID, networkName string) error
}
