package model

import (
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/model/eval"
	"github.com/KyloRilo/helios/pkg/model/graph"
	"github.com/KyloRilo/helios/pkg/secret"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/zclconf/go-cty/cty"
)

func readConfigFile(path string, target interface{}, overrides ...map[string]cty.Value) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("Failed to read config file: %s", err)
	}
	if err := decodeConfig(src, path, target, overrides...); err != nil {
		return fmt.Errorf("Failed to parse config: %s", err)
	}
	return nil
}

func parseConfig(conf string, target interface{}, overrides ...map[string]cty.Value) error {
	if err := decodeConfig([]byte(conf), "config.hcl", target, overrides...); err != nil {
		return fmt.Errorf("Unable to Decode Body => %s", err)
	}
	return nil
}

func decodeConfig(src []byte, filename string, target interface{}, overrides ...map[string]cty.Value) error {
	result, err := eval.BuildEvalContextStructured(src, filename, overrides...)
	if err != nil {
		return err
	}
	if err := validateAndBindSecrets(result, target); err != nil {
		return err
	}

	switch cfg := target.(type) {
	case *HManifest:
		return decodeManifest(result, cfg)
	case *HCluster:
		result.PrepareBodyForScope(result.Remain, "")
		directDiags := gohcl.DecodeBody(result.Remain, result.ConfigContextFor(""), target)
		if !directDiags.HasErrors() {
			attachSecretMetadata(result, target)
			return nil
		}

		manifest := &HManifest{}
		if err := decodeManifest(result, manifest); err != nil {
			return fmt.Errorf("%s", secret.RedactText(directDiags.Error()))
		}
		if len(manifest.Clusters) != 1 {
			return fmt.Errorf("Config invalid... Multi-cluster is unsupported")
		}
		*cfg = manifest.Clusters[0]
		return nil
	default:
		ctx := result.ConfigContextFor("")
		diags := gohcl.DecodeBody(result.Remain, ctx, target)
		if diags.HasErrors() {
			return fmt.Errorf("%s", secret.RedactText(diags.Error()))
		}
		return nil
	}
}

func decodeManifest(result *eval.EvalResult, target *HManifest) error {
	schema := &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "cluster", LabelNames: []string{"name"}}},
	}
	content, diags := result.Remain.Content(schema)
	if diags.HasErrors() {
		return fmt.Errorf("%s", secret.RedactText(diags.Error()))
	}
	target.Clusters = make([]HCluster, 0, len(content.Blocks))
	for _, block := range content.Blocks {
		name := ""
		if len(block.Labels) > 0 {
			name = block.Labels[0]
		}
		result.PrepareBodyForScope(block.Body, name)
		cluster := HCluster{}
		blockDiags := gohcl.DecodeBody(block.Body, result.ConfigContextFor(name), &cluster)
		if blockDiags.HasErrors() {
			return fmt.Errorf("%s", secret.RedactText(blockDiags.Error()))
		}
		cluster.Name = name
		applyClusterSecretMetadata(&cluster, result, name)
		target.Clusters = append(target.Clusters, cluster)
	}
	return nil
}

func validateAndBindSecrets(result *eval.EvalResult, target interface{}) error {
	switch target.(type) {
	case *HManifest:
		// Manifest declarations are only valid inside a cluster block. The
		// direct HCluster path uses the implicit top-level scope instead.
		if len(result.DeclarationsFor("")) > 0 {
			return fmt.Errorf("secret blocks must be declared inside a cluster block")
		}
	case *HCluster:
		// Top-level declarations belong to the implicit cluster scope.
	default:
		if len(result.Secrets) > 0 {
			return fmt.Errorf("secret blocks are only allowed in cluster-scoped cluster config")
		}
		return nil
	}
	if err := result.ValidateSecretReferences(result.Remain); err != nil {
		return err
	}
	if err := result.BindSecretReferences(result.Remain); err != nil {
		return err
	}
	return nil
}

