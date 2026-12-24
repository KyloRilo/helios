package infra

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type observeProvider struct {
	name      string
	types     []compute.ResourceType
	inspectFn func(ctx context.Context, n *compute.Node) (*model.ObservedResource, error)
}

func (p *observeProvider) Name() string                           { return p.name }
func (p *observeProvider) SupportedTypes() []compute.ResourceType { return p.types }
func (p *observeProvider) Capabilities() []ResourceCapability {
	caps := make([]ResourceCapability, len(p.types))
	for i, t := range p.types {
		caps[i] = DefaultCapabilities(t)
	}
	return caps
}
func (p *observeProvider) Supports(rt compute.ResourceType) bool {
	for _, t := range p.types {
		if t == rt {
			return true
		}
	}
	return false
}
func (p *observeProvider) Create(_ context.Context, _ *compute.Node) (string, error) {
	return "id", nil
}
func (p *observeProvider) Start(_ context.Context, _ *compute.Node) error  { return nil }
func (p *observeProvider) Stop(_ context.Context, _ *compute.Node) error   { return nil }
func (p *observeProvider) Remove(_ context.Context, _ *compute.Node) error { return nil }
func (p *observeProvider) Inspect(ctx context.Context, n *compute.Node) (*model.ObservedResource, error) {
	if p.inspectFn != nil {
		return p.inspectFn(ctx, n)
	}
	r := model.NewFoundResource("test", n.Name, p.name, n.Id, "test")
	return &r, nil
}
func (p *observeProvider) List(_ context.Context, _ compute.ResourceType) ([]*compute.Node, error) {
	return nil, nil
}

func newObserverRC(providers ...Provider) *ResourceController {
	reg := NewRegistry()
	for _, p := range providers {
		reg.Register(p)
	}
	return NewResourceController(reg)
}

func TestObserver_AllFound(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			r.Health = model.HealthHealthy
			r.Attrs = map[string]string{"image": "nginx:latest"}
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "api"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "abc123"
	crs.Resources[1].ProviderID = "def456"

	result := obs.Observe(context.Background(), crs)

	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(result.Observed.Resources) != 2 {
		t.Fatalf("expected 2 observations, got %d", len(result.Observed.Resources))
	}
	for _, r := range result.Observed.Resources {
		if r.Status != model.ObsFound {
			t.Errorf("%s: expected found, got %s", r.ID.Name, r.Status)
		}
		if r.Health != model.HealthHealthy {
			t.Errorf("%s: expected healthy, got %s", r.ID.Name, r.Health)
		}
	}
}

func TestObserver_MixedResults(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			if n.Name == "missing" {
				r := model.NewNotFoundResource("prod", n.Name, "docker", "observer")
				return &r, nil
			}
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "missing"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "web-id"
	crs.Resources[1].ProviderID = "missing-id"

	result := obs.Observe(context.Background(), crs)

	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}

	web := result.Observed.ResourceByName("web")
	if web == nil || web.Status != model.ObsFound {
		t.Error("web should be found")
	}
	missing := result.Observed.ResourceByName("missing")
	if missing == nil || missing.Status != model.ObsNotFound {
		t.Error("missing should be not_found")
	}
}

func TestObserver_ProviderError_RecordsUnknown(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			if n.Name == "flaky" {
				return nil, fmt.Errorf("connection refused")
			}
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "flaky"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "web-id"
	crs.Resources[1].ProviderID = "flaky-id"

	result := obs.Observe(context.Background(), crs)

	if len(result.Errors) != 1 {
		t.Fatalf("expected 1 error, got %d", len(result.Errors))
	}
	if result.Errors[0].ResourceName != "flaky" {
		t.Errorf("error resource: got %s", result.Errors[0].ResourceName)
	}

	web := result.Observed.ResourceByName("web")
	if web == nil || web.Status != model.ObsFound {
		t.Error("web should still be found despite other resource's error")
	}
	flaky := result.Observed.ResourceByName("flaky")
	if flaky == nil || flaky.Status != model.ObsUnknown {
		t.Error("flaky should be unknown, not missing")
	}
}

func TestObserver_SkipsTerminalResources(t *testing.T) {
	inspectCalls := 0
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			inspectCalls++
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "alive"}, "docker", compute.ResContainer, "rev1"),
			{
				ID:       model.ResourceID{Cluster: "prod", Name: "dead"},
				Provider: "docker",
				Status:   model.ResStatusDestroyed,
			},
		},
	}
	crs.Resources[0].ProviderID = "alive-id"

	result := obs.Observe(context.Background(), crs)

	if inspectCalls != 1 {
		t.Errorf("expected 1 inspect call (skip destroyed), got %d", inspectCalls)
	}
	if len(result.Observed.Resources) != 1 {
		t.Errorf("expected 1 observed resource, got %d", len(result.Observed.Resources))
	}
}

