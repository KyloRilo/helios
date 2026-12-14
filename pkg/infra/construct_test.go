package infra

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

type testConstruct struct {
	name      string
	resources []*compute.Node
	children  []Construct
}

func (c *testConstruct) Name() string               { return c.name }
func (c *testConstruct) Resources() []*compute.Node { return c.resources }
func (c *testConstruct) Children() []Construct      { return c.children }

func TestScope_Path(t *testing.T) {
	root := NewScope("cluster")
	child := root.Child("network")
	grandchild := child.Child("public")

	if root.Path() != "cluster" {
		t.Errorf("expected 'cluster', got %s", root.Path())
	}
	if child.Path() != "cluster/network" {
		t.Errorf("expected 'cluster/network', got %s", child.Path())
	}
	if grandchild.Path() != "cluster/network/public" {
		t.Errorf("expected 'cluster/network/public', got %s", grandchild.Path())
	}
}

func TestFlatten_SingleConstruct(t *testing.T) {
	c := &testConstruct{
		name: "network",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)),
			compute.NewNode(compute.WithName("subnet-a"), compute.WithResourceType(compute.ResSubnet)),
		},
	}

	scope := NewScope("prod")
	nodes := Flatten(c, scope)

	if len(nodes) != 2 {
		t.Fatalf("expected 2, got %d", len(nodes))
	}
	if nodes[0].Scope != "prod/network" {
		t.Errorf("expected scope 'prod/network', got %s", nodes[0].Scope)
	}
}

func TestFlatten_NestedConstructs(t *testing.T) {
	child := &testConstruct{
		name: "subnets",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("public-a"), compute.WithResourceType(compute.ResSubnet)),
			compute.NewNode(compute.WithName("public-b"), compute.WithResourceType(compute.ResSubnet)),
		},
	}

	parent := &testConstruct{
		name: "network",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)),
		},
		children: []Construct{child},
	}

	nodes := Flatten(parent, NewScope("prod"))

	if len(nodes) != 3 {
		t.Fatalf("expected 3, got %d", len(nodes))
	}

	// Check scoping
	for _, n := range nodes {
		if n.Name == "vpc" && n.Scope != "prod/network" {
			t.Errorf("vpc scope: expected 'prod/network', got %s", n.Scope)
		}
		if n.Name == "public-a" && n.Scope != "prod/network/subnets" {
			t.Errorf("public-a scope: expected 'prod/network/subnets', got %s", n.Scope)
		}
	}
}

func TestFlatten_SortedByName(t *testing.T) {
	c := &testConstruct{
		name: "infra",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("z-last")),
			compute.NewNode(compute.WithName("a-first")),
			compute.NewNode(compute.WithName("m-middle")),
		},
	}

	nodes := Flatten(c, NewScope("root"))
	if nodes[0].Name != "a-first" || nodes[1].Name != "m-middle" || nodes[2].Name != "z-last" {
		t.Errorf("expected sorted order, got %s, %s, %s", nodes[0].Name, nodes[1].Name, nodes[2].Name)
	}
}

func TestValidateConstruct_NoDuplicates(t *testing.T) {
	c := &testConstruct{
		name: "net",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("vpc")),
			compute.NewNode(compute.WithName("subnet")),
		},
	}

	if err := ValidateConstruct(c, NewScope("prod")); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateConstruct_DuplicateResourceName(t *testing.T) {
	c := &testConstruct{
		name: "net",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("vpc")),
			compute.NewNode(compute.WithName("vpc")),
		},
	}

	if err := ValidateConstruct(c, NewScope("prod")); err == nil {
		t.Error("expected error for duplicate resource name")
	}
}

func TestValidateConstruct_DuplicateChildName(t *testing.T) {
	c := &testConstruct{
		name: "root",
		children: []Construct{
			&testConstruct{name: "net"},
			&testConstruct{name: "net"},
		},
	}

	if err := ValidateConstruct(c, NewScope("prod")); err == nil {
		t.Error("expected error for duplicate child construct name")
	}
}

