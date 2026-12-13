package graph

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func makeNodes(names ...string) []*compute.Node {
	nodes := make([]*compute.Node, len(names))
	for i, name := range names {
		nodes[i] = compute.NewNode(compute.WithName(name))
	}
	return nodes
}

func TestNewClusterGraph(t *testing.T) {
	topo, err := New(map[string][]string{
		"db":  {},
		"api": {"db"},
	})
	if err != nil {
		t.Fatal(err)
	}

	cg, err := NewClusterGraph(topo, makeNodes("db", "api"))
	if err != nil {
		t.Fatalf("expected no error but got %v", err)
	}
	if cg.NodeCount() != 2 {
		t.Errorf("expected 2 nodes but got %d", cg.NodeCount())
	}
}

func TestNewClusterGraphNodeNotInTopology(t *testing.T) {
	topo, _ := New(map[string][]string{"db": {}})
	_, err := NewClusterGraph(topo, makeNodes("db", "extra"))
	if err == nil {
		t.Error("expected error for node not in topology")
	}
}

func TestNewClusterGraphTopologyNodeMissing(t *testing.T) {
	topo, _ := New(map[string][]string{"db": {}, "api": {"db"}})
	_, err := NewClusterGraph(topo, makeNodes("db"))
	if err == nil {
		t.Error("expected error for topology node with no compute node")
	}
}

func TestClusterGraphGet(t *testing.T) {
	topo, _ := New(map[string][]string{"db": {}, "api": {"db"}})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "api"))

	n := cg.Get("db")
	if n == nil || n.Name != "db" {
		t.Errorf("expected db node but got %v", n)
	}

	if cg.Get("nonexistent") != nil {
		t.Error("expected nil for nonexistent node")
	}
}

func TestClusterGraphNodes(t *testing.T) {
	topo, _ := New(map[string][]string{"db": {}, "api": {"db"}, "web": {"api"}})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "api", "web"))

	nodes := cg.Nodes()
	if len(nodes) != 3 {
		t.Fatalf("expected 3 nodes but got %d", len(nodes))
	}
	// NodeNames returns sorted, so order is api, db, web
	if nodes[0].Name != "api" || nodes[1].Name != "db" || nodes[2].Name != "web" {
		t.Errorf("unexpected node order: %s, %s, %s", nodes[0].Name, nodes[1].Name, nodes[2].Name)
	}
}

func TestClusterGraphLevels(t *testing.T) {
	topo, _ := New(map[string][]string{
		"db":    {},
		"cache": {},
		"api":   {"db", "cache"},
		"web":   {"api"},
	})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "cache", "api", "web"))

	levels, err := cg.Levels()
	if err != nil {
		t.Fatal(err)
	}

	if len(levels) != 3 {
		t.Fatalf("expected 3 levels but got %d", len(levels))
	}

	// Level 0: db, cache (no deps)
	if len(levels[0]) != 2 {
		t.Fatalf("expected 2 nodes in level 0 but got %d", len(levels[0]))
	}
	if levels[0][0].Name != "cache" || levels[0][1].Name != "db" {
		t.Errorf("level 0: expected [cache, db] but got [%s, %s]", levels[0][0].Name, levels[0][1].Name)
	}

	// Level 1: api
	if len(levels[1]) != 1 || levels[1][0].Name != "api" {
		t.Errorf("level 1: expected [api] but got %v", levels[1])
	}

	// Level 2: web
	if len(levels[2]) != 1 || levels[2][0].Name != "web" {
		t.Errorf("level 2: expected [web] but got %v", levels[2])
	}
}

