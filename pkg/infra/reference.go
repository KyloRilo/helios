package infra

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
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
	switch decls := v.(type) {
	case []OutputDeclaration:
		return decls
	case []any:
		result := make([]OutputDeclaration, 0, len(decls))
		for _, item := range decls {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["Name"].(string)
			typ, _ := m["Type"].(string)
			if name != "" {
				result = append(result, OutputDeclaration{Name: name, Type: typ})
			}
		}
		return result
	default:
		return nil
	}
}

// ExtractReferences recursively scans a node's Properties for ResourceRef
// values, including refs nested in maps and arrays.
func ExtractReferences(node *compute.Node) []ResourceRef {
	if node.Properties == nil {
		return nil
	}
	var refs []ResourceRef
	for _, v := range node.Properties {
		refs = append(refs, extractRefsFromValue(v)...)
	}
	return refs
}

func extractRefsFromValue(v any) []ResourceRef {
	var refs []ResourceRef
	_, _ = walkResourceRefs(v, "", func(ref ResourceRef, _ string) (any, bool, error) {
		refs = append(refs, ref)
		return nil, false, nil
	})
	return refs
}

type resourceRefVisitor func(ref ResourceRef, path string) (any, bool, error)

// walkResourceRefs recursively walks maps, slices, arrays, and interfaces. The
// visitor may replace a reference by returning replace=true. Concrete
// collection types are preserved when possible; if a reference expands to a
// value of a different type (for example []ResourceRef to []string-like values),
// the result is widened to []any/map[string]any instead of failing.
func walkResourceRefs(value any, path string, visit resourceRefVisitor) (any, error) {
	if value == nil {
		return nil, nil
	}
	if ref, ok := value.(ResourceRef); ok {
		replacement, replace, err := visit(ref, path)
		if err != nil {
			return nil, err
		}
		if replace {
			return replacement, nil
		}
		return value, nil
	}
	if ref, ok := IsResourceRef(value); ok {
		replacement, replace, err := visit(ref, path)
		if err != nil {
			return nil, err
		}
		if replace {
			return replacement, nil
		}
		return value, nil
	}

	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Interface, reflect.Ptr:
		if rv.IsNil() {
			return value, nil
		}
		inner, err := walkResourceRefs(rv.Elem().Interface(), path, visit)
		if err != nil {
			return nil, err
		}
		if inner == nil {
			return nil, nil
		}
		iv := reflect.ValueOf(inner)
		if iv.Type().AssignableTo(rv.Type()) {
			return inner, nil
		}
		if rv.Kind() == reflect.Ptr && iv.Type().AssignableTo(rv.Elem().Type()) {
			ptr := reflect.New(rv.Elem().Type())
			ptr.Elem().Set(iv)
			return ptr.Interface(), nil
		}
		return inner, nil

	case reflect.Map:
		if rv.IsNil() {
			return value, nil
		}
		type mapEntry struct {
			key   reflect.Value
			value any
		}
		entries := make([]mapEntry, 0, rv.Len())
		preserve := true
		iter := rv.MapRange()
		for iter.Next() {
			key := iter.Key()
			childPath := fmt.Sprint(key.Interface())
			if path != "" {
				childPath = path + "." + childPath
			}
			transformed, err := walkResourceRefs(iter.Value().Interface(), childPath, visit)
			if err != nil {
				return nil, err
			}
			if transformed != nil && !reflect.TypeOf(transformed).AssignableTo(rv.Type().Elem()) {
				preserve = false
			}
			if transformed == nil && rv.Type().Elem().Kind() != reflect.Interface &&
				rv.Type().Elem().Kind() != reflect.Map && rv.Type().Elem().Kind() != reflect.Slice &&
				rv.Type().Elem().Kind() != reflect.Ptr {
				preserve = false
			}
			entries = append(entries, mapEntry{key: key, value: transformed})
		}
		if preserve {
			out := reflect.MakeMapWithSize(rv.Type(), len(entries))
			for _, entry := range entries {
				var v reflect.Value
				if entry.value == nil {
					v = reflect.Zero(rv.Type().Elem())
				} else {
					v = reflect.ValueOf(entry.value)
				}
				out.SetMapIndex(entry.key, v)
			}
			return out.Interface(), nil
		}
		out := make(map[string]any, len(entries))
		for _, entry := range entries {
			if entry.key.Kind() != reflect.String {
				return nil, fmt.Errorf("cannot widen map with non-string key %v", entry.key)
			}
			out[entry.key.String()] = entry.value
		}
		return out, nil

	case reflect.Slice:
		if rv.IsNil() {
			return value, nil
		}
		values := make([]any, rv.Len())
		preserve := true
		for i := 0; i < rv.Len(); i++ {
			childPath := fmt.Sprintf("%s[%d]", path, i)
			transformed, err := walkResourceRefs(rv.Index(i).Interface(), childPath, visit)
			if err != nil {
				return nil, err
			}
			values[i] = transformed
			if transformed != nil && !reflect.TypeOf(transformed).AssignableTo(rv.Type().Elem()) {
				preserve = false
			}
			if transformed == nil && rv.Type().Elem().Kind() != reflect.Interface &&
				rv.Type().Elem().Kind() != reflect.Map && rv.Type().Elem().Kind() != reflect.Slice &&
				rv.Type().Elem().Kind() != reflect.Ptr {
				preserve = false
			}
		}
		if preserve {
			out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
			for i, item := range values {
				if item == nil {
					out.Index(i).Set(reflect.Zero(rv.Type().Elem()))
				} else {
					out.Index(i).Set(reflect.ValueOf(item))
				}
			}
			return out.Interface(), nil
		}
		return values, nil

	case reflect.Array:
		values := make([]any, rv.Len())
		preserve := true
		for i := 0; i < rv.Len(); i++ {
			childPath := fmt.Sprintf("%s[%d]", path, i)
			transformed, err := walkResourceRefs(rv.Index(i).Interface(), childPath, visit)
			if err != nil {
				return nil, err
			}
			values[i] = transformed
			if transformed != nil && !reflect.TypeOf(transformed).AssignableTo(rv.Type().Elem()) {
				preserve = false
			}
		}
		if preserve {
			out := reflect.New(rv.Type()).Elem()
			for i, item := range values {
				if item != nil {
					out.Index(i).Set(reflect.ValueOf(item))
				}
			}
			return out.Interface(), nil
		}
		return values, nil
	}
	return value, nil
}

