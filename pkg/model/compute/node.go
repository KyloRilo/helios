package compute

import "fmt"

type OptionsApplier interface {
	Apply(def Node) error
}

type NodeOption func(def *Node)

func (opt NodeOption) Apply(def *Node) {
	opt(def)
}

type Context struct {
	Path   string            `json:"path,omitempty"`
	File   string            `json:"file,omitempty"`
	Args   map[string]string `json:"args,omitempty"`
	Target string            `json:"target,omitempty"`
}

type Status string

const (
	Init      Status = "INIT"
	Ready     Status = "READY"
	Created   Status = "CREATED"
	Updating  Status = "UPDATING"
	Up        Status = "UP"
	Down      Status = "DOWN"
	Destroyed Status = "DESTROYED"
	Error     Status = "ERROR"
)

type LifecycleCategory string

const (
	LifecycleFull       LifecycleCategory = "full"
	LifecycleCreateOnly LifecycleCategory = "create_destroy"
)

func (rt ResourceType) LifecycleCategory() LifecycleCategory {
	if rt.IsStartable() {
		return LifecycleFull
	}
	return LifecycleCreateOnly
}

var fullLifecycleTransitions = map[Status][]Status{
	Ready:     {Created, Error},
	Created:   {Up, Destroyed, Error},
	Up:        {Down, Updating, Error},
	Updating:  {Up, Error},
	Down:      {Up, Destroyed, Error},
	Destroyed: {Ready, Error},
	Error:     {Ready, Destroyed},
}

var createOnlyTransitions = map[Status][]Status{
	Ready:     {Created, Error},
	Created:   {Destroyed, Error},
	Destroyed: {Ready, Error},
	Error:     {Ready, Destroyed},
}

func ValidTransitions(rt ResourceType) map[Status][]Status {
	if rt.LifecycleCategory() == LifecycleFull {
		return fullLifecycleTransitions
	}
	return createOnlyTransitions
}