func attachSecretMetadata(result *eval.EvalResult, target interface{}) {
	switch cfg := target.(type) {
	case *HCluster:
		applyClusterSecretMetadata(cfg, result, "")
	case *HManifest:
		for i := range cfg.Clusters {
			cluster := &cfg.Clusters[i]
			applyClusterSecretMetadata(cluster, result, cluster.Name)
		}
	}
}

func applyClusterSecretMetadata(cluster *HCluster, result *eval.EvalResult, scope string) {
	declarations := result.DeclarationsFor(scope)
	cluster.Secrets = normalizeReferencesForDeclarations(declarations)
	cluster.SecretWarnings = result.WarningsFor(scope)
	cluster.SecretRefs = map[string]ServiceSecretRefs{}
	for i := range cluster.Services {
		svc := &cluster.Services[i]
		refs := result.BindingsFor(scope, svc.Name)
		svc.SecretEnvRefs = refs.Environment
		svc.SecretBuildArgRefs = refs.BuildArgs
		if len(refs.Environment) > 0 || len(refs.BuildArgs) > 0 {
			cluster.SecretRefs[svc.Name] = refs
		}
	}
	if err := validateInlineSecretOwnership(cluster.Name, cluster.Secrets, result.InlineReferences(scope)); err != nil {
		cluster.SecretOwnershipError = err
	}
}

type Config interface {
	IsValid() (bool, error)
}

type HConfig struct{}

func (cfg HConfig) IsValid() (bool, error) {
	return false, fmt.Errorf("Validation Unimplemented")
}

type HManifest struct {
	HConfig
	Clusters []HCluster `hcl:"cluster,block"`
}

func (cfg HManifest) IsValid() (bool, error) {
	if len(cfg.Clusters) > 1 {
		return false, fmt.Errorf("Config invalid... Multi-cluster is unsupported")
	}

	return true, nil
}

type HCluster struct {
	HConfig
	Name     string     `hcl:"name,label"`
	Services []HService `hcl:"service,block"`

	// Secrets, SecretRefs, and SecretOwnershipError are in-memory evaluator
	// metadata only. They are intentionally excluded from persistence schemas
	// until the persistence story defines the versioned format.
	Secrets              []SecretDeclaration          `json:"-"`
	SecretRefs           map[string]ServiceSecretRefs `json:"-"`
	SecretWarnings       []SecretWarning              `json:"-"`
	SecretOwnershipError error                        `json:"-"`
}

func (cfg HCluster) IsValid() (bool, error) {
	if cfg.Name == "" {
		return false, fmt.Errorf("Cluster name is required")
	}

	if len(cfg.Services) == 0 {
		return false, fmt.Errorf("At least one service is required")
	}

	for _, svc := range cfg.Services {
		if ok, err := svc.IsValid(); !ok {
			return false, fmt.Errorf("Service %s is invalid => %s", svc.Name, err)
		}
	}

	if cfg.SecretOwnershipError != nil {
		return false, cfg.SecretOwnershipError
	}
	if err := validateSecretDeclarations(cfg.Name, cfg.Secrets, cfg.SecretRefs); err != nil {
		return false, err
	}

	deps := make(map[string][]string, len(cfg.Services))
	for _, svc := range cfg.Services {
		deps[svc.Name] = svc.DependsOn
	}
	g, err := graph.New(deps)
	if err != nil {
		return false, fmt.Errorf("Dependency graph is invalid: %s", err)
	}
	if err := g.Validate(); err != nil {
		return false, fmt.Errorf("Dependency graph is invalid: %s", err)
	}

	return true, nil
}