func nodeKey(n *compute.Node) string {
	if n.Scope != "" {
		return n.Scope + "/" + n.Name
	}
	return n.Name
}

// resolveRefName resolves a reference relative to the referring node's scope.
// Already-qualified references are preserved.
func resolveRefName(n *compute.Node, refName string) string {
	if refName == "" || strings.Contains(refName, "/") {
		return refName
	}
	if n.Scope != "" {
		return n.Scope + "/" + refName
	}
	return refName
}

func resolveNodeKey(nodes []*compute.Node, owner *compute.Node, refName string) (string, bool) {
	candidate := resolveRefName(owner, refName)
	for _, n := range nodes {
		if nodeKey(n) == candidate {
			return candidate, true
		}
	}
	if strings.Contains(refName, "/") {
		return candidate, false
	}
	var match string
	for _, n := range nodes {
		if n.Name != refName {
			continue
		}
		if match != "" {
			return candidate, false
		}
		match = nodeKey(n)
	}
	return match, match != ""
}

// InferDependencies extracts implicit dependency edges from resource references
// in a set of nodes. Returns a map of canonical node key → []dependency keys.
func InferDependencies(nodes []*compute.Node) map[string][]string {
	deps := make(map[string][]string)
	for _, n := range nodes {
		refs := ExtractReferences(n)
		if len(refs) == 0 {
			continue
		}
		seen := make(map[string]bool)
		for _, ref := range refs {
			dep, ok := resolveNodeKey(nodes, n, ref.ResourceName)
			if !ok || dep == "" {
				continue
			}
			if !seen[dep] && dep != nodeKey(n) {
				seen[dep] = true
				deps[nodeKey(n)] = append(deps[nodeKey(n)], dep)
			}
		}
	}
	return deps
}

