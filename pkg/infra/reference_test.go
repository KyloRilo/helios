package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestDeclareOutputs(t *testing.T) {
	n := compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC))
	DeclareOutputs(n,
		OutputDeclaration{Name: "id", Type: "id"},
		OutputDeclaration{Name: "cidr", Type: "cidr"},
	)

	decls := GetOutputDeclarations(n)
	if len(decls) != 2 {
		t.Fatalf("expected 2 declarations, got %d", len(decls))
	}
	if decls[0].Name != "id" || decls[1].Name != "cidr" {
		t.Errorf("unexpected declarations: %+v", decls)
	}
}

func TestGetOutputDeclarations_NilProperties(t *testing.T) {
	n := compute.NewNode(compute.WithName("web"))
	decls := GetOutputDeclarations(n)
	if decls != nil {
		t.Errorf("expected nil, got %v", decls)
	}
}

func TestExtractReferences(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"cidr":   "10.0.1.0/24",
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	refs := ExtractReferences(n)
	if len(refs) != 1 {
		t.Fatalf("expected 1 ref, got %d", len(refs))
	}
	if refs[0].ResourceName != "vpc" || refs[0].OutputKey != "id" {
		t.Errorf("unexpected ref: %+v", refs[0])
	}
}

func TestExtractReferences_NoRefs(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithProperties(map[string]any{"cidr": "10.0.0.0/16"}),
	)
	refs := ExtractReferences(n)
	if len(refs) != 0 {
		t.Errorf("expected 0 refs, got %d", len(refs))
	}
}

func TestInferDependencies(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(
			compute.WithName("vpc"),
			compute.WithResourceType(compute.ResVPC),
		),
		compute.NewNode(
			compute.WithName("subnet"),
			compute.WithResourceType(compute.ResSubnet),
			compute.WithProperties(map[string]any{
				"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
			}),
		),
		compute.NewNode(
			compute.WithName("instance"),
			compute.WithResourceType(compute.ResInstance),
			compute.WithProperties(map[string]any{
				"subnet_id": ResourceRef{ResourceName: "subnet", OutputKey: "id"},
				"sg_id":     ResourceRef{ResourceName: "vpc", OutputKey: "default_sg"},
			}),
		),
	}

	deps := InferDependencies(nodes)
	if len(deps["subnet"]) != 1 || deps["subnet"][0] != "vpc" {
		t.Errorf("subnet deps: %v", deps["subnet"])
	}
	if len(deps["instance"]) != 2 {
		t.Errorf("instance deps: expected 2, got %v", deps["instance"])
	}
	if deps["vpc"] != nil {
		t.Errorf("vpc should have no inferred deps, got %v", deps["vpc"])
	}
}

func TestInferDependencies_NoSelfRef(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("weird"),
		compute.WithProperties(map[string]any{
			"self": ResourceRef{ResourceName: "weird", OutputKey: "id"},
		}),
	)
	deps := InferDependencies([]*compute.Node{n})
	if len(deps["weird"]) != 0 {
		t.Errorf("self-references should not create deps: %v", deps["weird"])
	}
}

func TestMergeDependencies(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc")),
		compute.NewNode(
			compute.WithName("subnet"),
			compute.WithDependsOn([]string{"vpc"}),
			compute.WithProperties(map[string]any{
				"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
			}),
		),
		compute.NewNode(
			compute.WithName("instance"),
			compute.WithProperties(map[string]any{
				"subnet_id": ResourceRef{ResourceName: "subnet", OutputKey: "id"},
			}),
		),
	}

	MergeDependencies(nodes)

	// subnet already had "vpc" — should not duplicate
	vpcCount := 0
	for _, d := range nodes[1].DependsOn {
		if d == "vpc" {
			vpcCount++
		}
	}
	if vpcCount != 1 {
		t.Errorf("subnet should have exactly 1 vpc dep, got %d", vpcCount)
	}

	// instance should gain "subnet" dep
	found := false
	for _, d := range nodes[2].DependsOn {
		if d == "subnet" {
			found = true
		}
	}
	if !found {
		t.Errorf("instance should have subnet dep, got %v", nodes[2].DependsOn)
	}
}

func TestValidateReferences_AllValid(t *testing.T) {
	vpc := compute.NewNode(compute.WithName("vpc"))
	DeclareOutputs(vpc, OutputDeclaration{Name: "id", Type: "id"})

	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	nodes := []*compute.Node{vpc, subnet}
	index := BuildOutputIndex(nodes)
	errs := ValidateReferences(nodes, index)
	if len(errs) != 0 {
		t.Errorf("expected no errors, got %v", errs)
	}
}

func TestValidateReferences_UnknownResource(t *testing.T) {
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "nonexistent", OutputKey: "id"},
		}),
	)

	errs := ValidateReferences([]*compute.Node{subnet}, nil)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d", len(errs))
	}
}