func TestValidateConstruct_ResourceAndChildNameCollision(t *testing.T) {
	c := &testConstruct{
		name: "root",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("net")),
		},
		children: []Construct{
			&testConstruct{name: "net"},
		},
	}

	if err := ValidateConstruct(c, NewScope("prod")); err == nil {
		t.Error("expected error for resource/child name collision")
	}
}

func TestValidateConstruct_NestedDuplicate(t *testing.T) {
	child := &testConstruct{
		name: "sub",
		resources: []*compute.Node{
			compute.NewNode(compute.WithName("dup")),
			compute.NewNode(compute.WithName("dup")),
		},
	}

	parent := &testConstruct{
		name:     "root",
		children: []Construct{child},
	}

	if err := ValidateConstruct(parent, NewScope("prod")); err == nil {
		t.Error("expected error for nested duplicate")
	}
}

func TestResourceRef_String(t *testing.T) {
	ref := ResourceRef{ResourceName: "vpc", OutputKey: "id"}
	expected := "${vpc.id}"
	if ref.String() != expected {
		t.Errorf("expected %s, got %s", expected, ref.String())
	}
}

func TestFlatten_EmptyConstruct(t *testing.T) {
	c := &testConstruct{name: "empty"}
	nodes := Flatten(c, NewScope("prod"))
	if len(nodes) != 0 {
		t.Errorf("expected 0, got %d", len(nodes))
	}
}

// --- BaseConstruct tests ---

func TestBaseConstruct_Instantiate(t *testing.T) {
	c := NewConstruct("network")
	if c.Name() != "network" {
		t.Errorf("expected 'network', got %s", c.Name())
	}
	if len(c.Resources()) != 0 {
		t.Error("new construct should have no resources")
	}
	if len(c.Children()) != 0 {
		t.Error("new construct should have no children")
	}
}

func TestBaseConstruct_AddResource(t *testing.T) {
	c := NewConstruct("network")
	vpc := compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC))

	if err := c.AddResource(vpc); err != nil {
		t.Fatalf("add resource: %v", err)
	}
	if len(c.Resources()) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(c.Resources()))
	}
	if c.Resources()[0].Name != "vpc" {
		t.Errorf("expected vpc, got %s", c.Resources()[0].Name)
	}
}

func TestBaseConstruct_AddResource_DuplicateRejected(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(compute.WithName("vpc")))

	err := c.AddResource(compute.NewNode(compute.WithName("vpc")))
	if err == nil {
		t.Error("expected error for duplicate resource name")
	}
}

func TestBaseConstruct_AddChild(t *testing.T) {
	parent := NewConstruct("infra")
	child := NewConstruct("network")

	if err := parent.AddChild(child); err != nil {
		t.Fatalf("add child: %v", err)
	}
	if len(parent.Children()) != 1 {
		t.Fatalf("expected 1 child, got %d", len(parent.Children()))
	}
	if parent.Children()[0].Name() != "network" {
		t.Errorf("expected network, got %s", parent.Children()[0].Name())
	}
}

func TestBaseConstruct_AddChild_DuplicateRejected(t *testing.T) {
	parent := NewConstruct("infra")
	parent.AddChild(NewConstruct("network"))

	err := parent.AddChild(NewConstruct("network"))
	if err == nil {
		t.Error("expected error for duplicate child construct name")
	}
}

func TestBaseConstruct_ResourceChildNameCollision(t *testing.T) {
	c := NewConstruct("root")
	c.AddResource(compute.NewNode(compute.WithName("net")))

	err := c.AddChild(NewConstruct("net"))
	if err == nil {
		t.Error("expected error for resource/child name collision")
	}
}

func TestBaseConstruct_ChildResourceNameCollision(t *testing.T) {
	c := NewConstruct("root")
	c.AddChild(NewConstruct("net"))

	err := c.AddResource(compute.NewNode(compute.WithName("net")))
	if err == nil {
		t.Error("expected error for child/resource name collision")
	}
}

