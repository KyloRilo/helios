# Infrastructure Construct System — Design

> **HELIOS-100** deliverable. Defines the subsystem boundary between construct authoring and execution, and maps every construct-system concept to the existing type it evolves.

---

## 1. Existing execution chain

```
HCL config
    │
    ▼
model.HCluster / model.HService          (parsed config)
    │
    ▼
core.NodeFromService()                    (config → resource translation)
    │
    ▼
compute.Node                              (resource representation)
    │
    ▼
graph.ClusterGraph / graph.Plan           (dependency ordering + diff)
    │
    ▼
compute.ComputeController / CompImpl      (status guardrails + delegation)
    │
    ▼
compute.CtrlShim                          (provider interface)
    │
    ├── DockerCtrl                         (containers, networks, images)
    ├── AwsCtrl                            (legacy shim — unsupported operations return errors)
    └── GcpCtrl                            (empty)
```

This chain will be preserved and generalized. No parallel execution path is introduced.

---

## 2. Subsystem boundaries

The infrastructure system has four layers. Each layer has a single direction of dependency — authoring never imports providers, providers never import constructs.

```
┌─────────────────────────────────────────────────────────┐
│  1. CONSTRUCT AUTHORING                                 │
│     Composes resources from reusable building blocks.   │
│     Provider-agnostic. Produces resource definitions.   │
│                                                         │
│     pkg/infra/construct/                                │
│     Types: Construct, Scope                             │
│     Depends on: pkg/infra (interfaces only)             │
└──────────────────────┬──────────────────────────────────┘
                       │ produces
                       ▼
┌─────────────────────────────────────────────────────────┐
│  2. RESOURCE DEFINITIONS & GRAPH                        │
│     Normalized, provider-agnostic resource IR.          │
│     Dependency graph, validation, diff/planning.        │
│                                                         │
│     pkg/infra/                     (interfaces + types) │
│     pkg/model/compute/node.go      (Node = resource)    │
│     pkg/model/graph/               (graph + plan)       │
│     Types: ResourceType, ResourceDef, ResourceID        │
│     Evolves: compute.Node, graph.ClusterGraph, Plan     │
└──────────────────────┬──────────────────────────────────┘
                       │ consumed by
                       ▼
┌─────────────────────────────────────────────────────────┐
│  3. PROVIDER TRANSLATION & EXECUTION                    │
│     Provider-specific lifecycle operations.             │
│     Each provider implements a common interface.        │
│                                                         │
│     pkg/infra/provider/            (Provider interface)  │
│     pkg/controller/compute/        (CompImpl dispatch)   │
│     Evolves: CtrlShim, ComputeController, CompImpl      │
│     Implements: Docker, AWS, GCP, Azure                  │
└──────────────────────┬──────────────────────────────────┘
                       │ coordinated by
                       ▼
┌─────────────────────────────────────────────────────────┐
│  4. ORCHESTRATION & STATE                               │
│     Topological execution, operation lifecycle,          │
│     desired/observed state, Raft FSM, Consul KV.        │
│                                                         │
│     pkg/service/core/              (CoreService)         │
│     pkg/controller/raft/           (operation FSM)       │
│     pkg/model/desired.go           (desired state)       │
│     pkg/model/observed.go          (observed state)      │
│     pkg/model/operation.go         (operation lifecycle)  │
│     Evolves: CoreService.ApplyPlan, GenGraph             │
└─────────────────────────────────────────────────────────┘
```

---

## 3. Type evolution map

### 3.1 compute.Node → universal resource

`compute.Node` is already the resource representation. It gains a `ResourceType` field and a generic properties bag for provider-specific configuration.

| Current field | Status | Notes |
|---|---|---|
| `Name` | Kept | Logical resource name within scope |
| `Id` | Kept | Provider-generated identifier |
| `Status` | Kept | Lifecycle state (Ready/Created/Up/Down/Destroyed/Error) |
| `Image` | Kept | Used by container and VM resource types |
| `Ports`, `Env`, `Volumes`, `Cmd`, etc. | Kept | Container-specific; accessed via typed helpers |
| `Healthcheck`, `Resources` | Kept | Provider-agnostic concepts |
| `DependsOn` | Kept | Dependency edges |
| **`ResourceType`** | **New** | `container`, `network`, `volume`, `vpc`, `subnet`, `security_group`, `ec2_instance`, `ebs_volume`, etc. |
| **`Properties`** | **New** | `map[string]any` — provider-specific configuration that doesn't fit common fields (e.g., `SubnetCIDR`, `InstanceType`, `AvailabilityZone`). Typed accessor helpers per resource type. |
| **`Scope`** | **New** | Hierarchical path from construct tree (e.g., `production/network/public`). Used for scoped `ResourceID`. |
| **`Outputs`** | **New** | `map[string]string` — resolved output values populated during execution (e.g., `vpc_id`, `subnet_id`, `private_ip`). |

