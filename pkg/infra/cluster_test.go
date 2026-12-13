package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestCluster_Basic(t *testing.T) {
	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()

	cluster := NewCluster("production").Add(network)

	if cluster.Name() != "production" {
		t.Errorf("expected production, got %s", cluster.Name())
	}
	if len(cluster.Constructs()) != 1 {
		t.Errorf("expected 1 construct, got %d", len(cluster.Constructs()))
	}
}

func TestCluster_MultipleConstructs(t *testing.T) {
	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()

	app := Build("app").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		MustBuild()

	storage := Build("storage").
		InfraResource(InfraResourceConfig{Name: "data", Type: compute.ResVolume}).
		MustBuild()

	cluster := NewCluster("prod").Add(network, app, storage)
	if len(cluster.Constructs()) != 3 {
		t.Errorf("expected 3, got %d", len(cluster.Constructs()))
	}
}

func TestCluster_DuplicateConstruct_Rejected(t *testing.T) {
	c1 := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()
	c2 := Build("network").
		InfraResource(InfraResourceConfig{Name: "other", Type: compute.ResVPC}).
		MustBuild()

	cluster := NewCluster("prod").Add(c1, c2)
	_, err := cluster.Synthesize()
	if err == nil {
		t.Error("expected error for duplicate construct name")
	}
}

func TestCluster_Synthesize(t *testing.T) {
	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		InfraResource(InfraResourceConfig{Name: "subnet", Type: compute.ResSubnet}).
		MustBuild()

	app := Build("app").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		Container(ContainerConfig{Name: "api", Image: "myapi:v1"}).
		MustBuild()

	cluster := NewCluster("prod").Add(network, app)
	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}

	if len(nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(nodes))
	}

	for _, n := range nodes {
		if n.Status != compute.Ready {
			t.Errorf("node %s status %s — synthesize should not provision", n.Name, n.Status)
		}
		if n.Id != "" {
			t.Errorf("node %s has provider ID — synthesize should not provision", n.Name)
		}
	}
}

func TestCluster_Synthesize_ScopedIdentity(t *testing.T) {
	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()

	cluster := NewCluster("staging").Add(network)
	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}

	if nodes[0].Scope != "staging/network" {
		t.Errorf("expected scope 'staging/network', got %s", nodes[0].Scope)
	}
}

func TestCluster_Synthesize_MergesDependencies(t *testing.T) {
	vpc := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
	)
	DeclareOutputs(vpc, OutputDeclaration{Name: "id", Type: "id"})

	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	c := NewConstruct("network")
	c.AddResource(vpc)
	c.AddResource(subnet)

	cluster := NewCluster("prod").Add(c)
	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}

	for _, n := range nodes {
		if n.Name == "subnet" {
			found := false
			for _, d := range n.DependsOn {
				if d == "vpc" || d == "prod/network/vpc" {
					found = true
				}
			}
			if !found {
				t.Errorf("subnet should depend on vpc, got %v", n.DependsOn)
			}
		}
	}
}

func TestCluster_Synthesize_ValidatesReferences(t *testing.T) {
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "nonexistent", OutputKey: "id"},
		}),
	)

	c := NewConstruct("network")
	c.AddResource(subnet)

	cluster := NewCluster("prod").Add(c)
	_, err := cluster.Synthesize()
	if err == nil {
		t.Error("expected error for unresolved reference")
	}
}

func TestCluster_WithProvider(t *testing.T) {
	docker := &fakeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer, compute.ResNetwork},
	}

	app := Build("app").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		MustBuild()

	cluster := NewCluster("prod").
		WithProvider(docker).
		Add(app)

	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if len(nodes) != 1 {
		t.Errorf("expected 1, got %d", len(nodes))
	}
}

func TestCluster_WithProvider_ValidatesTypes(t *testing.T) {
	docker := &fakeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	}

	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()

	cluster := NewCluster("prod").
		WithProvider(docker).
		Add(network)

	_, err := cluster.Synthesize()
	if err == nil {
		t.Error("expected error — VPC not supported by docker provider")
	}
}

func TestCluster_WithRegistry(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&fakeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})
	reg.Register(&fakeProvider{
		name:  "aws",
		types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance},
	})

	network := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		MustBuild()

	app := Build("app").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		MustBuild()

	cluster := NewCluster("prod").
		WithRegistry(reg).
		Add(network, app)

	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if len(nodes) != 2 {
		t.Errorf("expected 2, got %d", len(nodes))
	}
}

func TestCluster_NoProvisioningOnSynthesize(t *testing.T) {
	app := Build("app").
		Container(ContainerConfig{Name: "web", Image: "nginx"}).
		Container(ContainerConfig{Name: "db", Image: "postgres:16"}).
		MustBuild()

	cluster := NewCluster("test").Add(app)
	nodes, err := cluster.Synthesize()
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}

	for _, n := range nodes {
		if n.Status != compute.Ready {
			t.Errorf("node %s: status should be Ready, got %s", n.Name, n.Status)
		}
		if n.Id != "" {
			t.Errorf("node %s: should have no provider ID", n.Name)
		}
		if len(n.Outputs) > 0 {
			t.Errorf("node %s: should have no outputs", n.Name)
		}
	}
}

func TestCluster_IndependentClusters(t *testing.T) {
	makeApp := func() Construct {
		return Build("app").
			Container(ContainerConfig{Name: "web", Image: "nginx"}).
			MustBuild()
	}

	staging := NewCluster("staging").Add(makeApp())
	prod := NewCluster("production").Add(makeApp())

	sNodes, err := staging.Synthesize()
	if err != nil {
		t.Fatalf("staging: %v", err)
	}
	pNodes, err := prod.Synthesize()
	if err != nil {
		t.Fatalf("prod: %v", err)
	}

	if sNodes[0].Scope == pNodes[0].Scope {
		t.Error("different clusters should produce different scopes")
	}
	if sNodes[0].Scope != "staging/app" {
		t.Errorf("staging scope: expected 'staging/app', got %s", sNodes[0].Scope)
	}
	if pNodes[0].Scope != "production/app" {
		t.Errorf("prod scope: expected 'production/app', got %s", pNodes[0].Scope)
	}
}