func IsValidTransition(rt ResourceType, from, to Status) bool {
	transitions := ValidTransitions(rt)
	targets, ok := transitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

// LifecycleOperation identifies a provider-neutral lifecycle action. Both the
// legacy compute controller and the newer resource controller use these values
// so their guardrails cannot drift apart.
type LifecycleOperation string

const (
	LifecycleCreate LifecycleOperation = "create"
	LifecycleStart  LifecycleOperation = "start"
	LifecycleStop   LifecycleOperation = "stop"
	LifecycleRemove LifecycleOperation = "remove"
)

// LifecycleStatuses returns the node statuses from which op is valid for rt.
// A nil result means the operation does not apply to the resource's lifecycle
// category at all (for example, starting a VPC).
func LifecycleStatuses(rt ResourceType, op LifecycleOperation) []Status {
	switch op {
	case LifecycleCreate:
		return []Status{Ready, Destroyed}
	case LifecycleStart:
		if !rt.IsStartable() {
			return nil
		}
		return []Status{Created, Down}
	case LifecycleStop:
		if !rt.IsStartable() {
			return nil
		}
		return []Status{Up}
	case LifecycleRemove:
		if !rt.IsStartable() {
			return []Status{Created}
		}
		return []Status{Created, Down}
	default:
		return nil
	}
}

// CanPerformLifecycleOperation reports whether op may run from status for a
// resource of type rt.
func CanPerformLifecycleOperation(rt ResourceType, status Status, op LifecycleOperation) bool {
	for _, candidate := range LifecycleStatuses(rt, op) {
		if candidate == status {
			return true
		}
	}
	return false
}

type RestartPolicy string

const (
	RestartNone          RestartPolicy = ""
	RestartNo            RestartPolicy = "no"
	RestartAlways        RestartPolicy = "always"
	RestartOnFailure     RestartPolicy = "on-failure"
	RestartUnlessStopped RestartPolicy = "unless-stopped"
)

func (rp RestartPolicy) IsRestartable() bool {
	return rp != RestartNone && rp != RestartNo
}

type Ports map[string]string

func (p Ports) ToStringArray() []string {
	ports := []string{}
	for portPub, portPriv := range p {
		ports = append(ports, fmt.Sprintf("%s:%s/tcp", portPub, portPriv))
	}

	return ports
}

type Healthcheck struct {
	Name   string   `json:"name,omitempty"`
	Test   string   `json:"test,omitempty"`
	HTTP   string   `json:"http,omitempty"`
	Method string   `json:"method,omitempty"`
	TCP    string   `json:"tcp,omitempty"`
	UDP    string   `json:"udp,omitempty"`
	GRPC   string   `json:"grpc,omitempty"`
	Args   []string `json:"args,omitempty"`

	Interval    string `json:"interval,omitempty"`
	Timeout     string `json:"timeout,omitempty"`
	Retries     int    `json:"retries,omitempty"`
	StartPeriod string `json:"start_period,omitempty"`

	TLSSkipVerify          bool   `json:"tls_skip_verify,omitempty"`
	GRPCUseTLS             bool   `json:"grpc_use_tls,omitempty"`
	SuccessBeforePassing   int    `json:"success_before_passing,omitempty"`
	FailuresBeforeCritical int    `json:"failures_before_critical,omitempty"`
	DeregisterAfter        string `json:"deregister_after,omitempty"`
}

type Resources struct {
	CPULimit          string `json:"cpu_limit,omitempty"`
	MemoryLimit       string `json:"memory_limit,omitempty"`
	CPUReservation    string `json:"cpu_reservation,omitempty"`
	MemoryReservation string `json:"memory_reservation,omitempty"`
}

// ResourceType identifies the kind of infrastructure resource.
// Zero value is treated as "container" for backward compatibility.
type ResourceType string

const (
	ResContainer     ResourceType = "container"
	ResNetwork       ResourceType = "network"
	ResVolume        ResourceType = "volume"
	ResVPC           ResourceType = "vpc"
	ResSubnet        ResourceType = "subnet"
	ResSecurityGroup ResourceType = "security_group"
	ResRouteTable    ResourceType = "route_table"
	ResInstance      ResourceType = "ec2_instance"
	ResEBSVolume     ResourceType = "ebs_volume"
	ResIAMRole       ResourceType = "iam_role"
	ResIAMProfile    ResourceType = "iam_instance_profile"
	ResNetInterface  ResourceType = "network_interface"
)

func (rt ResourceType) IsStartable() bool {
	switch rt {
	case ResContainer, ResInstance, "":
		return true
	default:
		return false
	}
}

type Node struct {
	Id           string            `json:"id,omitempty"`
	Image        string            `json:"image,omitempty"`
	Name         string            `json:"name"`
	ResourceType ResourceType      `json:"resource_type,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Ports        Ports             `json:"ports,omitempty"`
	Cmd          string            `json:"cmd,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Volumes      map[string]string `json:"volumes,omitempty"`
	Context      *Context          `json:"context,omitempty"`
	Status       Status            `json:"status"`
	Hostname     string            `json:"hostname,omitempty"`
	Restart      RestartPolicy     `json:"restart,omitempty"`
	Replicas     int               `json:"replicas,omitempty"`
	Networks     []string          `json:"networks,omitempty"`
	Healthcheck  *Healthcheck      `json:"healthcheck,omitempty"`
	Healthchecks []Healthcheck     `json:"healthchecks,omitempty"`
	Resources    *Resources        `json:"resources,omitempty"`
	Entrypoint   string            `json:"entrypoint,omitempty"`
	WorkingDir   string            `json:"working_dir,omitempty"`
	User         string            `json:"user,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	EnvFile      string            `json:"env_file,omitempty"`
	Expose       []string          `json:"expose,omitempty"`
	DependsOn    []string          `json:"depends_on,omitempty"`
	Scope        string            `json:"scope,omitempty"`
	Properties   map[string]any    `json:"properties,omitempty"`
	Outputs      map[string]string `json:"outputs,omitempty"`
}

func (n *Node) EffectiveType() ResourceType {
	if n.ResourceType == "" {
		return ResContainer
	}
	return n.ResourceType
}

func (n *Node) GetProperty(key string) (any, bool) {
	if n.Properties == nil {
		return nil, false
	}
	v, ok := n.Properties[key]
	return v, ok
}

func (n *Node) SetOutput(key, value string) {
	if n.Outputs == nil {
		n.Outputs = make(map[string]string)
	}
	n.Outputs[key] = value
}

func (n *Node) GetOutput(key string) (string, bool) {
	if n.Outputs == nil {
		return "", false
	}
	v, ok := n.Outputs[key]
	return v, ok
}

func (n *Node) AddTags(tag ...string) {
	if n.Tags == nil {
		n.Tags = []string{}
	}

	n.Tags = append(n.Tags, tag...)
}

func WithId(id string) NodeOption {
	return func(node *Node) {
		node.Id = id
	}
}

func WithImage(img string) NodeOption {
	return func(node *Node) {
		node.Image = img
	}
}

func WithName(name string) NodeOption {
	return func(node *Node) {
		node.Name = name
	}
}

func WithCmd(cmd string) NodeOption {
	return func(node *Node) {
		node.Cmd = cmd
	}
}

func WithPorts(ports map[string]string) NodeOption {
	return func(node *Node) {
		node.Ports = ports
	}
}
func WithEnv(env map[string]string) NodeOption {
	return func(node *Node) {
		node.Env = env
	}
}

func WithVolumes(vols map[string]string) NodeOption {
	return func(node *Node) {
		node.Volumes = vols
	}
}

func WithContext(ctx *Context) NodeOption {
	return func(node *Node) {
		node.Context = ctx
	}
}

func WithTags(tags []string) NodeOption {
	return func(node *Node) {
		node.Tags = tags
	}
}

func WithStatus(stat Status) NodeOption {
	return func(node *Node) {
		node.Status = stat
	}
}

func WithHostname(hostname string) NodeOption {
	return func(node *Node) {
		node.Hostname = hostname
	}
}

func WithRestart(policy RestartPolicy) NodeOption {
	return func(node *Node) {
		node.Restart = policy
	}
}

func WithReplicas(n int) NodeOption {
	return func(node *Node) {
		node.Replicas = n
	}
}

func WithNetworks(networks []string) NodeOption {
	return func(node *Node) {
		node.Networks = networks
	}
}

func WithHealthcheck(hc *Healthcheck) NodeOption {
	return func(node *Node) {
		node.Healthcheck = hc
		if hc != nil {
			healthcheck := *hc
			healthcheck.Args = append([]string(nil), hc.Args...)
			node.Healthchecks = []Healthcheck{healthcheck}
		} else {
			node.Healthchecks = nil
		}
	}
}

func WithHealthchecks(healthchecks []Healthcheck) NodeOption {
	return func(node *Node) {
		node.SetHealthchecks(healthchecks)
	}
}

func WithResources(res *Resources) NodeOption {
	return func(node *Node) {
		node.Resources = res
	}
}

func WithEntrypoint(ep string) NodeOption {
	return func(node *Node) {
		node.Entrypoint = ep
	}
}

func WithWorkingDir(dir string) NodeOption {
	return func(node *Node) {
		node.WorkingDir = dir
	}
}

func WithUser(user string) NodeOption {
	return func(node *Node) {
		node.User = user
	}
}

func WithLabels(labels map[string]string) NodeOption {
	return func(node *Node) {
		node.Labels = labels
	}
}

func WithEnvFile(path string) NodeOption {
	return func(node *Node) {
		node.EnvFile = path
	}
}

func WithExpose(ports []string) NodeOption {
	return func(node *Node) {
		node.Expose = ports
	}
}

func WithDependsOn(deps []string) NodeOption {
	return func(node *Node) {
		node.DependsOn = deps
	}
}

func WithResourceType(rt ResourceType) NodeOption {
	return func(node *Node) {
		node.ResourceType = rt
	}
}

func WithScope(scope string) NodeOption {
	return func(node *Node) {
		node.Scope = scope
	}
}

func WithProperties(props map[string]any) NodeOption {
	return func(node *Node) {
		node.Properties = props
	}
}

func WithProperty(key string, value any) NodeOption {
	return func(node *Node) {
		if node.Properties == nil {
			node.Properties = make(map[string]any)
		}
		node.Properties[key] = value
	}
}

func NewNode(opts ...NodeOption) *Node {
	node := &Node{
		Status: Ready,
	}

	for _, opt := range opts {
		opt.Apply(node)
	}

	return node
}