**Backward compatibility.** Existing code that creates `Node` with container fields continues to work. `ResourceType` defaults to `container` when unset (zero value behavior via `NewNode`). The `Properties` and `Outputs` maps are nil-safe.

### 3.2 compute.Status → resource-type-aware lifecycle

The existing state machine applies to all startable resources (containers, EC2 instances):

```
Ready → Created → Up → Down → Destroyed
                              ↗ (re-create)
```

Non-startable resources (VPC, subnet, security group, IAM role, EBS volume) use a reduced machine:

```
Ready → Created → Destroyed
```

The `NodeAction` validation in `CompImpl` dispatches on `ResourceType`:
- Startable types: current behavior unchanged.
- Non-startable types: `Start`/`Stop` actions are rejected; `Create`/`Remove` work as today.

A `ResourceType.IsStartable() bool` method encodes this.

### 3.3 CtrlShim → Provider interface

`CtrlShim` becomes the foundation for the `Provider` interface (`pkg/infra/provider.go`). The new interface adds resource-type dispatch, observation, and capability advertisement. **Implemented in HELIOS-101 and HELIOS-103.**

| Current CtrlShim method | Evolution | Status |
|---|---|---|
| `createNode(ctx, *Node) (string, error)` | `Create(ctx, *Node) (string, error)` — dispatches on `Node.ResourceType` | **Done** |
| `startNode(ctx, *Node) error` | `Start(ctx, *Node) error` — rejected for non-startable types | **Done** |
| `stopNode(ctx, *Node) error` | `Stop(ctx, *Node) error` — rejected for non-startable types | **Done** |
| `removeNode(ctx, *Node) error` | `Remove(ctx, *Node) error` — dispatches on `Node.ResourceType` | **Done** |
| `nodeStatus(ctx, *Node) (Status, error)` | `Inspect(ctx, *Node) (*ObservedResource, error)` — returns observation model | **Done** |
| `listNodes(ctx) ([]*Node, error)` | `List(ctx, ResourceType) ([]*Node, error)` — type-filtered | **Done** |
| `createNetwork(ctx, string) error` | `NetworkManager.CreateNetwork` — optional interface | **Done** |
| `removeNetwork(ctx, string) error` | `NetworkManager.RemoveNetwork` — optional interface | **Done** |
| `connectNetwork(ctx, container, network) error` | `NetworkManager.ConnectNetwork` — optional interface | **Done** |
| `buildImage(ctx, *Node) error` | `Builder.Build(ctx, *Node) error` — optional interface | **Done** |
| `waitForExit(ctx, *Node) (int64, error)` | `Waiter.WaitForExit` — optional interface | **Done** |
| **(new)** | `SupportedTypes() []ResourceType` — capability advertisement | **Done** |
| **(new)** | `Capabilities() []ResourceCapability` — per-type operation advertisement | **Done** |

`Operation` type (`create`, `start`, `stop`, `remove`, `inspect`) and `ResourceCapability` struct define what each provider supports per resource type. `DefaultCapabilities(rt)` derives standard capabilities from `IsStartable()`. The optional `CreateStartBehavior` interface marks resource types whose `Create` already starts them (AWS EC2 instances). The shared `RequiresStartAfterCreate` helper is used by both `PlanExecutor` and `CoreService.StartCluster`, so neither path issues a separate `Start`.

**Docker provider** implements: `container`, `network`, `volume`.
**AWS provider** implements: `ec2_instance`, `vpc`, `subnet`, `security_group`, `ebs_volume`, `iam_role`, `iam_instance_profile`, `network_interface`, `route_table`.

### 3.4 CompImpl → resource-type-aware executor

The `CompImpl` pattern is preserved for backward compatibility in `pkg/controller/compute/` with resource-type-aware status guardrails (HELIOS-102). The generalized evolution is `ResourceController` (`pkg/infra/controller.go`), which wraps a `Registry` and applies the same guardrail + delegation pattern. **Implemented in HELIOS-103.**

