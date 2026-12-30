package model

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"unsafe"

	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/KyloRilo/helios/pkg/secret"
)

const desiredStateLegacySchemaVersion = 1
const desiredStateSchemaVersion = 2

type PublicOutput struct {
	ResourceID ResourceID `json:"resource_id"`
	OutputKey  string     `json:"output_key"`
	OutputName string     `json:"output_name,omitempty"`
}

type DesiredState struct {
	SchemaVersion int                          `json:"schema_version"`
	ClusterID     string                       `json:"cluster_id"`
	ClusterName   string                       `json:"cluster_name"`
	Revision      string                       `json:"revision"`
	Resources     []DesiredResource            `json:"resources"`
	Secrets       []SecretDeclaration          `json:"secrets,omitempty"`
	SecretRefs    map[string]ServiceSecretRefs `json:"secret_refs,omitempty"`
	Outputs       map[string]PublicOutput      `json:"outputs,omitempty"`
	Expanded      bool                         `json:"expanded,omitempty"`
}

type ResourceID struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	Scope   string `json:"scope,omitempty"`
}

func (id ResourceID) String() string {
	if id.Scope != "" {
		return id.Cluster + "/" + id.Scope + "/" + id.Name
	}
	return id.Cluster + "/" + id.Name
}

func (id ResourceID) QualifiedName() string {
	if id.Scope != "" {
		return id.Scope + "/" + id.Name
	}
	return id.Name
}

// Key returns the canonical key for this resource within a cluster.
// It is the value used by graph, state, plan, and observation lookups.
func (id ResourceID) Key() string {
	return id.QualifiedName()
}

// ResourceKeyFromNode builds the canonical key for a compute node.
func ResourceKeyFromNode(n *compute.Node) string {
	return compute.ResourceKey(n)
}

// ResolveDependencyKey resolves a dependency reference from the perspective of
// a resource. Scoped resources may reference a sibling by bare name, while
// unscoped resources continue to use bare names. Already-qualified references
// ("scope/name" or "cluster/scope/name") are preserved.
func ResolveDependencyKey(id ResourceID, dep string) string {
	return compute.ResolveDependencyKey(id.Cluster, id.Scope, dep)
}

// ResolveDependencyKeys resolves a list of dependency references.
func ResolveDependencyKeys(id ResourceID, deps []string) []string {
	return compute.ResolveDependencyKeys(id.Cluster, id.Scope, deps)
}

type DesiredResource struct {
	ID           ResourceID           `json:"id"`
	Provider     string               `json:"provider"`
	ResourceType compute.ResourceType `json:"resource_type,omitempty"`
	Service      ServiceSpec          `json:"service"`
	Properties   map[string]any       `json:"properties,omitempty"`
	DependsOn    []string             `json:"depends_on,omitempty"`
}

type ServiceSpec struct {
	Image         string               `json:"image,omitempty"`
	Build         *BuildSpec           `json:"build,omitempty"`
	Command       string               `json:"command,omitempty"`
	Entrypoint    string               `json:"entrypoint,omitempty"`
	WorkingDir    string               `json:"working_dir,omitempty"`
	User          string               `json:"user,omitempty"`
	Hostname      string               `json:"hostname,omitempty"`
	Restart       string               `json:"restart,omitempty"`
	Replicas      int                  `json:"replicas,omitempty"`
	EnvFile       string               `json:"env_file,omitempty"`
	Ports         map[string]string    `json:"ports,omitempty"`
	Volumes       map[string]string    `json:"volumes,omitempty"`
	Environment   map[string]string    `json:"environment,omitempty"`
	Labels        map[string]string    `json:"labels,omitempty"`
	Expose        []string             `json:"expose,omitempty"`
	Networks      []string             `json:"networks,omitempty"`
	Healthchecks  []HealthcheckSpec    `json:"healthchecks,omitempty"`
	Resources     *ResourcesSpec       `json:"resources,omitempty"`
	SecretEnvRefs map[string]SecretRef `json:"secret_env_refs,omitempty"`
}

type BuildSpec struct {
	Context       string               `json:"context"`
	Dockerfile    string               `json:"dockerfile"`
	Args          map[string]string    `json:"args,omitempty"`
	Target        string               `json:"target,omitempty"`
	SecretArgRefs map[string]SecretRef `json:"secret_arg_refs,omitempty"`
}

