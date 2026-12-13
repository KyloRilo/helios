package infra

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ResourceController dispatches lifecycle operations to the correct provider
// based on a node's resource type, applying status guardrails before delegation.
// This evolves the CompImpl pattern to be registry-aware and multi-provider.
type ResourceController struct {
	registry *Registry
}

func NewResourceController(registry *Registry) *ResourceController {
	return &ResourceController{registry: registry}
}

func (rc *ResourceController) Registry() *Registry {
	return rc.registry
}

func (rc *ResourceController) Create(ctx context.Context, node *compute.Node) (string, error) {
	p, err := rc.resolve(node, OpCreate)
	if err != nil {
		return "", err
	}

	if err := rc.validateStatus(node, OpCreate); err != nil {
		return "", err
	}

	id, err := p.Create(ctx, node)
	if err != nil {
		node.Status = compute.Error
		return "", err
	}

	node.Id = id
	node.Status = compute.Created
	return id, nil
}

func (rc *ResourceController) Start(ctx context.Context, node *compute.Node) error {
	p, err := rc.resolve(node, OpStart)
	if err != nil {
		return err
	}

	if err := rc.validateStatus(node, OpStart); err != nil {
		return err
	}

	if err := p.Start(ctx, node); err != nil {
		node.Status = compute.Error
		return err
	}

	node.Status = compute.Up
	return nil
}

func (rc *ResourceController) Stop(ctx context.Context, node *compute.Node) error {
	p, err := rc.resolve(node, OpStop)
	if err != nil {
		return err
	}

	if err := rc.validateStatus(node, OpStop); err != nil {
		return err
	}

	if err := p.Stop(ctx, node); err != nil {
		node.Status = compute.Error
		return err
	}

	node.Status = compute.Down
	return nil
}

func (rc *ResourceController) Remove(ctx context.Context, node *compute.Node) error {
	p, err := rc.resolve(node, OpRemove)
	if err != nil {
		return err
	}

	if err := rc.validateStatus(node, OpRemove); err != nil {
		return err
	}

	if err := p.Remove(ctx, node); err != nil {
		node.Status = compute.Error
		return err
	}

	node.Status = compute.Destroyed
	return nil
}

func (rc *ResourceController) Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	p, err := rc.resolve(node, OpInspect)
	if err != nil {
		return nil, err
	}
	return p.Inspect(ctx, node)
}

func (rc *ResourceController) Build(ctx context.Context, node *compute.Node) error {
	p, err := rc.registry.ForNode(node)
	if err != nil {
		return err
	}
	builder, ok := p.(Builder)
	if !ok {
		return fmt.Errorf("provider %q does not support builds", p.Name())
	}
	return builder.Build(ctx, node)
}

func (rc *ResourceController) WaitForExit(ctx context.Context, node *compute.Node) (int64, error) {
	p, err := rc.registry.ForNode(node)
	if err != nil {
		return 0, err
	}
	waiter, ok := p.(Waiter)
	if !ok {
		return 0, fmt.Errorf("provider %q does not support wait-for-exit", p.Name())
	}
	return waiter.WaitForExit(ctx, node)
}

// TranslateResource translates a single desired resource into provider-specific
// configuration by dispatching to the provider's Translator implementation.
func (rc *ResourceController) TranslateResource(resource model.DesiredResource) (*ResourceTranslation, error) {
	rt := resource.EffectiveType()
	p, err := rc.registry.ForType(rt)
	if err != nil {
		return nil, fmt.Errorf("translating %s: %w", resource.ID, err)
	}
	translator, ok := p.(Translator)
	if !ok {
		return nil, fmt.Errorf("provider %q does not support resource translation", p.Name())
	}
	return translator.Translate(resource)
}

// ValidateResource checks that a desired resource's configuration is valid
// for its target provider without translating it.
func (rc *ResourceController) ValidateResource(resource model.DesiredResource) error {
	rt := resource.EffectiveType()
	p, err := rc.registry.ForType(rt)
	if err != nil {
		return fmt.Errorf("validating %s: %w", resource.ID, err)
	}
	translator, ok := p.(Translator)
	if !ok {
		return fmt.Errorf("provider %q does not support resource validation", p.Name())
	}
	return translator.ValidateResource(resource)
}

// TranslateAll translates all resources in a desired state, returning
// translations in the same order. Stops on the first translation error.
func (rc *ResourceController) TranslateAll(desired *model.DesiredState) ([]*ResourceTranslation, error) {
	translations := make([]*ResourceTranslation, 0, len(desired.Resources))
	for _, r := range desired.Resources {
		t, err := rc.TranslateResource(r)
		if err != nil {
			return nil, err
		}
		translations = append(translations, t)
	}
	return translations, nil
}

func (rc *ResourceController) resolve(node *compute.Node, op Operation) (Provider, error) {
	if err := rc.registry.ValidateOperation(node, op); err != nil {
		return nil, err
	}
	return rc.registry.ForNode(node)
}

var statusForOp = map[Operation]struct {
	startable    []compute.Status
	nonStartable []compute.Status
}{
	OpCreate: {
		startable:    []compute.Status{compute.Ready, compute.Destroyed},
		nonStartable: []compute.Status{compute.Ready, compute.Destroyed},
	},
	OpStart: {
		startable:    []compute.Status{compute.Created, compute.Down},
		nonStartable: nil,
	},
	OpStop: {
		startable:    []compute.Status{compute.Up},
		nonStartable: nil,
	},
	OpRemove: {
		startable:    []compute.Status{compute.Created, compute.Down},
		nonStartable: []compute.Status{compute.Created},
	},
}

func (rc *ResourceController) validateStatus(node *compute.Node, op Operation) error {
	rules, ok := statusForOp[op]
	if !ok {
		return nil
	}

	var expected []compute.Status
	if node.EffectiveType().IsStartable() {
		expected = rules.startable
	} else {
		expected = rules.nonStartable
	}

	if expected == nil {
		return fmt.Errorf("operation %q not valid for resource type %q", op, node.EffectiveType())
	}

	for _, s := range expected {
		if node.Status == s {
			return nil
		}
	}

	return fmt.Errorf(
		"node %q is %s; %s requires one of %v",
		node.Name, node.Status, op, expected,
	)
}
