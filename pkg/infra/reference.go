package infra

import (
	"fmt"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

// OutputDeclaration describes an output a resource will produce during execution.
type OutputDeclaration struct {
	Name string
	Type string // "string", "id", "arn", "cidr", "ip" — informational, not enforced at runtime
}

// DeclareOutputs stores output declarations on a node's Properties under a
// reserved key. These are metadata — they describe what the provider will
// populate on Node.Outputs during execution.
func DeclareOutputs(node *compute.Node, decls ...OutputDeclaration) {
	if node.Properties == nil {
		node.Properties = make(map[string]any)
	}
	node.Properties["_output_declarations"] = decls
}

// GetOutputDeclarations returns the output declarations for a node, if any.
func GetOutputDeclarations(node *compute.Node) []OutputDeclaration {
	if node.Properties == nil {
		return nil
	}
	v, ok := node.Properties["_output_declarations"]
	if !ok {
		return nil
	}
	decls, ok := v.([]OutputDeclaration)
	if !ok {
		return nil
	}
	return decls
}

// ExtractReferences scans a node's Properties for ResourceRef values and
// returns all found references. Recognizes both typed ResourceRef and
// deserialized map[string]any representations.
func ExtractReferences(node *compute.Node) []ResourceRef {
	if node.Properties == nil {
		return nil
	}
	var refs []ResourceRef
	for _, v := range node.Properties {
		if ref, ok := v.(ResourceRef); ok {
			refs = append(refs, ref)
		} else if ref, ok := IsResourceRef(v); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

// InferDependencies extracts implicit dependency edges from resource references
// in a set of nodes. Returns a map of node name → []dependency names derived
// from references. These are merged with explicit DependsOn.
func InferDependencies(nodes []*compute.Node) map[string][]string {
	deps := make(map[string][]string)
	for _, n := range nodes {
		refs := ExtractReferences(n)
		if len(refs) == 0 {
			continue
		}
		seen := make(map[string]bool)
		for _, ref := range refs {
			if !seen[ref.ResourceName] && ref.ResourceName != n.Name {
				seen[ref.ResourceName] = true
				deps[n.Name] = append(deps[n.Name], ref.ResourceName)
			}
		}
	}
	return deps
}

// MergeDependencies combines explicit DependsOn with inferred reference
// dependencies, deduplicating entries.
func MergeDependencies(nodes []*compute.Node) {
	inferred := InferDependencies(nodes)
	for _, n := range nodes {
		extra, ok := inferred[n.Name]
		if !ok {
			continue
		}
		existing := make(map[string]bool, len(n.DependsOn))
		for _, d := range n.DependsOn {
			existing[d] = true
		}
		for _, d := range extra {
			if !existing[d] {
				n.DependsOn = append(n.DependsOn, d)
				existing[d] = true
			}
		}
	}
}

// ValidateReferences checks that all ResourceRef values in nodes resolve to
// known resource names and declared output keys. The knownOutputs map is
// keyed by resource name, with values being sets of output key names.
func ValidateReferences(nodes []*compute.Node, knownOutputs map[string][]string) []error {
	nodeNames := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		nodeNames[n.Name] = true
	}

	var errs []error
	for _, n := range nodes {
		for propKey, v := range n.Properties {
			ref, ok := v.(ResourceRef)
			if !ok {
				ref, ok = IsResourceRef(v)
			}
			if !ok {
				continue
			}
			if !nodeNames[ref.ResourceName] {
				errs = append(errs, fmt.Errorf(
					"resource %q property %q references unknown resource %q",
					n.Name, propKey, ref.ResourceName,
				))
				continue
			}
			if outputs, ok := knownOutputs[ref.ResourceName]; ok {
				found := false
				for _, o := range outputs {
					if o == ref.OutputKey {
						found = true
						break
					}
				}
				if !found {
					errs = append(errs, fmt.Errorf(
						"resource %q property %q references unknown output %q on resource %q",
						n.Name, propKey, ref.OutputKey, ref.ResourceName,
					))
				}
			}
		}
	}
	return errs
}

// BuildOutputIndex builds the knownOutputs map from a set of nodes by reading
// their output declarations.
func BuildOutputIndex(nodes []*compute.Node) map[string][]string {
	index := make(map[string][]string)
	for _, n := range nodes {
		decls := GetOutputDeclarations(n)
		if len(decls) == 0 {
			continue
		}
		keys := make([]string, len(decls))
		for i, d := range decls {
			keys[i] = d.Name
		}
		index[n.Name] = keys
	}
	return index
}

// ResolveReferences replaces ResourceRef values in a node's Properties with
// the actual output values from the resolved outputs map (resourceName → outputKey → value).
// Returns an error if a referenced output has not been resolved yet.
func ResolveReferences(node *compute.Node, resolved map[string]map[string]string) error {
	if node.Properties == nil {
		return nil
	}
	for key, v := range node.Properties {
		ref, ok := v.(ResourceRef)
		if !ok {
			ref, ok = IsResourceRef(v)
		}
		if !ok {
			continue
		}
		outputs, ok := resolved[ref.ResourceName]
		if !ok {
			return fmt.Errorf(
				"resource %q property %q: outputs for %q not yet resolved",
				node.Name, key, ref.ResourceName,
			)
		}
		val, ok := outputs[ref.OutputKey]
		if !ok {
			return fmt.Errorf(
				"resource %q property %q: output %q not found on %q",
				node.Name, key, ref.OutputKey, ref.ResourceName,
			)
		}
		node.Properties[key] = val
	}
	return nil
}