type HealthcheckSpec struct {
	Name     string `json:"name"`
	Interval string `json:"interval,omitempty"`
	Timeout  string `json:"timeout,omitempty"`

	Test   string   `json:"test,omitempty"`
	HTTP   string   `json:"http,omitempty"`
	Method string   `json:"method,omitempty"`
	TCP    string   `json:"tcp,omitempty"`
	UDP    string   `json:"udp,omitempty"`
	GRPC   string   `json:"grpc,omitempty"`
	Args   []string `json:"args,omitempty"`

	TLSSkipVerify bool `json:"tls_skip_verify,omitempty"`
	GRPCUseTLS    bool `json:"grpc_use_tls,omitempty"`

	Retries     int    `json:"retries,omitempty"`
	StartPeriod string `json:"start_period,omitempty"`

	SuccessBeforePassing   int    `json:"success_before_passing,omitempty"`
	FailuresBeforeCritical int    `json:"failures_before_critical,omitempty"`
	DeregisterAfter        string `json:"deregister_after,omitempty"`
}

type ResourcesSpec struct {
	CPULimit          string `json:"cpu_limit,omitempty"`
	MemoryLimit       string `json:"memory_limit,omitempty"`
	CPUReservation    string `json:"cpu_reservation,omitempty"`
	MemoryReservation string `json:"memory_reservation,omitempty"`
}

// NewDesiredState produces a normalized desired-state from an evaluated HCluster.
// Resources are sorted by name for deterministic ordering.
func NewDesiredState(cluster HCluster) *DesiredState {
	schemaVersion := desiredStateLegacySchemaVersion
	if len(cluster.Secrets) > 0 || hasNamedServiceRefs(cluster.Services) {
		schemaVersion = desiredStateSchemaVersion
	}
	ds := &DesiredState{
		SchemaVersion: schemaVersion,
		ClusterID:     ClusterID(cluster.Name),
		ClusterName:   cluster.Name,
		Revision:      ConfigRevision(cluster),
		Resources:     make([]DesiredResource, len(cluster.Services)),
		Secrets:       cloneSecretDeclarations(cluster.Secrets),
		SecretRefs:    cloneServiceSecretRefsMap(cluster.SecretRefs),
	}

	for i, svc := range cluster.Services {
		ds.Resources[i] = desiredResourceFromService(cluster.Name, svc)
	}

	sort.Slice(ds.Resources, func(i, j int) bool {
		return ds.Resources[i].ID.Key() < ds.Resources[j].ID.Key()
	})

	return ds
}

func effectiveProvider(provider string) string {
	if provider == "" {
		return "docker"
	}
	return provider
}

func desiredResourceFromService(clusterName string, svc HService) DesiredResource {
	r := DesiredResource{
		ID:        ResourceID{Cluster: clusterName, Name: svc.Name},
		Provider:  effectiveProvider(svc.Provider),
		DependsOn: svc.DependsOn,
		Service: ServiceSpec{
			Image:         svc.Image,
			Command:       svc.Command,
			Entrypoint:    svc.Entrypoint,
			WorkingDir:    svc.WorkingDir,
			User:          svc.User,
			Hostname:      svc.Hostname,
			Restart:       svc.Restart,
			Replicas:      svc.Replicas,
			EnvFile:       svc.EnvFile,
			Ports:         svc.Ports,
			Volumes:       svc.Volumes,
			Environment:   redactMapWithRefs(svc.Environment, svc.SecretEnvRefs),
			Labels:        svc.Labels,
			Expose:        svc.Expose,
			Networks:      svc.Networks,
			SecretEnvRefs: cloneSecretRefMap(svc.SecretEnvRefs),
		},
	}

	if svc.Build != nil {
		buildRefs := svc.SecretBuildArgRefs
		if len(buildRefs) == 0 {
			buildRefs = svc.Build.SecretBuildArgRefs
		}
		r.Service.Build = &BuildSpec{
			Context:       svc.Build.Context,
			Dockerfile:    svc.Build.Dockerfile,
			Args:          redactMapWithRefs(svc.Build.Args, buildRefs),
			Target:        svc.Build.Target,
			SecretArgRefs: cloneSecretRefMap(buildRefs),
		}
	}

	if len(svc.Healthchecks) > 0 {
		r.Service.Healthchecks = make([]HealthcheckSpec, len(svc.Healthchecks))
		for i, hc := range svc.Healthchecks {
			r.Service.Healthchecks[i] = HealthcheckSpec{
				Name:                   hc.Name,
				Interval:               hc.Interval,
				Timeout:                hc.Timeout,
				Test:                   hc.Test,
				HTTP:                   hc.HTTP,
				Method:                 hc.Method,
				TCP:                    hc.TCP,
				UDP:                    hc.UDP,
				GRPC:                   hc.GRPC,
				Args:                   hc.Args,
				TLSSkipVerify:          hc.TLSSkipVerify,
				GRPCUseTLS:             hc.GRPCUseTLS,
				Retries:                hc.Retries,
				StartPeriod:            hc.StartPeriod,
				SuccessBeforePassing:   hc.SuccessBeforePassing,
				FailuresBeforeCritical: hc.FailuresBeforeCritical,
				DeregisterAfter:        hc.DeregisterAfter,
			}
		}
	}

	if svc.Resources != nil {
		r.Service.Resources = &ResourcesSpec{
			CPULimit:          svc.Resources.CPULimit,
			MemoryLimit:       svc.Resources.MemoryLimit,
			CPUReservation:    svc.Resources.CPUReservation,
			MemoryReservation: svc.Resources.MemoryReservation,
		}
	}

	return r
}

