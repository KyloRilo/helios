package infra

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

// Construct is a composable unit that produces resource definitions.
// Constructs are provider-agnostic — they produce compute.Node values
// with ResourceType and Properties; providers translate these into
// real API calls.
type Construct interface {
	// Name returns the construct's identifier within its parent scope.
	Name() string

	// Resources returns the resource definitions this construct directly owns.
	Resources() []*compute.Node

	// Children returns nested child constructs.
	Children() []Construct
}

// isNilConstruct reports whether c is nil or holds a typed nil pointer. A
// Construct interface can be non-nil while its dynamic value is nil.
func isNilConstruct(c Construct) bool {
	if c == nil {
		return true
	}
	value := reflect.ValueOf(c)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// Scope represents a hierarchical position in the construct tree.
// Used to generate scoped ResourceIDs (e.g., "production/network/public-a").
type Scope struct {
	Parent *Scope
	Name   string
}

func NewScope(name string) *Scope {
	return &Scope{Name: name}
}

func (s *Scope) Child(name string) *Scope {
	return &Scope{Parent: s, Name: name}
}

func (s *Scope) Path() string {
	if s.Parent == nil {
		return s.Name
	}
	return s.Parent.Path() + "/" + s.Name
}

// Flatten recursively collects cloned resources from a construct tree,
// applying scoped names without mutating the construct's shared nodes.
// Resources are sorted by canonical key for determinism. Invalid trees are
// reported through FlattenWithError; Flatten returns nil for those trees.
func Flatten(c Construct, scope *Scope) []*compute.Node {
	nodes, _ := FlattenWithError(c, scope)
	return nodes
}

// FlattenWithError is the error-returning form of Flatten.
func FlattenWithError(c Construct, scope *Scope) ([]*compute.Node, error) {
	if isNilConstruct(c) {
		return nil, fmt.Errorf("cannot flatten a nil construct")
	}
	if scope == nil {
		return nil, fmt.Errorf("cannot flatten construct %q with a nil scope", c.Name())
	}
	currentScope := scope.Child(c.Name())

	var all []*compute.Node
	for _, r := range c.Resources() {
		if r == nil {
			return nil, fmt.Errorf("construct %q contains a nil resource", c.Name())
		}
		clone, err := cloneNodeWithError(r)
		if err != nil {
			return nil, fmt.Errorf("cannot clone resource %q in construct %q: %w", r.Name, c.Name(), err)
		}
		clone.Scope = currentScope.Path()
		all = append(all, clone)
	}

	for _, child := range c.Children() {
		if isNilConstruct(child) {
			return nil, fmt.Errorf("construct %q contains a nil child", c.Name())
		}
		children, err := FlattenWithError(child, currentScope)
		if err != nil {
			return nil, err
		}
		all = append(all, children...)
	}

	sort.Slice(all, func(i, j int) bool {
		return compute.ResourceKey(all[i]) < compute.ResourceKey(all[j])
	})

	return all, nil
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func cloneNode(node *compute.Node) *compute.Node {
	clone, _ := cloneNodeWithMode(node, true)
	return clone
}

func cloneNodeWithError(node *compute.Node) (*compute.Node, error) {
	return cloneNodeWithMode(node, true)
}

func cloneNodeWithMode(node *compute.Node, strict bool) (*compute.Node, error) {
	clone := *node
	clone.Tags = append([]string(nil), node.Tags...)
	clone.Networks = append([]string(nil), node.Networks...)
	clone.Expose = append([]string(nil), node.Expose...)
	clone.DependsOn = append([]string(nil), node.DependsOn...)
	clone.Env = cloneStringMap(node.Env)
	clone.Volumes = cloneStringMap(node.Volumes)
	clone.Labels = cloneStringMap(node.Labels)
	if node.Ports != nil {
		clone.Ports = make(compute.Ports, len(node.Ports))
		for key, value := range node.Ports {
			clone.Ports[key] = value
		}
	}
	if node.Context != nil {
		contextCopy := *node.Context
		contextCopy.Args = cloneStringMap(node.Context.Args)
		clone.Context = &contextCopy
	}
	if node.Healthchecks != nil {
		clone.Healthchecks = make([]compute.Healthcheck, len(node.Healthchecks))
		for i, healthcheck := range node.Healthchecks {
			clone.Healthchecks[i] = healthcheck
			clone.Healthchecks[i].Args = append([]string(nil), healthcheck.Args...)
		}
	}
	if node.Healthcheck != nil {
		healthcheck := *node.Healthcheck
		healthcheck.Args = append([]string(nil), node.Healthcheck.Args...)
		clone.Healthcheck = &healthcheck
	}
	if node.Resources != nil {
		resources := *node.Resources
		clone.Resources = &resources
	}
	properties, err := clonePropertyValueMapMode(node.Properties, strict)
	if err != nil {
		return nil, fmt.Errorf("cannot clone resource %q properties: %w", node.Name, err)
	}
	clone.Properties = properties
	clone.Outputs = cloneStringMap(node.Outputs)
	return &clone, nil
}

func clonePropertyValueMap(values map[string]any) map[string]any {
	out, _ := clonePropertyValueMapMode(values, false)
	return out
}

func clonePropertyValueMapWithError(values map[string]any) (map[string]any, error) {
	return clonePropertyValueMapMode(values, true)
}

func clonePropertyValueMapMode(values map[string]any, strict bool) (map[string]any, error) {
	if values == nil {
		return nil, nil
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		cloned, err := cloneNodePropertyValueMode(value, key, strict)
		if err != nil {
			return nil, err
		}
		out[key] = cloned
	}
	return out, nil
}

func cloneNodePropertyValue(value any) any {
	cloned, err := cloneNodePropertyValueMode(value, "", false)
	if err != nil {
		return value
	}
	return cloned
}

func cloneNodePropertyValueStrict(value any, path string) (any, error) {
	return cloneNodePropertyValueMode(value, path, true)
}

func cloneNodePropertyValueMode(value any, path string, strict bool) (any, error) {
	if value == nil {
		return nil, nil
	}
	cloned, err := cloneReflectedProperty(reflect.ValueOf(value), path, strict)
	if err != nil {
		return nil, err
	}
	if !cloned.IsValid() {
		return nil, nil
	}
	return cloned.Interface(), nil
}

var (
	resourceRefType       = reflect.TypeOf(ResourceRef{})
	outputDeclarationType = reflect.TypeOf(OutputDeclaration{})
)

func cloneReflectedProperty(value reflect.Value, path string, strict bool) (reflect.Value, error) {
	if !value.IsValid() {
		return value, nil
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		cloned, err := cloneReflectedProperty(value.Elem(), path, strict)
		if err != nil {
			return reflect.Value{}, err
		}
		out := reflect.New(value.Type()).Elem()
		if cloned.IsValid() {
			out.Set(cloned)
		}
		return out, nil

	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		cloned, err := cloneReflectedProperty(value.Elem(), path, strict)
		if err != nil {
			return reflect.Value{}, err
		}
		out := reflect.New(value.Type().Elem())
		out.Elem().Set(cloned)
		return out, nil

	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		out := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			key := iter.Key()
			childPath := fmt.Sprintf("%s.%v", path, key.Interface())
			cloned, err := cloneReflectedProperty(iter.Value(), childPath, strict)
			if err != nil {
				return reflect.Value{}, err
			}
			if !cloned.IsValid() {
				cloned = reflect.Zero(value.Type().Elem())
			}
			out.SetMapIndex(key, cloned)
		}
		return out, nil

	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		out := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			cloned, err := cloneReflectedProperty(value.Index(i), fmt.Sprintf("%s[%d]", path, i), strict)
			if err != nil {
				return reflect.Value{}, err
			}
			if !cloned.IsValid() {
				cloned = reflect.Zero(value.Type().Elem())
			}
			out.Index(i).Set(cloned)
		}
		return out, nil

	case reflect.Array:
		out := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			cloned, err := cloneReflectedProperty(value.Index(i), fmt.Sprintf("%s[%d]", path, i), strict)
			if err != nil {
				return reflect.Value{}, err
			}
			if !cloned.IsValid() {
				cloned = reflect.Zero(value.Type().Elem())
			}
			out.Index(i).Set(cloned)
		}
		return out, nil

	case reflect.Struct:
		switch value.Type() {
		case resourceRefType, outputDeclarationType:
			return value, nil
		}
		if structFieldsExported(value.Type()) {
			out := reflect.New(value.Type()).Elem()
			out.Set(value)
			for i := 0; i < value.NumField(); i++ {
				cloned, err := cloneReflectedProperty(value.Field(i), fmt.Sprintf("%s.%s", path, value.Type().Field(i).Name), strict)
				if err != nil {
					return reflect.Value{}, err
				}
				if !cloned.IsValid() {
					cloned = reflect.Zero(value.Type().Field(i).Type)
				}
				out.Field(i).Set(cloned)
			}
			return out, nil
		}
		if strict {
			return reflect.Value{}, unsupportedPropertyError(path, value.Type())
		}
		return value, nil

	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.String:
		return value, nil

	default:
		if strict {
			return reflect.Value{}, unsupportedPropertyError(path, value.Type())
		}
		return value, nil
	}
}

