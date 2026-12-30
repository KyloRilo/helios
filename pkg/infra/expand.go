package infra

import (
	"fmt"
	"sort"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ProviderMetadataKey records the provider responsible for an expanded node.
// It allows expansion to preserve provider attribution across synthesis.
const ProviderMetadataKey = "_helios_provider"

// ServiceExpander converts a high-level service definition into provider-specific
// infrastructure resources. This is Core's internal expansion mechanism —
// users declare services, expanders produce the low-level resource graph.
type ServiceExpander interface {
	// Expand takes a service-level DesiredResource and returns a Construct
	// containing the provider-specific resources needed to realize that service.
	Expand(clusterName string, resource model.DesiredResource) (Construct, error)

	// Provider returns the provider name this expander handles.
	Provider() string
}

// ExpanderRegistry maps provider names to ServiceExpanders.
type ExpanderRegistry struct {
	expanders map[string]ServiceExpander
}

func NewExpanderRegistry() *ExpanderRegistry {
	return &ExpanderRegistry{expanders: make(map[string]ServiceExpander)}
}

// NewDefaultExpanderRegistry returns the built-in expanders. Provider-specific
// expanders that require configuration (e.g. AWS) are registered by the
// composition root.
func NewDefaultExpanderRegistry() *ExpanderRegistry {
	reg := NewExpanderRegistry()
	_ = reg.Register(NewDockerExpander())
	return reg
}

func (r *ExpanderRegistry) Register(e ServiceExpander) error {
	name := e.Provider()
	if _, exists := r.expanders[name]; exists {
		return fmt.Errorf("expander already registered for provider %q", name)
	}
	r.expanders[name] = e
	return nil
}

func (r *ExpanderRegistry) Get(provider string) (ServiceExpander, bool) {
	e, ok := r.expanders[provider]
	return e, ok
}

// ExpandServices takes a service-level DesiredState and returns an expanded
// DesiredState containing provider-specific infrastructure resources.
// Services whose provider has no registered expander are passed through unchanged.
func ExpandServices(state *model.DesiredState, registry *ExpanderRegistry) (*model.DesiredState, error) {
	if state == nil {
		return nil, fmt.Errorf("desired state is nil")
	}
	secrets := cloneSecretDeclarationsForExpansion(state.Secrets)
	if state.Expanded {
		clone := *state
		clone.Secrets = secrets
		clone.Resources = make([]model.DesiredResource, len(state.Resources))
		for i := range state.Resources {
			clone.Resources[i] = state.Resources[i].Clone()
		}
		return &clone, nil
	}

	cluster := NewCluster(state.ClusterName)
	var passthrough []model.DesiredResource

	for _, resource := range state.Resources {
		expander, ok := registry.Get(resource.Provider)
		if !ok {
			passthrough = append(passthrough, resource)
			continue
		}

		construct, err := expander.Expand(state.ClusterName, resource)
		if err != nil {
			return nil, fmt.Errorf("expanding service %q: %w", resource.ID.Name, err)
		}

		cluster.Add(construct)
	}

	var expandedResources []model.DesiredResource

	if len(cluster.Constructs()) > 0 {
		nodes, err := cluster.Synthesize()
		if err != nil {
			return nil, fmt.Errorf("synthesizing expanded resources: %w", err)
		}

		for _, node := range nodes {
			expandedResources = append(expandedResources, desiredResourceFromNode(state.ClusterName, node))
		}
	}

	expandedResources = append(expandedResources, passthrough...)

	// Service-level expansion should preserve the service's identity. A
	// top-level construct named after the service must not add a redundant
	// scope segment (e.g. web -> prod/web/web). Child constructs keep their
	// scopes so same-named resources in separate constructs remain distinct.
	serviceScopes := make(map[string]bool)
	for _, resource := range state.Resources {
		serviceScopes[state.ClusterName+"/"+resource.ID.Name] = true
	}
	if err := normalizeExpandedIdentities(expandedResources, serviceScopes); err != nil {
		return nil, err
	}

	sort.Slice(expandedResources, func(i, j int) bool {
		return expandedResources[i].ID.Key() < expandedResources[j].ID.Key()
	})

	outputs := collectExpandedOutputs(cluster, state.ClusterName, serviceScopes, state.Outputs)
	restoreExpandedSecretRefs(expandedResources, state.Resources)
	return &model.DesiredState{
		SchemaVersion: state.SchemaVersion,
		ClusterID:     state.ClusterID,
		ClusterName:   state.ClusterName,
		Revision:      state.Revision,
		Resources:     expandedResources,
		Secrets:       secrets,
		Outputs:       outputs,
		Expanded:      true,
	}, nil
}

func cloneSecretDeclarationsForExpansion(in []model.SecretDeclaration) []model.SecretDeclaration {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.SecretDeclaration, len(in))
	for i, decl := range in {
		out[i] = decl
		out[i].Fields = append([]string(nil), decl.Fields...)
		out[i].References = append([]model.SecretRef(nil), decl.References...)
	}
	return out
}