// Clone returns a deep copy of the desired resource. Maps, slices, build
// configuration, healthchecks, and resources are copied so callers can mutate
// the clone without changing the plan or desired state.
func (r DesiredResource) Clone() DesiredResource {
	out := r
	out.DependsOn = append([]string(nil), r.DependsOn...)
	out.Properties = cloneStringAnyMap(r.Properties)
	out.Service = r.Service.Clone()
	return out
}

// Clone returns a deep copy of the service spec.
func (s ServiceSpec) Clone() ServiceSpec {
	out := s
	out.Ports = cloneStringMap(s.Ports)
	out.Volumes = cloneStringMap(s.Volumes)
	out.Environment = cloneStringMap(s.Environment)
	out.SecretEnvRefs = cloneSecretRefMap(s.SecretEnvRefs)
	out.Labels = cloneStringMap(s.Labels)
	out.Expose = append([]string(nil), s.Expose...)
	out.Networks = append([]string(nil), s.Networks...)
	if s.Build != nil {
		out.Build = s.Build.Clone()
	}
	if s.Healthchecks != nil {
		out.Healthchecks = make([]HealthcheckSpec, len(s.Healthchecks))
		copy(out.Healthchecks, s.Healthchecks)
		for i := range s.Healthchecks {
			out.Healthchecks[i].Args = append([]string(nil), s.Healthchecks[i].Args...)
		}
	}
	if s.Resources != nil {
		resources := *s.Resources
		out.Resources = &resources
	}
	return out
}

// Clone returns a deep copy of the build spec.
func (s *BuildSpec) Clone() *BuildSpec {
	if s == nil {
		return nil
	}
	out := *s
	out.Args = cloneStringMap(s.Args)
	out.SecretArgRefs = cloneSecretRefMap(s.SecretArgRefs)
	return &out
}

func cloneSecretDeclarations(in []SecretDeclaration) []SecretDeclaration {
	if len(in) == 0 {
		return nil
	}
	out := make([]SecretDeclaration, len(in))
	for i, decl := range in {
		out[i] = decl
		out[i].Fields = append([]string(nil), decl.Fields...)
		out[i].References = append([]SecretRef(nil), decl.References...)
	}
	return out
}

