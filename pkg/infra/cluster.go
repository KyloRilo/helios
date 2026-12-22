package infra

import (
	"fmt"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ClusterConstruct is the top-level entry point for infrastructure composition.
// It roots all constructs under a cluster-scoped identity, associates providers,
// and generates a complete, validated resource graph. No provisioning is performed.
type ClusterConstruct struct {
	name       string
	constructs []Construct
	registry   *Registry
	names      map[string]bool
	errors     []error
}

func NewCluster(name string) *ClusterConstruct {
	return &ClusterConstruct{
		name:  name,
		names: make(map[string]bool),
	}
}

func (c *ClusterConstruct) Name() string { return c.name }

func (c *ClusterConstruct) WithProvider(p Provider) *ClusterConstruct {
	if c.registry == nil {
		c.registry = NewRegistry()
	}
	if err := c.registry.Register(p); err != nil {
		c.errors = append(c.errors, err)
	}
	return c
}

func (c *ClusterConstruct) WithRegistry(r *Registry) *ClusterConstruct {
	c.registry = r
	return c
}

func (c *ClusterConstruct) Add(constructs ...Construct) *ClusterConstruct {
	for _, construct := range constructs {
		if isNilConstruct(construct) {
			c.errors = append(c.errors, fmt.Errorf("cannot add a nil construct to cluster %q", c.name))
			continue
		}
		if c.names[construct.Name()] {
			c.errors = append(c.errors, fmt.Errorf("duplicate construct %q in cluster %q", construct.Name(), c.name))
			continue
		}
		c.names[construct.Name()] = true
		c.constructs = append(c.constructs, construct)
	}
	return c
}

func (c *ClusterConstruct) Constructs() []Construct {
	return c.constructs
}

func (c *ClusterConstruct) Registry() *Registry {
	return c.registry
}

// Synthesize flattens all constructs into a validated resource set with
// merged dependencies. Returns the complete set of nodes and any errors.
// No provisioning is performed.
func (c *ClusterConstruct) Synthesize() ([]*compute.Node, error) {
	if len(c.errors) > 0 {
		return nil, c.joinErrors()
	}

	scope := NewScope(c.name)
	var allNodes []*compute.Node

	for _, construct := range c.constructs {
		if err := ValidateConstruct(construct, scope); err != nil {
			c.errors = append(c.errors, err)
			continue
		}
		nodes, err := FlattenWithError(construct, scope)
		if err != nil {
			c.errors = append(c.errors, err)
			continue
		}
		allNodes = append(allNodes, nodes...)
	}

	if len(c.errors) > 0 {
		return nil, c.joinErrors()
	}

	// Check for name collisions across constructs at the flattened level
	seen := make(map[string]*compute.Node)
	for _, n := range allNodes {
		key := compute.ResourceKey(n)
		if existing, ok := seen[key]; ok {
			c.errors = append(c.errors, fmt.Errorf(
				"resource name collision: %q and %q both resolve to %s",
				existing.Name, n.Name, key,
			))
		}
		seen[key] = n
	}

	if len(c.errors) > 0 {
		return nil, c.joinErrors()
	}

	// Validate references and merge dependencies. Construct outputs are
	// added to the node output index so references to exposed outputs resolve.
	outputIndex := BuildOutputIndex(allNodes)
	constructOutputs := make(map[string]ConstructOutput)
	for _, construct := range c.constructs {
		for key, output := range CollectOutputs(construct, scope) {
			constructOutputs[key] = output
		}
	}
	MergeOutputIndex(outputIndex, constructOutputs)
	publicOutputs := make(map[string]model.PublicOutput)
	for key, out := range constructOutputs {
		id := model.ResourceID{Cluster: c.name, Name: out.ResourceName}
		if i := strings.LastIndex(out.ResourceName, "/"); i >= 0 {
			id.Scope = out.ResourceName[:i]
			id.Name = out.ResourceName[i+1:]
		}
		public := model.PublicOutput{ResourceID: id, OutputKey: out.OutputKey, OutputName: out.OutputName}
		alias := strings.TrimPrefix(key, c.name+"/")
		publicOutputs[alias] = public
		publicOutputs[key] = public
	}
	refErrors := ValidateReferencesWithOutputs(allNodes, outputIndex, publicOutputs)
	if len(refErrors) > 0 {
		for _, e := range refErrors {
			c.errors = append(c.errors, e)
		}
		return nil, c.joinErrors()
	}

	MergeDependencies(allNodes)

	// Validate providers if registry is set
	if c.registry != nil {
		for _, n := range allNodes {
			if err := c.registry.ValidateNode(n); err != nil {
				c.errors = append(c.errors, err)
			}
		}
		if len(c.errors) > 0 {
			return nil, c.joinErrors()
		}
	}

	return allNodes, nil
}

func (c *ClusterConstruct) joinErrors() error {
	msgs := make([]string, len(c.errors))
	for i, e := range c.errors {
		msgs[i] = e.Error()
	}
	return fmt.Errorf("cluster %q: %s", c.name, strings.Join(msgs, "; "))
}