func TestClusterGraphReverseLevels(t *testing.T) {
	topo, _ := New(map[string][]string{
		"db":  {},
		"api": {"db"},
		"web": {"api"},
	})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "api", "web"))

	levels, err := cg.ReverseLevels()
	if err != nil {
		t.Fatal(err)
	}

	if len(levels) != 3 {
		t.Fatalf("expected 3 levels but got %d", len(levels))
	}

	// Reverse: web first (depends on nothing in reverse), then api, then db
	if levels[0][0].Name != "web" {
		t.Errorf("reverse level 0: expected web but got %s", levels[0][0].Name)
	}
	if levels[1][0].Name != "api" {
		t.Errorf("reverse level 1: expected api but got %s", levels[1][0].Name)
	}
	if levels[2][0].Name != "db" {
		t.Errorf("reverse level 2: expected db but got %s", levels[2][0].Name)
	}
}

func TestClusterGraphRoots(t *testing.T) {
	topo, _ := New(map[string][]string{
		"db":    {},
		"cache": {},
		"api":   {"db"},
	})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "cache", "api"))

	roots := cg.Roots()
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots but got %d", len(roots))
	}
	if roots[0].Name != "cache" || roots[1].Name != "db" {
		t.Errorf("expected roots [cache, db] but got [%s, %s]", roots[0].Name, roots[1].Name)
	}
}

func TestClusterGraphDependents(t *testing.T) {
	topo, _ := New(map[string][]string{
		"db":  {},
		"api": {"db"},
		"web": {"db"},
	})
	cg, _ := NewClusterGraph(topo, makeNodes("db", "api", "web"))

	deps := cg.Dependents("db")
	if len(deps) != 2 {
		t.Fatalf("expected 2 dependents but got %d", len(deps))
	}
	if deps[0].Name != "api" || deps[1].Name != "web" {
		t.Errorf("expected dependents [api, web] but got [%s, %s]", deps[0].Name, deps[1].Name)
	}
}

func TestClusterGraphTopology(t *testing.T) {
	topo, _ := New(map[string][]string{"db": {}})
	cg, _ := NewClusterGraph(topo, makeNodes("db"))

	if cg.Topology() != topo {
		t.Error("expected Topology() to return the original graph")
	}
}

func TestClusterGraphSingleNode(t *testing.T) {
	topo, _ := New(map[string][]string{"solo": {}})
	cg, _ := NewClusterGraph(topo, makeNodes("solo"))

	levels, err := cg.Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 1 || len(levels[0]) != 1 || levels[0][0].Name != "solo" {
		t.Errorf("expected single level with solo node")
	}

	roots := cg.Roots()
	if len(roots) != 1 || roots[0].Name != "solo" {
		t.Error("expected solo as only root")
	}

	deps := cg.Dependents("solo")
	if len(deps) != 0 {
		t.Error("expected no dependents for solo")
	}
}

func TestFromNodes_Basic(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("db")),
		compute.NewNode(compute.WithName("api"), compute.WithDependsOn([]string{"db"})),
		compute.NewNode(compute.WithName("web"), compute.WithDependsOn([]string{"api"})),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatalf("FromNodes: %v", err)
	}

	if cg.NodeCount() != 3 {
		t.Errorf("expected 3, got %d", cg.NodeCount())
	}

	levels, err := cg.Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 3 {
		t.Fatalf("expected 3 levels, got %d", len(levels))
	}
	if levels[0][0].Name != "db" {
		t.Errorf("level 0: expected db, got %s", levels[0][0].Name)
	}
	if levels[1][0].Name != "api" {
		t.Errorf("level 1: expected api, got %s", levels[1][0].Name)
	}
	if levels[2][0].Name != "web" {
		t.Errorf("level 2: expected web, got %s", levels[2][0].Name)
	}
}

func TestFromNodes_IndependentResources(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc")),
		compute.NewNode(compute.WithName("iam_role")),
		compute.NewNode(compute.WithName("volume")),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatalf("FromNodes: %v", err)
	}

	roots := cg.Roots()
	if len(roots) != 3 {
		t.Errorf("expected 3 independent roots, got %d", len(roots))
	}

	levels, err := cg.Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 1 {
		t.Errorf("independent nodes should be 1 level, got %d", len(levels))
	}
}