`ResourceController` provides:
- Registry-based dispatch — looks up the correct `Provider` for each node's `EffectiveType()`.
- Operation validation — checks `ResourceCapability` before delegation (e.g., `Start` rejected for VPCs).
- Status guardrails — validates node status against lifecycle category before delegating.
- Optional interface dispatch — `Build()` delegates to `Builder`, `WaitForExit()` to `Waiter`.
- Multi-provider support — a single controller can dispatch to Docker + AWS + GCP simultaneously.

### 3.5 NodeFromService → provider translation

`NodeFromService` currently lives in `core.go` and translates `HService → Node` for Docker containers. This becomes the Docker provider's translation method:

```go
// In the Docker provider adapter
func (d *DockerProvider) TranslateService(svc model.HService) *compute.Node {
    // Current NodeFromService logic, with ResourceType=container
}
```

For AWS, an equivalent translation exists:
```go
func (a *AWSProvider) TranslateInstanceDef(def InstanceDef) *compute.Node {
    // Produces Node with ResourceType=ec2_instance, Properties from def
}
```

The construct system's `Construct.Resources()` produces `[]compute.Node` directly — constructs are the new authoring path; `NodeFromService` is the HCL→Docker bridge. Service expansion materializes provider constructs into `DesiredState` with canonical scoped identities; `DesiredState.Outputs` carries public construct outputs into plans so cross-service references resolve from provider outputs recorded in `ResourceState.Outputs`. Expansion is idempotent once `DesiredState.Expanded` is set.

### 3.6 CoreService → heterogeneous resource orchestration

`CoreService` currently assumes all nodes are containers in one provider. It evolves:

| Current behavior | Evolution |
|---|---|
| `GenGraph` builds graph from `[]HService` | Builds graph from `[]*compute.Node` with mixed resource types |
| `CreateCluster` creates one network then all containers | Creates resources in dependency order — networks before subnets before instances before containers |
| `ApplyPlan` dispatches create/update/destroy | Dispatches to the correct provider per resource type via `CompImpl` |
| `PlanUpdate` diffs against `DiffTarget` | Diffs against resource-type-aware targets (properties bag comparison, not just image/command) |

### 3.7 graph.ClusterGraph and graph.Plan → resource-type-aware

**Status: Implemented (HELIOS-120–124)**

`ClusterGraph` is now the unified resource graph for both legacy HService flows and construct-generated resources:

- **`FromNodes([]*compute.Node)`** — the primary bridge from `ClusterConstruct.Synthesize()` to execution ordering. Extracts deps from `DependsOn`, builds the DAG, validates (cycle/missing dep detection), and returns a `ClusterGraph`. This replaces the need for callers to manually construct dep maps and call `graph.New()` + `NewClusterGraph()`.

- **Validation:** `ValidateGraph(cg, ...NodeValidator)` checks structural validity (empty names, duplicate identities) and runs provider-specific `NodeValidator` callbacks. Returns `*ValidationError`.

- **Serialization:** `MarshalJSON`/`UnmarshalJSON` with `SchemaVersion` (currently 1). `UnsupportedVersionError` for forward compatibility. Deserialization cross-validates serialized nodes and topology entries, rejecting duplicate identities, missing dependencies, mismatched dependency edges, and cycles.

- **Inspection:** `ByType()`, `ByScope()`, `Dependencies()`, `Scopes()` for querying without provider execution.

- **Node serialization:** `compute.Node` and all nested types have JSON tags. `ResourceRef` values in `Properties` serialize with a `_ref` marker and round-trip through `infra.IsResourceRef()`; typed `ResourceRef` unmarshalling always restores the marker. Reference extraction, validation, dependency inference, and execution-time resolution recurse through maps, slices, and arrays; resolution uses canonical scoped identities and public construct outputs.

`DiffTarget` still exists for the legacy `Diff()` function. Future work: replace with `ResourceRevision`-based diffing that compares content hashes of full node definitions.

`Plan` and `PlanAction` are already resource-type-agnostic (name + op + reason). No changes needed.

---

## 4. Construct authoring layer

Constructs are the new authoring abstraction. A construct is a composable unit that produces resource definitions.

```go
type Construct interface {
    Name() string
    Resources() []*compute.Node
    Children() []Construct
}
```

A `NetworkConstruct` might produce:
```
Node{ResourceType: "vpc", Name: "main", Properties: {cidr: "10.0.0.0/16"}}
Node{ResourceType: "subnet", Name: "public-a", Properties: {cidr: "10.0.1.0/24", az: "us-east-1a"}, DependsOn: ["main"]}
Node{ResourceType: "subnet", Name: "public-b", Properties: {cidr: "10.0.2.0/24", az: "us-east-1b"}, DependsOn: ["main"]}
Node{ResourceType: "security_group", Name: "web-sg", DependsOn: ["main"]}
```

