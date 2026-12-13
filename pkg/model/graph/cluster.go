package graph

import (
	"encoding/json"
	"fmt"
	"sort"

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
		if !topo.HasNode(n.Name) {
			return nil, fmt.Errorf("node %q not found in topology", n.Name)
		}
		nodes[n.Name] = n
	}

	for _, name := range topo.NodeNames() {
		if _, ok := nodes[name]; !ok {
			return nil, fmt.Errorf("topology node %q has no matching compute node", name)
		}
	}

	return &ClusterGraph{topology: topo, nodes: nodes}, nil
}

func (cg *ClusterGraph) Get(name string) *compute.Node {
	return cg.nodes[name]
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
	depNames := cg.topology.Dependents(name)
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
	deps := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		deps[n.Name] = n.DependsOn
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
	edges, ok := cg.topology.edges[name]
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
		sort.Slice(level, func(a, b int) bool { return level[a].Name < level[b].Name })
		levels[i] = level
	}
	return levels
}

type serializedGraph struct {
	SchemaVersion int              `json:"schema_version"`
	Nodes         []*compute.Node  `json:"nodes"`
	Dependencies  map[string][]string `json:"dependencies"`
}

// MarshalJSON serializes a ClusterGraph to a stable JSON representation
// that includes a schema version for forward compatibility.
func (cg *ClusterGraph) MarshalJSON() ([]byte, error) {
	deps := make(map[string][]string, len(cg.nodes))
	for name := range cg.nodes {
		edges := cg.topology.edges[name]
		depList := make([]string, 0, len(edges))
		for dep := range edges {
			depList = append(depList, dep)
		}
		sort.Strings(depList)
		deps[name] = depList
	}

	return json.Marshal(serializedGraph{
		SchemaVersion: SchemaVersion,
		Nodes:         cg.Nodes(),
		Dependencies:  deps,
	})
}

// UnmarshalJSON deserializes a ClusterGraph from JSON.
// Returns an error for unsupported schema versions.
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

	topo, err := New(sg.Dependencies)
	if err != nil {
		return fmt.Errorf("reconstruct topology: %w", err)
	}

	nodeMap := make(map[string]*compute.Node, len(sg.Nodes))
	for _, n := range sg.Nodes {
		nodeMap[n.Name] = n
	}

	cg.topology = topo
	cg.nodes = nodeMap
	return nil
}
