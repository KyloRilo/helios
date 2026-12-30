package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/google/uuid"
)

var heliosNamespace = uuid.MustParse("a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")

// ClusterID returns a deterministic UUID v5 for a cluster name.
func ClusterID(clusterName string) string {
	return uuid.NewSHA1(heliosNamespace, []byte(clusterName)).String()
}

// ConfigRevision computes a SHA-256 content hash of a normalized HCluster.
// Equivalent configurations produce the same hash regardless of map iteration
// order or service declaration order.
func ConfigRevision(cluster HCluster) string {
	norm := normalizeCluster(cluster)
	data, _ := json.Marshal(norm)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("sha256:%x", sum)
}

type normalizedCluster struct {
	Name     string              `json:"name"`
	Services []normalizedService `json:"services"`
	Secrets  []normalizedSecret  `json:"secrets,omitempty"`
}

type normalizedSecret struct {
	Namespace       string   `json:"namespace"`
	Name            string   `json:"name"`
	Instance        string   `json:"instance,omitempty"`
	InstanceIsIndex bool     `json:"instance_is_index,omitempty"`
	Fields          []string `json:"fields"`
	HasValue        bool     `json:"has_value"`
	References      []string `json:"references,omitempty"`
}

type normalizedSecretRef struct {
	Key             string `json:"key"`
	Identity        string `json:"identity"`
	ReferenceType   string `json:"reference_type"`
	InstanceIsIndex bool   `json:"instance_is_index"`
}

type normalizedResourceSecretRef struct {
	Sink            string `json:"sink"`
	Key             string `json:"key"`
	Identity        string `json:"identity"`
	ReferenceType   string `json:"reference_type"`
	InstanceIsIndex bool   `json:"instance_is_index"`
}

type normalizedService struct {
	Name         string                `json:"name"`
	Provider     string                `json:"provider,omitempty"`
	Image        string                `json:"image,omitempty"`
	Build        *normalizedBuild      `json:"build,omitempty"`
	Command      string                `json:"command,omitempty"`
	Entrypoint   string                `json:"entrypoint,omitempty"`
	WorkingDir   string                `json:"working_dir,omitempty"`
	User         string                `json:"user,omitempty"`
	Hostname     string                `json:"hostname,omitempty"`
	Restart      string                `json:"restart,omitempty"`
	Replicas     int                   `json:"replicas,omitempty"`
	EnvFile      string                `json:"env_file,omitempty"`
	Ports        [][2]string           `json:"ports,omitempty"`
	Volumes      [][2]string           `json:"volumes,omitempty"`
	Environment  [][2]string           `json:"environment,omitempty"`
	Labels       [][2]string           `json:"labels,omitempty"`
	Expose       []string              `json:"expose,omitempty"`
	Networks     []string              `json:"networks,omitempty"`
	DependsOn    []string              `json:"depends_on,omitempty"`
	Healthchecks []normalizedHC        `json:"healthchecks,omitempty"`
	Resources    *normalizedRes        `json:"resources,omitempty"`
	SecretEnv    []normalizedSecretRef `json:"secret_environment,omitempty"`
	SecretArgs   []normalizedSecretRef `json:"secret_build_args,omitempty"`
}

type normalizedBuild struct {
	Context    string      `json:"context"`
	Dockerfile string      `json:"dockerfile"`
	Args       [][2]string `json:"args,omitempty"`
	Target     string      `json:"target,omitempty"`
}

type normalizedHC struct {
	Name                   string   `json:"name"`
	Interval               string   `json:"interval,omitempty"`
	Timeout                string   `json:"timeout,omitempty"`
	Test                   string   `json:"test,omitempty"`
	HTTP                   string   `json:"http,omitempty"`
	Method                 string   `json:"method,omitempty"`
	TCP                    string   `json:"tcp,omitempty"`
	UDP                    string   `json:"udp,omitempty"`
	GRPC                   string   `json:"grpc,omitempty"`
	Args                   []string `json:"args,omitempty"`
	TLSSkipVerify          bool     `json:"tls_skip_verify,omitempty"`
	GRPCUseTLS             bool     `json:"grpc_use_tls,omitempty"`
	Retries                int      `json:"retries,omitempty"`
	StartPeriod            string   `json:"start_period,omitempty"`
	SuccessBeforePassing   int      `json:"success_before_passing,omitempty"`
	FailuresBeforeCritical int      `json:"failures_before_critical,omitempty"`
	DeregisterAfter        string   `json:"deregister_after,omitempty"`
}