A `ComputeConstruct` might produce:
```
Node{ResourceType: "ec2_instance", Name: "worker-1", Properties: {instance_type: "t3.large"}, DependsOn: ["public-a", "web-sg"]}
```

Constructs compose: a `ClusterConstruct` contains a `NetworkConstruct` and a `ComputeConstruct`, and flattens their resources into a single dependency graph. `Flatten` clones each resource before applying scope, so reusing a construct in multiple clusters never mutates shared nodes. Property cloning recurses through arbitrary nested maps, slices, arrays, and typed variants while preserving `ResourceRef` markers; unsupported property shapes return an error from `FlattenWithError` rather than silently sharing mutable state. `FlattenWithError`, `ValidateConstruct`, `ClusterConstruct.Add`, `BaseConstruct.AddChild`, and `CollectOutputs` also report nil and typed-nil constructs/children as errors.

**Key constraint:** Constructs never import provider packages. They produce `compute.Node` values with `ResourceType` and `Properties`. The provider translates these into real API calls.

---

## 5. Package layout

```
pkg/
├── infra/                          # NEW — construct system core
│   ├── construct.go                # Construct interface, Scope, flatten
│   ├── resource_type.go            # ResourceType constants, IsStartable
│   ├── provider.go                 # Provider interface (evolves CtrlShim)
│   └── registry.go                 # Provider registry (type → provider mapping)
│
├── model/
│   ├── compute/
│   │   └── node.go                 # Node gains ResourceType, Properties, Scope, Outputs
│   ├── graph/
│   │   ├── cluster.go              # ClusterGraph — unchanged structurally
│   │   └── plan.go                 # DiffTarget evolves to property-hash comparison
│   ├── desired.go                  # DesiredState — unchanged
│   ├── observed.go                 # ObservedState — unchanged
│   ├── operation.go                # Operation — unchanged
│   └── revision.go                 # ClusterID, ConfigRevision — unchanged
│
├── controller/
│   ├── compute/
│   │   ├── compute.go              # CompImpl gains resource-type dispatch + provider registry
│   │   ├── docker.go               # DockerCtrl implements Provider for container/network/volume
│   │   ├── aws.go                  # Legacy AwsCtrl returns unsupported-operation errors (superseded by pkg/provider/aws/)
│   │   └── gcp.go                  # GcpCtrl implements Provider (future)
│   └── raft/                       # Unchanged — operation FSM
│
├── provider/
│   └── aws/                        # AWS infra.Provider + infra.Translator (EC2/IAM SDK v2)
│       ├── provider.go             # Provider struct, interface dispatch, registry integration
│       ├── config.go               # AWS config, endpoint override for emulator
│       ├── translate.go            # Translator impl, required property validation
│       ├── network.go              # VPC, Subnet, SecurityGroup, RouteTable operations
│       ├── instance.go             # EC2 instance lifecycle (startable)
│       ├── resources.go            # EBS, NetworkInterface, IAM Role, IAM Instance Profile
│       └── errors.go               # ProviderError wrapping, property helpers
│
└── service/
    └── core/
        └── core.go                 # CoreService evolves for heterogeneous resource graphs
```

---

## 6. What does NOT change

- **Raft FSM** — operation records, fencing tokens, idempotency, per-cluster serialization. These are execution-layer concerns independent of resource types.
- **Consul KV** — cluster infrastructure state, service registration, bootstrap coordination.
- **Proto.Actor** — leader/worker grains, build delegation. Workers execute tasks; the task may now be "create a VPC" instead of "build an image."
- **HCL evaluation** — `HManifest → HCluster → HService` parsing. HCL integration with constructs (HELIOS-160+) is a later phase.
- **CLI commands** — validate, plan, graph, up, down, apply, status.
- **Desired/observed state models** — `DesiredState`, `ObservedState`, `ObservedResource` already support `ResourceID` and provider-agnostic observation.

---

## 7. Migration path

The evolution is additive and backward-compatible at each step:

1. **Add `ResourceType` and `Properties` to `compute.Node`** (HELIOS-101/102). Zero value = `container`. All existing code works unchanged.
2. **Define `Provider` interface in `pkg/infra/`** (HELIOS-101/103). `CtrlShim` methods map 1:1. Docker implements it first.
3. **Add provider registry to `CompImpl`** (HELIOS-103). Falls back to current behavior for `container` type.
4. **Build construct framework** (HELIOS-110–114). Constructs produce `[]*compute.Node`. Can be tested without providers.
5. **Extend `CoreService` and `ClusterGraph`** (HELIOS-120–122). Heterogeneous graphs with resource-type-aware diffing.
6. **Implement AWS provider** (HELIOS-132). Plugs into the same `Provider` interface.
7. **Wire constructs → graph → provider → execution end-to-end** (HELIOS-140–141).