func TestFromNodes_CycleDetected(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("a"), compute.WithDependsOn([]string{"b"})),
		compute.NewNode(compute.WithName("b"), compute.WithDependsOn([]string{"a"})),
	}

	_, err := FromNodes(nodes)
	if err == nil {
		t.Error("expected cycle error")
	}
}

func TestFromNodes_MissingDependency(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("subnet"), compute.WithDependsOn([]string{"vpc"})),
	}

	_, err := FromNodes(nodes)
	if err == nil {
		t.Error("expected missing dependency error")
	}
}

func TestFromNodes_CrossConstructDeps(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithScope("prod/network")),
		compute.NewNode(compute.WithName("subnet"), compute.WithScope("prod/network"), compute.WithDependsOn([]string{"vpc"})),
		compute.NewNode(compute.WithName("web"), compute.WithScope("prod/app"), compute.WithDependsOn([]string{"subnet"})),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatalf("FromNodes: %v", err)
	}

	levels, err := cg.Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 3 {
		t.Fatalf("expected 3 levels, got %d", len(levels))
	}

	// web depends on subnet (cross-construct), which depends on vpc
	deps := cg.Dependents("subnet")
	if len(deps) != 1 || deps[0].Name != "web" {
		t.Errorf("expected web to depend on subnet, got %v", deps)
	}
}

func TestFromNodes_ReverseLevels(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc")),
		compute.NewNode(compute.WithName("subnet"), compute.WithDependsOn([]string{"vpc"})),
		compute.NewNode(compute.WithName("instance"), compute.WithDependsOn([]string{"subnet"})),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}

	levels, err := cg.ReverseLevels()
	if err != nil {
		t.Fatal(err)
	}

	if levels[0][0].Name != "instance" {
		t.Errorf("reverse level 0: expected instance, got %s", levels[0][0].Name)
	}
	if levels[2][0].Name != "vpc" {
		t.Errorf("reverse level 2: expected vpc, got %s", levels[2][0].Name)
	}
}

func TestValidateGraph_Valid(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)),
		compute.NewNode(compute.WithName("subnet"), compute.WithResourceType(compute.ResSubnet), compute.WithDependsOn([]string{"vpc"})),
	}
	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}

	if err := ValidateGraph(cg); err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

func TestValidateGraph_EmptyName(t *testing.T) {
	topo, _ := New(map[string][]string{"": {}})
	cg, _ := NewClusterGraph(topo, []*compute.Node{compute.NewNode()})

	err := ValidateGraph(cg)
	if err == nil {
		t.Error("expected error for empty name")
	}
}

func TestValidateGraph_CustomValidator(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)),
		compute.NewNode(compute.WithName("web"), compute.WithResourceType(compute.ResContainer)),
	}
	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}

	rejectContainers := func(n *compute.Node) error {
		if n.EffectiveType() == compute.ResContainer {
			return fmt.Errorf("containers not allowed")
		}
		return nil
	}

	err = ValidateGraph(cg, rejectContainers)
	if err == nil {
		t.Error("expected validation error")
	}
	ve, ok := err.(*ValidationError)
	if !ok {
		t.Fatalf("expected *ValidationError, got %T", err)
	}
	if len(ve.Errors) != 1 {
		t.Errorf("expected 1 error, got %d", len(ve.Errors))
	}
}

func TestValidateGraph_MultipleValidators(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("web"), compute.WithResourceType(compute.ResContainer)),
	}
	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}

	v1 := func(n *compute.Node) error {
		return fmt.Errorf("v1 fails")
	}
	v2 := func(n *compute.Node) error {
		return fmt.Errorf("v2 fails")
	}

	err = ValidateGraph(cg, v1, v2)
	if err == nil {
		t.Error("expected error")
	}
	ve := err.(*ValidationError)
	if len(ve.Errors) != 2 {
		t.Errorf("expected 2 errors, got %d: %v", len(ve.Errors), ve.Errors)
	}
}

