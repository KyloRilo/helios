package graph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

const SchemaVersion = 1

type ClusterGraph struct {
	topology *Graph
	nodes    map[string]*compute.Node
}

func NewClusterGraph(topo *Graph, nodeList []*compute.Node) (*ClusterGraph, error) {
	nodes := make(map[string]*compute.Node, len(nodeList))
	for _, n := range nodeList {
		key := compute.ResourceKey(n)
		if !topo.HasNode(key) {
			return nil, fmt.Errorf("node %q not found in topology", key)
		}
		if _, exists := nodes[key]; exists {
			return nil, fmt.Errorf("duplicate resource identity %q", key)
		}
		nodes[key] = n
	}

	for _, key := range topo.NodeNames() {
		if _, ok := nodes[key]; !ok {
			return nil, fmt.Errorf("topology node %q has no matching compute node", key)
		}
	}

	return &ClusterGraph{topology: topo, nodes: nodes}, nil
}

func (cg *ClusterGraph) Get(name string) *compute.Node {
	key, ok := cg.resolveKey(name)
	if !ok {
		return nil
	}
	return cg.nodes[key]
}

func (cg *ClusterGraph) resolveKey(name string) (string, bool) {
	if cg.topology.HasNode(name) {
		return name, true
	}
	match := ""
	for key, n := range cg.nodes {
		if n.Name != name {
			continue
		}
		if match != "" {
			return "", false
		}
		match = key
	}
	return match, match != ""
}

func (cg *ClusterGraph) Topology() *Graph {
	return cg.topology
}

func (cg *ClusterGraph) Nodes() []*compute.Node {
	names := cg.topology.NodeNames()
	result := make([]*compute.Node, 0, len(names))
	for _, name := range names {
		result = append(result, cg.nodes[name])
	}
	return result
}

func (cg *ClusterGraph) Levels() ([][]*compute.Node, error) {
	stringLevels, err := cg.topology.Levels()
	if err != nil {
		return nil, err
	}
	return cg.mapLevels(stringLevels), nil
}

func (cg *ClusterGraph) ReverseLevels() ([][]*compute.Node, error) {
	rev := cg.topology.Reverse()
	stringLevels, err := rev.Levels()
	if err != nil {
		return nil, err
	}
	return cg.mapLevels(stringLevels), nil
}

func (cg *ClusterGraph) Roots() []*compute.Node {
	names := cg.topology.Roots()
	result := make([]*compute.Node, 0, len(names))
	for _, name := range names {
		result = append(result, cg.nodes[name])
	}
	return result
}

func (cg *ClusterGraph) Dependents(name string) []*compute.Node {
	key, ok := cg.resolveKey(name)
	if !ok {
		return nil
	}
	depNames := cg.topology.Dependents(key)
	result := make([]*compute.Node, 0, len(depNames))
	for _, n := range depNames {
		result = append(result, cg.nodes[n])
	}
	return result
}

func (cg *ClusterGraph) NodeCount() int {
	return len(cg.nodes)
}

// FromNodes builds a ClusterGraph directly from compute nodes using their
// DependsOn fields as dependency edges. This is the primary bridge from
// construct synthesis (ClusterConstruct.Synthesize) to execution ordering.
// NodeValidator is a callback for provider-specific or custom validation of
// individual nodes. Return nil if the node is valid.
type NodeValidator func(node *compute.Node) error

// ValidateGraph checks a ClusterGraph for structural validity independently
// of provisioning. It verifies: no unnamed nodes, no duplicate identities,
// valid topology (no cycles, no missing deps — already enforced by FromNodes),
// and optionally runs provider-specific validation via NodeValidator callbacks.
func ValidateGraph(cg *ClusterGraph, validators ...NodeValidator) error {
	var errs []error

	seen := make(map[string]bool)
	for _, n := range cg.Nodes() {
		if n.Name == "" {
			errs = append(errs, fmt.Errorf("resource with empty name"))
			continue
		}

		key := n.Name
		if n.Scope != "" {
			key = n.Scope + "/" + n.Name
		}
		if seen[key] {
			errs = append(errs, fmt.Errorf("duplicate resource identity %q", key))
		}
		seen[key] = true

		for _, v := range validators {
			if err := v(n); err != nil {
				errs = append(errs, fmt.Errorf("resource %q: %w", n.Name, err))
			}
		}
	}

	if len(errs) > 0 {
		return &ValidationError{Errors: errs}
	}
	return nil
}