func TestValidateReferences_UnknownOutput(t *testing.T) {
	vpc := compute.NewNode(compute.WithName("vpc"))
	DeclareOutputs(vpc, OutputDeclaration{Name: "id", Type: "id"})

	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "nonexistent"},
		}),
	)

	nodes := []*compute.Node{vpc, subnet}
	index := BuildOutputIndex(nodes)
	errs := ValidateReferences(nodes, index)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestBuildOutputIndex(t *testing.T) {
	vpc := compute.NewNode(compute.WithName("vpc"))
	DeclareOutputs(vpc,
		OutputDeclaration{Name: "id", Type: "id"},
		OutputDeclaration{Name: "cidr", Type: "cidr"},
	)

	web := compute.NewNode(compute.WithName("web"))

	index := BuildOutputIndex([]*compute.Node{vpc, web})
	if len(index) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(index))
	}
	if len(index["vpc"]) != 2 {
		t.Errorf("expected 2 output keys for vpc, got %d", len(index["vpc"]))
	}
}

func TestResolveReferences_Success(t *testing.T) {
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"cidr":   "10.0.1.0/24",
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	resolved := map[string]map[string]string{
		"vpc": {"id": "vpc-abc123"},
	}

	err := ResolveReferences(subnet, resolved)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	v, ok := subnet.GetProperty("vpc_id")
	if !ok || v != "vpc-abc123" {
		t.Errorf("expected vpc-abc123, got %v", v)
	}

	// Non-ref properties preserved
	cidr, ok := subnet.GetProperty("cidr")
	if !ok || cidr != "10.0.1.0/24" {
		t.Errorf("cidr should be preserved, got %v", cidr)
	}
}

func TestResolveReferences_MissingResource(t *testing.T) {
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	err := ResolveReferences(subnet, map[string]map[string]string{})
	if err == nil {
		t.Error("expected error for unresolved resource")
	}
}

func TestResolveReferences_MissingOutput(t *testing.T) {
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	resolved := map[string]map[string]string{
		"vpc": {"arn": "arn:aws:..."},
	}

	err := ResolveReferences(subnet, resolved)
	if err == nil {
		t.Error("expected error for missing output key")
	}
}

func TestResolveReferences_NilProperties(t *testing.T) {
	n := compute.NewNode(compute.WithName("web"))
	err := ResolveReferences(n, nil)
	if err != nil {
		t.Errorf("nil properties should be a no-op, got %v", err)
	}
}

func TestEndToEnd_ReferenceWorkflow(t *testing.T) {
	// 1. Build constructs with references
	vpc := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr": "10.0.0.0/16"}),
	)
	DeclareOutputs(vpc,
		OutputDeclaration{Name: "id", Type: "id"},
		OutputDeclaration{Name: "default_sg", Type: "id"},
	)

	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"cidr":   "10.0.1.0/24",
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)
	DeclareOutputs(subnet, OutputDeclaration{Name: "id", Type: "id"})

	instance := compute.NewNode(
		compute.WithName("worker"),
		compute.WithResourceType(compute.ResInstance),
		compute.WithProperties(map[string]any{
			"subnet_id": ResourceRef{ResourceName: "subnet", OutputKey: "id"},
			"sg_id":     ResourceRef{ResourceName: "vpc", OutputKey: "default_sg"},
		}),
	)

	nodes := []*compute.Node{vpc, subnet, instance}

	// 2. Validate references
	index := BuildOutputIndex(nodes)
	errs := ValidateReferences(nodes, index)
	if len(errs) != 0 {
		t.Fatalf("validation errors: %v", errs)
	}

	// 3. Infer + merge dependencies
	MergeDependencies(nodes)
	if len(subnet.DependsOn) != 1 || subnet.DependsOn[0] != "vpc" {
		t.Errorf("subnet deps: %v", subnet.DependsOn)
	}
	if len(instance.DependsOn) != 2 {
		t.Errorf("instance deps: expected 2, got %v", instance.DependsOn)
	}

	// 4. Simulate execution: resolve references with provider outputs
	resolved := map[string]map[string]string{
		"vpc":    {"id": "vpc-abc123", "default_sg": "sg-xyz789"},
		"subnet": {"id": "subnet-def456"},
	}

	if err := ResolveReferences(subnet, resolved); err != nil {
		t.Fatalf("resolve subnet: %v", err)
	}
	if err := ResolveReferences(instance, resolved); err != nil {
		t.Fatalf("resolve instance: %v", err)
	}

	// 5. Verify resolved values
	v, _ := subnet.GetProperty("vpc_id")
	if v != "vpc-abc123" {
		t.Errorf("subnet vpc_id: expected vpc-abc123, got %v", v)
	}

	v, _ = instance.GetProperty("subnet_id")
	if v != "subnet-def456" {
		t.Errorf("instance subnet_id: expected subnet-def456, got %v", v)
	}

	v, _ = instance.GetProperty("sg_id")
	if v != "sg-xyz789" {
		t.Errorf("instance sg_id: expected sg-xyz789, got %v", v)
	}
}