func cloneSecretRefMapForExpansion(in map[string]model.SecretRef) map[string]model.SecretRef {
	if in == nil {
		return nil
	}
	out := make(map[string]model.SecretRef, len(in))
	for key, ref := range in {
		out[key] = ref
	}
	return out
}

// restoreExpandedSecretRefs rebuilds service-level structured references on
// expanded provider resources by canonical identity. Provider expanders only
// carry legacy string maps, so the structured ref map must be restored from
// the originating service rather than inferred from a rendered string.
func restoreExpandedSecretRefs(expanded, sources []model.DesiredResource) {
	byName := make(map[string]model.DesiredResource, len(sources))
	byKey := make(map[string]model.DesiredResource, len(sources))
	for _, source := range sources {
		byName[source.ID.Name] = source
		byKey[source.ID.Key()] = source
	}
	for i := range expanded {
		source, ok := byKey[expanded[i].ID.Key()]
		if !ok {
			source, ok = byName[expanded[i].ID.Name]
		}
		if !ok {
			continue
		}
		if len(source.Service.SecretEnvRefs) > 0 {
			expanded[i].Service.SecretEnvRefs = cloneSecretRefMapForExpansion(source.Service.SecretEnvRefs)
		}
		if expanded[i].Service.Build != nil && source.Service.Build != nil && len(source.Service.Build.SecretArgRefs) > 0 {
			expanded[i].Service.Build.SecretArgRefs = cloneSecretRefMapForExpansion(source.Service.Build.SecretArgRefs)
		}
	}
}