type HService struct {
	HConfig
	ID           string
	Provider     string            `hcl:"provider,optional"`
	Name         string            `hcl:"name,label"`
	Image        string            `hcl:"image,optional"`
	Build        *Build            `hcl:"build,block"`
	Command      string            `hcl:"command,optional"`
	Volumes      map[string]string `hcl:"volumes,optional"`
	Environment  map[string]string `hcl:"environment,optional"`
	Hostname     string            `hcl:"hostname,optional"`
	Ports        map[string]string `hcl:"ports,optional"`
	Expose       []string          `hcl:"expose,optional"`
	DependsOn    []string          `hcl:"depends_on,optional"`
	Entrypoint   string            `hcl:"entrypoint,optional"`
	WorkingDir   string            `hcl:"working_dir,optional"`
	User         string            `hcl:"user,optional"`
	Labels       map[string]string `hcl:"labels,optional"`
	EnvFile      string            `hcl:"env_file,optional"`
	Restart      string            `hcl:"restart,optional"`
	Replicas     int               `hcl:"replicas,optional"`
	Networks     []string          `hcl:"networks,optional"`
	Healthchecks []Healthcheck     `hcl:"healthcheck,block"`
	Resources    *Resources        `hcl:"resources,block"`

	SecretEnvRefs      map[string]SecretRef `json:"secret_env_refs,omitempty"`
	SecretBuildArgRefs map[string]SecretRef `json:"secret_build_arg_refs,omitempty"`
}

var validRestartPolicies = map[compute.RestartPolicy]bool{
	compute.RestartNone:          true,
	compute.RestartNo:            true,
	compute.RestartAlways:        true,
	compute.RestartOnFailure:     true,
	compute.RestartUnlessStopped: true,
}

func (svc HService) IsValid() (bool, error) {
	if svc.Image == "" && svc.Build == nil {
		return false, fmt.Errorf("Service %s must have either an image or build configuration", svc.Name)
	}

	if svc.Image != "" && svc.Build != nil {
		return false, fmt.Errorf("Service %s cannot have both image and build configuration", svc.Name)
	}

	if !validRestartPolicies[compute.RestartPolicy(svc.Restart)] {
		return false, fmt.Errorf("Service %s has invalid restart policy '%s'", svc.Name, svc.Restart)
	}

	if svc.Replicas < 0 {
		return false, fmt.Errorf("Service %s replicas must be non-negative", svc.Name)
	}

	if err := compute.ValidateHealthcheckProbes(healthcheckProbes(svc.Healthchecks)); err != nil {
		return false, fmt.Errorf("Service %s has invalid healthchecks: %w", svc.Name, err)
	}

	if err := validateSensitiveConfigWithRefs("environment", svc.Environment, svc.SecretEnvRefs); err != nil {
		return false, fmt.Errorf("Service %s %w", svc.Name, err)
	}
	if svc.Build != nil {
		if err := validateSensitiveConfigWithRefs("build args", svc.Build.Args, svc.SecretBuildArgRefs); err != nil {
			return false, fmt.Errorf("Service %s %w", svc.Name, err)
		}
	}

	return true, nil
}

func validateSensitiveConfig(kind string, values map[string]string) error {
	return validateSensitiveConfigWithRefs(kind, values, nil)
}

func validateSensitiveConfigWithRefs(kind string, values map[string]string, refs map[string]SecretRef) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, ok := refs[key]; ok {
			continue
		}
		value := values[key]
		if value == "" || !secret.IsSensitiveKey(key) {
			continue
		}
		if secret.IsVaultReference(value) || value == secret.Marker {
			continue
		}
		return fmt.Errorf("contains literal value for sensitive %s key %q; use vault:<path>#<field>", kind, key)
	}
	return nil
}

type Build struct {
	Context    string            `hcl:"context"`
	Dockerfile string            `hcl:"dockerfile"`
	Args       map[string]string `hcl:"args,optional"`
	Target     string            `hcl:"target,optional"`

	SecretBuildArgRefs map[string]SecretRef `json:"secret_build_arg_refs,omitempty"`
}