func TestExtractReferences_NestedCollections(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("instance"),
		compute.WithProperties(map[string]any{
			"security_group_ids": []any{
				ResourceRef{ResourceName: "sg", OutputKey: "id", Ref: true},
			},
			"nested": map[string]any{
				"subnet": map[string]any{
					"_ref":          true,
					"resource_name": "subnet",
					"output_key":    "id",
				},
			},
		}),
	)

	refs := ExtractReferences(n)
	if len(refs) != 2 {
		t.Fatalf("expected 2 nested refs, got %d: %#v", len(refs), refs)
	}
}

func TestValidateReferences_NestedRefs(t *testing.T) {
	sg := compute.NewNode(compute.WithName("sg"), compute.WithResourceType(compute.ResSecurityGroup))
	DeclareOutputs(sg, OutputDeclaration{Name: "group_id", Type: "id"})

	instance := compute.NewNode(
		compute.WithName("instance"),
		compute.WithProperties(map[string]any{
			"security_group_ids": []any{
				ResourceRef{ResourceName: "sg", OutputKey: "group_id", Ref: true},
			},
		}),
	)

	nodes := []*compute.Node{sg, instance}
	index := BuildOutputIndex(nodes)
	if errs := ValidateReferences(nodes, index); len(errs) != 0 {
		t.Fatalf("expected nested refs to validate, got %v", errs)
	}

	instance.Properties["security_group_ids"] = []any{
		ResourceRef{ResourceName: "missing", OutputKey: "id", Ref: true},
	}
	if errs := ValidateReferences(nodes, index); len(errs) == 0 {
		t.Fatal("expected missing nested ref to fail validation")
	}
}

func TestResolveReferences_NestedRefs(t *testing.T) {
	instance := compute.NewNode(
		compute.WithName("instance"),
		compute.WithProperties(map[string]any{
			"security_group_ids": []any{
				ResourceRef{ResourceName: "sg", OutputKey: "group_id", Ref: true},
			},
			"nested": map[string]any{
				"subnet": ResourceRef{ResourceName: "subnet", OutputKey: "id", Ref: true},
			},
		}),
	)

	resolved := map[string]map[string]string{
		"sg":     {"group_id": "sg-123"},
		"subnet": {"id": "subnet-456"},
	}
	if err := ResolveReferences(instance, resolved); err != nil {
		t.Fatalf("resolve nested refs: %v", err)
	}

	sgIDs := instance.Properties["security_group_ids"].([]any)
	if sgIDs[0] != "sg-123" {
		t.Fatalf("security_group_ids[0] = %v", sgIDs[0])
	}
	nested := instance.Properties["nested"].(map[string]any)
	if nested["subnet"] != "subnet-456" {
		t.Fatalf("nested subnet = %v", nested["subnet"])
	}
}

func TestResourceRef_DeserializedMarker(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("instance"),
		compute.WithProperties(map[string]any{
			"vpc_id": map[string]any{
				"_ref":          true,
				"resource_name": "vpc",
				"output_key":    "id",
			},
		}),
	)
	ref, ok := IsResourceRef(n.Properties["vpc_id"])
	if !ok {
		t.Fatal("expected resource ref")
	}
	if !ref.Ref {
		t.Error("expected Ref marker to be true")
	}
}

func TestExposeOutput_RequiresDeclaredOutput(t *testing.T) {
	c := NewConstruct("network")
	vpc := compute.NewNode(compute.WithName("vpc"))
	DeclareOutputs(vpc, OutputDeclaration{Name: "vpc_id", Type: "id"})
	c.AddResource(vpc)

	if err := c.ExposeOutput("bad", "vpc", "missing"); err == nil {
		t.Fatal("expected undeclared output to be rejected")
	}
	if err := c.ExposeOutput("ok", "vpc", "vpc_id"); err != nil {
		t.Fatalf("declared output should be accepted: %v", err)
	}
}

func TestCluster_ReferencesUseScopedIdentity(t *testing.T) {
	vpc := compute.NewNode(compute.WithName("vpc"), compute.WithScope("prod/network"))
	DeclareOutputs(vpc, OutputDeclaration{Name: "id", Type: "id"})
	subnet := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithScope("prod/network"),
		compute.WithProperties(map[string]any{
			"vpc_id": ResourceRef{ResourceName: "vpc", OutputKey: "id"},
		}),
	)

	nodes := []*compute.Node{vpc, subnet}
	index := BuildOutputIndex(nodes)
	if errs := ValidateReferences(nodes, index); len(errs) != 0 {
		t.Fatalf("scoped references should validate: %v", errs)
	}
}