At no point does a parallel execution path exist. Each step extends the existing chain.

**Topological sorting:** Both `PlanExecutor` and `BuildInfraGraph` delegate to `model/graph.Graph.Levels()` for dependency ordering. The executor uses `Reverse().Levels()` for delete ordering. There is one topo-sort implementation (`model/graph`), not three.

**Concurrency control:** `PlanExecutor` and `InfraPlanner` share bounded lock striping for `ClusterResourceState`. Executor provider calls run outside that lock; a per-resource lock serializes lifecycle operations on the same resource without reducing parallelism across independent resources.

---

## 8. Test fixtures (`pkg/infra/testfixtures.go`)

Deterministic test infrastructure for reconciliation, planning, and provider behavior without live cloud accounts.

### FakeProvider

Configurable provider that simulates any resource state:

- **Per-resource behavior** — `FakeResource` entries control status (found/not-found/unknown), health (healthy/unhealthy/unknown), attributes, and per-operation errors (CreateErr, InspectErr, RemoveErr, etc.).
- **Latency injection** — `SetCreateDelay(d)` / `SetInspectDelay(d)` for timeout testing with context cancellation.
- **Dynamic state** — Create adds resources, Remove deletes them, so multi-step reconciliation flows work naturally.

### State fixture builders

- **`DesiredStateFixture(cluster, revision, ...resources)`** — builds `*model.DesiredState` with typed `DesiredResourceFixture` entries (name, provider, image, command, ports, dependencies).
- **`ResourceStateFixture(cluster, ...entries)`** — builds `*model.ClusterResourceState` with `ResourceStateEntry` entries (name, provider, provider ID, status, observation, health, error).

### Test coverage (HELIOS-070)

| Test | What it verifies |
|---|---|
| PresentResource, MissingResource, UnhealthyResource, UnknownResource, ChangedResource | FakeProvider inspection states |
| InspectError, CreateError, CreateSuccess, RemoveSuccess | FakeProvider operation outcomes |
| InspectTimeout, CreateTimeout | Context-based timeout behavior |
| List | Only found resources are listed |
| DesiredStateFixture, ResourceStateFixture | Builder correctness |
| UncertainObservationBlocksDestruction | Unknown observations block reconciliation when changes are pending |
| DeterministicPlan_AddResource, DeterministicPlan_RemoveOrphan | Plan determinism |
| ConstructComposition_NoProvider | Construct synthesis without provider execution |
| InfraGraph_Deterministic | Topological ordering in resource graphs |

### Concurrency and failure tests (HELIOS-071)

`pkg/infra/concurrency_test.go` — 15 tests, all pass with `-race`.

| Test | What it verifies |
|---|---|
| SimultaneousApplySameCluster_OneWins | Concurrent reconciliation of same cluster completes without deadlock |
| IndependentClusters_NoCrossContamination | Parallel reconciliation of different clusters produces correct, isolated results |
| ApplyVsDestroy_FSMSerializes | Concurrent apply and destroy produce valid, non-panicking operation records |
| ContextCancellationInterruptsExecution | Cancelled context interrupts in-flight provider operations |
| StaleWorkerRejectedAfterFailover | Worker guard rejects stale fencing tokens after coordinator change |
| StaleLeaderCannotOverwriteNewGeneration | Lower fencing token cannot usurp a higher-generation coordinator |
| DuplicateOperationDedup | Concurrent identical submissions each produce unique operation IDs |
| DuplicateTaskDispatch_IdempotentTerminal | Terminal task status rejects duplicate transitions |
| ObservationFailure_GracefulDegradation | Inspect errors block reconciliation instead of causing destructive actions |
| ResumeAfterPartialFailure | ResumeOperation skips succeeded tasks and retries only failed ones |
| OperationStateMachineEnforced | All valid/invalid operation transitions tested |
| TaskStateMachineEnforced | All valid/invalid task transitions tested |
| ReconcilerBackoffAfterFailures | Consecutive failures increase backoff; ShouldReconcile respects backoff |
| WorkerGuardConcurrentAccess | Concurrent acquire/release/heartbeat/health-check with no data races |
| PausedClusterBlocksReconciliation | Paused clusters return paused status; resume re-enables reconciliation |