func collectExpandedOutputs(cluster *ClusterConstruct, clusterName string, serviceScopes map[string]bool, inherited map[string]model.PublicOutput) map[string]model.PublicOutput {
	result := make(map[string]model.PublicOutput, len(inherited))
	for key, output := range inherited {
		result[key] = output
	}
	for _, construct := range cluster.Constructs() {
		for key, output := range CollectOutputs(construct, NewScope(clusterName)) {
			id := model.ResourceID{Cluster: clusterName, Name: output.ResourceName}
			if i := strings.LastIndex(output.ResourceName, "/"); i >= 0 {
				id.Scope = output.ResourceName[:i]
				id.Name = output.ResourceName[i+1:]
			}
			if serviceScopes[id.Scope] {
				id.Scope = ""
			}
			public := model.PublicOutput{
				ResourceID: id,
				OutputKey:  output.OutputKey,
				OutputName: output.OutputName,
			}
			alias := strings.TrimPrefix(key, clusterName+"/")
			result[alias] = public
			result[key] = public
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func desiredResourceFromNode(clusterID string, node *compute.Node) model.DesiredResource {
	r := model.DesiredResource{
		ID: model.ResourceID{
			Cluster: clusterID,
			Name:    node.Name,
			Scope:   node.Scope,
		},
		Provider:     providerForExpandedNode(node),
		ResourceType: node.ResourceType,
		DependsOn:    node.DependsOn,
		Properties:   propertiesWithoutProviderMetadata(node.Properties),
	}

	r.Service = model.ServiceSpec{
		Image:       node.Image,
		Command:     node.Cmd,
		Entrypoint:  node.Entrypoint,
		WorkingDir:  node.WorkingDir,
		User:        node.User,
		Hostname:    node.Hostname,
		Restart:     string(node.Restart),
		Replicas:    node.Replicas,
		Ports:       node.Ports,
		Volumes:     node.Volumes,
		Labels:      node.Labels,
		Expose:      node.Expose,
		Networks:    node.Networks,
		EnvFile:     node.EnvFile,
		Environment: node.Env,
	}
	if node.Context != nil {
		r.Service.Build = &model.BuildSpec{
			Context:    node.Context.Path,
			Dockerfile: node.Context.File,
			Args:       node.Context.Args,
			Target:     node.Context.Target,
		}
	}
	if healthchecks := node.AllHealthchecks(); len(healthchecks) > 0 {
		r.Service.Healthchecks = model.HealthcheckSpecsFromCompute(healthchecks)
	}
	if node.Resources != nil {
		r.Service.Resources = &model.ResourcesSpec{
			CPULimit:          node.Resources.CPULimit,
			MemoryLimit:       node.Resources.MemoryLimit,
			CPUReservation:    node.Resources.CPUReservation,
			MemoryReservation: node.Resources.MemoryReservation,
		}
	}

	return r
}

func propertiesWithoutProviderMetadata(properties map[string]any) map[string]any {
	return clonePropertyMap(properties)
}

func clonePropertyMap(properties map[string]any) map[string]any {
	if properties == nil {
		return nil
	}
	result := make(map[string]any, len(properties))
	for key, value := range properties {
		if key == ProviderMetadataKey || key == "_output_declarations" {
			continue
		}
		result[key] = clonePropertyValue(value)
	}
	return result
}

func clonePropertyValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return clonePropertyMap(v)
	case map[string]string:
		out := make(map[string]string, len(v))
		for key, item := range v {
			out[key] = item
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = clonePropertyValue(item)
		}
		return out
	case []string:
		return append([]string(nil), v...)
	case []ResourceRef:
		return append([]ResourceRef(nil), v...)
	default:
		return v
	}
}

func ExpandConstructsForService(clusterName string, resource model.DesiredResource, registry *ExpanderRegistry) (map[string]ConstructOutput, error) {
	expander, ok := registry.Get(resource.Provider)
	if !ok {
		return nil, nil
	}
	construct, err := expander.Expand(clusterName, resource)
	if err != nil {
		return nil, err
	}
	return CollectOutputs(construct, NewScope(clusterName)), nil
}

func normalizeExpandedIdentities(resources []model.DesiredResource, serviceScopes map[string]bool) error {
	keyMap := make(map[string]string, len(resources)*2)
	finalKeys := make(map[string]string, len(resources))
	nameKeys := make(map[string][]string, len(resources))
	newScopes := make([]string, len(resources))

	for i := range resources {
		oldKey := resources[i].ID.Key()
		newScope := resources[i].ID.Scope
		if newScope != "" && serviceScopes[newScope] {
			newScope = ""
		}
		newScopes[i] = newScope
		newKey := resources[i].ID.Name
		if newScope != "" {
			newKey = newScope + "/" + resources[i].ID.Name
		}
		keyMap[oldKey] = newKey
		keyMap[newKey] = newKey
		finalKeys[newKey] = newKey
		nameKeys[resources[i].ID.Name] = append(nameKeys[resources[i].ID.Name], newKey)
	}

	seen := make(map[string]bool, len(resources))
	for i := range resources {
		oldScope := resources[i].ID.Scope
		resources[i].ID.Scope = newScopes[i]

		deps := make([]string, 0, len(resources[i].DependsOn))
		seenDeps := make(map[string]bool, len(resources[i].DependsOn))
		for _, dep := range resources[i].DependsOn {
			mapped := canonicalExpandedName(dep, oldScope, newScopes[i], keyMap, finalKeys, nameKeys)
			if mapped == "" || mapped == resources[i].ID.Key() {
				continue
			}
			if !seenDeps[mapped] {
				seenDeps[mapped] = true
				deps = append(deps, mapped)
			}
		}
		resources[i].DependsOn = deps
		resources[i].Properties = normalizeRefsInProperties(resources[i].Properties, oldScope, newScopes[i], keyMap, finalKeys, nameKeys)

		key := resources[i].ID.Key()
		if seen[key] {
			return fmt.Errorf("expanded resource identity collision: %q", key)
		}
		seen[key] = true
	}
	return nil
}

func canonicalExpandedName(name, oldScope, newScope string, keyMap, finalKeys map[string]string, nameKeys map[string][]string) string {
	if name == "" {
		return ""
	}
	if mapped, ok := keyMap[name]; ok {
		return mapped
	}
	if strings.Contains(name, "/") {
		if _, ok := finalKeys[name]; ok {
			return name
		}
		return name
	}
	if oldScope != "" {
		if mapped, ok := keyMap[oldScope+"/"+name]; ok {
			return mapped
		}
	}
	candidate := name
	if newScope != "" {
		candidate = newScope + "/" + name
	}
	if _, ok := finalKeys[candidate]; ok {
		return candidate
	}
	if keys := nameKeys[name]; len(keys) == 1 {
		return keys[0]
	}
	return name
}

func trimScopePrefix(value, scope string) string {
	prefix := scope + "/"
	if strings.HasPrefix(value, prefix) {
		return strings.TrimPrefix(value, prefix)
	}
	return value
}

func normalizeRefsInProperties(properties map[string]any, oldScope, newScope string, keyMap, finalKeys map[string]string, nameKeys map[string][]string) map[string]any {
	if properties == nil {
		return nil
	}
	result := make(map[string]any, len(properties))
	for key, value := range properties {
		result[key] = normalizeRefValue(value, oldScope, newScope, keyMap, finalKeys, nameKeys)
	}
	return result
}

func normalizeRefValue(value any, oldScope, newScope string, keyMap, finalKeys map[string]string, nameKeys map[string][]string) any {
	switch v := value.(type) {
	case ResourceRef:
		v.ResourceName = canonicalExpandedName(v.ResourceName, oldScope, newScope, keyMap, finalKeys, nameKeys)
		return v
	case map[string]any:
		if ref, ok := IsResourceRef(v); ok {
			ref.ResourceName = canonicalExpandedName(ref.ResourceName, oldScope, newScope, keyMap, finalKeys, nameKeys)
			v["_ref"] = true
			v["resource_name"] = ref.ResourceName
			v["output_key"] = ref.OutputKey
			return v
		}
		for key, nested := range v {
			v[key] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys)
		}
		return v
	case []any:
		for i, nested := range v {
			v[i] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys)
		}
		return v
	case []map[string]any:
		for i, nested := range v {
			v[i] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys).(map[string]any)
		}
		return v
	case []ResourceRef:
		for i, ref := range v {
			ref.ResourceName = canonicalExpandedName(ref.ResourceName, oldScope, newScope, keyMap, finalKeys, nameKeys)
			v[i] = ref
		}
		return v
	case map[string][]any:
		for key, nested := range v {
			v[key] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys).([]any)
		}
		return v
	case map[string]map[string]any:
		for key, nested := range v {
			v[key] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys).(map[string]any)
		}
		return v
	case [2]any:
		for i, nested := range v {
			v[i] = normalizeRefValue(nested, oldScope, newScope, keyMap, finalKeys, nameKeys)
		}
		return v
	default:
		return value
	}
}