func structFieldsExported(t reflect.Type) bool {
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).PkgPath != "" {
			return false
		}
	}
	return true
}

func unsupportedPropertyError(path string, t reflect.Type) error {
	if path == "" {
		path = "<root>"
	}
	return fmt.Errorf("unsupported property type %s at %s", t, path)
}

// ValidateConstruct checks a construct tree for duplicate names within
// each scope level and returns errors for any conflicts.
func ValidateConstruct(c Construct, scope *Scope) error {
	if isNilConstruct(c) {
		return fmt.Errorf("cannot validate a nil construct")
	}
	if scope == nil {
		return fmt.Errorf("cannot validate construct %q with a nil scope", c.Name())
	}
	currentScope := scope.Child(c.Name())
	seen := make(map[string]bool)

	for _, r := range c.Resources() {
		if r == nil {
			return fmt.Errorf("construct %q contains a nil resource", c.Name())
		}
		if seen[r.Name] {
			return fmt.Errorf("duplicate resource name %q in scope %s", r.Name, currentScope.Path())
		}
		seen[r.Name] = true
	}

	for _, child := range c.Children() {
		if isNilConstruct(child) {
			return fmt.Errorf("construct %q contains a nil child", c.Name())
		}
		if seen[child.Name()] {
			return fmt.Errorf("duplicate construct name %q in scope %s", child.Name(), currentScope.Path())
		}
		seen[child.Name()] = true
		if err := ValidateConstruct(child, currentScope); err != nil {
			return err
		}
	}

	return nil
}