type normalizedRes struct {
	CPULimit          string `json:"cpu_limit,omitempty"`
	MemoryLimit       string `json:"memory_limit,omitempty"`
	CPUReservation    string `json:"cpu_reservation,omitempty"`
	MemoryReservation string `json:"memory_reservation,omitempty"`
}

func normalizeCluster(c HCluster) normalizedCluster {
	svcs := make([]normalizedService, len(c.Services))
	for i, s := range c.Services {
		svcs[i] = normalizeService(s)
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].Name < svcs[j].Name })
	return normalizedCluster{
		Name:     c.Name,
		Services: svcs,
		Secrets:  normalizedSecrets(c.Secrets),
	}
}

// normalizedSecrets captures declaration identity and field-set metadata only.
// Sensitive values are deliberately not part of the normalized revision.
func normalizedSecrets(secrets []SecretDeclaration) []normalizedSecret {
	if len(secrets) == 0 {
		return nil
	}
	out := make([]normalizedSecret, 0, len(secrets))
	for _, decl := range secrets {
		fields := append([]string(nil), decl.Fields...)
		sort.Strings(fields)
		name := decl.Name
		if decl.Ref.Name != "" {
			name = decl.Ref.Name
		}
		references := make([]string, 0, len(decl.References))
		for _, ref := range decl.References {
			references = append(references, canonicalSecretRefIdentity(ref))
		}
		sort.Strings(references)
		instance := decl.Instance
		if instance == "" {
			instance = "default"
		}
		out = append(out, normalizedSecret{
			Namespace:       decl.Namespace,
			Name:            name,
			Instance:        instance,
			InstanceIsIndex: decl.Ref.InstanceIsIndex,
			Fields:          fields,
			HasValue:        decl.HasValue,
			References:      references,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Instance < out[j].Instance
	})
	return out
}

func normalizedSecretRefs(refs map[string]SecretRef) []normalizedSecretRef {
	if len(refs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(refs))
	for key := range refs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]normalizedSecretRef, 0, len(keys))
	for _, key := range keys {
		ref := refs[key]
		out = append(out, normalizedSecretRef{
			Key:             key,
			Identity:        canonicalSecretRefIdentity(ref),
			ReferenceType:   "named",
			InstanceIsIndex: ref.InstanceIsIndex,
		})
	}
	return out
}

func canonicalSecretRefIdentity(ref SecretRef) string {
	instance := ref.Instance
	if instance == "" {
		instance = "default"
	}
	indexMode := "key"
	if ref.InstanceIsIndex {
		indexMode = "index"
	}
	return ref.Namespace + "/" + ref.Name + "/" + instance + "/" + indexMode + "/" + ref.Field
}

func normalizeService(s HService) normalizedService {
	ns := normalizedService{
		Name:        s.Name,
		Provider:    hashProvider(s.Provider),
		Image:       s.Image,
		Command:     s.Command,
		Entrypoint:  s.Entrypoint,
		WorkingDir:  s.WorkingDir,
		User:        s.User,
		Hostname:    s.Hostname,
		Restart:     s.Restart,
		Replicas:    s.Replicas,
		EnvFile:     s.EnvFile,
		Ports:       sortedMap(s.Ports),
		Volumes:     sortedMap(s.Volumes),
		Environment: sortedMap(secret.RedactMap(s.Environment)),
		Labels:      sortedMap(s.Labels),
		Expose:      sortedStrings(s.Expose),
		Networks:    sortedStrings(s.Networks),
		DependsOn:   sortedStrings(s.DependsOn),
		SecretEnv:   normalizedSecretRefs(s.SecretEnvRefs),
	}

	if s.Build != nil {
		ns.Build = &normalizedBuild{
			Context:    s.Build.Context,
			Dockerfile: s.Build.Dockerfile,
			Args:       sortedMap(secret.RedactMap(s.Build.Args)),
			Target:     s.Build.Target,
		}
		mergedBuildRefs := make(map[string]SecretRef, len(s.SecretBuildArgRefs)+len(s.Build.SecretBuildArgRefs))
		for key, ref := range s.SecretBuildArgRefs {
			mergedBuildRefs[key] = ref
		}
		for key, ref := range s.Build.SecretBuildArgRefs {
			mergedBuildRefs[key] = ref
		}
		ns.SecretArgs = normalizedSecretRefs(mergedBuildRefs)
	}

	if len(s.Healthchecks) > 0 {
		healthchecks := make([]compute.Healthcheck, len(s.Healthchecks))
		for i, hc := range s.Healthchecks {
			healthchecks[i] = hc.ToCompute()
		}
		ns.Healthchecks = normalizedHealthchecks(healthchecks)
	}

	if s.Resources != nil {
		ns.Resources = &normalizedRes{
			CPULimit:          s.Resources.CPULimit,
			MemoryLimit:       s.Resources.MemoryLimit,
			CPUReservation:    s.Resources.CPUReservation,
			MemoryReservation: s.Resources.MemoryReservation,
		}
	}

	return ns
}