func providerForExpandedNode(node *compute.Node) string {
	if node.Properties != nil {
		if provider, ok := node.Properties[ProviderMetadataKey].(string); ok && provider != "" {
			return provider
		}
		if provider, ok := node.Properties["provider"].(string); ok && provider != "" {
			return provider
		}
	}
	switch node.ResourceType {
	case compute.ResVPC, compute.ResSubnet, compute.ResSecurityGroup, compute.ResRouteTable,
		compute.ResInstance, compute.ResEBSVolume, compute.ResNetInterface,
		compute.ResIAMRole, compute.ResIAMProfile:
		return "aws"
	default:
		return "docker"
	}
}

func svcProperties(properties map[string]any) map[string]any {
	if properties == nil {
		return nil
	}
	result := make(map[string]any, len(properties))
	for key, value := range properties {
		if key == ProviderMetadataKey || key == "_output_declarations" {
			continue
		}
		result[key] = clonePropertyValue(value)
	}
	return result
}

func mergeProviderMetadata(properties map[string]any, provider string) map[string]any {
	result := make(map[string]any, len(properties)+1)
	for key, value := range properties {
		result[key] = value
	}
	result[ProviderMetadataKey] = provider
	return result
}

// DockerExpander converts a service spec into Docker container and network resources.
type DockerExpander struct{}

func NewDockerExpander() *DockerExpander {
	return &DockerExpander{}
}

func (e *DockerExpander) Provider() string { return "docker" }

func (e *DockerExpander) Expand(clusterName string, resource model.DesiredResource) (Construct, error) {
	svc := resource.Service
	c := NewConstruct(resource.ID.Name)

	container := &compute.Node{
		Name:         resource.ID.Name,
		Image:        svc.Image,
		Cmd:          svc.Command,
		Entrypoint:   svc.Entrypoint,
		WorkingDir:   svc.WorkingDir,
		User:         svc.User,
		Hostname:     svc.Hostname,
		Restart:      compute.RestartPolicy(svc.Restart),
		Ports:        svc.Ports,
		Volumes:      svc.Volumes,
		Env:          svc.Environment,
		Labels:       svc.Labels,
		Expose:       svc.Expose,
		Networks:     svc.Networks,
		EnvFile:      svc.EnvFile,
		Replicas:     svc.Replicas,
		ResourceType: compute.ResContainer,
		Status:       compute.Ready,
		DependsOn:    resource.DependsOn,
		Properties:   mergeProviderMetadata(svcProperties(resource.Properties), "docker"),
	}

	if svc.Build != nil {
		container.Context = &compute.Context{
			Path:   svc.Build.Context,
			File:   svc.Build.Dockerfile,
			Args:   svc.Build.Args,
			Target: svc.Build.Target,
		}
	}

	if len(svc.Healthchecks) > 0 {
		container.SetHealthchecks(model.HealthcheckSpecsToCompute(svc.Healthchecks))
	}

	if svc.Resources != nil {
		container.Resources = &compute.Resources{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}
	}

	if err := c.AddResource(container); err != nil {
		return nil, err
	}

	return c, nil
}