type Healthcheck struct {
	Name     string `hcl:"name,label"`
	Interval string `hcl:"interval,optional"`
	Timeout  string `hcl:"timeout,optional"`

	// Check type — exactly one should be set.
	Test   string   `hcl:"test,optional"`
	HTTP   string   `hcl:"http,optional"`
	Method string   `hcl:"method,optional"`
	TCP    string   `hcl:"tcp,optional"`
	UDP    string   `hcl:"udp,optional"`
	GRPC   string   `hcl:"grpc,optional"`
	Args   []string `hcl:"args,optional"`

	// TLS options for HTTP/TCP/gRPC checks.
	TLSSkipVerify bool `hcl:"tls_skip_verify,optional"`
	GRPCUseTLS    bool `hcl:"grpc_use_tls,optional"`

	// Docker-specific — only used when Test is set.
	Retries     int    `hcl:"retries,optional"`
	StartPeriod string `hcl:"start_period,optional"`

	// Thresholds and deregistration.
	SuccessBeforePassing   int    `hcl:"success_before_passing,optional"`
	FailuresBeforeCritical int    `hcl:"failures_before_critical,optional"`
	DeregisterAfter        string `hcl:"deregister_after,optional"`
}

type Resources struct {
	CPULimit          string `hcl:"cpu_limit,optional"`
	MemoryLimit       string `hcl:"memory_limit,optional"`
	CPUReservation    string `hcl:"cpu_reservation,optional"`
	MemoryReservation string `hcl:"memory_reservation,optional"`
}

type LeaderConfig struct {
	HConfig
	Name         string            `hcl:"name"`
	ClusterName  string            `hcl:"cluster_name,optional"`
	Host         string            `hcl:"host"`
	Port         int               `hcl:"port"`
	NodeID       string            `hcl:"node_id,optional"`
	WorkerID     string            `hcl:"worker_id,optional"`
	RaftDir      string            `hcl:"raft_dir,optional"`
	RaftBind     string            `hcl:"raft_bind,optional"`
	Bootstrap    bool              `hcl:"bootstrap,optional"`
	RaftPeers    map[string]string `hcl:"raft_peers,optional"`
	OTLPEndpoint string            `hcl:"otlp_endpoint,optional"`
	VaultAddr    string            `hcl:"vault_addr,optional"`
	VaultToken   string            `hcl:"vault_token,optional"`
	ManifestPath string            `hcl:"manifest_path,optional"`

	// DesiredStateRetention is the number of desired-state revision snapshots
	// to keep after each successful write. Zero means the safe default (10).
	DesiredStateRetention int           `hcl:"desired_state_retention,optional"`
	Healthchecks          []Healthcheck `hcl:"healthcheck,block"`
}

func (cfg LeaderConfig) IsValid() (bool, error) {
	if cfg.Name == "" {
		return false, fmt.Errorf("leader config: name is required")
	}
	if cfg.Host == "" {
		return false, fmt.Errorf("leader config: host is required")
	}
	if cfg.Port == 0 {
		return false, fmt.Errorf("leader config: port is required")
	}
	if cfg.DesiredStateRetention < 0 {
		return false, fmt.Errorf("leader config: desired_state_retention must be between %d and %d, got %d", MinDesiredStateRetention, MaxDesiredStateRetention, cfg.DesiredStateRetention)
	}
	if cfg.DesiredStateRetention > MaxDesiredStateRetention {
		return false, fmt.Errorf("leader config: desired_state_retention must be between %d and %d, got %d", MinDesiredStateRetention, MaxDesiredStateRetention, cfg.DesiredStateRetention)
	}
	return true, nil
}

// DesiredStateRetentionPolicy resolves the optional HCL retention setting into
// a validated policy. Unset (zero) uses DefaultDesiredStateRetention.
func (cfg LeaderConfig) DesiredStateRetentionPolicy() (DesiredStateRetentionPolicy, error) {
	if cfg.DesiredStateRetention == 0 {
		return DefaultDesiredStateRetentionPolicy(), nil
	}
	return NewDesiredStateRetentionPolicy(cfg.DesiredStateRetention)
}

