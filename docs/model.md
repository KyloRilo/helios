# Model Layer

Domain types, HCL config parsing, compute node model, eval engine, and dependency graph/plan system. Everything here is pure data — no runtime dependencies on Docker, Consul, or Proto.Actor.

---

## Config Hierarchy

> `pkg/model/config.go`

HCL manifests are parsed into a `HManifest > HCluster > HService` hierarchy. All config types embed `HConfig` and implement the `Config` interface (`IsValid() (bool, error)`).

- **HManifest** — top-level, contains `[]HCluster`. Max 1 cluster allowed.
- **HCluster** — named cluster with `[]HService` plus in-memory `Secrets` declaration metadata, structured `SecretRefs`, warnings, and an optional ownership error. Validates name, services, the dependency graph, declaration names/namespaces/fields, and service secret references; `Secrets`, `SecretRefs`, `SecretWarnings`, and `SecretOwnershipError` remain `json:"-"` on the HCL-facing type. See [HCL Config](hcl-config.md) for the healthcheck and secret schemas.
- **HService** — a container definition. Must have `Image` XOR `Build`. Supports optional sub-blocks `Healthchecks` (repeatable labeled block), `Resources`, and `Build` (context, dockerfile, args, target). Valid restart policies: `""`, `no`, `always`, `on-failure`, `unless-stopped`. Structured env/build-arg references are carried in `SecretEnvRefs`/`SecretBuildArgRefs` for persistence and revision identity while plaintext values remain excluded from revision normalization. See [HCL Config](hcl-config.md) for the healthcheck schema.
- **LeaderConfig** / **WorkerConfig** — separate top-level configs for node binaries. Leader has `Name`, `ClusterName` (shared Proto.Actor cluster name, defaults to `"helios"`), `Host`, `Port`, `NodeID`, `RaftDir`, `RaftBind`, `Bootstrap`, `RaftPeers`, `OTLPEndpoint` (optional OTLP gRPC endpoint for telemetry export, e.g. `"otel-collector:4317"`), `VaultAddr`, `VaultToken`, `ManifestPath` (when set, triggers bootstrap mode — the leader creates all infrastructure from this manifest file), `Healthchecks`, and optional `DesiredStateRetention` (`desired_state_retention` in HCL, valid range 1–100; omitted or zero resolves to the default 10). Worker has `Name`, `ClusterName`, `Host`, `Port`, `ProjectDir` (path to mounted project directory for builds).
- **ClusterState** (`state.go`) — serializable cluster state for CLI persistence. Contains optional `ClusterID` and `Revision` fields (omitted in legacy data), cluster name, network name, manifest path, and `[]NodeState` (name, container ID, status, dependencies). Methods: `UpdateNodes`, `Save`, `LoadState`, `RemoveState`. State files live in `.helios/<cluster>.state.json`. `MigrateState(clusterName, src, dst StateStore)` copies from one store to another; `MigrateStateContext` adds cancellation checks around the load, destination write, and best-effort source removal, while destinations implementing `ContextStateStore` (`SaveContext`/`RemoveContext`) can stop between individual key writes. Once the destination save succeeds it is authoritative; source cleanup is best-effort so a local file removal failure cannot strand bootstrap. This is used to rotate from file-based to Consul KV during bootstrap while stopping persistence if the bootstrap lease is lost. `NewFileStateStoreWithDir(dir)` creates a file store at a custom directory (used inside bootstrap containers). `StateStore`, `DesiredStateStore`, and `ResourceStateStore` interfaces are defined here; their Consul key layout, CAS behavior, and retention semantics are documented in [Consul KV State Store](clustering.md#consul-kv-state-store), with `DefaultDesiredStateRetention = 10`.
- **Cluster Identity and Revision** (`revision.go`) — `ClusterID(name)` returns a deterministic UUID v5 for a cluster name (fixed Helios namespace). `ConfigRevision(HCluster)` returns a `sha256:` content hash of a canonically normalized cluster config. Normalization sorts services by name, maps by key, and string slices alphabetically, ensuring equivalent configs always produce the same hash regardless of declaration or iteration order. All deployment-relevant fields are included. Provider identity is included only when it adds information: `""` and `"docker"` are equivalent and preserve the pre-HELIOS-301 hash representation, while non-default providers alter the revision (HELIOS-301/#140). `ResourceRevision(*compute.Node)` computes a SHA-256 content hash of an individual resource's complete definition: identity/scope, resource type, image/build context, command/entrypoint, env, ports, volumes, labels, networks, dependencies, tags, healthchecks, resources, and typed properties. Properties use canonical JSON with sorted keys so booleans, strings, numbers, arrays, maps, and `ResourceRef`-shaped values retain type distinctions and remain stable across JSON round-trips. Runtime state (Id, Status, Outputs, timestamps) is excluded. `ResourceRevisionForDesired(DesiredResource)` uses the same canonical node hash as `ResourceRevision` for the legacy `""`/`"docker"` default, preserving existing hashes and planner noop behavior across upgrade; non-default providers are hashed with the canonical node so provider-only changes and different non-default providers are distinguishable. Because provider identity was omitted for every provider before HELIOS-301, old non-default state has the same legacy hash as old default state. The planner therefore also uses the recorded `ResourceState.Provider` as a migration discriminator: old non-default state changing to desired `""`/`"docker"` updates even though the hashes collide, while genuinely unchanged default state stays noop. Non-default provider state may thus plan one update when the provider first changes, including a change to the default; this one-time transition does not apply to genuinely unchanged default-provider state. `ConfigRevision` cannot identify that old non-default-to-default transition from config alone because the pre-change config hash also omitted provider; the planner's per-resource recorded provider covers it. `ResourceRevision(compute.Node)` intentionally keeps its runtime node input shape and therefore does not include provider. `desiredRevisionForResource` preserves synthetic/legacy non-SHA revisions for backward compatibility, including bypassing the provider migration discriminator. Multi-healthcheck revision coverage beyond the existing canonical healthcheck list remains HELIOS-265.
- **Operation and Task Lifecycle** (`operation.go`) — `Operation` represents a durable mutating request (apply/destroy/refresh) with globally unique ID, cluster identity, revision reference, idempotency key, fencing token slot, and schema version. `IdempotencyKeyFor(cluster, opType, revision)` derives a deterministic SHA-256-based key; `NewOperation` populates it automatically. `NewOperationWithKey` accepts a caller-supplied key for client-driven dedup. `InfraPlan` may carry an explicit idempotency key; the executor uses it instead of the revision-derived key. Otherwise the revision-derived key is suffixed with `ClusterResourceState.Incarnation`, so the same operation cannot replay across create/teardown lifetimes even when config revisions match. `PayloadFingerprint()` hashes cluster identity, operation type, revision, and the sorted set of task resource/action intents for conflict detection. State machine: `Pending → Accepted → Running → {Succeeded, Failed, Interrupted, NeedsIntervention}` with `Rejected`/`Superseded` from earlier states. `Task` represents a unit of work within an operation (per-resource action) with its own state machine: `Pending → Dispatched → Running → {Succeeded, Failed, Unknown}` with `Skipped`. All transitions are enforced by `Transition()` which rejects invalid moves. Terminal states (`IsTerminal`) are distinguished from retryable (`IsRetryable`: `Interrupted` for ops, `Unknown` for tasks). Timestamps tracked at each lifecycle boundary. Helper methods: `AddTasks`, `TaskByID`, `TaskByResource`, `PendingTasks`, `AllTasksTerminal`, `HasFailedTasks`. `Operation.Clone()` and `Task.Clone()` deep-copy tasks and pointer timestamps for isolation at FSM/snapshot boundaries. JSON-serializable with no fields for secret values.
- **Observed State Model** (`observed.go`) — `ObservedState` is a point-in-time snapshot of what a provider reports about a cluster's resources. Each `ObservedResource` carries a `ResourceID` (same as desired), provider-native ID, `ObservationStatus` (`found`/`not_found`/`unknown`), `ResourceHealth` (`healthy`/`unhealthy`/`degraded`/`unknown`), observed attributes (`Attrs` map), observation timestamp, source, and optional error. `unknown` status explicitly represents provider errors/timeouts and must NOT be treated as deletion. `Declared` flag distinguishes managed resources from orphans (found but undeclared). `CorrelateWithDesired()` marks each resource declared/undeclared by canonical key and adds `not_found` entries for desired resources missing from observation. Query methods: `PresentResources()`, `UnknownResources()`, `Orphans()`, `ResourceByName()` (canonical or unambiguous bare name), `ResourceMap()` (canonical-key indexed). Constructors: `NewFoundResource`, `NewNotFoundResource`, `NewUnknownResource`. JSON round-trip via `Marshal()`/`UnmarshalObservedState()`. `Attrs` is a generic provider-defined map; example keys are not universal. See the [Docker observation key contract](compute-controller.md#generalized-provider-system) for Docker's supported `status`/`image` keys and intentionally absent `ports`/`env`.
- **Resource State Model** (`resource_state.go`) — `ResourceState` is the unified state of a single infrastructure resource, tying together desired config, observed provider state, and execution metadata. Fields: `ResourceID`, `Provider`, `ProviderID` (assigned after creation), `ResourceType`, `ResourceStatus`, `DesiredRev`, `LastObservation` (`ObservationSnapshot`), `LastOperation` (`OperationRef`), `Outputs` (provider-generated values available to downstream references), timestamps. `ResourceStatus` lifecycle: `pending → creating → active → updating/drifted/destroying → destroyed/failed`, with `unknown` for unresolvable states. State machine enforced by `Transition()` which rejects invalid moves via `validResourceTransitions` map. Failed and unknown states allow recovery transitions (retry). `IsTerminal()` returns true only for `destroyed`. `IsActionable()` returns true for states that accept new operations (pending/active/drifted/failed). `ClusterResourceState` holds all resource states for a cluster plus an `Incarnation` UUID that changes each time the cluster is created from scratch (legacy state receives one before teardown). Teardown idempotency is scoped to that incarnation so a later create/teardown lifetime cannot reuse an earlier lifetime's destroy operation, while retries within one lifetime still deduplicate. Query methods: `ResourceByName` (canonical key), `ResourceMap` (keyed by canonical key), `ActiveResources` (non-terminal), `FailedResources`, `UpsertResource` (add-or-replace by canonical key). JSON round-trip via `Marshal()`/`UnmarshalClusterResourceState()`. `ResourceStateStore` interface (`state.go`): `SaveResourceState` (whole cluster), `LoadResourceState`, `SaveSingleResourceState` (per-resource with CAS concurrency), `DeleteResourceState`. Implemented by `ConsulStateStore`; key layout and CAS semantics are canonical in [Consul KV State Store](clustering.md#consul-kv-state-store).
- **Desired State Model** (`desired.go`) — `DesiredState` is the normalized, versioned representation of what a cluster should look like, produced from HCL evaluation via `NewDesiredState(HCluster)`. Each resource has a stable `ResourceID` (cluster + scope + name), a provider tag (defaulting to `"docker"` when omitted), a `ResourceType` (defaults to `"container"` via `EffectiveType()`), a `ServiceSpec` containing container/service-specific fields, and an optional `Properties map[string]any` for provider-specific configuration (e.g., VPC CIDR blocks, instance types). `DesiredState.Outputs` maps public construct aliases to concrete resources/output keys, and `Expanded` makes expansion idempotent. `HService.Provider` is configurable via HCL and defaults to Docker. `ResourceID.Scope` supports hierarchical construct scoping (e.g., `network/subnets`); `String()` renders as `cluster/scope/name` when scope is set, `cluster/name` otherwise. `QualifiedName()` returns `scope/name` or just `name`, and `Key()` is the canonical per-cluster identity used by graph/state/plan/observation maps. Bare-name lookups are compatibility-only and succeed only when unambiguous. `ResourceID.Cluster` is the cluster name in both HCL-derived and expanded resources (`ClusterID` remains the deterministic UUID). The model carries `ClusterID` and `Revision` from HELIOS-002, plus a `Secrets` declaration-metadata slice that persists only names, namespaces, instances, fields, value-presence flags, and structured references—never value material—so snapshot revision validation can rebuild the same identity after JSON round trips. Bridge methods: `DiffTargets()` produces `graph.DiffTarget` input for the legacy `graph.Diff` compatibility engine, `ToHServices()` converts resources back for code expecting HCL-originated types, `ToHCluster()` additionally restores declaration metadata and service-level env/build-arg references for revision recomputation without sensitive values, `DependencyMap()` returns the canonical key graph with dependency references resolved relative to scope, `ResourceMap()` returns a canonical-key-indexed lookup, and `Lookup()` supports canonical or unambiguous bare-name lookup. `DiffTargets()` and `DependencyMap()` are not the production CLI plan path: `helios plan` sends a snapshot to the leader, which expands the desired state and calls `infra.InfraPlanner.Plan` (see [CLI & TUI](cli-tui.md#protoactor-client-commands) and [Service Orchestration](service-orchestration.md#coreservice)). JSON round-trip via `Marshal()`/`UnmarshalDesiredState()`. Secret values are stored as references (e.g. `vault:secret/...`), not resolved values. Persisted through `DesiredStateStore`; the Consul key layout, transaction boundaries, and retention behavior are canonical in [Consul KV State Store](clustering.md#consul-kv-state-store). `SchemaVersion` field (currently 1) enables forward-compatible deserialization; `UnmarshalDesiredState` rejects versions newer than supported, accepts version 0 (legacy/missing field). `CoreService.PlanUpdate` and `ApplyPlan` accept `*DesiredState`. The CLI serializes the evaluated `DesiredState` into `PlanUpdateRequest`/`ApplyPlanRequest` with a revision and SHA-256 snapshot digest; `LeaderService` treats that snapshot as authoritative, validates its structure/revision/digest and cluster identity (`ClusterName` plus deterministic `ClusterID` must match the receiving leader's configured cluster), and never re-reads the manifest on the production path (preserving CLI variable overrides). Legacy path-only requests are still converted via `NewDesiredState()` and are subject to the same cluster identity check. `CoreService.PlanUpdate` expands and provider-validates before planning; `handleApplyPlan` validates and plans before persisting desired state, Core persists desired intent again before provider mutation, and old revisions are pruned after the successful desired write (create and apply).

- **Desired-State Retention** (`retention.go`) — `DesiredStateRetentionPolicy` validates the bounded retention count (`MinDesiredStateRetention = 1`, `MaxDesiredStateRetention = 100`, default 10); zero is normalized to the default for optional config compatibility. `RevisionProtector` supplies additional protected revision IDs; the default `NoopRevisionProtector` deliberately supplies no in-flight/recovery/rollback pins. PR #116 is merged into the current base, but this change does not wire its durable operations into the protector, so no durable in-flight/recovery protection is claimed here. `DesiredStateRevisionPruner` is the policy-aware store seam used by Core, while the older `DesiredStateStore.PruneDesiredStateRevisions` method remains for compatibility. `DesiredStateRetentionStatus` carries retained count, configured policy, prune activity, and failures to leader status. Canonical prune ordering, CAS behavior, and protection semantics live in [Consul KV State Store](clustering.md#consul-kv-state-store).

- **Convergence Model** (`convergence.go`) — `ComputeConvergence(clusterName, desired, resources, now)` compares `DesiredState` against `ClusterResourceState` to produce a `ConvergenceReport`. Per-resource status: `converged` (active + found), `missing` (not in resource state, pending, or observed not_found), `changed` (drifted or failed), `unhealthy` (unhealthy/degraded health), `orphaned` (in resource state but not desired, non-terminal only), `unknown` (observation unknown or unresolvable). Cluster-level `ConvergenceStatus`: `converged` (all resources converged), `drifted` (any missing/changed/orphaned), `incomplete` (unhealthy but no drift), `unknown` (any unknown or no resources). Stale detection: observations older than `StalenessThreshold` (5 minutes) are flagged. `ConvergenceSummary` holds counts by status plus stale count. Either input can be nil — the report degrades gracefully. `FormatConvergenceReport()` produces human-readable text output. Used by the leader's `handleConvergence` handler (reads desired + resource state from Consul KV) and exposed via `ConvergenceRequest`/`ConvergenceResponse` proto messages and the CLI `convergence` command.

Each config type has `Parse*()` (from string) and `Read*File()` (from disk) constructors.

## Actor Service Interface

> `pkg/model/model.go`

`ActorService` defines `GetServiceName()` and `Receive(actor.Context)`. `BaseService` provides a default no-op implementation via `NewBaseActorService(name)`. Both `CoreService` and `LeaderService` embed this.

---

## Compute Node

> `pkg/model/compute/node.go`

The `Node` struct is the universal resource representation for all infrastructure resource types (containers, networks, VPCs, instances, volumes, etc.). It carries resource identity (`Name`, `Id`, `Scope`), lifecycle state (`Status`), resource type (`ResourceType`), container-specific configuration (image, ports, env, volumes, healthchecks, resources), provider-specific properties (`Properties map[string]any`), and execution outputs (`Outputs map[string]string`). `Healthchecks` retains the full HCL-derived collection; the legacy singular `Healthcheck` points at the `test`-type entry selected for the Docker runtime (or the first entry when no `test` check exists).

`ResourceType` identifies the kind of infrastructure resource. Zero value defaults to `container` (via `EffectiveType()`). `IsStartable()` returns true for types with Start/Stop semantics (container, ec2_instance); false for create/destroy-only types (vpc, subnet, security_group, etc.).

`Properties` carries provider-specific configuration that doesn't fit common fields (e.g., `SubnetCIDR`, `InstanceType`, `AvailabilityZone`). Accessed via `GetProperty(key)` and set via `WithProperty(key, value)` or `WithProperties(map)`.

`Outputs` stores provider-generated values populated during execution (e.g., `vpc_id`, `subnet_id`, `private_ip`). Accessed via `GetOutput(key)` and `SetOutput(key, value)`.

`Scope` records the hierarchical position in a construct tree (e.g., `prod/network/public`).

**Serialization:** All `Node` fields carry JSON tags (`json:"field_name,omitempty"`). Nested types (`Context`, `Healthcheck`, `Resources`) also have JSON tags. Full JSON round-trip is supported for both the legacy singular `healthcheck` field and the plural `healthchecks` collection; legacy singular JSON is migrated into the plural collection on decode. `Healthchecks`, `SetHealthchecks`, `ToCompute`/`FromCompute`, construct flattening, desired-resource cloning, and revision normalization deep-copy healthcheck argument slices so callers cannot mutate shared state. Full JSON round-trip also covers `Properties map[string]any` containing `ResourceRef` values (which serialize with a `_ref` marker and can be recognized post-deserialization via `infra.IsResourceRef()`). Typed `ResourceRef` unmarshalling restores the `_ref` marker even when it is omitted in the source JSON.

**Construction** uses the functional options pattern: `NewNode(opts ...NodeOption)` where each `With*` function sets a field. `NewNode` starts with `Status = Ready`; an explicit `WithStatus(Init)` is preserved rather than being rewritten to `Ready`.

### Lifecycle Categories

`LifecycleCategory` distinguishes resources with full Start/Stop semantics from create/destroy-only resources. `ResourceType.LifecycleCategory()` returns the appropriate category.

**Full lifecycle** (containers, EC2 instances — `IsStartable() == true`):
```
Init → Ready → Created → Up → Down → Destroyed
                  ↓        ↓     ↑
                  └→ Updating → Up
Error ← (any state) → Ready | Destroyed
```

**Create/destroy only** (VPC, subnet, security group, network, volume, IAM — `IsStartable() == false`):
```
Init → Ready → Created → Destroyed
Error ← (any state) → Ready | Destroyed
```

`ValidTransitions(rt)` returns the transition map for a resource type. `IsValidTransition(rt, from, to)` checks whether a specific transition is valid.

Status constants are defined in the model layer. Lifecycle-operation guardrails are shared by the legacy `pkg/controller/compute` guardrail and the newer `pkg/infra.ResourceController`: both delegate to `LifecycleStatuses(rt, op)` / `CanPerformLifecycleOperation(rt, status, op)` in `pkg/model/compute`. Start/Stop are rejected for non-startable resource types.

Unsupported transitions are rejected rather than silently applied: `IsValidTransition` returns `false`, and controller lifecycle guards return an error identifying the node, action, actual status, and expected statuses. Infrastructure execution records `ResourceState.Transition` failures in the action result's `Error` field so the caller can surface them to the user.

---

## Error Types

> `pkg/model/errors/errors.go`

- **`InvalidNodeStatus`** — returned by the controller layer when a node action is attempted in a disallowed state. Contains `NodeName`, `NodeStatus`, `Expected` statuses, and `Action`.
- **`BaseError`** — has an `ErrorCode` and `Err`, but is essentially unused outside its own test.

---

## HCL Eval Engine

> `pkg/model/eval/eval.go`

Two entry points: `BuildEvalContext(src, filename)` returns an eval context + body; `BuildFileEvalContext(path, src)` returns just the context. Both run the same pipeline:

1. **Parse** HCL source
2. **Variables** (`extractVariables`) — `variable` blocks resolved from their `default` attribute (no external injection). Populates `var.*` namespace. Variables marked `sensitive = true` are stored only in an evaluator-private map and omitted from `var`, so dynamic traversal and whole-object functions cannot read them; direct, indexed, whole-`var`, and function use outside `secret.value` is rejected.
3. **Locals** (`extractLocals`) — topologically sorted by inter-local dependencies, then evaluated incrementally. Populates `local.*` namespace.
4. **Objects** (`extractObjects`) — `object` blocks define file artifacts inline. Each object uses `objectBlock`/`objectDef` structs and resolves to a path: `source` references an existing file (resolved relative to manifest dir via `resolveObjectPath`), `body` writes content to `.helios/tmp/` via `writeObjectTempFile`, which replaces an existing target via same-directory temp file + atomic rename and leaves the file mode `0644`. Supports `for_each` iteration (produces a `cty.TupleVal` of path objects). Populates `object.*` namespace.
5. **Secrets** (`extractSecretDefinitions`) — cluster-scoped `secret` blocks produce declaration metadata and an unforgeable capsule namespace (`secret.*`). Value material is accepted only as a direct sensitive-variable traversal (optionally indexed by `each.key` or a literal) and returned separately in `SecretInputs`, keyed by cluster/namespace/name/instance. Reference-only declarations are valid offline. Sensitive values never enter the eval context, bindings, or normalized revision input.
6. **Secret reference validation** (`ValidateStaticSecretReferences`) — runs before dynamic expansion so statically visible references, including forward and cross-cluster forms, cannot be hidden by materializing mixed `each.*`/secret expressions into literals. Dynamic instance expressions (for example `secret.tenant[each.key].token`) expose only their static prefix during this pass and are validated after expansion, once `each.*` has become a literal key; the full `ValidateSecretReferences` pass then checks existence, fields, scope, and source-order identity. Unknown, cross-cluster, and forward references fail in either pass.
7. **Dynamic blocks** (`expandDynamicBlocks`) — `dynamic "type" { for_each = ... content { ... } }` expanded in-place. Supports list, map, and number iteration with `each.key`/`each.value`. Secret references are rejected in `for_each`, labels, and all content fields except `service.environment` and `service.build.args`, which are validated and bound as structured refs. Label expansion rejects non-string values without panicking.
8. **Resource refs** (`extractResourceRefs`) — `service` and `cluster` block labels registered as string values (e.g., `service.db` → `"db"`).

**Functions available:** `format`, `join`, `upper`, `lower`, `replace`, `split`, `trimspace`, `substr`, `strlen`, `concat`, `coalesce`, `lookup` (map key with default), `range` (generate `[0..n-1]`), `jsonencode` (serialize a value to JSON string).

---

## Graph & Plan Engine

### Graph (DAG)

> `pkg/model/graph/graph.go`

`Graph` is a directed acyclic graph built from a dependency map. Uses Kahn's algorithm for topological sort and level computation. Key methods: `TopoSort()`, `Levels()` (parallel-execution tiers), `Reverse()` (for teardown ordering), `Roots()`, `Dependents()`. Returns `CycleError` or `MissingDepError` on invalid input.

### ClusterGraph

> `pkg/model/graph/cluster.go`

Binds a `Graph` topology to `compute.Node` objects. Provides `Levels()` (startup order) and `ReverseLevels()` (teardown order) returning `[][]*compute.Node`. Construction validates that topology nodes and compute nodes match 1:1.

**`FromNodes([]*compute.Node) (*ClusterGraph, error)`** — The primary bridge from construct synthesis to execution ordering. Nodes are keyed by `compute.ResourceKey(scope/name)`, and duplicate scoped identities are rejected instead of collapsing in a map. Dependency references resolve against the referring node's scope, then its parent scope, then a unique bare name across the graph. This is the entry point for construct-generated resources: `ClusterConstruct.Synthesize()` → `FromNodes()` → `ClusterGraph`.

**Validation:** `ValidateGraph(cg, ...NodeValidator) error` validates a graph independently of provisioning — checks for empty names, duplicate identities (scope-qualified), and runs optional `NodeValidator` callbacks for provider-specific checks. Returns `*ValidationError` with all failures.

**Serialization:** `ClusterGraph` implements `json.Marshaler`/`json.Unmarshaler`. Serialized form includes `SchemaVersion` (currently 1), node data, and dependency edges. `UnsupportedVersionError` returned for unknown versions. Unmarshalling requires the node list and dependency map to agree exactly: duplicate scoped identities, missing or extra topology entries, dependency mismatches, unknown dependencies, and cycles are rejected before the graph is accepted.

**Inspection:** `ByType(ResourceType)`, `ByScope(scope)`, `Dependencies(name)`, `Scopes()` — query nodes by type, scope, direct dependencies, or enumerate distinct scopes. All return sorted results. No provider execution required.

### Plan & Diff

> `pkg/model/graph/plan.go`

`Diff(desired, desiredDeps, current)` compares a desired `[]DiffTarget` against a `ClusterGraph` and produces a `Plan` with actions: `OpCreate`, `OpUpdate`, `OpDestroy`, `OpNoop`. Actions are organized into dependency-respecting levels.

The legacy `graph.Diff` path still only diffs 5 fields: image, command, entrypoint, restart, replicas. The HELIOS-269 leader-backed CLI path does not call it: `helios plan` uses the leader's `InfraPlanner` path, so `DiffTargets()` is no longer the production CLI plan path. The infra planner uses `ResourceRevision` for full resource-definition comparison; `DiffTarget` field-by-field comparison remains a legacy compatibility API for direct callers and tests. `ResourceRevision` covers all deployment-relevant node fields; the desired-resource wrapper used by the planner additionally covers non-default effective providers so provider-only changes cannot silently noop, while the legacy `""`/`"docker"` default keeps its pre-HELIOS-301 hash for upgrade compatibility (HELIOS-301/#140).

---

## Known Issues

- **`OptionsApplier` interface mismatch** (`compute/node.go`) — interface signature doesn't match `NodeOption.Apply`; never satisfied
- **Limited plan diff** (`graph/plan.go`) — only compares 5 of 20+ node fields
- **`WorkerConfig` minimal** (`config.go`) — has `Name`, `ClusterName`, `Host`, `Port`, `ProjectDir` but no custom validation
- **`BaseError` unused** (`errors/errors.go`) — unexported `error()` method and `ErrorCode` never used
- **`HService.ID` unpopulated** (`config.go`) — no HCL tag, never set
- **No external variable injection** (`eval/eval.go`) — variables must have defaults; no runtime override mechanism
- **`BuildFileEvalContext` redundancy** (`eval/eval.go`) — nearly identical to `BuildEvalContext` but drops body return
