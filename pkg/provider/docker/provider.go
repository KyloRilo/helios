package docker

import (
	"context"
	"fmt"
	"time"

	compCtrl "github.com/KyloRilo/helios/pkg/controller/compute"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/containerd/errdefs"
)

var (
	_ infra.Provider       = (*Provider)(nil)
	_ infra.Builder        = (*Provider)(nil)
	_ infra.Waiter         = (*Provider)(nil)
	_ infra.NetworkManager = (*Provider)(nil)
	_ infra.Translator     = (*Provider)(nil)
)

// Controller is the legacy Docker compute surface used by the provider.
type Controller interface {
	CreateNetwork(ctx context.Context, name string) error
	RemoveNetwork(ctx context.Context, name string) error
	ConnectNetwork(ctx context.Context, containerNameOrID, networkName string) error
	BuildImage(ctx context.Context, node *compute.Node) (string, error)
	CreateNode(ctx context.Context, node *compute.Node) (string, error)
	StartNode(ctx context.Context, node *compute.Node) error
	ListNodes(ctx context.Context) ([]*compute.Node, error)
	StopNode(ctx context.Context, node *compute.Node) error
	RemoveNode(ctx context.Context, node *compute.Node) error
	NodeStatus(ctx context.Context, node *compute.Node) (compute.Status, error)
	InspectNode(ctx context.Context, node *compute.Node) (*compute.Node, error)
	WaitForExit(ctx context.Context, node *compute.Node) (int64, error)
}

// Provider adapts the existing Docker compute controller to infra.Provider.
type Provider struct {
	controller Controller
}

func New(ctx context.Context) (*Provider, error) {
	ctrl, err := compCtrl.NewComputeController(ctx, compCtrl.ControllerArgs{})
	if err != nil {
		return nil, fmt.Errorf("creating Docker provider: %w", err)
	}
	return &Provider{controller: ctrl}, nil
}

func NewWithController(controller Controller) (*Provider, error) {
	if controller == nil {
		return nil, fmt.Errorf("docker provider requires a compute controller")
	}
	return &Provider{controller: controller}, nil
}

func (p *Provider) Name() string { return "docker" }

func (p *Provider) SupportedTypes() []compute.ResourceType {
	return []compute.ResourceType{compute.ResContainer}
}

func (p *Provider) Supports(rt compute.ResourceType) bool {
	return rt == "" || rt == compute.ResContainer
}

func (p *Provider) Capabilities() []infra.ResourceCapability {
	return []infra.ResourceCapability{infra.DefaultCapabilities(compute.ResContainer)}
}

func (p *Provider) Create(ctx context.Context, node *compute.Node) (string, error) {
	if !p.Supports(node.EffectiveType()) {
		return "", fmt.Errorf("docker provider does not support resource type %s", node.EffectiveType())
	}
	if err := compute.ValidateImageSource(node.Image, node.Context); err != nil {
		return "", fmt.Errorf("invalid image/build configuration for %s: %w", node.Name, err)
	}
	if err := compute.ValidateHealthchecks(node.AllHealthchecks()); err != nil {
		return "", fmt.Errorf("invalid healthchecks for %s: %w", node.Name, err)
	}
	return p.controller.CreateNode(ctx, node)
}

func (p *Provider) Start(ctx context.Context, node *compute.Node) error {
	if !p.Supports(node.EffectiveType()) {
		return fmt.Errorf("docker provider does not support resource type %s", node.EffectiveType())
	}
	return p.controller.StartNode(ctx, node)
}

func (p *Provider) Stop(ctx context.Context, node *compute.Node) error {
	if !p.Supports(node.EffectiveType()) {
		return fmt.Errorf("docker provider does not support resource type %s", node.EffectiveType())
	}
	return p.controller.StopNode(ctx, node)
}

func (p *Provider) Remove(ctx context.Context, node *compute.Node) error {
	if !p.Supports(node.EffectiveType()) {
		return fmt.Errorf("docker provider does not support resource type %s", node.EffectiveType())
	}
	return p.controller.RemoveNode(ctx, node)
}

func (p *Provider) Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	if !p.Supports(node.EffectiveType()) {
		return nil, fmt.Errorf("docker provider does not support resource type %s", node.EffectiveType())
	}
	if node.Id == "" {
		obs := model.NewNotFoundResource("", node.Name, p.Name(), "inspect")
		return &obs, nil
	}

	inspected, err := p.controller.InspectNode(ctx, node)
	if err != nil {
		if errdefs.IsNotFound(err) {
			obs := model.NewNotFoundResource("", node.Name, p.Name(), "inspect")
			return &obs, nil
		}
		return nil, err
	}

	status := inspected.Status
	obs := model.NewFoundResource("", node.Name, p.Name(), node.Id, "inspect")
	obs.ObservedAt = time.Now().UTC()
	obs.Attrs = map[string]string{"status": string(status)}
	if inspected.Image != "" {
		obs.Attrs["image"] = inspected.Image
	}
	switch status {
	case compute.Up:
		obs.Health = model.HealthHealthy
	case compute.Created, compute.Down:
		obs.Health = model.HealthUnhealthy
	case compute.Error:
		obs.Health = model.HealthUnhealthy
	default:
		obs.Health = model.HealthUnknown
	}
	return &obs, nil
}