func cloneSecretRefMap(in map[string]SecretRef) map[string]SecretRef {
	if in == nil {
		return nil
	}
	out := make(map[string]SecretRef, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneServiceSecretRefsMap(in map[string]ServiceSecretRefs) map[string]ServiceSecretRefs {
	if in == nil {
		return nil
	}
	out := make(map[string]ServiceSecretRefs, len(in))
	for name, refs := range in {
		out[name] = ServiceSecretRefs{
			Environment: cloneSecretRefMap(refs.Environment),
			BuildArgs:   cloneSecretRefMap(refs.BuildArgs),
		}
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStringAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	if v == nil {
		return nil
	}
	return cloneReflectValue(reflect.ValueOf(v)).Interface()
}

func cloneReflectValue(value reflect.Value) reflect.Value {
	return cloneReflectValueDepth(value, 0)
}

func cloneReflectValueDepth(value reflect.Value, depth int) reflect.Value {
	if !value.IsValid() {
		return value
	}
	if depth > maxClonePropertyDepth {
		return reflect.Zero(value.Type())
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		cloned := cloneReflectValueDepth(value.Elem(), depth+1)
		out := reflect.New(value.Type()).Elem()
		out.Set(cloned)
		return out
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneReflectValueDepth(iter.Value(), depth+1))
		}
		return out
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneReflectValueDepth(value.Index(i), depth+1))
		}
		return out
	case reflect.Array:
		out := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneReflectValueDepth(value.Index(i), depth+1))
		}
		return out
	case reflect.Struct:
		out := reflect.New(value.Type()).Elem()
		source := cloneSourceValue(value)
		if source.CanInterface() {
			out.Set(source)
		}
		cloneExportedFields(out, source, depth+1)
		return out
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.New(value.Type().Elem())
		out.Elem().Set(cloneReflectValueDepth(cloneSourceValue(value.Elem()), depth+1))
		return out
	default:
		return cloneSourceValue(value)
	}
}

func cloneSourceValue(value reflect.Value) reflect.Value {
	if !value.IsValid() || value.CanInterface() {
		return value
	}
	if value.CanAddr() {
		return reflect.NewAt(value.Type(), unsafe.Pointer(value.UnsafeAddr())).Elem()
	}
	return value
}

const maxClonePropertyDepth = 100

func cloneExportedFields(dst, src reflect.Value, depth int) {
	typeInfo := dst.Type()
	for i := 0; i < dst.NumField(); i++ {
		field := typeInfo.Field(i)
		dstField := dst.Field(i)
		srcField := src.Field(i)
		if field.Anonymous {
			fieldType := field.Type
			if fieldType.Kind() == reflect.Pointer {
				if srcField.IsNil() {
					continue
				}
				cloned := cloneReflectValueDepth(srcField, depth+1)
				setCloneValue(dstField, cloned)
				continue
			}
			if fieldType.Kind() == reflect.Struct {
				cloneExportedFields(dstField, srcField, depth+1)
				continue
			}
		}
		if field.PkgPath != "" {
			continue
		}
		setCloneValue(dstField, cloneReflectValueDepth(srcField, depth+1))
	}
}

func setCloneValue(dst, src reflect.Value) {
	if !src.IsValid() {
		return
	}
	if src.Type().AssignableTo(dst.Type()) && dst.CanSet() {
		dst.Set(src)
		return
	}
	if dst.CanAddr() {
		reflect.NewAt(dst.Type(), unsafe.Pointer(dst.UnsafeAddr())).Elem().Set(src)
	}
}