// MergeDependencies combines explicit DependsOn with inferred reference
// dependencies, canonicalizes keys, and deduplicates entries.
func MergeDependencies(nodes []*compute.Node) {
	inferred := InferDependencies(nodes)
	for _, n := range nodes {
		canonical := make([]string, 0, len(n.DependsOn))
		existing := make(map[string]bool, len(n.DependsOn))
		for _, d := range n.DependsOn {
			resolved := resolveNodeKeyOrCanonical(nodes, n, d)
			if resolved == "" || resolved == nodeKey(n) {
				continue
			}
			if !existing[resolved] {
				existing[resolved] = true
				canonical = append(canonical, resolved)
			}
		}
		for _, d := range inferred[nodeKey(n)] {
			if d == "" || d == nodeKey(n) || existing[d] {
				continue
			}
			existing[d] = true
			canonical = append(canonical, d)
		}
		n.DependsOn = canonical
	}
}

func resolveNodeKeyOrCanonical(nodes []*compute.Node, owner *compute.Node, dep string) string {
	if resolved, ok := resolveNodeKey(nodes, owner, dep); ok {
		return resolved
	}
	if owner.Scope == "" {
		return dep
	}
	if strings.Contains(dep, "/") {
		return dep
	}
	return owner.Scope + "/" + dep
}

// ValidateReferences checks that all ResourceRef values in nodes resolve to
// known resources and declared output keys, including refs nested in maps and
// arrays.
func ValidateReferences(nodes []*compute.Node, knownOutputs map[string][]string) []error {
	return ValidateReferencesWithOutputs(nodes, knownOutputs, nil)
}

// ValidateReferencesWithOutputs is ValidateReferences with support for public
// construct output aliases (for example a service exposing "network/vpc_id").
func ValidateReferencesWithOutputs(nodes []*compute.Node, knownOutputs map[string][]string, publicOutputs map[string]model.PublicOutput) []error {
	var errs []error

	validateRef := func(owner *compute.Node, path string, ref ResourceRef) {
		if _, ok := ResolvePublicOutputRef(ref, publicOutputs); ok {
			return
		}
		resolved, ok := resolveNodeKey(nodes, owner, ref.ResourceName)
		if !ok {
			errs = append(errs, fmt.Errorf(
				"resource %q property %q references unknown resource %q",
				owner.Name, path, ref.ResourceName,
			))
			return
		}
		if outputs, ok := knownOutputs[resolved]; ok {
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
					owner.Name, path, ref.OutputKey, ref.ResourceName,
				))
			}
		}
	}

	for _, n := range nodes {
		for key, value := range n.Properties {
			_, _ = walkResourceRefs(value, key, func(ref ResourceRef, path string) (any, bool, error) {
				validateRef(n, path, ref)
				return nil, false, nil
			})
		}
	}
	return errs
}

// BuildOutputIndex builds the knownOutputs map from a set of nodes by reading
// their output declarations. Keys are canonical scope-qualified resource keys.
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
		key := nodeKey(n)
		if _, exists := index[key]; exists {
			index[key] = append(index[key], "")
			continue
		}
		index[key] = keys
	}
	return index
}

// MergeOutputIndex adds construct-exposed outputs to a node output index.
func MergeOutputIndex(index map[string][]string, outputs map[string]ConstructOutput) {
	for _, out := range outputs {
		index[out.ResourceName] = appendUnique(index[out.ResourceName], out.OutputKey)
	}
}

func appendUnique(values []string, value string) []string {
	for _, v := range values {
		if v == value {
			return values
		}
	}
	return append(values, value)
}

// ResolveReferences replaces ResourceRef values in a node's Properties with
// actual output values from the resolved map. It recurses through maps,
// slices, and arrays, including security_group_ids style []any{ResourceRef{...}}.
func ResolveReferences(node *compute.Node, resolved map[string]map[string]string) error {
	if node.Properties == nil {
		return nil
	}

	resolve := func(ref ResourceRef, path string) (any, bool, error) {
		candidates := []string{ref.ResourceName}
		if !strings.Contains(ref.ResourceName, "/") && node.Scope != "" {
			candidates = append([]string{node.Scope + "/" + ref.ResourceName}, candidates...)
		}
		for _, name := range candidates {
			outputs, ok := resolved[name]
			if !ok {
				continue
			}
			val, ok := outputs[ref.OutputKey]
			if !ok {
				return nil, true, fmt.Errorf("resource %q property %q: output %q not found on %q", node.Name, path, ref.OutputKey, ref.ResourceName)
			}
			return val, true, nil
		}
		return nil, true, fmt.Errorf("resource %q property %q: outputs for %q not yet resolved", node.Name, path, ref.ResourceName)
	}

	for key, value := range node.Properties {
		resolvedValue, err := walkResourceRefs(value, key, resolve)
		if err != nil {
			return err
		}
		node.Properties[key] = resolvedValue
	}
	return nil
}

