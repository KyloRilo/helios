package infra

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestFlatten_DoesNotMutateSharedConstruct(t *testing.T) {
	shared := NewConstruct("shared")
	shared.AddResource(compute.NewNode(
		compute.WithName("worker"),
		compute.WithResourceType(compute.ResContainer),
		compute.WithProperties(map[string]any{
			"nested": map[string]any{"key": "original"},
			"array":  [3]any{1, map[string]any{"inner": "x"}, []any{2}},
		}),
	))

	staging := NewCluster("staging").Add(shared)
	prod := NewCluster("prod").Add(shared)

	stagingNodes, err := staging.Synthesize()
	if err != nil {
		t.Fatalf("staging synthesis: %v", err)
	}
	prodNodes, err := prod.Synthesize()
	if err != nil {
		t.Fatalf("prod synthesis: %v", err)
	}

	if got := stagingNodes[0].Scope; got != "staging/shared" {
		t.Fatalf("staging scope = %q", got)
	}
	if got := prodNodes[0].Scope; got != "prod/shared" {
		t.Fatalf("prod scope = %q", got)
	}
	if got := shared.Resources()[0].Scope; got != "" {
		t.Fatalf("shared resource scope mutated to %q", got)
	}

	stagingNodes[0].Scope = "changed"
	stagingNodes[0].Properties["nested"].(map[string]any)["key"] = "changed"
	prodNodes[0].Scope = "also-changed"

	if got := shared.Resources()[0].Scope; got != "" {
		t.Fatalf("shared resource scope mutated through synthesized node to %q", got)
	}
	nested := shared.Resources()[0].Properties["nested"].(map[string]any)
	if nested["key"] != "original" {
		t.Fatalf("shared properties mutated through synthesized node: %v", nested["key"])
	}
	array := shared.Resources()[0].Properties["array"].([3]any)
	if array[1].(map[string]any)["inner"] != "x" {
		t.Fatalf("shared array element mutated: %v", array[1])
	}
}

func TestFlatten_ConcurrentSynthesisIsRaceFree(t *testing.T) {
	shared := NewConstruct("shared")
	shared.AddResource(compute.NewNode(
		compute.WithName("worker"),
		compute.WithResourceType(compute.ResContainer),
		compute.WithProperties(map[string]any{
			"nested": map[string]any{"key": "value"},
			"array":  [3]any{1, map[string]any{"inner": "x"}, []any{2}},
		}),
	))

	const goroutines = 24
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cluster := NewCluster(string(rune('a' + i))).Add(shared)
			nodes, err := cluster.Synthesize()
			if err != nil {
				errs <- err
				return
			}
			if len(nodes) != 1 {
				errs <- fmt.Errorf("got %d nodes", len(nodes))
				return
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent synthesis: %v", err)
	}
}

