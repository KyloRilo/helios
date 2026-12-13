package infra

import (
	"fmt"
	"strings"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ConstructBuilder provides a fluent API for composing constructs.
// Errors are collected during chaining and surfaced at Build() time,
// allowing the full chain to be written without intermediate error checks.
// No provider operations are performed — this is pure configuration.
type ConstructBuilder struct {
	base   *BaseConstruct
	errors []error
}

func Build(name string) *ConstructBuilder {
	return &ConstructBuilder{base: NewConstruct(name)}
}

func (b *ConstructBuilder) Resource(node *compute.Node) *ConstructBuilder {
	if err := b.base.AddResource(node); err != nil {
		b.errors = append(b.errors, err)
	}
	return b
}

func (b *ConstructBuilder) Child(child Construct) *ConstructBuilder {
	if err := b.base.AddChild(child); err != nil {
		b.errors = append(b.errors, err)
	}
	return b
}

func (b *ConstructBuilder) Container(cfg ContainerConfig) *ConstructBuilder {
	if err := cfg.Validate(); err != nil {
		b.errors = append(b.errors, err)
		return b
	}
	return b.Resource(cfg.ToNode())
}

func (b *ConstructBuilder) InfraResource(cfg InfraResourceConfig) *ConstructBuilder {
	if err := cfg.Validate(); err != nil {
		b.errors = append(b.errors, err)
		return b
	}
	return b.Resource(cfg.ToNode())
}

// Output declares a public output that maps to an internal resource's output key.
func (b *ConstructBuilder) Output(outputName, resourceName, outputKey string) *ConstructBuilder {
	if err := b.base.ExposeOutput(outputName, resourceName, outputKey); err != nil {
		b.errors = append(b.errors, err)
	}
	return b
}

// Validate checks all collected errors and runs structural validation.
func (b *ConstructBuilder) Validate() error {
	if err := ValidateConstruct(b.base, NewScope("_validate")); err != nil {
		b.errors = append(b.errors, err)
	}
	if len(b.errors) == 0 {
		return nil
	}
	msgs := make([]string, len(b.errors))
	for i, e := range b.errors {
		msgs[i] = e.Error()
	}
	return fmt.Errorf("construct %q has %d error(s): %s", b.base.name, len(b.errors), strings.Join(msgs, "; "))
}

// Build validates and returns the construct, or an error if validation fails.
func (b *ConstructBuilder) Build() (Construct, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return b.base, nil
}

// MustBuild is like Build but panics on error. Intended for static
// definitions in tests and examples.
func (b *ConstructBuilder) MustBuild() Construct {
	c, err := b.Build()
	if err != nil {
		panic(err)
	}
	return c
}

// ContainerConfig is typed configuration for container resources.
type ContainerConfig struct {
	Name       string
	Image      string
	Build      *compute.Context
	Command    string
	Entrypoint string
	Ports      compute.Ports
	Env        map[string]string
	Volumes    map[string]string
	Networks   []string
	DependsOn  []string
	Restart    compute.RestartPolicy
	Replicas   int
	Labels     map[string]string
}

func (c ContainerConfig) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("container config: name is required")
	}
	if c.Image == "" && c.Build == nil {
		return fmt.Errorf("container %q: image or build context is required", c.Name)
	}
	if c.Image != "" && c.Build != nil {
		return fmt.Errorf("container %q: image and build are mutually exclusive", c.Name)
	}
	return nil
}

func (c ContainerConfig) ToNode() *compute.Node {
	opts := []compute.NodeOption{
		compute.WithName(c.Name),
		compute.WithResourceType(compute.ResContainer),
	}
	if c.Image != "" {
		opts = append(opts, compute.WithImage(c.Image))
	}
	if c.Build != nil {
		opts = append(opts, compute.WithContext(c.Build))
	}
	if c.Command != "" {
		opts = append(opts, compute.WithCmd(c.Command))
	}
	if c.Entrypoint != "" {
		opts = append(opts, compute.WithEntrypoint(c.Entrypoint))
	}
	if c.Ports != nil {
		opts = append(opts, compute.WithPorts(c.Ports))
	}
	if c.Env != nil {
		opts = append(opts, compute.WithEnv(c.Env))
	}
	if c.Volumes != nil {
		opts = append(opts, compute.WithVolumes(c.Volumes))
	}
	if len(c.Networks) > 0 {
		opts = append(opts, compute.WithNetworks(c.Networks))
	}
	if len(c.DependsOn) > 0 {
		opts = append(opts, compute.WithDependsOn(c.DependsOn))
	}
	if c.Restart != "" {
		opts = append(opts, compute.WithRestart(c.Restart))
	}
	if c.Replicas > 0 {
		opts = append(opts, compute.WithReplicas(c.Replicas))
	}
	if c.Labels != nil {
		opts = append(opts, compute.WithLabels(c.Labels))
	}
	return compute.NewNode(opts...)
}

// InfraResourceConfig is typed configuration for non-container infrastructure
// resources (VPCs, subnets, security groups, instances, etc.).
type InfraResourceConfig struct {
	Name         string
	Type         compute.ResourceType
	Properties   map[string]any
	DependsOn    []string
	Image        string // for instances
	Labels       map[string]string
}

// DefaultType is ResVPC if unset.
func (c InfraResourceConfig) effectiveType() compute.ResourceType {
	if c.Type == "" {
		return compute.ResVPC
	}
	return c.Type
}

func (c InfraResourceConfig) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("infra resource config: name is required")
	}
	if c.Type == "" {
		return fmt.Errorf("infra resource %q: type is required", c.Name)
	}
	return nil
}

func (c InfraResourceConfig) ToNode() *compute.Node {
	opts := []compute.NodeOption{
		compute.WithName(c.Name),
		compute.WithResourceType(c.effectiveType()),
	}
	if c.Properties != nil {
		opts = append(opts, compute.WithProperties(c.Properties))
	}
	if len(c.DependsOn) > 0 {
		opts = append(opts, compute.WithDependsOn(c.DependsOn))
	}
	if c.Image != "" {
		opts = append(opts, compute.WithImage(c.Image))
	}
	if c.Labels != nil {
		opts = append(opts, compute.WithLabels(c.Labels))
	}
	return compute.NewNode(opts...)
}