type normalizedNode struct {
	Name         string               `json:"name"`
	ResourceType string               `json:"resource_type"`
	Scope        string               `json:"scope,omitempty"`
	Image        string               `json:"image,omitempty"`
	Cmd          string               `json:"cmd,omitempty"`
	Entrypoint   string               `json:"entrypoint,omitempty"`
	WorkingDir   string               `json:"working_dir,omitempty"`
	User         string               `json:"user,omitempty"`
	Hostname     string               `json:"hostname,omitempty"`
	Restart      string               `json:"restart,omitempty"`
	Replicas     int                  `json:"replicas,omitempty"`
	EnvFile      string               `json:"env_file,omitempty"`
	Ports        [][2]string          `json:"ports,omitempty"`
	Volumes      [][2]string          `json:"volumes,omitempty"`
	Env          [][2]string          `json:"env,omitempty"`
	Labels       [][2]string          `json:"labels,omitempty"`
	Expose       []string             `json:"expose,omitempty"`
	Networks     []string             `json:"networks,omitempty"`
	DependsOn    []string             `json:"depends_on,omitempty"`
	Context      *compute.Context     `json:"context,omitempty"`
	Healthchecks []normalizedHC       `json:"healthchecks,omitempty"`
	Resources    *compute.Resources   `json:"resources,omitempty"`
	Tags         []string             `json:"tags,omitempty"`
	Properties   [][2]json.RawMessage `json:"properties,omitempty"`
}

func normalizedHealthchecks(healthchecks []compute.Healthcheck) []normalizedHC {
	if len(healthchecks) == 0 {
		return nil
	}
	hcs := make([]normalizedHC, len(healthchecks))
	for i, hc := range healthchecks {
		hcs[i] = normalizedHC{
			Name:                   hc.Name,
			Interval:               hc.Interval,
			Timeout:                hc.Timeout,
			Test:                   hc.Test,
			HTTP:                   hc.HTTP,
			Method:                 hc.Method,
			TCP:                    hc.TCP,
			UDP:                    hc.UDP,
			GRPC:                   hc.GRPC,
			Args:                   append([]string(nil), hc.Args...),
			TLSSkipVerify:          hc.TLSSkipVerify,
			GRPCUseTLS:             hc.GRPCUseTLS,
			Retries:                hc.Retries,
			StartPeriod:            hc.StartPeriod,
			SuccessBeforePassing:   hc.SuccessBeforePassing,
			FailuresBeforeCritical: hc.FailuresBeforeCritical,
			DeregisterAfter:        hc.DeregisterAfter,
		}
	}
	sort.Slice(hcs, func(i, j int) bool {
		if hcs[i].Name != hcs[j].Name {
			return hcs[i].Name < hcs[j].Name
		}
		left, _ := json.Marshal(hcs[i])
		right, _ := json.Marshal(hcs[j])
		return string(left) < string(right)
	})
	return hcs
}

func normalizeNode(n *compute.Node) normalizedNode {
	return normalizedNode{
		Name:         n.Name,
		ResourceType: string(n.EffectiveType()),
		Scope:        n.Scope,
		Image:        n.Image,
		Cmd:          n.Cmd,
		Entrypoint:   n.Entrypoint,
		WorkingDir:   n.WorkingDir,
		User:         n.User,
		Hostname:     n.Hostname,
		Restart:      string(n.Restart),
		Replicas:     n.Replicas,
		EnvFile:      n.EnvFile,
		Ports:        sortedMap(portsToMap(n.Ports)),
		Volumes:      sortedMap(n.Volumes),
		Env:          sortedMap(secret.RedactMap(n.Env)),
		Labels:       sortedMap(n.Labels),
		Expose:       sortedStrings(n.Expose),
		Networks:     sortedStrings(n.Networks),
		DependsOn:    sortedStrings(n.DependsOn),
		Context:      normalizedContext(n.Context),
		Healthchecks: normalizedHealthchecks(n.AllHealthchecks()),
		Resources:    n.Resources,
		Tags:         sortedStrings(n.Tags),
		Properties:   canonicalProperties(secret.RedactAnyMap(n.Properties)),
	}
}