func TestClusterGraph_JSONRoundTrip(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(
			compute.WithName("vpc"),
			compute.WithResourceType(compute.ResVPC),
			compute.WithScope("prod/network"),
		),
		compute.NewNode(
			compute.WithName("subnet"),
			compute.WithResourceType(compute.ResSubnet),
			compute.WithScope("prod/network"),
			compute.WithDependsOn([]string{"vpc"}),
		),
		compute.NewNode(
			compute.WithName("web"),
			compute.WithResourceType(compute.ResContainer),
			compute.WithImage("nginx"),
			compute.WithScope("prod/app"),
			compute.WithDependsOn([]string{"subnet"}),
		),
	}

	original, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var restored ClusterGraph
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if restored.NodeCount() != original.NodeCount() {
		t.Errorf("node count: %d != %d", restored.NodeCount(), original.NodeCount())
	}

	for _, name := range []string{"vpc", "subnet", "web"} {
		n := restored.Get(name)
		if n == nil {
			t.Errorf("missing node %q", name)
			continue
		}
		orig := original.Get(name)
		if n.Scope != orig.Scope {
			t.Errorf("%s scope: %q != %q", name, n.Scope, orig.Scope)
		}
		if n.EffectiveType() != orig.EffectiveType() {
			t.Errorf("%s type: %q != %q", name, n.EffectiveType(), orig.EffectiveType())
		}
	}

	// Verify dependency ordering is preserved
	levels, err := restored.Levels()
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 3 {
		t.Fatalf("expected 3 levels, got %d", len(levels))
	}
	if levels[0][0].Name != "vpc" {
		t.Errorf("level 0: expected vpc, got %s", levels[0][0].Name)
	}
}

func TestClusterGraph_JSONIncludesSchemaVersion(t *testing.T) {
	nodes := []*compute.Node{compute.NewNode(compute.WithName("x"))}
	cg, _ := FromNodes(nodes)

	data, _ := json.Marshal(cg)

	var raw map[string]json.RawMessage
	json.Unmarshal(data, &raw)

	var version int
	json.Unmarshal(raw["schema_version"], &version)
	if version != SchemaVersion {
		t.Errorf("schema_version: expected %d, got %d", SchemaVersion, version)
	}
}

func TestClusterGraph_UnsupportedVersion(t *testing.T) {
	data := []byte(`{"schema_version": 999, "nodes": [], "dependencies": {}}`)

	var cg ClusterGraph
	err := json.Unmarshal(data, &cg)
	if err == nil {
		t.Error("expected error for unsupported version")
	}
	var uve *UnsupportedVersionError
	if !errors.As(err, &uve) {
		t.Errorf("expected UnsupportedVersionError, got %T: %v", err, err)
	}
}

func TestClusterGraph_JSONPreservesDependencies(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("a")),
		compute.NewNode(compute.WithName("b"), compute.WithDependsOn([]string{"a"})),
	}
	cg, _ := FromNodes(nodes)

	data, _ := json.Marshal(cg)
	var restored ClusterGraph
	json.Unmarshal(data, &restored)

	deps := restored.Dependents("a")
	if len(deps) != 1 || deps[0].Name != "b" {
		t.Errorf("dependency not preserved: %v", deps)
	}
}

func TestClusterGraph_ByType(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithResourceType(compute.ResVPC)),
		compute.NewNode(compute.WithName("subnet"), compute.WithResourceType(compute.ResSubnet)),
		compute.NewNode(compute.WithName("web"), compute.WithResourceType(compute.ResContainer)),
		compute.NewNode(compute.WithName("api"), compute.WithResourceType(compute.ResContainer)),
	}
	cg, _ := FromNodes(nodes)

	containers := cg.ByType(compute.ResContainer)
	if len(containers) != 2 {
		t.Fatalf("expected 2 containers, got %d", len(containers))
	}

	vpcs := cg.ByType(compute.ResVPC)
	if len(vpcs) != 1 || vpcs[0].Name != "vpc" {
		t.Errorf("expected 1 vpc, got %v", vpcs)
	}

	if len(cg.ByType(compute.ResIAMRole)) != 0 {
		t.Error("expected 0 iam_roles")
	}
}

