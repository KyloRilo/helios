package infra

import (
	"fmt"
	"sort"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ServiceExpander converts a high-level service definition into provider-specific
// infrastructure resources. This is Core's internal expansion mechanism —
// users declare services, expanders produce the low-level resource graph.
type ServiceExpander interface {
	// Expand takes a service-level DesiredResource and returns a Construct
	// containing the provider-specific resources needed to realize that service.
	Expand(clusterName string, resource model.DesiredResource) (Construct, error)

	// Provider returns the provider name this expander handles.
	Provider() string
}

// ExpanderRegistry maps provider names to ServiceExpanders.
type ExpanderRegistry struct {
	expanders map[string]ServiceExpander
}

func NewExpanderRegistry() *ExpanderRegistry {
	return &ExpanderRegistry{expanders: make(map[string]ServiceExpander)}
}

func (r *ExpanderRegistry) Register(e ServiceExpander) error {
	name := e.Provider()
	if _, exists := r.expanders[name]; exists {
		return fmt.Errorf("expander already registered for provider %q", name)
	}
	r.expanders[name] = e
	return nil
}

func (r *ExpanderRegistry) Get(provider string) (ServiceExpander, bool) {
	e, ok := r.expanders[provider]
	return e, ok
}

// ExpandServices takes a service-level DesiredState and returns an expanded
// DesiredState containing provider-specific infrastructure resources.
// Services whose provider has no registered expander are passed through unchanged.
func ExpandServices(state *model.DesiredState, registry *ExpanderRegistry) (*model.DesiredState, error) {
	if state == nil {
		return nil, fmt.Errorf("desired state is nil")
	}

	cluster := NewCluster(state.ClusterName)
	var passthrough []model.DesiredResource

	for _, resource := range state.Resources {
		expander, ok := registry.Get(resource.Provider)
		if !ok {
			passthrough = append(passthrough, resource)
			continue
		}

		construct, err := expander.Expand(state.ClusterName, resource)
		if err != nil {
			return nil, fmt.Errorf("expanding service %q: %w", resource.ID.Name, err)
		}

		cluster.Add(construct)
	}

	var expandedResources []model.DesiredResource

	if len(cluster.Constructs()) > 0 {
		nodes, err := cluster.Synthesize()
		if err != nil {
			return nil, fmt.Errorf("synthesizing expanded resources: %w", err)
		}

		for _, node := range nodes {
			expandedResources = append(expandedResources, desiredResourceFromNode(state.ClusterID, node))
		}
	}

	expandedResources = append(expandedResources, passthrough...)

	sort.Slice(expandedResources, func(i, j int) bool {
		return expandedResources[i].ID.Name < expandedResources[j].ID.Name
	})

	return &model.DesiredState{
		SchemaVersion: state.SchemaVersion,
		ClusterID:     state.ClusterID,
		ClusterName:   state.ClusterName,
		Revision:      state.Revision,
		Resources:     expandedResources,
	}, nil
}

func desiredResourceFromNode(clusterID string, node *compute.Node) model.DesiredResource {
	r := model.DesiredResource{
		ID: model.ResourceID{
			Cluster: clusterID,
			Name:    node.Name,
			Scope:   node.Scope,
		},
		ResourceType: node.ResourceType,
		DependsOn:    node.DependsOn,
		Properties:   node.Properties,
	}

	if node.Image != "" || node.Cmd != "" || node.Hostname != "" {
		r.Service = model.ServiceSpec{
			Image:      node.Image,
			Command:    node.Cmd,
			Entrypoint: node.Entrypoint,
			WorkingDir: node.WorkingDir,
			User:       node.User,
			Hostname:   node.Hostname,
			Restart:    string(node.Restart),
			Ports:      node.Ports,
			Volumes:    node.Volumes,
			Labels:     node.Labels,
			Expose:     node.Expose,
			Networks:   node.Networks,
		}
		if node.EnvFile != "" {
			r.Service.EnvFile = node.EnvFile
		}
		if node.Env != nil {
			r.Service.Environment = node.Env
		}
	}

	return r
}

// DockerExpander converts a service spec into Docker container and network resources.
type DockerExpander struct{}

func NewDockerExpander() *DockerExpander {
	return &DockerExpander{}
}

func (e *DockerExpander) Provider() string { return "docker" }

func (e *DockerExpander) Expand(clusterName string, resource model.DesiredResource) (Construct, error) {
	svc := resource.Service
	c := NewConstruct(resource.ID.Name)

	container := &compute.Node{
		Name:         resource.ID.Name,
		Image:        svc.Image,
		Cmd:          svc.Command,
		Entrypoint:   svc.Entrypoint,
		WorkingDir:   svc.WorkingDir,
		User:         svc.User,
		Hostname:     svc.Hostname,
		Restart:      compute.RestartPolicy(svc.Restart),
		Ports:        svc.Ports,
		Volumes:      svc.Volumes,
		Env:          svc.Environment,
		Labels:       svc.Labels,
		Expose:       svc.Expose,
		Networks:     svc.Networks,
		EnvFile:      svc.EnvFile,
		ResourceType: compute.ResContainer,
		Status:       compute.Ready,
		DependsOn:    resource.DependsOn,
	}

	if svc.Build != nil {
		container.Context = &compute.Context{
			Path:   svc.Build.Context,
			File:   svc.Build.Dockerfile,
			Args:   svc.Build.Args,
			Target: svc.Build.Target,
		}
	}

	if len(svc.Healthchecks) > 0 && svc.Healthchecks[0].Test != "" {
		hc := svc.Healthchecks[0]
		container.Healthcheck = &compute.Healthcheck{
			Test:        hc.Test,
			Interval:    hc.Interval,
			Timeout:     hc.Timeout,
			Retries:     hc.Retries,
			StartPeriod: hc.StartPeriod,
		}
	}

	if svc.Resources != nil {
		container.Resources = &compute.Resources{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}
	}

	if err := c.AddResource(container); err != nil {
		return nil, err
	}

	return c, nil
}