func TestBaseConstruct_ImplementsConstructInterface(t *testing.T) {
	var _ Construct = NewConstruct("test")
}

func TestBaseConstruct_Flatten(t *testing.T) {
	parent := NewConstruct("infra")
	parent.AddResource(compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
	))

	child := NewConstruct("subnets")
	child.AddResource(compute.NewNode(
		compute.WithName("public-a"),
		compute.WithResourceType(compute.ResSubnet),
	))
	child.AddResource(compute.NewNode(
		compute.WithName("public-b"),
		compute.WithResourceType(compute.ResSubnet),
	))
	parent.AddChild(child)

	nodes := Flatten(parent, NewScope("prod"))
	if len(nodes) != 3 {
		t.Fatalf("expected 3 resources, got %d", len(nodes))
	}

	for _, n := range nodes {
		if n.Name == "vpc" && n.Scope != "prod/infra" {
			t.Errorf("vpc scope: expected 'prod/infra', got %s", n.Scope)
		}
		if n.Name == "public-a" && n.Scope != "prod/infra/subnets" {
			t.Errorf("public-a scope: expected 'prod/infra/subnets', got %s", n.Scope)
		}
	}
}

func TestBaseConstruct_Validate(t *testing.T) {
	c := NewConstruct("infra")
	c.AddResource(compute.NewNode(compute.WithName("vpc")))
	c.AddResource(compute.NewNode(compute.WithName("subnet")))

	if err := ValidateConstruct(c, NewScope("prod")); err != nil {
		t.Errorf("valid construct rejected: %v", err)
	}
}

func TestBaseConstruct_NoProviderOperations(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr": "10.0.0.0/16"}),
	))

	child := NewConstruct("subnets")
	child.AddResource(compute.NewNode(
		compute.WithName("public"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperty("cidr", "10.0.1.0/24"),
	))
	c.AddChild(child)

	nodes := Flatten(c, NewScope("prod"))
	for _, n := range nodes {
		if n.Status != compute.Ready {
			t.Errorf("resource %s has status %s — composition should not change status", n.Name, n.Status)
		}
		if n.Id != "" {
			t.Errorf("resource %s has Id %q — composition should not set provider IDs", n.Name, n.Id)
		}
	}
}

func TestBaseConstruct_MultipleResources(t *testing.T) {
	c := NewConstruct("compute")
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("worker-%d", i)
		c.AddResource(compute.NewNode(
			compute.WithName(name),
			compute.WithResourceType(compute.ResInstance),
		))
	}

	if len(c.Resources()) != 5 {
		t.Errorf("expected 5 resources, got %d", len(c.Resources()))
	}

	nodes := Flatten(c, NewScope("prod"))
	if len(nodes) != 5 {
		t.Errorf("expected 5 flattened nodes, got %d", len(nodes))
	}
}

func TestBaseConstruct_DeeplyNested(t *testing.T) {
	root := NewConstruct("root")
	level1 := NewConstruct("l1")
	level2 := NewConstruct("l2")
	level3 := NewConstruct("l3")
	level3.AddResource(compute.NewNode(compute.WithName("deep")))
	level2.AddChild(level3)
	level1.AddChild(level2)
	root.AddChild(level1)

	nodes := Flatten(root, NewScope("cluster"))
	if len(nodes) != 1 {
		t.Fatalf("expected 1, got %d", len(nodes))
	}
	if nodes[0].Scope != "cluster/root/l1/l2/l3" {
		t.Errorf("expected scope 'cluster/root/l1/l2/l3', got %s", nodes[0].Scope)
	}
}

// --- Output exposure and encapsulation tests (HELIOS-112) ---