// BaseConstruct is the concrete, mutable implementation of Construct.
// Custom constructs embed this to get standard resource/child registration,
// duplicate detection, and recursive flattening. Composition is pure data
// manipulation — no provider operations are performed.
type BaseConstruct struct {
	name         string
	resources    []*compute.Node
	children     []Construct
	names        map[string]bool
	outputs      []ConstructOutput
	autoDeclared map[string]bool
}

func NewConstruct(name string) *BaseConstruct {
	return &BaseConstruct{
		name:         name,
		names:        make(map[string]bool),
		autoDeclared: make(map[string]bool),
	}
}

func (c *BaseConstruct) Name() string               { return c.name }
func (c *BaseConstruct) Resources() []*compute.Node { return c.resources }
func (c *BaseConstruct) Children() []Construct      { return c.children }

// AddResource registers a resource definition. Returns an error if the name
// collides with an existing resource or child construct in this scope.
func (c *BaseConstruct) AddResource(node *compute.Node) error {
	if node == nil {
		return fmt.Errorf("cannot add a nil resource to construct %q", c.name)
	}
	if c.names[node.Name] {
		return fmt.Errorf("duplicate name %q in construct %q", node.Name, c.name)
	}
	c.names[node.Name] = true
	c.resources = append(c.resources, node)
	return nil
}

// AddChild registers a child construct. Returns an error if the name
// collides with an existing resource or child construct in this scope.
func (c *BaseConstruct) AddChild(child Construct) error {
	if isNilConstruct(child) {
		return fmt.Errorf("cannot add a nil child to construct %q", c.name)
	}
	if c.names[child.Name()] {
		return fmt.Errorf("duplicate name %q in construct %q", child.Name(), c.name)
	}
	c.names[child.Name()] = true
	c.children = append(c.children, child)
	return nil
}

// OutputExposer is an optional interface for constructs that expose selected
// internal outputs. Consumers see only declared outputs — internal resource
// details remain encapsulated.
type OutputExposer interface {
	DeclaredOutputs() []ConstructOutput
}

// ConstructOutput maps a public output name to an internal resource's output key.
// The ResourceName is relative to this construct's scope.
type ConstructOutput struct {
	OutputName   string `json:"output_name"`
	ResourceName string `json:"resource_name"`
	OutputKey    string `json:"output_key"`
}

func (o ConstructOutput) Ref() ResourceRef {
	return ResourceRef{ResourceName: o.ResourceName, OutputKey: o.OutputKey, Ref: true}
}

