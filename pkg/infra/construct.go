package infra

import (
	"encoding/json"
	"fmt"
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

// Flatten recursively collects all resources from a construct tree,
// applying scoped names. Resources are sorted by name for determinism.
func Flatten(c Construct, scope *Scope) []*compute.Node {
	currentScope := scope.Child(c.Name())

	var all []*compute.Node
	for _, r := range c.Resources() {
		r.Scope = currentScope.Path()
		all = append(all, r)
	}

	for _, child := range c.Children() {
		all = append(all, Flatten(child, currentScope)...)
	}

	sort.Slice(all, func(i, j int) bool {
		return all[i].Name < all[j].Name
	})

	return all
}

// ValidateConstruct checks a construct tree for duplicate names within
// each scope level and returns errors for any conflicts.
func ValidateConstruct(c Construct, scope *Scope) error {
	currentScope := scope.Child(c.Name())
	seen := make(map[string]bool)

	for _, r := range c.Resources() {
		if seen[r.Name] {
			return fmt.Errorf("duplicate resource name %q in scope %s", r.Name, currentScope.Path())
		}
		seen[r.Name] = true
	}

	for _, child := range c.Children() {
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
	return ResourceRef{ResourceName: o.ResourceName, OutputKey: o.OutputKey}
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
	ref.Ref = p.Ref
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