func portsToMap(p compute.Ports) map[string]string {
	if p == nil {
		return nil
	}
	m := make(map[string]string, len(p))
	for k, v := range p {
		m[k] = v
	}
	return m
}

func normalizedContext(ctx *compute.Context) *compute.Context {
	if ctx == nil {
		return nil
	}
	out := *ctx
	out.Args = secret.RedactMap(ctx.Args)
	return &out
}

func sortedMap(m map[string]string) [][2]string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([][2]string, len(keys))
	for i, k := range keys {
		pairs[i] = [2]string{k, m[k]}
	}
	return pairs
}

func sortedStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := make([]string, len(s))
	copy(out, s)
	sort.Strings(out)
	return out
}

func canonicalProperties(m map[string]any) [][2]json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([][2]json.RawMessage, 0, len(keys))
	for _, k := range keys {
		data, err := json.Marshal(m[k])
		if err != nil {
			// Keep an explicit error marker so non-JSON values cannot
			// silently compare equal.
			data = []byte(fmt.Sprintf("\"unmarshalable:%T\"", m[k]))
		}
		pairs = append(pairs, [2]json.RawMessage{json.RawMessage(strconv.Quote(k)), data})
	}
	return pairs
}

// ResourceRevision computes a SHA-256 content hash of a compute.Node's
// definition fields (excluding runtime state like Id, Status, Outputs).
// Same resource configuration always produces the same hash.
func ResourceRevision(n *compute.Node) string {
	norm := normalizeNode(n)
	data, _ := json.Marshal(norm)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("sha256:%x", sum)
}

type normalizedDesiredResource struct {
	Provider string                        `json:"provider,omitempty"`
	Node     normalizedNode                `json:"node"`
	Refs     []normalizedResourceSecretRef `json:"secret_refs,omitempty"`
}

// hashProvider returns the provider token that changes a revision hash. The
// legacy ""/"docker" default is omitted so pre-HELIOS-301 hashes for unchanged
// default-provider state remain stable. Non-default providers are included
// because they were previously omitted from revision identity.
func hashProvider(provider string) string {
	effective := effectiveProvider(provider)
	if effective == "docker" {
		return ""
	}
	return effective
}

// ResourceRevisionForDesired computes a content hash for a normalized desired
// resource. The canonical node representation is identical to
// ResourceRevision(compute.Node). Non-default effective providers are hashed
// with that node in an envelope so provider-only changes are visible, while
// the legacy ""/"docker" default keeps the pre-HELIOS-301 hash exactly.
func ResourceRevisionForDesired(r DesiredResource) string {
	provider := hashProvider(r.Provider)
	node := normalizeNode(r.CanonicalNode())
	refs := normalizedDesiredRefs(r)
	if provider == "" && len(refs) == 0 {
		data, _ := json.Marshal(node)
		sum := sha256.Sum256(data)
		return fmt.Sprintf("sha256:%x", sum)
	}
	norm := normalizedDesiredResource{
		Provider: provider,
		Node:     node,
		Refs:     refs,
	}
	data, _ := json.Marshal(norm)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("sha256:%x", sum)
}

// normalizedDesiredRefs is an additive per-resource revision component. It is
// omitted entirely for legacy resources so their historical hashes remain
// byte-compatible. The compatibility env/build strings are redacted before
// hashing, making the structured reference the only meaningful difference.
func normalizedDesiredRefs(r DesiredResource) []normalizedResourceSecretRef {
	var refs []normalizedResourceSecretRef
	for key, ref := range r.Service.SecretEnvRefs {
		refs = append(refs, normalizedResourceSecretRef{
			Sink:            "environment",
			Key:             key,
			Identity:        canonicalSecretRefIdentity(ref),
			ReferenceType:   "named",
			InstanceIsIndex: ref.InstanceIsIndex,
		})
	}
	if r.Service.Build != nil {
		for key, ref := range r.Service.Build.SecretArgRefs {
			refs = append(refs, normalizedResourceSecretRef{
				Sink:            "build_args",
				Key:             key,
				Identity:        canonicalSecretRefIdentity(ref),
				ReferenceType:   "named",
				InstanceIsIndex: ref.InstanceIsIndex,
			})
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Sink != refs[j].Sink {
			return refs[i].Sink < refs[j].Sink
		}
		if refs[i].Key != refs[j].Key {
			return refs[i].Key < refs[j].Key
		}
		return refs[i].Identity < refs[j].Identity
	})
	return refs
}