func TestBaseConstruct_ExposeOutput(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)))

	if err := c.ExposeOutput("vpc_id", "vpc", "id"); err != nil {
		t.Fatalf("expose output: %v", err)
	}

	outputs := c.DeclaredOutputs()
	if len(outputs) != 1 {
		t.Fatalf("expected 1 output, got %d", len(outputs))
	}
	if outputs[0].OutputName != "vpc_id" || outputs[0].ResourceName != "vpc" || outputs[0].OutputKey != "id" {
		t.Errorf("unexpected output: %+v", outputs[0])
	}
}

func TestBaseConstruct_ExposeOutput_UnknownResource(t *testing.T) {
	c := NewConstruct("network")
	err := c.ExposeOutput("vpc_id", "nonexistent", "id")
	if err == nil {
		t.Error("expected error for unknown resource")
	}
}

func TestBaseConstruct_ExposeOutput_DuplicateName(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(compute.WithName("vpc")))
	c.ExposeOutput("vpc_id", "vpc", "id")

	err := c.ExposeOutput("vpc_id", "vpc", "arn")
	if err == nil {
		t.Error("expected error for duplicate output name")
	}
}

func TestConstructOutput_Ref(t *testing.T) {
	o := ConstructOutput{OutputName: "vpc_id", ResourceName: "vpc", OutputKey: "id"}
	ref := o.Ref()
	if ref.ResourceName != "vpc" || ref.OutputKey != "id" {
		t.Errorf("unexpected ref: %+v", ref)
	}
	if ref.String() != "${vpc.id}" {
		t.Errorf("expected ${vpc.id}, got %s", ref.String())
	}
}

func TestCollectOutputs_SingleLevel(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(compute.WithName("vpc")))
	c.ExposeOutput("vpc_id", "vpc", "id")

	outputs := CollectOutputs(c, NewScope("prod"))
	key := "prod/network/vpc_id"
	out, ok := outputs[key]
	if !ok {
		t.Fatalf("expected output at %q, got keys: %v", key, outputKeys(outputs))
	}
	if out.ResourceName != "prod/network/vpc" {
		t.Errorf("expected qualified resource name 'prod/network/vpc', got %s", out.ResourceName)
	}
}

func TestCollectOutputs_Nested(t *testing.T) {
	child := NewConstruct("subnets")
	child.AddResource(compute.NewNode(compute.WithName("public-a")))
	child.ExposeOutput("subnet_id", "public-a", "id")

	parent := NewConstruct("network")
	parent.AddResource(compute.NewNode(compute.WithName("vpc")))
	parent.ExposeOutput("vpc_id", "vpc", "id")
	parent.AddChild(child)

	outputs := CollectOutputs(parent, NewScope("prod"))
	if len(outputs) != 2 {
		t.Fatalf("expected 2 outputs, got %d: %v", len(outputs), outputKeys(outputs))
	}

	vpcOut := outputs["prod/network/vpc_id"]
	if vpcOut.ResourceName != "prod/network/vpc" {
		t.Errorf("vpc resource: expected 'prod/network/vpc', got %s", vpcOut.ResourceName)
	}

	subnetOut := outputs["prod/network/subnets/subnet_id"]
	if subnetOut.ResourceName != "prod/network/subnets/public-a" {
		t.Errorf("subnet resource: expected 'prod/network/subnets/public-a', got %s", subnetOut.ResourceName)
	}
}

func TestCollectOutputs_NoOutputs(t *testing.T) {
	c := NewConstruct("plain")
	c.AddResource(compute.NewNode(compute.WithName("web")))

	outputs := CollectOutputs(c, NewScope("prod"))
	if len(outputs) != 0 {
		t.Errorf("expected 0 outputs, got %d", len(outputs))
	}
}

func TestEncapsulation_InternalResourcesNotInOutputs(t *testing.T) {
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(compute.WithName("vpc")))
	c.AddResource(compute.NewNode(compute.WithName("route-table")))
	c.ExposeOutput("vpc_id", "vpc", "id")

	outputs := CollectOutputs(c, NewScope("prod"))
	if len(outputs) != 1 {
		t.Errorf("only vpc_id should be exposed, got %d outputs", len(outputs))
	}
	if _, ok := outputs["prod/network/vpc_id"]; !ok {
		t.Error("vpc_id should be in outputs")
	}
}