// ResolvePublicOutputRef resolves a reference through public output aliases
// first, then returns the concrete resource ID and provider output key.
func ResolvePublicOutputRef(ref ResourceRef, outputs map[string]model.PublicOutput) (model.PublicOutput, bool) {
	if outputs == nil {
		return model.PublicOutput{}, false
	}
	combined := ref.ResourceName + "/" + ref.OutputKey
	if out, ok := outputs[combined]; ok {
		if out.OutputName == "" || out.OutputName == ref.OutputKey {
			return out, true
		}
	}
	if out, ok := outputs[ref.ResourceName]; ok {
		if out.OutputName == ref.OutputKey || (out.OutputName == "" && out.OutputKey == ref.OutputKey) {
			return out, true
		}
	}
	return model.PublicOutput{}, false
}

// ResolveReferencesFromState resolves references in a node's Properties using
// outputs recorded in cluster resource state.
func ResolveReferencesFromState(node *compute.Node, state *model.ClusterResourceState) error {
	return resolveReferencesFromStateWithOutputs(node, state, nil)
}

func resolveReferencesFromStateWithOutputs(node *compute.Node, state *model.ClusterResourceState, publicOutputs map[string]model.PublicOutput) error {
	if node == nil || state == nil || len(node.Properties) == 0 {
		return nil
	}
	resolved := make(map[string]map[string]string, len(state.Resources))
	bareCounts := make(map[string]int, len(state.Resources))
	for i := range state.Resources {
		rs := &state.Resources[i]
		if rs.Status != model.ResStatusActive || len(rs.Outputs) == 0 {
			continue
		}
		resolved[rs.ID.Key()] = rs.Outputs
		bareCounts[rs.ID.Name]++
	}
	for i := range state.Resources {
		rs := &state.Resources[i]
		if rs.Status != model.ResStatusActive || len(rs.Outputs) == 0 {
			continue
		}
		if bareCounts[rs.ID.Name] == 1 {
			resolved[rs.ID.Name] = rs.Outputs
		}
	}

	// Resolve public output aliases to concrete resources first. This lets a
	// service reference another service's exposed output by its public name.
	if len(publicOutputs) > 0 {
		aliases := make(map[string]map[string]string, len(publicOutputs)*2)
		for alias, out := range publicOutputs {
			outputs, ok := resolved[out.ResourceID.Key()]
			if !ok {
				continue
			}
			value, ok := outputs[out.OutputKey]
			if !ok {
				continue
			}
			name := out.OutputName
			if name == "" {
				name = out.OutputKey
			}
			parent := alias
			if i := strings.LastIndex(alias, "/"); i >= 0 {
				parent = alias[:i]
			}
			if aliases[parent] == nil {
				aliases[parent] = make(map[string]string)
			}
			aliases[parent][name] = value
			aliases[alias] = map[string]string{name: value}
		}
		return ResolveReferences(node, mergeResolvedOutputs(resolved, aliases))
	}
	return ResolveReferences(node, resolved)
}

func mergeResolvedOutputs(base, aliases map[string]map[string]string) map[string]map[string]string {
	for key, value := range aliases {
		base[key] = value
	}
	return base
}

// ResolvePropertiesFromState returns a deep copy of properties with references
// resolved from cluster resource state. The input map is not mutated.
func ResolvePropertiesFromState(properties map[string]any, owner model.ResourceID, state *model.ClusterResourceState) (map[string]any, error) {
	return ResolvePropertiesFromStateWithOutputs(properties, owner, state, nil)
}

func ResolvePropertiesFromStateWithOutputs(properties map[string]any, owner model.ResourceID, state *model.ClusterResourceState, outputs map[string]model.PublicOutput) (map[string]any, error) {
	if properties == nil {
		return nil, nil
	}
	node := &compute.Node{
		Name:       owner.Name,
		Scope:      owner.Scope,
		Properties: clonePropertyMap(properties),
	}
	if err := resolveReferencesFromStateWithOutputs(node, state, outputs); err != nil {
		return nil, err
	}
	return node.Properties, nil
}