type WorkerConfig struct {
	HConfig
	Name                  string   `hcl:"name"`
	ClusterName           string   `hcl:"cluster_name,optional"`
	Host                  string   `hcl:"host,optional"`
	Port                  int      `hcl:"port,optional"`
	ProjectDir            string   `hcl:"project_dir,optional"`
	AllowedCoordinatorIDs []string `hcl:"allowed_coordinators,optional"`
	HeartbeatInterval     string   `hcl:"heartbeat_interval,optional"`
	HeartbeatTimeout      string   `hcl:"heartbeat_timeout,optional"`
}

// WorkerTiming validates the optional coordinator-loss timing configuration.
// Zero values use the production defaults (10s interval, 30s timeout).
func (cfg WorkerConfig) WorkerTiming() (interval, timeout time.Duration, err error) {
	interval = 10 * time.Second
	timeout = 30 * time.Second
	if cfg.HeartbeatInterval != "" {
		interval, err = time.ParseDuration(cfg.HeartbeatInterval)
		if err != nil {
			return 0, 0, fmt.Errorf("worker heartbeat_interval: %w", err)
		}
	}
	if cfg.HeartbeatTimeout != "" {
		timeout, err = time.ParseDuration(cfg.HeartbeatTimeout)
		if err != nil {
			return 0, 0, fmt.Errorf("worker heartbeat_timeout: %w", err)
		}
	}
	if interval <= 0 {
		return 0, 0, fmt.Errorf("worker heartbeat_interval must be positive")
	}
	if timeout <= interval {
		return 0, 0, fmt.Errorf("worker heartbeat_timeout must exceed heartbeat_interval")
	}
	return interval, timeout, nil
}

func ParseManifest(confStr string, overrides ...map[string]cty.Value) (*HManifest, error) {
	manifest := &HManifest{}
	err := parseConfig(confStr, manifest, overrides...)
	if err != nil {
		return nil, err
	}
	return manifest, nil
}

func ReadManifestFile(path string, overrides ...map[string]cty.Value) (*HManifest, error) {
	manifest := &HManifest{}
	err := readConfigFile(path, manifest, overrides...)
	if err != nil {
		return nil, err
	}
	return manifest, nil
}

func ParseClusterConfig(confStr string, overrides ...map[string]cty.Value) (*HCluster, error) {
	cluster := &HCluster{}
	err := parseConfig(confStr, cluster, overrides...)
	if err != nil {
		return nil, err
	}
	if err := validateCluster(cluster); err != nil {
		return nil, err
	}
	return cluster, nil
}

func ReadClusterConfigFile(path string, overrides ...map[string]cty.Value) (*HCluster, error) {
	cluster := &HCluster{}
	err := readConfigFile(path, cluster, overrides...)
	if err != nil {
		return nil, err
	}
	if err := validateCluster(cluster); err != nil {
		return nil, err
	}
	return cluster, nil
}

func validateCluster(cluster *HCluster) error {
	if ok, err := cluster.IsValid(); !ok {
		return fmt.Errorf("Cluster config is invalid => %s", err)
	}
	return nil
}

func ParseLeaderConfig(confStr string, overrides ...map[string]cty.Value) (*LeaderConfig, error) {
	leaderConf := &LeaderConfig{}
	err := parseConfig(confStr, leaderConf, overrides...)
	if err != nil {
		return nil, err
	}
	return leaderConf, nil
}

func ReadLeaderConfigFile(path string, overrides ...map[string]cty.Value) (*LeaderConfig, error) {
	leaderConf := &LeaderConfig{}
	err := readConfigFile(path, leaderConf, overrides...)
	if err != nil {
		return nil, err
	}
	return leaderConf, nil
}

func ParseWorkerConfig(confStr string, overrides ...map[string]cty.Value) (*WorkerConfig, error) {
	workerConf := &WorkerConfig{}
	err := parseConfig(confStr, workerConf, overrides...)
	if err != nil {
		return nil, err
	}
	return workerConf, nil
}

func ReadWorkerConfigFile(path string, overrides ...map[string]cty.Value) (*WorkerConfig, error) {
	workerConf := &WorkerConfig{}
	err := readConfigFile(path, workerConf, overrides...)
	if err != nil {
		return nil, err
	}
	return workerConf, nil
}