// ToNode converts a desired resource into its canonical compute-node
// representation. This is the single source used by translation and revision
// hashing so planning, provider execution, and persistence agree on identity
// and definition fields.
func (r DesiredResource) ToNode() *compute.Node {
	opts := []compute.NodeOption{
		compute.WithName(r.ID.Name),
		compute.WithScope(r.ID.Scope),
		compute.WithResourceType(r.EffectiveType()),
		compute.WithCmd(r.Service.Command),
		compute.WithEntrypoint(r.Service.Entrypoint),
		compute.WithPorts(r.Service.Ports),
		compute.WithExpose(r.Service.Expose),
		compute.WithVolumes(r.Service.Volumes),
		compute.WithEnv(r.Service.Environment),
		compute.WithEnvFile(r.Service.EnvFile),
		compute.WithHostname(r.Service.Hostname),
		compute.WithWorkingDir(r.Service.WorkingDir),
		compute.WithUser(r.Service.User),
		compute.WithLabels(r.Service.Labels),
		compute.WithDependsOn(r.DependsOn),
		compute.WithRestart(compute.RestartPolicy(r.Service.Restart)),
		compute.WithReplicas(r.Service.Replicas),
		compute.WithNetworks(r.Service.Networks),
		compute.WithProperties(r.Properties),
	}
	if r.Service.Build != nil {
		opts = append(opts, compute.WithContext(&compute.Context{
			Path:   r.Service.Build.Context,
			File:   r.Service.Build.Dockerfile,
			Args:   r.Service.Build.Args,
			Target: r.Service.Build.Target,
		}))
	} else if r.Service.Image != "" {
		opts = append(opts, compute.WithImage(r.Service.Image))
	}
	if len(r.Service.Healthchecks) > 0 {
		healthchecks := make([]compute.Healthcheck, len(r.Service.Healthchecks))
		for i, hc := range r.Service.Healthchecks {
			healthchecks[i] = compute.Healthcheck{
				Name:                   hc.Name,
				Test:                   hc.Test,
				HTTP:                   hc.HTTP,
				Method:                 hc.Method,
				TCP:                    hc.TCP,
				UDP:                    hc.UDP,
				GRPC:                   hc.GRPC,
				Args:                   hc.Args,
				Interval:               hc.Interval,
				Timeout:                hc.Timeout,
				Retries:                hc.Retries,
				StartPeriod:            hc.StartPeriod,
				TLSSkipVerify:          hc.TLSSkipVerify,
				GRPCUseTLS:             hc.GRPCUseTLS,
				SuccessBeforePassing:   hc.SuccessBeforePassing,
				FailuresBeforeCritical: hc.FailuresBeforeCritical,
				DeregisterAfter:        hc.DeregisterAfter,
			}
		}
		opts = append(opts, compute.WithHealthchecks(healthchecks))
	}
	if r.Service.Resources != nil {
		opts = append(opts, compute.WithResources(&compute.Resources{
			CPULimit:          r.Service.Resources.CPULimit,
			MemoryLimit:       r.Service.Resources.MemoryLimit,
			CPUReservation:    r.Service.Resources.CPUReservation,
			MemoryReservation: r.Service.Resources.MemoryReservation,
		}))
	}
	return compute.NewNode(opts...)
}

// CanonicalNode returns a deep-copied compute node for revision hashing or
// provider execution. Mutation of the result cannot alter the desired resource.
func (r DesiredResource) CanonicalNode() *compute.Node {
	return r.Clone().ToNode()
}

// EffectiveType returns the resource type, defaulting to "container" when unset.
func (r *DesiredResource) EffectiveType() compute.ResourceType {
	if r.ResourceType == "" {
		return compute.ResContainer
	}
	return r.ResourceType
}

// ResourceMap returns resources indexed by their canonical scoped key.
func (ds *DesiredState) ResourceMap() map[string]*DesiredResource {
	m := make(map[string]*DesiredResource, len(ds.Resources))
	for i := range ds.Resources {
		m[ds.Resources[i].ID.Key()] = &ds.Resources[i]
	}
	return m
}

// DependencyMap returns the dependency graph as canonical key → []dependency-key.
func (ds *DesiredState) DependencyMap() map[string][]string {
	deps := make(map[string][]string, len(ds.Resources))
	for _, r := range ds.Resources {
		deps[r.ID.Key()] = ResolveDependencyKeys(r.ID, r.DependsOn)
	}
	return deps
}

// Lookup returns a resource by canonical key. For backward compatibility it
// also accepts a bare name when that name is unambiguous.
func (ds *DesiredState) Lookup(key string) *DesiredResource {
	for i := range ds.Resources {
		if ds.Resources[i].ID.Key() == key {
			return &ds.Resources[i]
		}
	}
	var match *DesiredResource
	for i := range ds.Resources {
		r := &ds.Resources[i]
		if r.ID.Name != key {
			continue
		}
		if match != nil {
			return nil
		}
		match = r
	}
	return match
}

// DiffTargets produces the DiffTarget slice consumed by graph.Diff,
// bridging the desired-state model to the existing plan engine.
func (ds *DesiredState) DiffTargets() []graph.DiffTarget {
	targets := make([]graph.DiffTarget, len(ds.Resources))
	for i, r := range ds.Resources {
		targets[i] = graph.DiffTarget{
			Name:       r.ID.Key(),
			Image:      r.Service.Image,
			Command:    r.Service.Command,
			Entrypoint: r.Service.Entrypoint,
			Restart:    compute.RestartPolicy(r.Service.Restart),
			Replicas:   r.Service.Replicas,
			DependsOn:  ResolveDependencyKeys(r.ID, r.DependsOn),
		}
	}
	return targets
}