// ExposeOutput declares a public output that maps to an internal resource's output.
func (c *BaseConstruct) ExposeOutput(outputName, resourceName, outputKey string) error {
	var resource *compute.Node
	for _, candidate := range c.resources {
		if candidate.Name == resourceName {
			resource = candidate
			break
		}
	}
	if resource == nil {
		return fmt.Errorf("cannot expose output from unknown resource %q in construct %q", resourceName, c.name)
	}
	for _, o := range c.outputs {
		if o.OutputName == outputName {
			return fmt.Errorf("duplicate output name %q in construct %q", outputName, c.name)
		}
	}
	if resource.Properties == nil {
		resource.Properties = make(map[string]any)
	}
	decls := GetOutputDeclarations(resource)
	found := false
	for _, decl := range decls {
		if decl.Name == outputKey {
			found = true
			break
		}
	}
	if !found {
		_, explicit := resource.Properties["_output_declarations"]
		auto := explicit && c.autoDeclared[resourceName]
		if explicit && !auto {
			return fmt.Errorf("resource %q does not declare output %q", resourceName, outputKey)
		}
		// ExposeOutput is both the authoring convenience and the declaration
		// boundary. Appending here preserves multiple outputs on one resource.
		resource.Properties["_output_declarations"] = append(decls, OutputDeclaration{Name: outputKey})
		c.autoDeclared[resourceName] = true
	}
	c.outputs = append(c.outputs, ConstructOutput{
		OutputName:   outputName,
		ResourceName: resourceName,
		OutputKey:    outputKey,
	})
	return nil
}

// DeclaredOutputs returns the construct's public output declarations.
func (c *BaseConstruct) DeclaredOutputs() []ConstructOutput {
	return c.outputs
}

// CollectOutputs recursively discovers all declared outputs from a construct tree,
// qualifying resource names with their scope path. Returns a map of
// "scope/outputName" → ConstructOutput with fully qualified ResourceName.
func CollectOutputs(c Construct, scope *Scope) map[string]ConstructOutput {
	if isNilConstruct(c) || scope == nil {
		return nil
	}
	currentScope := scope.Child(c.Name())
	result := make(map[string]ConstructOutput)

	if exposer, ok := c.(OutputExposer); ok {
		for _, o := range exposer.DeclaredOutputs() {
			qualifiedKey := currentScope.Path() + "/" + o.OutputName
			result[qualifiedKey] = ConstructOutput{
				OutputName:   o.OutputName,
				ResourceName: currentScope.Path() + "/" + o.ResourceName,
				OutputKey:    o.OutputKey,
			}
		}
	}

	for _, child := range c.Children() {
		if child == nil {
			continue
		}
		for k, v := range CollectOutputs(child, currentScope) {
			result[k] = v
		}
	}

	return result
}

// ResourceRef represents a reference to an output of another resource.
// When used in a resource's Properties, it establishes an implicit dependency
// and resolves to the referenced resource's output value during execution.
type ResourceRef struct {
	ResourceName string `json:"resource_name"`
	OutputKey    string `json:"output_key"`
	Ref          bool   `json:"_ref"`
}

func (ref ResourceRef) String() string {
	return fmt.Sprintf("${%s.%s}", ref.ResourceName, ref.OutputKey)
}

func (ref ResourceRef) MarshalJSON() ([]byte, error) {
	type plain struct {
		Ref          bool   `json:"_ref"`
		ResourceName string `json:"resource_name"`
		OutputKey    string `json:"output_key"`
	}
	return json.Marshal(plain{Ref: true, ResourceName: ref.ResourceName, OutputKey: ref.OutputKey})
}

func (ref *ResourceRef) UnmarshalJSON(data []byte) error {
	type plain struct {
		Ref          bool   `json:"_ref"`
		ResourceName string `json:"resource_name"`
		OutputKey    string `json:"output_key"`
	}
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	ref.ResourceName = p.ResourceName
	ref.OutputKey = p.OutputKey
	ref.Ref = true
	return nil
}

// IsResourceRef checks if a deserialized map[string]any value represents a ResourceRef.
func IsResourceRef(v any) (ResourceRef, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return ResourceRef{}, false
	}
	isRef, _ := m["_ref"].(bool)
	if !isRef {
		return ResourceRef{}, false
	}
	name, _ := m["resource_name"].(string)
	key, _ := m["output_key"].(string)
	if name == "" || key == "" {
		return ResourceRef{}, false
	}
	return ResourceRef{ResourceName: name, OutputKey: key, Ref: true}, true
}