func FromNodes(nodes []*compute.Node) (*ClusterGraph, error) {
	keysByName := make(map[string][]string, len(nodes))
	keySet := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		key := compute.ResourceKey(n)
		if keySet[key] {
			return nil, fmt.Errorf("duplicate resource identity %q", key)
		}
		keySet[key] = true
		keysByName[n.Name] = append(keysByName[n.Name], key)
	}

	deps := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		key := compute.ResourceKey(n)
		deps[key] = resolveNodeDependencies(n, keysByName, keySet)
	}

	topo, err := New(deps)
	if err != nil {
		return nil, err
	}

	if err := topo.Validate(); err != nil {
		return nil, err
	}

	return NewClusterGraph(topo, nodes)
}

// ByType returns all nodes of the given resource type.
func (cg *ClusterGraph) ByType(rt compute.ResourceType) []*compute.Node {
	var result []*compute.Node
	for _, n := range cg.Nodes() {
		if n.EffectiveType() == rt {
			result = append(result, n)
		}
	}
	return result
}

// ByScope returns all nodes belonging to a given scope.
func (cg *ClusterGraph) ByScope(scope string) []*compute.Node {
	var result []*compute.Node
	for _, n := range cg.Nodes() {
		if n.Scope == scope {
			result = append(result, n)
		}
	}
	return result
}

// Dependencies returns the direct dependencies of the named node.
func (cg *ClusterGraph) Dependencies(name string) []*compute.Node {
	key, ok := cg.resolveKey(name)
	if !ok {
		return nil
	}
	edges, ok := cg.topology.edges[key]
	if !ok {
		return nil
	}
	names := make([]string, 0, len(edges))
	for dep := range edges {
		names = append(names, dep)
	}
	sort.Strings(names)
	result := make([]*compute.Node, 0, len(names))
	for _, n := range names {
		result = append(result, cg.nodes[n])
	}
	return result
}

// Scopes returns the distinct scope values present in the graph.
func (cg *ClusterGraph) Scopes() []string {
	seen := make(map[string]bool)
	for _, n := range cg.nodes {
		if n.Scope != "" {
			seen[n.Scope] = true
		}
	}
	result := make([]string, 0, len(seen))
	for s := range seen {
		result = append(result, s)
	}
	sort.Strings(result)
	return result
}

func (cg *ClusterGraph) mapLevels(stringLevels [][]string) [][]*compute.Node {
	levels := make([][]*compute.Node, len(stringLevels))
	for i, sl := range stringLevels {
		level := make([]*compute.Node, len(sl))
		for j, name := range sl {
			level[j] = cg.nodes[name]
		}
		sort.Slice(level, func(a, b int) bool {
			return compute.ResourceKey(level[a]) < compute.ResourceKey(level[b])
		})
		levels[i] = level
	}
	return levels
}

type serializedGraph struct {
	SchemaVersion int                 `json:"schema_version"`
	Nodes         []*compute.Node     `json:"nodes"`
	Dependencies  map[string][]string `json:"dependencies"`
}

// MarshalJSON serializes a ClusterGraph to a stable JSON representation
// that includes a schema version for forward compatibility.
func (cg *ClusterGraph) MarshalJSON() ([]byte, error) {
	deps := make(map[string][]string, len(cg.nodes))
	for key := range cg.nodes {
		edges := cg.topology.edges[key]
		depList := make([]string, 0, len(edges))
		for dep := range edges {
			depList = append(depList, dep)
		}
		sort.Strings(depList)
		deps[key] = depList
	}

	return json.Marshal(serializedGraph{
		SchemaVersion: SchemaVersion,
		Nodes:         cg.Nodes(),
		Dependencies:  deps,
	})
}