// ToHCluster reconstructs the service-level cluster identity, including the
// declaration metadata and structured references that contribute to the
// desired-state revision. It never restores sensitive value material.
func (ds *DesiredState) ToHCluster() HCluster {
	cluster := HCluster{
		Name:     ds.ClusterName,
		Services: ds.ToHServices(),
		Secrets:  cloneSecretDeclarations(ds.Secrets),
	}
	refs := map[string]ServiceSecretRefs{}
	for _, svc := range cluster.Services {
		serviceRefs := ServiceSecretRefs{
			Environment: cloneSecretRefMap(svc.SecretEnvRefs),
			BuildArgs:   cloneSecretRefMap(svc.SecretBuildArgRefs),
		}
		if len(serviceRefs.Environment) > 0 || len(serviceRefs.BuildArgs) > 0 {
			refs[svc.Name] = serviceRefs
		}
	}
	if len(refs) > 0 {
		cluster.SecretRefs = refs
	}
	if len(ds.SecretRefs) > 0 {
		cluster.SecretRefs = cloneServiceSecretRefsMap(ds.SecretRefs)
	}
	return cluster
}

// ToHServices converts back to HService slice for consumption by
// code that still expects HCL-originated types (e.g. NodeFromService).
func (ds *DesiredState) ToHServices() []HService {
	svcs := make([]HService, len(ds.Resources))
	for i, r := range ds.Resources {
		svc := HService{
			Name:          r.ID.Name,
			Provider:      r.Provider,
			Image:         r.Service.Image,
			Command:       r.Service.Command,
			Entrypoint:    r.Service.Entrypoint,
			WorkingDir:    r.Service.WorkingDir,
			User:          r.Service.User,
			Hostname:      r.Service.Hostname,
			Restart:       r.Service.Restart,
			Replicas:      r.Service.Replicas,
			EnvFile:       r.Service.EnvFile,
			Ports:         cloneStringMap(r.Service.Ports),
			Volumes:       cloneStringMap(r.Service.Volumes),
			Environment:   cloneStringMap(r.Service.Environment),
			Labels:        cloneStringMap(r.Service.Labels),
			Expose:        append([]string(nil), r.Service.Expose...),
			Networks:      append([]string(nil), r.Service.Networks...),
			DependsOn:     append([]string(nil), r.DependsOn...),
			SecretEnvRefs: cloneSecretRefMap(r.Service.SecretEnvRefs),
		}

		if r.Service.Build != nil {
			svc.Build = &Build{
				Context:            r.Service.Build.Context,
				Dockerfile:         r.Service.Build.Dockerfile,
				Args:               cloneStringMap(r.Service.Build.Args),
				Target:             r.Service.Build.Target,
				SecretBuildArgRefs: cloneSecretRefMap(r.Service.Build.SecretArgRefs),
			}
			svc.SecretBuildArgRefs = cloneSecretRefMap(r.Service.Build.SecretArgRefs)
		}

		if len(r.Service.Healthchecks) > 0 {
			svc.Healthchecks = make([]Healthcheck, len(r.Service.Healthchecks))
			for j, hc := range r.Service.Healthchecks {
				svc.Healthchecks[j] = Healthcheck{
					Name:                   hc.Name,
					Interval:               hc.Interval,
					Timeout:                hc.Timeout,
					Test:                   hc.Test,
					HTTP:                   hc.HTTP,
					Method:                 hc.Method,
					TCP:                    hc.TCP,
					UDP:                    hc.UDP,
					GRPC:                   hc.GRPC,
					Args:                   hc.Args,
					TLSSkipVerify:          hc.TLSSkipVerify,
					GRPCUseTLS:             hc.GRPCUseTLS,
					Retries:                hc.Retries,
					StartPeriod:            hc.StartPeriod,
					SuccessBeforePassing:   hc.SuccessBeforePassing,
					FailuresBeforeCritical: hc.FailuresBeforeCritical,
					DeregisterAfter:        hc.DeregisterAfter,
				}
			}
		}

		if r.Service.Resources != nil {
			svc.Resources = &Resources{
				CPULimit:          r.Service.Resources.CPULimit,
				MemoryLimit:       r.Service.Resources.MemoryLimit,
				CPUReservation:    r.Service.Resources.CPUReservation,
				MemoryReservation: r.Service.Resources.MemoryReservation,
			}
		}

		svcs[i] = svc
	}
	return svcs
}