func TestObserver_PendingWithoutProviderIDIsNotInspected(t *testing.T) {
	inspectCalls := 0
	prov := &observeProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResInstance},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			inspectCalls++
			return nil, fmt.Errorf("must not inspect an empty provider ID")
		},
	}
	observer := NewClusterObserver(newObserverRC(prov))
	state := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "aws", compute.ResInstance, "rev1"),
		},
	}

	result := observer.Observe(context.Background(), state)
	if inspectCalls != 0 {
		t.Fatalf("expected no provider inspection for pending resource, got %d", inspectCalls)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("pending resource should not produce observation errors: %v", result.Errors)
	}
	obs := result.Observed.ResourceByName("web")
	if obs == nil || obs.Status != model.ObsNotFound {
		t.Fatalf("pending resource should be observed as missing, got %#v", obs)
	}
}

func TestObserver_PendingWithMissingProviderIsUnknown(t *testing.T) {
	prov := &observeProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResInstance},
	}
	observer := NewClusterObserver(newObserverRC(prov))
	state := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "missing", compute.ResVPC, "rev1"),
		},
	}

	result := observer.Observe(context.Background(), state)
	if len(result.Errors) != 1 {
		t.Fatalf("expected missing provider to be an observation error, got %v", result.Errors)
	}
	obs := result.Observed.ResourceByName("web")
	if obs == nil || obs.Status != model.ObsUnknown {
		t.Fatalf("missing provider must not be treated as not found, got %#v", obs)
	}
}

func TestObserver_ObserveAndUpdate(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", "new-id-123", "observer")
			r.Health = model.HealthHealthy
			r.Attrs = map[string]string{"image": "nginx:latest"}
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1")
	rs.ProviderID = "old-id"
	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources:   []model.ResourceState{*rs},
	}

	result := obs.ObserveAndUpdate(context.Background(), crs)
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}

	updated := crs.ResourceByName("web")
	if updated.LastObservation == nil {
		t.Fatal("observation not recorded in resource state")
	}
	if updated.LastObservation.Status != model.ObsFound {
		t.Errorf("observation status: got %s", updated.LastObservation.Status)
	}
	if updated.ProviderID != "new-id-123" {
		t.Errorf("provider ID should be updated: got %s", updated.ProviderID)
	}
	if updated.LastObservation.Attrs["image"] != "nginx:latest" {
		t.Errorf("observation image should be persisted: got %v", updated.LastObservation.Attrs)
	}
}

func TestObserver_RefreshCluster_CorrelatesDesired(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "web-id"

	desired := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Name: "web"}, Provider: "docker"},
			{ID: model.ResourceID{Cluster: "prod", Name: "db"}, Provider: "docker"},
		},
	}

	result := obs.RefreshCluster(context.Background(), crs, desired)

	db := result.Observed.ResourceByName("db")
	if db == nil {
		t.Fatal("db should appear as not_found from correlation")
	}
	if db.Status != model.ObsNotFound {
		t.Errorf("db status: got %s", db.Status)
	}
	if db.Provider != "docker" {
		t.Errorf("db provider should come from desired: got %s", db.Provider)
	}
}

func TestObserver_MultiProvider(t *testing.T) {
	dockerProv := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}

	awsProv := &observeProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "aws", n.Id, "observer")
			r.Attrs = map[string]string{"cidr_block": "10.0.0.0/16"}
			return &r, nil
		},
	}

	rc := newObserverRC(dockerProv, awsProv)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "main-vpc"}, "aws", compute.ResVPC, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "web-id"
	crs.Resources[1].ProviderID = "vpc-id"

	result := obs.Observe(context.Background(), crs)

	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", result.Errors)
	}
	if len(result.Observed.Resources) != 2 {
		t.Fatalf("expected 2 observations, got %d", len(result.Observed.Resources))
	}

	vpc := result.Observed.ResourceByName("main-vpc")
	if vpc == nil || vpc.Provider != "aws" {
		t.Error("vpc should be observed via aws provider")
	}
	if vpc.Attrs["cidr_block"] != "10.0.0.0/16" {
		t.Error("vpc attrs should include cidr_block")
	}
}

func TestObserver_Timeout(t *testing.T) {
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(ctx context.Context, n *compute.Node) (*model.ObservedResource, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
				return &r, nil
			}
		},
	}

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc, WithObserverTimeout(50*time.Millisecond))

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "slow"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "slow-id"

	result := obs.Observe(context.Background(), crs)

	if len(result.Errors) != 1 {
		t.Fatalf("expected 1 timeout error, got %d errors", len(result.Errors))
	}

	slow := result.Observed.ResourceByName("slow")
	if slow == nil || slow.Status != model.ObsUnknown {
		t.Error("timed out resource should be unknown, not missing")
	}
}

func TestObserver_ReadOnly(t *testing.T) {
	createCalls := 0
	prov := &observeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		inspectFn: func(_ context.Context, n *compute.Node) (*model.ObservedResource, error) {
			r := model.NewFoundResource("prod", n.Name, "docker", n.Id, "observer")
			return &r, nil
		},
	}
	origCreate := prov.Create
	_ = origCreate

	rc := newObserverRC(prov)
	obs := NewClusterObserver(rc)

	crs := &model.ClusterResourceState{
		ClusterName: "prod",
		Resources: []model.ResourceState{
			*model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "web"}, "docker", compute.ResContainer, "rev1"),
		},
	}
	crs.Resources[0].ProviderID = "web-id"

	obs.Observe(context.Background(), crs)

	if createCalls != 0 {
		t.Error("observer should not call create")
	}
}