// UnmarshalJSON deserializes and validates a ClusterGraph from JSON.
// The serialized node list and dependency topology must describe exactly the
// same identities and edges; neither side is trusted independently.
func (cg *ClusterGraph) UnmarshalJSON(data []byte) error {
	var raw struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.SchemaVersion != SchemaVersion {
		return &UnsupportedVersionError{Got: raw.SchemaVersion, Supported: SchemaVersion}
	}

	var sg serializedGraph
	if err := json.Unmarshal(data, &sg); err != nil {
		return err
	}

	nodeMap := make(map[string]*compute.Node, len(sg.Nodes))
	for _, n := range sg.Nodes {
		if n == nil {
			return fmt.Errorf("graph contains a nil node")
		}
		if n.Name == "" {
			return fmt.Errorf("graph contains a node with an empty name")
		}
		key := compute.ResourceKey(n)
		if _, exists := nodeMap[key]; exists {
			return fmt.Errorf("duplicate resource identity %q", key)
		}
		nodeMap[key] = n
	}

	for key := range sg.Dependencies {
		if _, ok := nodeMap[key]; !ok {
			return fmt.Errorf("dependency entry %q has no matching compute node", key)
		}
	}
	if len(sg.Dependencies) != len(nodeMap) {
		missing := make([]string, 0)
		for key := range nodeMap {
			if _, ok := sg.Dependencies[key]; !ok {
				missing = append(missing, key)
			}
		}
		sort.Strings(missing)
		return fmt.Errorf("topology is missing dependency entries for nodes: %v", missing)
	}

	keysByName := make(map[string][]string, len(nodeMap))
	keySet := make(map[string]bool, len(nodeMap))
	for key, n := range nodeMap {
		keySet[key] = true
		keysByName[n.Name] = append(keysByName[n.Name], key)
	}
	for name := range keysByName {
		sort.Strings(keysByName[name])
	}

	canonicalDeps := make(map[string][]string, len(nodeMap))
	for key, n := range nodeMap {
		fromNode := dedupeStrings(resolveNodeDependencies(n, keysByName, keySet))
		fromTopology := dedupeStrings(append([]string(nil), sg.Dependencies[key]...))
		sort.Strings(fromNode)
		sort.Strings(fromTopology)
		if strings.Join(fromNode, "\x00") != strings.Join(fromTopology, "\x00") {
			return fmt.Errorf("node %q dependencies %v do not match serialized topology %v", key, fromNode, fromTopology)
		}
		canonicalDeps[key] = fromTopology
	}

	topo, err := New(canonicalDeps)
	if err != nil {
		return fmt.Errorf("reconstruct topology: %w", err)
	}
	if err := topo.Validate(); err != nil {
		return fmt.Errorf("validate topology: %w", err)
	}

	cg.topology = topo
	cg.nodes = nodeMap
	return nil
}

// resolveNodeDependencies resolves bare dependency references against the
// nodes in the graph. If a bare name is unique, it resolves to that node's
// canonical scoped key even across scopes. Ambiguous bare references fall back
// to the referring node's scope and are reported by validation if unresolved.
func resolveNodeDependencies(n *compute.Node, keysByName map[string][]string, keySet map[string]bool) []string {
	resolved := make([]string, 0, len(n.DependsOn))
	for _, dep := range n.DependsOn {
		if dep == "" {
			continue
		}
		if keySet[dep] {
			resolved = append(resolved, dep)
			continue
		}
		if keys, ok := keysByName[dep]; ok && len(keys) == 1 {
			resolved = append(resolved, keys[0])
			continue
		}

		scoped := compute.ResolveDependencyKey("", n.Scope, dep)
		if keySet[scoped] {
			resolved = append(resolved, scoped)
			continue
		}

		if n.Scope != "" {
			parent := n.Scope
			if idx := strings.LastIndex(parent, "/"); idx >= 0 {
				parent = parent[:idx]
			} else {
				parent = ""
			}
			candidate := compute.ResolveDependencyKey("", parent, dep)
			if keySet[candidate] {
				resolved = append(resolved, candidate)
				continue
			}
		}

		// Preserve the dependency so graph construction reports a precise
		// missing-dependency error instead of silently dropping the edge.
		resolved = append(resolved, scoped)
	}
	return dedupeStrings(resolved)
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