// RedactedCopy returns a deep copy whose sensitive literals are replaced
// with the redaction marker. References and non-sensitive values remain intact.
func (r DesiredResource) RedactedCopy() DesiredResource {
	out := r.Clone()
	out.Service.Environment = redactMapWithRefs(r.Service.Environment, r.Service.SecretEnvRefs)
	if out.Service.Build != nil {
		out.Service.Build.Args = redactMapWithRefs(r.Service.Build.Args, r.Service.Build.SecretArgRefs)
	}
	out.Properties = secret.RedactAnyMap(r.Properties)
	return out
}

// MarshalJSON applies the same redaction as RedactedCopy so direct JSON
// encoding cannot bypass defensive persistence.
func (r DesiredResource) MarshalJSON() ([]byte, error) {
	type alias DesiredResource
	out := r.RedactedCopy()
	return json.Marshal(alias(out))
}

// MarshalJSON applies defensive redaction to the service spec.
func (s ServiceSpec) MarshalJSON() ([]byte, error) {
	type alias ServiceSpec
	out := s.Clone()
	out.Environment = redactMapWithRefs(s.Environment, s.SecretEnvRefs)
	if out.Build != nil {
		out.Build.Args = redactMapWithRefs(s.Build.Args, s.Build.SecretArgRefs)
	}
	return json.Marshal(alias(out))
}

// Marshal returns a deterministic JSON serialization.
func (ds *DesiredState) Marshal() ([]byte, error) {
	return json.Marshal(ds)
}

// MarshalJSON validates the persistence contract before producing bytes so
// direct struct construction cannot bypass named-reference or redaction rules.
func (ds DesiredState) MarshalJSON() ([]byte, error) {
	if err := ds.validatePersistence(); err != nil {
		return nil, err
	}
	type alias DesiredState
	return json.Marshal(alias(ds))
}

// UnmarshalJSON validates the complete envelope after decoding.
func (ds *DesiredState) UnmarshalJSON(data []byte) error {
	type alias DesiredState
	if err := json.Unmarshal(data, (*alias)(ds)); err != nil {
		return err
	}
	return ds.validatePersistence()
}

// Validate checks the complete persistence contract without serializing.
// It is the shared gate used by planning and leader snapshot acceptance.
func (ds *DesiredState) Validate() error {
	return ds.validatePersistence()
}

func (ds *DesiredState) validatePersistence() error {
	if ds.SchemaVersion > desiredStateSchemaVersion {
		return fmt.Errorf("unsupported desired state schema version %d (max supported: %d)", ds.SchemaVersion, desiredStateSchemaVersion)
	}
	legacy := ds.SchemaVersion < desiredStateSchemaVersion
	named := len(ds.Secrets) > 0 || len(ds.SecretRefs) > 0 || hasNamedDesiredResources(ds.Resources)
	if named && legacy {
		return fmt.Errorf("desired state schema version %d cannot carry named secret references", ds.SchemaVersion)
	}
	if err := validateClusterSecretPersistence(ds.ToHCluster(), legacy); err != nil {
		return err
	}
	for _, resource := range ds.Resources {
		if err := validateSecretProperties(resource.Properties, legacy); err != nil {
			return fmt.Errorf("resource %s: %w", resource.ID.Key(), err)
		}
	}
	if !legacy && !ds.Expanded {
		expected := ConfigRevision(ds.ToHCluster())
		if ds.Revision != expected {
			return fmt.Errorf("desired state revision mismatch: contents hash to %q, not %q", expected, ds.Revision)
		}
	}
	return nil
}

// UnmarshalDesiredState restores a DesiredState from JSON.
// Returns an error if the schema version is newer than supported.
func UnmarshalDesiredState(data []byte) (*DesiredState, error) {
	ds := &DesiredState{}
	if err := json.Unmarshal(data, ds); err != nil {
		return nil, err
	}
	return ds, nil
}