func TestReusableConstruct_DifferentScopes(t *testing.T) {
	makeSubnet := func(name, cidr string) *BaseConstruct {
		c := NewConstruct(name)
		c.AddResource(compute.NewNode(
			compute.WithName("subnet"),
			compute.WithResourceType(compute.ResSubnet),
			compute.WithProperty("cidr", cidr),
		))
		c.ExposeOutput("subnet_id", "subnet", "id")
		return c
	}

	root := NewConstruct("network")
	root.AddChild(makeSubnet("public", "10.0.1.0/24"))
	root.AddChild(makeSubnet("private", "10.0.2.0/24"))

	nodes := Flatten(root, NewScope("prod"))
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}

	scopes := map[string]bool{}
	for _, n := range nodes {
		scopes[n.Scope] = true
	}
	if !scopes["prod/network/public"] || !scopes["prod/network/private"] {
		t.Errorf("expected both scopes present, got %v", scopes)
	}

	outputs := CollectOutputs(root, NewScope("prod"))
	if len(outputs) != 2 {
		t.Errorf("expected 2 outputs from reused constructs, got %d", len(outputs))
	}
}

func TestBuilder_Output(t *testing.T) {
	c, err := Build("network").
		InfraResource(InfraResourceConfig{Name: "vpc", Type: compute.ResVPC}).
		Output("vpc_id", "vpc", "id").
		Build()

	if err != nil {
		t.Fatalf("build: %v", err)
	}

	exposer, ok := c.(OutputExposer)
	if !ok {
		t.Fatal("construct should implement OutputExposer")
	}
	outs := exposer.DeclaredOutputs()
	if len(outs) != 1 || outs[0].OutputName != "vpc_id" {
		t.Errorf("unexpected outputs: %+v", outs)
	}
}

func TestBuilder_Output_InvalidResource(t *testing.T) {
	_, err := Build("network").
		Output("vpc_id", "nonexistent", "id").
		Build()

	if err == nil {
		t.Error("expected error for output referencing unknown resource")
	}
}

func outputKeys(m map[string]ConstructOutput) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestResourceRef_JSONRoundTrip(t *testing.T) {
	ref := ResourceRef{ResourceName: "vpc", OutputKey: "id"}

	data, err := json.Marshal(ref)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored ResourceRef
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.ResourceName != "vpc" || restored.OutputKey != "id" {
		t.Errorf("unexpected: %+v", restored)
	}
}

func TestResourceRef_InProperties_RoundTrip(t *testing.T) {
	node := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"cidr":   "10.0.1.0/24",
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	data, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored compute.Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// Scalar property preserved
	cidr, ok := restored.Properties["cidr"]
	if !ok || cidr != "10.0.1.0/24" {
		t.Errorf("cidr: %v", cidr)
	}

	// ResourceRef comes back as map[string]any — verify IsResourceRef recognizes it
	ref, ok := IsResourceRef(restored.Properties["vpc_id"])
	if !ok {
		t.Fatalf("expected ResourceRef, got %T: %v", restored.Properties["vpc_id"], restored.Properties["vpc_id"])
	}
	if ref.ResourceName != "vpc" || ref.OutputKey != "id" {
		t.Errorf("ref mismatch: %+v", ref)
	}
}

func TestIsResourceRef_Negative(t *testing.T) {
	if _, ok := IsResourceRef("plain string"); ok {
		t.Error("string should not be a ResourceRef")
	}
	if _, ok := IsResourceRef(map[string]any{"name": "foo"}); ok {
		t.Error("map without _ref should not be a ResourceRef")
	}
	if _, ok := IsResourceRef(map[string]any{"_ref": true}); ok {
		t.Error("map without resource_name/output_key should not be a ResourceRef")
	}
}