func TestNilInputsReturnErrors(t *testing.T) {
	t.Run("flatten nil construct", func(t *testing.T) {
		nodes, err := FlattenWithError(nil, NewScope("prod"))
		if err == nil {
			t.Fatal("expected error")
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
	})

	t.Run("validate nil construct", func(t *testing.T) {
		if err := ValidateConstruct(nil, NewScope("prod")); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("flatten with nil scope", func(t *testing.T) {
		nodes, err := FlattenWithError(NewConstruct("x"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "nil scope") {
			t.Fatalf("expected nil scope error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
		if got := Flatten(NewConstruct("x"), nil); got != nil {
			t.Fatalf("Flatten should return nil for invalid input, got %v", got)
		}
	})

	t.Run("add nil resource", func(t *testing.T) {
		if err := NewConstruct("x").AddResource(nil); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("add nil child", func(t *testing.T) {
		if err := NewConstruct("x").AddChild(nil); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("cluster add nil", func(t *testing.T) {
		cluster := NewCluster("prod")
		cluster.Add(nil)
		if _, err := cluster.Synthesize(); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("resource list contains nil", func(t *testing.T) {
		c := &testConstruct{name: "x", resources: []*compute.Node{nil}}
		if err := ValidateConstruct(c, NewScope("prod")); err == nil {
			t.Fatal("expected error")
		}
		nodes, err := FlattenWithError(c, NewScope("prod"))
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "nil resource") {
			t.Fatalf("expected nil resource error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
	})

	t.Run("child list contains nil", func(t *testing.T) {
		c := &testConstruct{name: "x", children: []Construct{nil}}
		if err := ValidateConstruct(c, NewScope("prod")); err == nil {
			t.Fatal("expected error")
		}
		nodes, err := FlattenWithError(c, NewScope("prod"))
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "nil child") {
			t.Fatalf("expected nil child error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
	})

	t.Run("nested flatten error propagates", func(t *testing.T) {
		nested := &testConstruct{name: "child", resources: []*compute.Node{nil}}
		parent := &testConstruct{name: "parent", children: []Construct{nested}}
		nodes, err := FlattenWithError(parent, NewScope("prod"))
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), `construct "child" contains a nil resource`) {
			t.Fatalf("expected child error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
	})
}

func TestExposeOutput_ValidatesResourceDeclaration(t *testing.T) {
	t.Run("missing explicit declaration", func(t *testing.T) {
		c := NewConstruct("network")
		vpc := compute.NewNode(compute.WithName("vpc"))
		DeclareOutputs(vpc, OutputDeclaration{Name: "id"})
		c.AddResource(vpc)

		if err := c.ExposeOutput("arn", "vpc", "arn"); err == nil {
			t.Fatal("expected error for undeclared output")
		}
	})

	t.Run("auto declaration cannot mask later invalid output", func(t *testing.T) {
		c := NewConstruct("network")
		vpc := compute.NewNode(compute.WithName("vpc"))
		c.AddResource(vpc)

		if err := c.ExposeOutput("id", "vpc", "id"); err != nil {
			t.Fatalf("first output: %v", err)
		}
		if err := c.ExposeOutput("arn", "vpc", "arn"); err != nil {
			t.Fatalf("second auto-declared output: %v", err)
		}
		decls := GetOutputDeclarations(vpc)
		if len(decls) != 2 {
			t.Fatalf("expected two declarations, got %v", decls)
		}
	})
}

func TestCollectOutputs_UsesScopedIdentity(t *testing.T) {
	parent := NewConstruct("network")
	child := NewConstruct("public")
	child.AddResource(compute.NewNode(compute.WithName("subnet")))
	child.ExposeOutput("subnet_id", "subnet", "id")
	parent.AddChild(child)

	outputs := CollectOutputs(parent, NewScope("prod"))
	out := outputs["prod/network/public/subnet_id"]
	if out.ResourceName != "prod/network/public/subnet" || out.OutputKey != "id" {
		t.Fatalf("unexpected scoped output: %+v", out)
	}

	nodes, err := FlattenWithError(parent, NewScope("prod"))
	if err != nil {
		t.Fatalf("flatten: %v", err)
	}
	index := BuildOutputIndex(nodes)
	if index["prod/network/public/subnet"] == nil {
		t.Fatalf("scoped resource missing from output index: %v", index)
	}
}

func TestResourceRefUnmarshalRestoresMarker(t *testing.T) {
	raw := []byte(`{"resource_name":"vpc","output_key":"id"}`)
	var ref ResourceRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !ref.Ref {
		t.Fatalf("ref marker not restored: %+v", ref)
	}
}

func TestRegistryResultsDeterministic(t *testing.T) {
	r := NewRegistry()
	_ = r.Register(&fakeProvider{name: "z-provider", types: []compute.ResourceType{compute.ResVolume, compute.ResNetwork}})
	_ = r.Register(&fakeProvider{name: "a-provider", types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet}})

	for i := 0; i < 20; i++ {
		providers := r.Providers()
		if providers[0].Name() != "a-provider" || providers[1].Name() != "z-provider" {
			t.Fatalf("providers not sorted: %v", []string{providers[0].Name(), providers[1].Name()})
		}
		types := r.SupportedTypes()
		want := []compute.ResourceType{compute.ResNetwork, compute.ResSubnet, compute.ResVolume, compute.ResVPC}
		for j := range want {
			if types[j] != want[j] {
				t.Fatalf("types not sorted: %v", types)
			}
		}
	}
}

func TestInfraGraphReportsInvalidTopology(t *testing.T) {
	state := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Name: "a"}, DependsOn: []string{"missing"}},
		},
	}
	ig := BuildInfraGraph(state)
	if ig.Err == nil {
		t.Fatal("expected missing dependency to be reported")
	}
	if text := ig.RenderText(); !strings.Contains(text, "missing") {
		t.Fatalf("render should report missing dependency, got:\n%s", text)
	}

	cycle := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Name: "a"}, DependsOn: []string{"b"}},
			{ID: model.ResourceID{Cluster: "prod", Name: "b"}, DependsOn: []string{"a"}},
		},
	}
	ig = BuildInfraGraph(cycle)
	if ig.Err == nil {
		t.Fatal("expected cycle to be reported")
	}
	if text := ig.RenderText(); !strings.Contains(text, "cycle") {
		t.Fatalf("render should report cycle, got:\n%s", text)
	}
}

func TestInfraGraph_BuildIsDeterministic(t *testing.T) {
	state := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Name: "b"}, DependsOn: []string{"a"}},
			{ID: model.ResourceID{Cluster: "prod", Name: "a"}},
		},
	}
	first := BuildInfraGraph(state)
	for i := 0; i < 20; i++ {
		next := BuildInfraGraph(state)
		if first.RenderText() != next.RenderText() {
			t.Fatalf("text render not deterministic:\n%s\n%s", first.RenderText(), next.RenderText())
		}
		if first.RenderDOT() != next.RenderDOT() {
			t.Fatalf("DOT render not deterministic:\n%s\n%s", first.RenderDOT(), next.RenderDOT())
		}
	}
}

func TestFlatten_DeepCopiesArbitraryNestedPropertyShapes(t *testing.T) {
	shared := NewConstruct("shared")
	shared.AddResource(compute.NewNode(
		compute.WithName("worker"),
		compute.WithResourceType(compute.ResContainer),
		compute.WithProperties(map[string]any{
			"quad": [4]any{
				map[string]any{"nested": "original"},
				[]map[string]string{{"typed": "original"}},
				map[string][]string{"items": {"first"}},
				[2]any{map[string]any{"deep": "original"}, "leaf"},
			},
			"typed_maps":         []map[string]string{{"key": "original"}},
			"typed_nested_maps":  map[string]map[string]string{"outer": {"key": "original"}},
			"typed_map_slices":   map[string][]map[string]string{"outer": {{"key": "original"}}},
			"nested_typed_slice": [][]string{{"original"}},
		}),
	))

	nodes, err := FlattenWithError(shared, NewScope("prod"))
	if err != nil {
		t.Fatalf("flatten: %v", err)
	}
	properties := nodes[0].Properties

	properties["quad"].([4]any)[0].(map[string]any)["nested"] = "changed"
	properties["quad"].([4]any)[1].([]map[string]string)[0]["typed"] = "changed"
	properties["quad"].([4]any)[2].(map[string][]string)["items"][0] = "changed"
	properties["quad"].([4]any)[3].([2]any)[0].(map[string]any)["deep"] = "changed"
	properties["typed_maps"].([]map[string]string)[0]["key"] = "changed"
	properties["typed_nested_maps"].(map[string]map[string]string)["outer"]["key"] = "changed"
	properties["typed_map_slices"].(map[string][]map[string]string)["outer"][0]["key"] = "changed"
	properties["nested_typed_slice"].([][]string)[0][0] = "changed"

	original := shared.Resources()[0].Properties
	if got := original["quad"].([4]any)[0].(map[string]any)["nested"]; got != "original" {
		t.Fatalf("shared quad map mutated: %v", got)
	}
	if got := original["quad"].([4]any)[1].([]map[string]string)[0]["typed"]; got != "original" {
		t.Fatalf("shared quad typed slice mutated: %v", got)
	}
	if got := original["quad"].([4]any)[2].(map[string][]string)["items"][0]; got != "first" {
		t.Fatalf("shared quad map slice mutated: %v", got)
	}
	if got := original["quad"].([4]any)[3].([2]any)[0].(map[string]any)["deep"]; got != "original" {
		t.Fatalf("shared nested array mutated: %v", got)
	}
	if got := original["typed_maps"].([]map[string]string)[0]["key"]; got != "original" {
		t.Fatalf("shared typed map slice mutated: %v", got)
	}
	if got := original["typed_nested_maps"].(map[string]map[string]string)["outer"]["key"]; got != "original" {
		t.Fatalf("shared typed nested map mutated: %v", got)
	}
	if got := original["typed_map_slices"].(map[string][]map[string]string)["outer"][0]["key"]; got != "original" {
		t.Fatalf("shared typed map slice value mutated: %v", got)
	}
	if got := original["nested_typed_slice"].([][]string)[0][0]; got != "original" {
		t.Fatalf("shared nested typed slice mutated: %v", got)
	}
}

func TestFlatten_PreservesResourceRefPropertyShapes(t *testing.T) {
	ref := ResourceRef{ResourceName: "vpc", OutputKey: "id", Ref: true}
	c := NewConstruct("network")
	c.AddResource(compute.NewNode(
		compute.WithName("subnet"),
		compute.WithProperties(map[string]any{
			"direct": ref,
			"refs":   []ResourceRef{ref},
			"decoded": map[string]any{
				"_ref":          true,
				"resource_name": "vpc",
				"output_key":    "id",
			},
			"nested": [4]any{ref, []ResourceRef{ref}},
		}),
	))

	nodes, err := FlattenWithError(c, NewScope("prod"))
	if err != nil {
		t.Fatalf("flatten: %v", err)
	}
	properties := nodes[0].Properties

	if got, ok := properties["direct"].(ResourceRef); !ok || got != ref {
		t.Fatalf("direct ResourceRef changed: %#v", properties["direct"])
	}
	refs, ok := properties["refs"].([]ResourceRef)
	if !ok || len(refs) != 1 || refs[0] != ref {
		t.Fatalf("ResourceRef slice changed: %#v", properties["refs"])
	}
	decoded, ok := properties["decoded"].(map[string]any)
	if !ok {
		t.Fatalf("decoded ResourceRef map changed type: %T", properties["decoded"])
	}
	if restored, ok := IsResourceRef(decoded); !ok || restored != ref {
		t.Fatalf("decoded ResourceRef marker not preserved: %#v", properties["decoded"])
	}
	nested := properties["nested"].([4]any)
	if got, ok := nested[0].(ResourceRef); !ok || got != ref {
		t.Fatalf("nested ResourceRef changed: %#v", nested[0])
	}
	if got, ok := nested[1].([]ResourceRef); !ok || len(got) != 1 || got[0] != ref {
		t.Fatalf("nested ResourceRef slice changed: %#v", nested[1])
	}
}

func TestFlatten_UnsupportedPropertyShapeReturnsError(t *testing.T) {
	c := &testConstruct{name: "bad", resources: []*compute.Node{
		compute.NewNode(
			compute.WithName("worker"),
			compute.WithProperties(map[string]any{
				"payload": [4]any{1, 2, 3, func() {}},
			}),
		),
	}}

	nodes, err := FlattenWithError(c, NewScope("prod"))
	if err == nil {
		t.Fatal("expected unsupported property shape to return an error")
	}
	if !strings.Contains(err.Error(), "unsupported property") {
		t.Fatalf("expected unsupported property error, got %v", err)
	}
	if nodes != nil {
		t.Fatalf("expected no nodes, got %v", nodes)
	}
}

func TestTypedNilConstructsReturnErrors(t *testing.T) {
	var typedNil *BaseConstruct

	t.Run("flatten", func(t *testing.T) {
		nodes, err := FlattenWithError(typedNil, NewScope("prod"))
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "nil construct") {
			t.Fatalf("expected nil construct error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
		if got := Flatten(typedNil, NewScope("prod")); got != nil {
			t.Fatalf("Flatten should return nil for typed-nil construct, got %v", got)
		}
	})

	t.Run("validate", func(t *testing.T) {
		if err := ValidateConstruct(typedNil, NewScope("prod")); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("cluster add", func(t *testing.T) {
		cluster := NewCluster("prod")
		cluster.Add(typedNil)
		if _, err := cluster.Synthesize(); err == nil {
			t.Fatal("expected error")
		} else if !strings.Contains(err.Error(), "nil construct") {
			t.Fatalf("expected nil construct error, got %v", err)
		}
	})

	t.Run("add child", func(t *testing.T) {
		if err := NewConstruct("parent").AddChild(typedNil); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("child list", func(t *testing.T) {
		parent := &testConstruct{name: "parent", children: []Construct{typedNil}}
		if err := ValidateConstruct(parent, NewScope("prod")); err == nil {
			t.Fatal("expected validate error")
		} else if !strings.Contains(err.Error(), "nil child") {
			t.Fatalf("expected nil child error, got %v", err)
		}
		nodes, err := FlattenWithError(parent, NewScope("prod"))
		if err == nil {
			t.Fatal("expected flatten error")
		}
		if !strings.Contains(err.Error(), "nil child") {
			t.Fatalf("expected nil child error, got %v", err)
		}
		if nodes != nil {
			t.Fatalf("expected no nodes, got %v", nodes)
		}
	})

	t.Run("collect outputs", func(t *testing.T) {
		if got := CollectOutputs(typedNil, NewScope("prod")); got != nil {
			t.Fatalf("expected nil outputs, got %v", got)
		}
		parent := &testConstruct{name: "parent", children: []Construct{typedNil}}
		if got := CollectOutputs(parent, NewScope("prod")); len(got) != 0 {
			t.Fatalf("expected no outputs, got %v", got)
		}
	})
}

func TestCloneNodePropertyValue_UnsupportedShapeIsObservable(t *testing.T) {
	value := func() {}
	if got := cloneNodePropertyValue(value); !reflect.ValueOf(got).IsValid() {
		t.Fatal("expected unsupported value to be returned for compatibility callers")
	}
}
