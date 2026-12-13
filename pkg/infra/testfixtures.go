package infra

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// FakeProvider is a configurable test provider that can simulate present, missing,
// changed, unhealthy, unknown, and error states for each resource.
type FakeProvider struct {
	ProviderName string

	mtx          sync.Mutex
	resources    map[string]*FakeResource
	generations  map[string]int
	createDelay  time.Duration
	inspectDelay time.Duration
}

// FakeResource describes how a resource should behave in the fake provider.
type FakeResource struct {
	Name       string
	ProviderID string
	Status     model.ObservationStatus
	Health     model.ResourceHealth
	Attrs      map[string]string
	Error      string

	CreateErr  error
	StartErr   error
	StopErr    error
	RemoveErr  error
	InspectErr error
}

// NewFakeProvider creates a fake provider with no resources.
func NewFakeProvider(name string) *FakeProvider {
	return &FakeProvider{
		ProviderName: name,
		resources:    make(map[string]*FakeResource),
		generations:  make(map[string]int),
	}
}

// AddResource registers a resource in the fake provider.
func (p *FakeProvider) AddResource(r *FakeResource) {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	p.resources[r.Name] = r
}

// Generation returns the number of successful Create calls for a resource.
func (p *FakeProvider) Generation(name string) int {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	return p.generations[name]
}

// SetCreateDelay adds artificial latency to Create calls.
func (p *FakeProvider) SetCreateDelay(d time.Duration) { p.createDelay = d }

// SetInspectDelay adds artificial latency to Inspect calls.
func (p *FakeProvider) SetInspectDelay(d time.Duration) { p.inspectDelay = d }

func (p *FakeProvider) Name() string { return p.ProviderName }

func (p *FakeProvider) SupportedTypes() []compute.ResourceType {
	return []compute.ResourceType{compute.ResContainer}
}

func (p *FakeProvider) Supports(rt compute.ResourceType) bool {
	return rt == compute.ResContainer
}

func (p *FakeProvider) Capabilities() []ResourceCapability {
	return []ResourceCapability{DefaultCapabilities(compute.ResContainer)}
}

func (p *FakeProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	if p.createDelay > 0 {
		select {
		case <-time.After(p.createDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	p.mtx.Lock()
	defer p.mtx.Unlock()

	r, ok := p.resources[node.Name]
	if ok && r.CreateErr != nil {
		return "", r.CreateErr
	}

	p.generations[node.Name]++
	id := fmt.Sprintf("fake-%s", node.Name)
	if r == nil {
		p.resources[node.Name] = &FakeResource{
			Name:       node.Name,
			ProviderID: id,
			Status:     model.ObsFound,
			Health:     model.HealthHealthy,
		}
	} else {
		r.ProviderID = id
		r.Status = model.ObsFound
	}
	return id, nil
}

func (p *FakeProvider) Start(_ context.Context, node *compute.Node) error {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	r, ok := p.resources[node.Name]
	if ok && r.StartErr != nil {
		return r.StartErr
	}
	return nil
}

func (p *FakeProvider) Stop(_ context.Context, node *compute.Node) error {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	r, ok := p.resources[node.Name]
	if ok && r.StopErr != nil {
		return r.StopErr
	}
	return nil
}

func (p *FakeProvider) Remove(_ context.Context, node *compute.Node) error {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	r, ok := p.resources[node.Name]
	if ok && r.RemoveErr != nil {
		return r.RemoveErr
	}
	delete(p.resources, node.Name)
	return nil
}

func (p *FakeProvider) Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	if p.inspectDelay > 0 {
		select {
		case <-time.After(p.inspectDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.mtx.Lock()
	defer p.mtx.Unlock()

	r, ok := p.resources[node.Name]
	if !ok {
		obs := model.NewNotFoundResource("test", node.Name, p.ProviderName, "fake")
		return &obs, nil
	}

	if r.InspectErr != nil {
		return nil, r.InspectErr
	}

	obs := model.ObservedResource{
		ID:         model.ResourceID{Cluster: "test", Name: r.Name},
		Provider:   p.ProviderName,
		ProviderID: r.ProviderID,
		Status:     r.Status,
		Health:     r.Health,
		Attrs:      r.Attrs,
		Declared:   true,
		ObservedAt: time.Now().UTC(),
		Source:     "fake",
		Error:      r.Error,
	}
	return &obs, nil
}

func (p *FakeProvider) List(_ context.Context, _ compute.ResourceType) ([]*compute.Node, error) {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	var nodes []*compute.Node
	for name, r := range p.resources {
		if r.Status == model.ObsFound {
			nodes = append(nodes, &compute.Node{Name: name, Id: r.ProviderID})
		}
	}
	return nodes, nil
}

// DesiredStateFixture builds a DesiredState for testing.
func DesiredStateFixture(clusterName, revision string, resources ...DesiredResourceFixture) *model.DesiredState {
	ds := &model.DesiredState{
		SchemaVersion: 1,
		ClusterID:     model.ClusterID(clusterName),
		ClusterName:   clusterName,
		Revision:      revision,
		Resources:     make([]model.DesiredResource, len(resources)),
	}
	for i, r := range resources {
		ds.Resources[i] = model.DesiredResource{
			ID:        model.ResourceID{Cluster: clusterName, Name: r.Name},
			Provider:  r.Provider,
			DependsOn: r.DependsOn,
			Service: model.ServiceSpec{
				Image:   r.Image,
				Command: r.Command,
				Ports:   r.Ports,
			},
		}
	}
	return ds
}

// DesiredResourceFixture describes a resource for DesiredStateFixture.
type DesiredResourceFixture struct {
	Name      string
	Provider  string
	Image     string
	Command   string
	Ports     map[string]string
	DependsOn []string
}

// ResourceStateFixture builds a ClusterResourceState for testing.
func ResourceStateFixture(clusterName string, resources ...ResourceStateEntry) *model.ClusterResourceState {
	crs := &model.ClusterResourceState{
		ClusterID:   model.ClusterID(clusterName),
		ClusterName: clusterName,
		Resources:   make([]model.ResourceState, len(resources)),
		UpdatedAt:   time.Now().UTC(),
	}
	for i, r := range resources {
		rs := model.ResourceState{
			ID:         model.ResourceID{Cluster: clusterName, Name: r.Name},
			Provider:   r.Provider,
			ProviderID: r.ProviderID,
			Status:     r.Status,
			Managed:    true,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if r.ObsStatus != "" {
			rs.LastObservation = &model.ObservationSnapshot{
				Status:     r.ObsStatus,
				Health:     r.Health,
				ObservedAt: r.ObservedAt,
				Error:      r.Error,
			}
		}
		crs.Resources[i] = rs
	}
	return crs
}

// ResourceStateEntry describes a resource for ResourceStateFixture.
type ResourceStateEntry struct {
	Name       string
	Provider   string
	ProviderID string
	Status     model.ResourceStatus
	ObsStatus  model.ObservationStatus
	Health     model.ResourceHealth
	ObservedAt time.Time
	Error      string
}