func TestClusterGraph_ByScope(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithScope("prod/network")),
		compute.NewNode(compute.WithName("subnet"), compute.WithScope("prod/network")),
		compute.NewNode(compute.WithName("web"), compute.WithScope("prod/app")),
	}
	cg, _ := FromNodes(nodes)

	net := cg.ByScope("prod/network")
	if len(net) != 2 {
		t.Errorf("expected 2 network nodes, got %d", len(net))
	}

	app := cg.ByScope("prod/app")
	if len(app) != 1 || app[0].Name != "web" {
		t.Errorf("expected web, got %v", app)
	}

	if len(cg.ByScope("nonexistent")) != 0 {
		t.Error("expected 0 for nonexistent scope")
	}
}

func TestClusterGraph_Dependencies(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc")),
		compute.NewNode(compute.WithName("subnet"), compute.WithDependsOn([]string{"vpc"})),
		compute.NewNode(compute.WithName("instance"), compute.WithDependsOn([]string{"vpc", "subnet"})),
	}
	cg, _ := FromNodes(nodes)

	deps := cg.Dependencies("instance")
	if len(deps) != 2 {
		t.Fatalf("expected 2 deps, got %d", len(deps))
	}

	if deps[0].Name != "subnet" || deps[1].Name != "vpc" {
		t.Errorf("deps should be sorted: %s, %s", deps[0].Name, deps[1].Name)
	}

	if len(cg.Dependencies("vpc")) != 0 {
		t.Error("vpc should have no deps")
	}

	if cg.Dependencies("nonexistent") != nil {
		t.Error("nonexistent should return nil")
	}
}

func TestClusterGraph_Scopes(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("vpc"), compute.WithScope("prod/network")),
		compute.NewNode(compute.WithName("subnet"), compute.WithScope("prod/network")),
		compute.NewNode(compute.WithName("web"), compute.WithScope("prod/app")),
		compute.NewNode(compute.WithName("bare")),
	}
	cg, _ := FromNodes(nodes)

	scopes := cg.Scopes()
	if len(scopes) != 2 {
		t.Fatalf("expected 2 scopes, got %d: %v", len(scopes), scopes)
	}
	if scopes[0] != "prod/app" || scopes[1] != "prod/network" {
		t.Errorf("unexpected scopes: %v", scopes)
	}
}

func TestClusterGraph_ScopedIdentityCollision(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("db"), compute.WithScope("prod/a"), compute.WithImage("postgres:15")),
		compute.NewNode(compute.WithName("db"), compute.WithScope("prod/b"), compute.WithImage("postgres:16")),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatalf("FromNodes: %v", err)
	}
	if cg.NodeCount() != 2 {
		t.Fatalf("expected 2 scoped nodes, got %d", cg.NodeCount())
	}
	if a := cg.Get("prod/a/db"); a == nil || a.Image != "postgres:15" {
		t.Fatalf("missing prod/a/db: %#v", a)
	}
	if b := cg.Get("prod/b/db"); b == nil || b.Image != "postgres:16" {
		t.Fatalf("missing prod/b/db: %#v", b)
	}
	if cg.Get("db") != nil {
		t.Fatal("ambiguous bare-name lookup should fail")
	}
	if err := ValidateGraph(cg); err != nil {
		t.Fatalf("ValidateGraph: %v", err)
	}
}

func TestClusterGraph_ScopedCrossConstructDependencies(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("db"), compute.WithScope("prod/a"), compute.WithImage("postgres:15")),
		compute.NewNode(compute.WithName("api"), compute.WithScope("prod/a"), compute.WithDependsOn([]string{"db"})),
	}

	cg, err := FromNodes(nodes)
	if err != nil {
		t.Fatal(err)
	}
	deps := cg.Dependencies("prod/a/api")
	if len(deps) != 1 || deps[0].Name != "db" || deps[0].Scope != "prod/a" {
		t.Fatalf("expected scoped db dependency, got %#v", deps)
	}
}
