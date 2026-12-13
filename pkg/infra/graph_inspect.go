package infra

import (
	"fmt"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
)

// InfraGraph provides inspection and visualization of an expanded resource graph.
// It works with both pre-expansion (service-level) and post-expansion (infra-level)
// DesiredState, without initiating any provisioning.
type InfraGraph struct {
	ClusterName string
	Resources   []InfraGraphNode
	Levels      [][]string
}

// InfraGraphNode represents a resource in the graph.
type InfraGraphNode struct {
	Name         string               `json:"name"`
	Scope        string               `json:"scope,omitempty"`
	Provider     string               `json:"provider,omitempty"`
	ResourceType compute.ResourceType `json:"resource_type"`
	DependsOn    []string             `json:"depends_on,omitempty"`
}

// BuildInfraGraph constructs an InfraGraph from a DesiredState.
func BuildInfraGraph(state *model.DesiredState) *InfraGraph {
	ig := &InfraGraph{
		ClusterName: state.ClusterName,
		Resources:   make([]InfraGraphNode, len(state.Resources)),
	}

	for i, r := range state.Resources {
		ig.Resources[i] = InfraGraphNode{
			Name:         r.ID.Name,
			Scope:        r.ID.Scope,
			Provider:     r.Provider,
			ResourceType: r.EffectiveType(),
			DependsOn:    r.DependsOn,
		}
	}

	ig.Levels = computeLevels(ig.Resources)
	return ig
}

// ByType returns resources grouped by resource type.
func (ig *InfraGraph) ByType() map[compute.ResourceType][]InfraGraphNode {
	result := make(map[compute.ResourceType][]InfraGraphNode)
	for _, r := range ig.Resources {
		result[r.ResourceType] = append(result[r.ResourceType], r)
	}
	return result
}

// ByScope returns resources grouped by scope.
func (ig *InfraGraph) ByScope() map[string][]InfraGraphNode {
	result := make(map[string][]InfraGraphNode)
	for _, r := range ig.Resources {
		scope := r.Scope
		if scope == "" {
			scope = "(root)"
		}
		result[scope] = append(result[scope], r)
	}
	return result
}

// RenderText produces a human-readable text representation of the graph.
func (ig *InfraGraph) RenderText() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "cluster %q infrastructure graph (%d resources, %d levels)\n\n", ig.ClusterName, len(ig.Resources), len(ig.Levels))

	for i, level := range ig.Levels {
		fmt.Fprintf(&sb, "  level %d:\n", i)
		for _, name := range level {
			node := ig.findNode(name)
			if node == nil {
				continue
			}
			label := fmt.Sprintf("    %s [%s]", name, node.ResourceType)
			if node.Scope != "" {
				label += fmt.Sprintf(" scope=%s", node.Scope)
			}
			if node.Provider != "" {
				label += fmt.Sprintf(" provider=%s", node.Provider)
			}
			sb.WriteString(label + "\n")
			if len(node.DependsOn) > 0 {
				fmt.Fprintf(&sb, "      → depends_on: %s\n", strings.Join(node.DependsOn, ", "))
			}
		}
	}

	return sb.String()
}

// RenderDOT produces a Graphviz DOT representation of the graph.
func (ig *InfraGraph) RenderDOT() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "digraph %q {\n", ig.ClusterName)
	sb.WriteString("  rankdir=TB;\n")
	sb.WriteString("  node [shape=box, style=filled];\n\n")

	colors := map[compute.ResourceType]string{
		compute.ResContainer:     "#e3f2fd",
		compute.ResNetwork:       "#e8f5e9",
		compute.ResVolume:        "#fff3e0",
		compute.ResVPC:           "#f3e5f5",
		compute.ResSubnet:        "#fce4ec",
		compute.ResSecurityGroup: "#fff9c4",
		compute.ResInstance:      "#e3f2fd",
		compute.ResIAMRole:       "#f1f8e9",
		compute.ResIAMProfile:    "#f1f8e9",
	}

	for _, r := range ig.Resources {
		color := colors[r.ResourceType]
		if color == "" {
			color = "#f5f5f5"
		}
		label := fmt.Sprintf("%s\\n[%s]", r.Name, r.ResourceType)
		if r.Scope != "" {
			label += fmt.Sprintf("\\nscope: %s", r.Scope)
		}
		fmt.Fprintf(&sb, "  %q [label=%q, fillcolor=%q];\n", r.Name, label, color)
	}

	sb.WriteString("\n")

	for _, r := range ig.Resources {
		for _, dep := range r.DependsOn {
			fmt.Fprintf(&sb, "  %q -> %q;\n", dep, r.Name)
		}
	}

	sb.WriteString("}\n")
	return sb.String()
}

func (ig *InfraGraph) findNode(name string) *InfraGraphNode {
	for i := range ig.Resources {
		if ig.Resources[i].Name == name {
			return &ig.Resources[i]
		}
	}
	return nil
}

func computeLevels(resources []InfraGraphNode) [][]string {
	nameSet := make(map[string]bool, len(resources))
	for _, r := range resources {
		nameSet[r.Name] = true
	}

	deps := make(map[string][]string, len(resources))
	for _, r := range resources {
		var filtered []string
		for _, dep := range r.DependsOn {
			if nameSet[dep] {
				filtered = append(filtered, dep)
			}
		}
		deps[r.Name] = filtered
	}

	g, err := graph.New(deps)
	if err != nil {
		var all []string
		for _, r := range resources {
			all = append(all, r.Name)
		}
		return [][]string{all}
	}

	levels, err := g.Levels()
	if err != nil {
		var all []string
		for _, r := range resources {
			all = append(all, r.Name)
		}
		return [][]string{all}
	}

	return levels
}