func (p *Provider) List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error) {
	if rt != "" && rt != compute.ResContainer {
		return nil, fmt.Errorf("docker provider does not support resource type %s", rt)
	}
	nodes, err := p.controller.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		node.ResourceType = compute.ResContainer
	}
	return nodes, nil
}

func (p *Provider) Build(ctx context.Context, node *compute.Node) error {
	if err := compute.ValidateImageSource(node.Image, node.Context); err != nil {
		return fmt.Errorf("invalid image/build configuration for %s: %w", node.Name, err)
	}
	_, err := p.controller.BuildImage(ctx, node)
	return err
}

func (p *Provider) WaitForExit(ctx context.Context, node *compute.Node) (int64, error) {
	return p.controller.WaitForExit(ctx, node)
}

func (p *Provider) CreateNetwork(ctx context.Context, name string) error {
	return p.controller.CreateNetwork(ctx, name)
}

func (p *Provider) RemoveNetwork(ctx context.Context, name string) error {
	return p.controller.RemoveNetwork(ctx, name)
}

func (p *Provider) ConnectNetwork(ctx context.Context, resourceID, networkName string) error {
	return p.controller.ConnectNetwork(ctx, resourceID, networkName)
}

func (p *Provider) ValidateResource(resource model.DesiredResource) error {
	if !p.Supports(resource.EffectiveType()) {
		return &infra.UnsupportedResourceError{
			Provider:     p.Name(),
			ResourceType: resource.EffectiveType(),
			ResourceName: resource.ID.Name,
			Reason:       "unsupported resource type",
		}
	}
	if err := compute.ValidateImageSource(resource.Service.Image, buildContext(resource)); err != nil {
		return fmt.Errorf("container %s: %w", resource.ID.Name, err)
	}
	if err := compute.ValidateHealthchecks(model.HealthcheckSpecsToCompute(resource.Service.Healthchecks)); err != nil {
		return fmt.Errorf("container %s has invalid healthchecks: %w", resource.ID.Name, err)
	}
	return nil
}

func buildContext(resource model.DesiredResource) *compute.Context {
	if resource.Service.Build == nil {
		return nil
	}
	return &compute.Context{
		Path:   resource.Service.Build.Context,
		File:   resource.Service.Build.Dockerfile,
		Args:   resource.Service.Build.Args,
		Target: resource.Service.Build.Target,
	}
}

func (p *Provider) Translate(resource model.DesiredResource) (*infra.ResourceTranslation, error) {
	if err := p.ValidateResource(resource); err != nil {
		return nil, err
	}

	resource = resource.Clone()
	for key := range resource.Properties {
		if key == infra.ProviderMetadataKey || key == "_output_declarations" {
			delete(resource.Properties, key)
		}
	}
	opts := []compute.NodeOption{
		compute.WithName(resource.ID.Name),
		compute.WithScope(resource.ID.Scope),
		compute.WithResourceType(resource.EffectiveType()),
		compute.WithCmd(resource.Service.Command),
		compute.WithEntrypoint(resource.Service.Entrypoint),
		compute.WithPorts(resource.Service.Ports),
		compute.WithExpose(resource.Service.Expose),
		compute.WithVolumes(resource.Service.Volumes),
		compute.WithEnv(resource.Service.Environment),
		compute.WithEnvFile(resource.Service.EnvFile),
		compute.WithHostname(resource.Service.Hostname),
		compute.WithWorkingDir(resource.Service.WorkingDir),
		compute.WithUser(resource.Service.User),
		compute.WithLabels(resource.Service.Labels),
		compute.WithDependsOn(resource.DependsOn),
		compute.WithRestart(compute.RestartPolicy(resource.Service.Restart)),
		compute.WithReplicas(resource.Service.Replicas),
		compute.WithNetworks(resource.Service.Networks),
		compute.WithProperties(resource.Properties),
	}
	if resource.Service.Build != nil {
		opts = append(opts, compute.WithContext(&compute.Context{
			Path:   resource.Service.Build.Context,
			File:   resource.Service.Build.Dockerfile,
			Args:   resource.Service.Build.Args,
			Target: resource.Service.Build.Target,
		}))
	} else if resource.Service.Image != "" {
		opts = append(opts, compute.WithImage(resource.Service.Image))
	}
	if len(resource.Service.Healthchecks) > 0 {
		opts = append(opts, compute.WithHealthchecks(model.HealthcheckSpecsToCompute(resource.Service.Healthchecks)))
	}
	if resource.Service.Resources != nil {
		opts = append(opts, compute.WithResources(&compute.Resources{
			CPULimit:          resource.Service.Resources.CPULimit,
			MemoryLimit:       resource.Service.Resources.MemoryLimit,
			CPUReservation:    resource.Service.Resources.CPUReservation,
			MemoryReservation: resource.Service.Resources.MemoryReservation,
		}))
	}

	return &infra.ResourceTranslation{
		Source:       resource.ID,
		Provider:     p.Name(),
		ResourceType: resource.EffectiveType(),
		Node:         compute.NewNode(opts...),
	}, nil
}
