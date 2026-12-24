---
type: module
status: current
source_paths:
  - pkg/model/model.go
  - pkg/model/desired.go
  - pkg/model/healthcheck.go
  - pkg/model/observed.go
  - pkg/model/resource_state.go
  - pkg/model/retention.go
  - pkg/model/revision.go
  - pkg/model/convergence.go
  - pkg/model/state.go
  - pkg/model/operation.go
  - pkg/model/operation_clone.go
  - pkg/model/compute/node.go
  - pkg/model/compute/healthcheck.go
  - pkg/model/compute/identity.go
  - pkg/model/errors/errors.go
  - pkg/model/desired_test.go
  - pkg/model/observed_test.go
  - pkg/model/resource_state_test.go
  - pkg/model/revision_test.go
  - pkg/model/convergence_test.go
  - pkg/model/operation_test.go
  - pkg/model/secret_redaction_test.go
  - pkg/model/state_test.go
  - pkg/model/state_migrate_test.go
  - pkg/model/compute/node_test.go
  - pkg/model/compute/healthcheck_test.go
  - pkg/model/errors/errors_test.go
  - pkg/infra/planner.go
  - pkg/infra/drift.go
  - pkg/infra/observer.go
  - pkg/infra/executor.go
  - pkg/infra/planner_test.go
  - pkg/infra/drift_test.go
  - pkg/infra/operation_executor.go
  - pkg/infra/recovery.go
  - pkg/infra/observer_test.go
  - pkg/infra/operation_executor_test.go
  - pkg/infra/recovery_test.go
  - pkg/infra/secret_resolver_test.go
  - pkg/controller/compute/compute.go
  - pkg/controller/compute/docker.go
  - pkg/controller/compute/docker_test.go
  - pkg/provider/docker/provider.go
  - pkg/provider/docker/provider_test.go
  - pkg/service/core/healthcheck_agreement_test.go
  - pkg/service/leader/leader.go
  - docs/model.md
  - docs/architecture-baseline.md
verified: 2026-12-24
verification: source-verified
tags:
  - state
  - providers
---

# Domain Model

The model package describes **what should exist**, **what providers report**, **what Helios has recorded**, and **whether those views agree**. It is data and transition logic, not a store, provider, or orchestration loop. The major relationships are:

```text
HCluster ──NewDesiredState──> DesiredState ──DesiredResource.ToNode/CanonicalNode──> compute.Node
                                      │                                               │
                                      │                                               ├─ lifecycle guards
                                      │                                               └─ ResourceRevision
                                      ▼
                           ClusterResourceState ◀── RecordObservation ── ObservedState
                                      │
                                      └── ComputeConvergence ──> ConvergenceReport

Operation ──RecordOperation──> ResourceState.LastOperation
```

The runtime handoffs connect those model views without implying one transaction:

```text
DesiredState ───────────┐
ClusterResourceState ───┼──InfraPlanner──> InfraPlan ──PlanExecutor──> provider mutation
ObservedState (optional)┘                                              │
                                                                       └─ recordSuccess ──> DesiredRev/Outputs/LastOperation
ClusterObserver ──RecordObservation──> ResourceState.LastObservation
```

The planner reads desired and recorded state plus an optional observation; the executor mutates providers and records resulting metadata, while observation independently refreshes evidence. `ComputeConvergence` is a read-only comparison over desired and recorded state. Cross-store atomicity and hydration belong to HELIOS-277; planning and execution sequencing belong to HELIOS-280.

**Implementation trackers and remaining edges:** see [Revision inputs and exclusions](#revision-inputs-and-exclusions) for provider revision coverage and [Forward canonical-note handoffs](#forward-canonical-note-handoffs) for ownership. All healthchecks are covered on current master by HELIOS-265 / PR #127. Effective-provider revision coverage is current-master behavior from HELIOS-301 / [#140](https://github.com/KyloRilo/helios/issues/140), merged as [PR #157](https://github.com/KyloRilo/helios/pull/157) at `b08f1231f585f5b933d16c8700be004b8a2cadc9`; Docker observation coverage is current-master behavior from HELIOS-302 / [#141](https://github.com/KyloRilo/helios/issues/141), merged as [PR #158](https://github.com/KyloRilo/helios/pull/158) at `ee0fa57d0345b9c73db31727ef69e285c60f7912`. The remaining boundaries are legacy-hash migration, provider-independent synthetic revisions, and intentionally absent Docker `ports`/`env` attrs.

`ResourceID` joins the views: cluster name plus optional scope plus resource name. Its `Key()` is the scope-qualified per-cluster key (`scope/name`, or bare `name` when unscoped); `String()` additionally prefixes the cluster name. `ClusterID` is a different identity: a deterministic UUID v5 derived from the cluster name. Scope, canonical keys, references, and provider-native identity belong to the canonical **Constructs and Resource Identity** note (HELIOS-276). Graph topology and traversal belong to **Graph and Planning** (HELIOS-275). Durable placement, hydration, and consistency between stores belong to **State Ownership and Consistency** (HELIOS-277); this note does not define those boundaries.

## Terminology and section map

This note uses the following terms as distinct views, not synonyms:

| Term | Short meaning | Canonical section |
|---|---|---|
| `DesiredState` / `DesiredResource` | Normalized intended cluster configuration and its per-resource definitions. | [Desired state](#desired-state-the-normalized-intent) |
| `ObservedState` / `ObservedResource` | Provider-reported evidence, including `found`, `not_found`, and `unknown`. | [Observed state](#observed-state-what-a-provider-reported) |
| `ResourceState` / `ResourceStatus` | Durable working record and its lifecycle (`pending`, `active`, `failed`, and so on). | [Resource state](#resource-state-the-durable-working-record) |
| `Operation` / `Task` | Requested mutation and its per-resource units of work. | [Operation state](#operation-state-the-record-of-requested-mutation) |
| `ConvergenceReport` | Read-only comparison of desired state with recorded resource state. | [Convergence](#convergence-comparing-desired-with-recorded-state) |
| `ResourceRevision` | Hash of one canonical node definition, used to detect per-resource change. | [Revision inputs](#revision-inputs-and-exclusions) |
| `InfraPlan` / `InfraOpUnknown` | Planner action list / an inconclusive-observation action that execution must not treat as permission to mutate. | [Errors and failure representation](#errors-and-failure-representation) |

## Desired state: the normalized intent

`DesiredState` is the versioned, normalized result of evaluating an `HCluster`. It carries the cluster identity and name, a `ConfigRevision`, the desired resources, public output aliases, and an `Expanded` marker used to make provider-specific expansion idempotent. `NewDesiredState` sorts resources by canonical key so serialization order is stable, and `desiredStateSchemaVersion` is currently 1. `UnmarshalDesiredState` accepts legacy version 0 and current version 1; legacy 0 remains 0 after decoding rather than being migrated in place. Every version greater than 1 is rejected, whether that is an increment to 2 or a larger jump, so forward compatibility requires an explicit decoder change.

Each `DesiredResource` has:

- a `ResourceID`, provider name, and optional resource type;
- a `ServiceSpec` containing the common service/container configuration, build, healthchecks, and resource limits;
- provider-specific `Properties`, which carry constructs or provider inputs that do not fit the common service fields; and
- dependency references.

Provider defaults to `docker` when omitted. `EffectiveType()` treats an empty resource type as `container`. `Clone()`/`CanonicalNode()` isolate mutable maps and slices, which matters when planner actions retain a desired-resource copy. `ToNode()` builds the canonical model-side node used by `CanonicalNode()` for revision hashing, while provider translation and executor conversion are parallel production paths (Docker `Translate` followed by `mergeDesiredService`) that must be kept aligned by implementation and tests rather than sharing one code path. `ResourceMap`, `DependencyMap`, and `Lookup` provide canonical-key views, with bare-name fallback only when unambiguous.

The revision functions answer related but distinct questions. `ConfigRevision(HCluster)` hashes a canonicalized **whole cluster configuration**: services sorted by name, maps converted to sorted key/value pairs, and order-insensitive string slices and healthchecks. `ResourceRevisionForDesired(DesiredResource)` hashes a **single canonical node** (plus the merged non-default-provider envelope from HELIOS-301 / PR #157), allowing a change to one resource to leave unrelated resource revisions unchanged. `ResourceRevision(compute.Node)` remains the node-only primitive used by that wrapper. `InfraPlanner` uses the per-resource revision when the cluster revision is a normal `sha256:` revision; synthetic/legacy cluster revisions are retained as-is for comparability during migration.

`DesiredState` also has store contracts (`DesiredStateStore`) for current and revision-addressed snapshots. Their actual key layout, CAS behavior, and retention rules are not owned here; see the future **Consul KV** (HELIOS-287) and **State Ownership and Consistency** (HELIOS-277) notes. Sensitive environment and build-argument literals are redacted to `[REDACTED]` in normalized desired state, while valid `vault:...` references remain intact. `DesiredResource.MarshalJSON` and `ServiceSpec.MarshalJSON` apply the same defensive redaction, so direct JSON encoding cannot bypass it; serialization does not mutate the source. `TestSecretRedaction_DesiredStatePersistence` covers literals, references, build args, and direct marshal. The merged HELIOS-223 / PR #136 boundary is distinct: references are preserved for later resolution, while sensitive literals and resolved secret material are scrubbed from persistence and diagnostics. This is a security boundary, not proof that every arbitrary provider payload or error is safe; execution-time resolution happens separately.

**Security warning:** do not place literal secrets or resolved secret values in environment configuration. Sensitive literals are replaced with `[REDACTED]` in desired snapshots, while valid `vault:...` references are preserved and resolved only at the execution boundary. Reference preservation is not scrubbing. Redaction is implemented for desired state, plans, operation/task records, resource state, and common diagnostic surfaces (HELIOS-223 / PR #136), but callers must still avoid putting secret material in arbitrary payloads or unstructured provider data.

## Observed state: what a provider reported

`ObservedState` is a timestamped snapshot produced by a named source, optionally with a cluster-level error. Each `ObservedResource` carries the same `ResourceID` shape as desired state, provider and provider-native ID, observation status, health, attributes, source, and an optional per-resource error. The three observation statuses are deliberately distinct:

| Status | Meaning | Important consequence |
|---|---|---|
| `found` | The provider confirmed the resource exists. | `IsPresent()` is true. |
| `not_found` | The provider confirmed the resource does not exist. | The resource is absent; this is the only status that is affirmative absence. |
| `unknown` | The provider could not determine existence (timeout, error, or partial response). | It is **not** deletion and must not be treated as `not_found`. |

Health is a separate dimension: `healthy`, `unhealthy`, `degraded`, or `unknown`. Newly constructed observations default to unknown health, even when the resource is found. `Attrs` is provider-specific evidence for drift comparison, not a normalized copy of desired configuration. On current master, Docker `Provider.Inspect` (HELIOS-302 / [#141](https://github.com/KyloRilo/helios/issues/141) / [PR #158](https://github.com/KyloRilo/helios/pull/158), merged as `ee0fa57d0345b9c73db31727ef69e285c60f7912`) makes one controller `InspectNode` call, which reuses the `ContainerInspect` path and derives status through the same `dockerNodeStatus` helper as `NodeStatus`. It emits `Attrs = {"status": ...}` plus `image` when `Container.Config.Image` is non-empty; an empty configured image is omitted, not replaced by the top-level Docker image ID. It deliberately emits no `ports` attr because desired ports do not normalize host IP, protocol, exposed/published mode, or daemon-assigned bindings, and no `env` attr because resolved environment values may contain secrets; the inspected node also leaves env and ports unpopulated. `DefaultComparator` checks well-known fields including `image`, `command`, `entrypoint`, `working_dir`, `user`, `hostname`, and `restart` against the desired `ServiceSpec` only when the corresponding attr key is present. An absent attr key is not drift, so Docker observations expose image drift only when a non-empty configured image is available, and ports/env differences do not produce drift. Provider adapters decide which attributes to expose. The two `unknown` values are not interchangeable: observation `unknown` means existence could not be determined, whereas health `unknown` means existence may be known but health evidence is unavailable; a `found` resource can therefore have unknown health.

`Declared` records whether the resource appears in desired state. A found, undeclared resource is an **observed orphan**; `not_found` cannot be an orphan. `CorrelateWithDesired` matches by canonical key, marks observed resources declared/undeclared, and appends `not_found` entries for desired resources absent from the observation. `PresentResources`, `UnknownResources`, `Orphans`, `ResourceMap`, and `ResourceByName` are the query views; the latter two use canonical keys and only accept a bare name when it is unambiguous.

A cluster-level `SetError` describes failure of the whole observation; the implementation comments require individual resources to remain `unknown` in that case. The observer follows this rule: per-resource provider errors are collected as `ResourceObserveError` values while the corresponding observations become `unknown`, allowing other resources to be observed. Reconciliation-time `DriftReport` behavior and drift categories are owned by **Reconciliation and Recovery** (HELIOS-281), not this note.

## Resource state: the durable working record

`ResourceState` joins three concerns for one resource: the desired revision and ownership metadata, the latest observation snapshot, and the last operation reference. `ClusterResourceState` is the cluster's collection with canonical-key lookup, upsert, active (non-terminal), and failed views. `NewResourceState` starts a managed resource at `pending` with a desired revision and UTC timestamps.

The lifecycle statuses are `pending`, `creating`, `active`, `updating`, `drifted`, `failed`, `destroying`, `destroyed`, and `unknown`. `Transition` enforces the transition table and rejects invalid moves with an error; it updates `UpdatedAt` only on success. The allowed graph is:

```text
pending ──> creating ──> active ──> updating ──> active
   │           │          │  │         │
   │           │          │  │         └──────> failed
   │           │          │  └──────────────> drifted ──> updating/active/destroying
   │           │          └─────────────────> destroying ──> destroyed | failed
   │           └────────────────────────────> failed
   └───────────────────────────────────────> destroyed

active ──> unknown ──> active | failed | destroying
failed ──> creating | updating | destroying | destroyed
destroying ──> destroyed | failed
```

Only `destroyed` is terminal. `pending`, `active`, `drifted`, and `failed` are actionable; `creating`, `updating`, `destroying`, and `destroyed` are not. Failed and unknown states have recovery paths rather than being terminal. Here too, lifecycle `unknown` is distinct from observation `unknown`: the former is a `ResourceStatus`, while the latter is provider evidence that must not be interpreted as absence. `ResStatusUpdating` exists and is valid in the transition graph, but note that the current node-to-resource mapping collapses legacy node `Updating` into `ResStatusActive`; that mapping is described below.

`Managed` is the ownership safety bit: true means Helios created and owns the resource, so removal from desired state makes it eligible for deletion; false means discovered/unowned and the planner must not auto-delete it. `ProviderID` is the backend identity, while `ID` is the Helios canonical identity. `DependsOn` preserves ordering for destruction. `Outputs` holds provider-generated values for downstream references, `LastObservation` retains the latest provider evidence, and `LastOperation` points to the operation that last touched the resource. `RecordObservation` replaces the snapshot, redacts observation attrs/errors, and may adopt the observed provider ID; it does not itself run the lifecycle transition graph. `ResourceState`, `ObservationSnapshot`, and `ClusterResourceState` also have defensive JSON marshaling for outputs, observation data, provider IDs, and errors. `UpsertResource` replaces by canonical key, so same-named resources in different scopes remain distinct.

The separate `ResourceStatusFromNodeStatus` mapping bridges the legacy node state machine into persistence: node `Ready` becomes `pending`, `Created` becomes `creating`, `Up`/`Updating`/`Down` become `active`, `Error` becomes `failed`, and `Destroyed` becomes `destroyed`; anything else becomes `unknown`. This mapping is deliberately coarse and must not be read as proof that a resource is healthy or running.

## Compute node: the executable resource shape

`compute.Node` is the universal resource definition used across containers and infrastructure resources. It carries identity (name, provider ID, scope), resource type, definition fields (image/build, command, environment, ports, volumes, healthchecks, resources, networks, dependencies, tags, labels), provider-specific `Properties`, lifecycle `Status`, and runtime `Outputs`. `EffectiveType()` makes the zero resource type a container. `ResourceType.IsStartable()` is true for containers, EC2 instances, and the zero value; all other types use create/destroy-only behavior.

`NewNode` applies functional options and starts at `Ready`; an explicit `WithStatus(Init)` is preserved rather than rewritten. The lifecycle categories are:

- **Full lifecycle** for startable resources: `Ready → Created` (or `Error`), then `Created → Up` (or `Destroyed`/`Error`); `Up` can go to `Down`, `Updating`, or `Error`; `Updating` returns to `Up` or `Error`; `Down` can start again, be destroyed, or fail. `Error` can return to `Ready` or go to `Destroyed`; `Destroyed` can return to `Ready` or `Error`.
- **Create/destroy only** for non-startable resources: `Ready → Created` (or `Error`), `Created → Destroyed` (or `Error`), with `Error` returning to `Ready` or `Destroyed`. There is no start/stop path.

`ValidTransitions(rt)` selects the map by lifecycle category, and `IsValidTransition` is the pure guard. The legacy `CompImpl` controller enforces its own action/status guardrails before create, start, stop, and remove, setting node status to `Error` when the backend call fails; provider/adapter execution details belong to **Compute and Storage Controllers** (HELIOS-282), **Provider System** (HELIOS-283), and **Planning and Execution** (HELIOS-280).

`Id`, `Status`, `Outputs`, and timestamps are runtime data and are excluded from `ResourceRevision`. Definition data is included: name, resource type, scope, image/build context, command/entrypoint, environment, ports, volumes, labels, networks, dependencies, tags, all healthchecks, resources, and canonically encoded properties. The revision machinery sorts maps and order-insensitive slices, and canonical JSON preserves property type distinctions (for example number `2` versus string `"2"`) across JSON round-trips.

## Revision inputs and exclusions

The revision surfaces have different, intentional inputs:

| Revision | Included | Excluded / boundary |
|---|---|---|
| `ConfigRevision(HCluster)` | Cluster name; each service's name, image, build context/dockerfile/args/target, command, entrypoint, working dir, user, hostname, restart policy, replicas, env file, sorted ports/volumes/environment/labels, sorted expose/networks/dependencies, all normalized healthchecks, resource limits, and a non-default effective-provider token. | HCL formatting and declaration order; maps are sorted. `ResourceType` is not in the normalized service record. Empty and explicit-`docker` providers omit the token for legacy hash compatibility; non-default providers are included. |
| `ResourceRevision(compute.Node)` | Name, effective resource type, scope, image, command, entrypoint, working dir, user, hostname, restart, replicas, env file, sorted ports/volumes/env/labels, sorted expose/networks/dependencies, build context, all healthchecks, resources, sorted tags, and typed properties. | Runtime `Id`, `Status`, `Outputs`, timestamps. The provider name is not a node field and therefore is not directly hashed; this node-only primitive is unchanged by HELIOS-301. |
| `ResourceRevisionForDesired(DesiredResource)` | The same canonical node as `ResourceRevision(CanonicalNode())`, wrapped with a non-default effective-provider token from HELIOS-301 / PR #157. | Empty and explicit-`docker` providers use the legacy canonical-node hash unchanged; other effective providers use the `{provider, node}` envelope. |

The `ToNode` conversion carries `DesiredResource.Properties` into `Node.Properties`, so provider-specific values and reference-shaped values are covered. It uses the build context when `Build` is set, otherwise the image when non-empty. Current master converts every `ServiceSpec.Healthchecks` entry with `compute.WithHealthchecks`. `SetHealthchecks` points singular `Node.Healthcheck` at the first `test`-type entry, falling back to the first entry when no test check exists; this is the selected runtime/legacy view, not the full collection. `Node.AllHealthchecks()` preserves the full collection for revision hashing. `ConfigRevision` and `ResourceRevisionForDesired` therefore both cover second and later healthchecks (HELIOS-265 / PR #127, tests `TestConfigRevision_AllHealthchecksDeterministic`, `TestResourceRevision_IncludesEveryHealthcheck`, and `TestResourceRevisionForDesired_IncludesAllHealthchecks`).

**Current-master provider revision behavior:** HELIOS-301 / [#140](https://github.com/KyloRilo/helios/issues/140) / [PR #157](https://github.com/KyloRilo/helios/pull/157) is merged as `b08f1231f585f5b933d16c8700be004b8a2cadc9`. `ConfigRevision` and `ResourceRevisionForDesired` now include a non-default effective-provider token: effective provider `""` is canonicalized to `docker`, and `hashProvider` omits the token for either default spelling. Legacy `""`/`"docker"` hashes therefore remain compatible, the two default spellings are equivalent, and unchanged default state stays noop. A non-default provider-only change changes both revisions, and pre-HELIOS-301 non-default state may plan one update when provider identity first appears. `ResourceRevision(compute.Node)` intentionally retains the node-only shape because provider is not a node field.

Legacy migration has one hash collision that the revision functions alone cannot distinguish: an old non-default provider's persisted `ResourceState.DesiredRev` equals the new default-provider hash because the old hashes omitted provider. After the revision comparison finds those hashes equal, the planner uses recorded `ResourceState.Provider` as the migration discriminator: old non-default state changing to `""`/`docker` plans an update, while old default/docker state stays noop. This discriminator applies to the legacy-matching revision path; synthetic/non-SHA cluster revisions remain provider-independent. `ConfigRevision` alone cannot reconstruct the old non-default-to-default transition because the old config hash omitted provider, so not all non-default provider transitions are visible from `ConfigRevision` alone.

**Impact on desired/observed tracking:** on current master, non-default provider-only changes are visible to both revision functions while `""`/`"docker"` remain hash-compatible. `ComputeConvergence` does not read `ResourceState.DesiredRev`; it uses desired membership, recorded lifecycle, and the latest observation status/health. It can therefore report a resource converged even when provider routing differs or observation lacks attributes, not because a revision comparison proved deployment equality, but because convergence ignores those inputs. A provider observation may confirm existence and health without closing this coverage gap. The safe reading is "converged according to desired membership, recorded lifecycle, and observation", not "every deployment-relevant field matches".

## Operation state: the record of requested mutation

`Operation` is a durable, identifiable mutating request (`apply`, `destroy`, or `refresh`) with a random UUID, deterministic cluster ID, revision, idempotency key, fencing-token slot, status, tasks, and timestamps. `NewOperation` derives `IdempotencyKeyFor(cluster, type, revision)`, and `PayloadFingerprint` covers the immutable request identity. `Operation` status is `pending → accepted → running`, then terminal/retryable outcomes as defined by its transition table. `Task` is a per-resource unit of work with its own status and attempts. `ResourceState.LastOperation` stores only an `OperationRef` (ID, type, revision, timestamp), not the operation itself.

Operation lifecycle, idempotency/conflict behavior, fencing generations, retry semantics, persistence, and recovery are canonically owned by **Operations and Fencing** (HELIOS-278). For orientation only: operation `succeeded`, `needs_intervention`, `rejected`, and `superseded` are terminal; `failed` and `interrupted` are retryable; task `unknown` is retryable. `Operation.Clone`/`Task.Clone` deep-copy slices and pointer timestamps so callers cannot mutate persisted or in-memory originals. `SetError` and direct operation/task JSON marshaling redact common secret assignments and configured exact values (HELIOS-223 / PR #136); this does not make arbitrary payloads safe to populate with secrets.

## Convergence: comparing desired with recorded state

`ComputeConvergence(clusterName, desired, resources, now)` is the canonical model-level report. It reads desired state and `ClusterResourceState` (not a live provider directly) and returns a `ConvergenceReport` with desired revision, observation metadata, per-resource details, and a summary. It accepts either input nil. If both are nil the status is `unknown`; desired-only input makes every desired resource `missing` and therefore the cluster `drifted`.

Per-resource status precedence is:

1. No matching resource-state entry: `missing`.
2. Last observation `not_found`: `missing`, even if lifecycle says active.
3. Last observation `unknown`: `unknown`.
4. Resource state `failed`: `changed` (with fallback error `resource in failed state` only if no observation error is already present).
5. Resource state `drifted`: `changed`.
6. Observation health `unhealthy` or `degraded`: `unhealthy`.
7. Resource state `active`: `converged`.
8. Resource state `pending` or `creating`: `missing`.
9. Anything else: `unknown`.

A desired resource whose observation is `ObsNotFound` is missing regardless of lifecycle state; an unknown observation dominates failed/drifted/health/active checks. A `not_found` resource cannot be marked `converged` through a stale active lifecycle status. `ResourceState.LastObservation` must exist for health, observed-at, staleness, and observation-error fields to appear in the detail.

**Orphan semantics in this report:** after desired resources are processed, any resource-state entry not present in desired is emitted as `orphaned` unless its lifecycle status is terminal (`destroyed`). This is based on resource-state membership and lifecycle, not on `ObservedResource.Declared` or `ObservedResource.IsOrphan`; a non-terminal record for an unmanaged resource can also be reported orphaned. Orphan entries carry provider ID and health/observation time when available. A terminal orphan is omitted entirely, not counted as converged.

**Staleness:** `StalenessThreshold` is 5 minutes. A resource detail is `Stale` when `now.Sub(LastObservation.ObservedAt) > 5m` (strictly greater). Staleness is a flag independent of convergence status; a resource can be both `converged` and stale, and `ConvergenceSummary.Stale` counts it. Future timestamps do not become stale under this comparison. Staleness does not by itself make the cluster status unknown or drifted, and it is not a promise that observation is fresh enough for destructive decisions.

**Cluster status precedence:** empty total → `unknown`; any `unknown` resource → `unknown`; any `missing`, `changed`, or `orphaned` → `drifted`; otherwise any `unhealthy` → `incomplete`; otherwise all resources converged → `converged`; any remaining combination → `unknown`. Thus `unknown` takes precedence over drift, and drift takes precedence over health-only incompleteness. `ConvergenceSummary.Total` includes desired resources plus non-terminal resource-state orphans and counts each resource status plus the stale flag.

`ConvergenceReport.ObservationTime` is the resource-state collection's `UpdatedAt`, while each resource uses its own `LastObservation.ObservedAt`; the report's `ObservationSource`/`ObservationError` fields are defined but `ComputeConvergence` does not populate them from its inputs. `FormatConvergenceReport` is the human-readable presentation. The leader's `handleConvergence` requires readiness and Consul availability, then reads the hydrated `l.core.DesiredState()` and `l.core.ResourceState()` snapshots and calls `ComputeConvergence`; it does not perform a fresh Consul KV read on that path. Wire request/response messages are owned by **API and Messaging** (HELIOS-288), not redefined here.

## Errors and failure representation

There are several different error surfaces; they are not interchangeable:

| Surface | What it represents |
|---|---|
| `model/errors.InvalidNodeStatus` | A legacy node action was attempted from the wrong status. It records node name, actual status, action, and expected statuses. `CompImpl` action guards return it; provider controller details belong to the controller/provider notes. |
| `model/errors.BaseError` | `ErrorCode` plus `Err`. Its `error()` formatting helper is unexported and only exercised by its test; it is not a general application error framework. |
| `ResourceState.Transition`, `Operation.Transition`, `Task.Transition` | Invalid lifecycle moves return ordinary Go errors and leave the status unchanged. |
| `ObservedResource.Error` and `ObservedState.Error` | Provider/observation diagnostics, paired with `unknown` rather than proof of deletion. `ResourceObserveError` aggregates per-resource observation failures without aborting the whole observation. |
| `ResourceConvergenceDetail.Error` | The last observation error, or `resource in failed state` for a failed resource without one. `ConvergenceReport.ObservationError` is a report field but is not filled by `ComputeConvergence` itself. |
| Provider/infrastructure errors | Provider capability, translation, execution, and retry/fencing errors belong to the provider, planning, and operation notes. Their messages should not be treated as domain state transitions by themselves. |

The important safety rule is that an observation failure is **unknown**, not `not_found`. The planner's unknown-observation branch emits `InfraOpUnknown`, a non-mutating plan action that execution skips; reconciliation behavior belongs to HELIOS-281. This prevents a provider error from being documented as an instruction to delete, create, or replace a resource.

Representative failure paths:

| Failure | Immediate domain/runtime result | Recovery boundary |
|---|---|---|
| Observation query fails or times out | `ClusterObserver` records a `ResourceObserveError` and emits an `ObsUnknown` resource; planning returns `InfraOpUnknown` and execution skips that action. | A later successful observation can replace `unknown`; no delete or recreate is inferred from the failure. Drift/recovery policy belongs to HELIOS-281. |
| Provider action is attempted from an invalid legacy node status | The `CompImpl` guard returns `InvalidNodeStatus` before the backend call, and backend failure sets node `Error`. | Node `Error` has explicit `Ready`/`Destroyed` transitions; this is not a successful-resource signal. Controller details belong to HELIOS-282/283. |
| One or more operation tasks fail | The task becomes `failed`, the operation becomes retryable `failed`, and its error is `one or more tasks failed`. | `ResumeOperation` skips succeeded tasks, resets failed/unknown tasks, and re-executes the rest; supersession and crash recovery belong to HELIOS-278. |
| A dead leader leaves uncertain tasks | Recovery examines `running`, `dispatched`, and `unknown` tasks rather than inferring their outcome. | Missing or `unknown` provider evidence produces `RecoveryIntervene`; otherwise the latest operation can resume. A newer operation supersedes an older failed/interrupted one. |

## Persistence types at the model boundary

`state.go` defines the storage contracts that keep model concerns separate from storage mechanics:

- `StateStore` for legacy `ClusterState` (cluster/network/manifest plus node name/ID/status/dependencies), with optional `ContextStateStore` cancellation support;
- `DesiredStateStore` for current and revision-addressed desired snapshots, including listing and pruning, with `DefaultDesiredStateRetention = 10`;
- `ResourceStateStore` for whole-cluster and single-resource persistence;
- `LeaderConfigStore` / `LeaderConfigDeleter` for the effective config snapshot needed by normal leader hydration.

`retention.go` bounds desired-state retention to 1–100 snapshots (default 10). `RevisionProtector` is the extension point for in-flight/recovery/rollback pins; the default `NoopRevisionProtector` supplies none beyond the store's current-revision protection, so no durable-operation pinning is implied here.

`FileStateStore` writes `.helios/<cluster>.state.json` for legacy `ClusterState`; Consul implementations and key/CAS/retention semantics are not redefined here. `MigrateState`/`MigrateStateContext` load from a source, save to a destination, then remove the source best-effort. Cancellation stops before or between writes, but already-written keys are not rolled back and cleanup failure is intentionally ignored after a successful destination save. Store ownership, migration atomicity limits, and hydration are canonical in **State Ownership and Consistency** (HELIOS-277) and **Consul KV** (HELIOS-287).

## Source anchors and invariants

Primary declarations: `pkg/model/desired.go` (`DesiredState`, `DesiredResource`, `ResourceID`, `NewDesiredState`, defensive redaction), `pkg/model/healthcheck.go` (model/compute healthcheck conversion), `pkg/model/observed.go` (`ObservedState`, `ObservedResource`, status/health enums, `CorrelateWithDesired`), `pkg/model/resource_state.go` (resource lifecycle and `ClusterResourceState`), `pkg/model/revision.go` (`ClusterID`, both revision functions, normalization), `pkg/model/convergence.go` (`ComputeConvergence`, staleness, report/summary), `pkg/model/state.go` (store contracts and file/migration behavior), `pkg/model/retention.go` (retention policy), `pkg/model/operation.go` / `operation_clone.go` (operation/task state), `pkg/model/compute/node.go`, `healthcheck.go`, and `identity.go` (node shape, lifecycle categories, all-healthcheck handling, resource keys), `pkg/model/errors/errors.go` (`InvalidNodeStatus`, `BaseError`), and `pkg/model/model.go` (legacy actor-service shim and cloud-provider names). The HCL `HManifest`/`HCluster`/`HService` input hierarchy belongs to **HCL Schema** (HELIOS-273) and **Configuration and HCL Evaluation** (HELIOS-274).

Tests that establish important invariants:

- `pkg/model/desired_test.go`: `TestNewDesiredState_Identity`, `TestNewDesiredState_ResourcesSortedByName`, `TestResourceID_WithScope`, `TestNewDesiredState_Provider`, `TestDesiredState_DependencyMap`, `TestDesiredState_RoundTrip`, `TestDesiredState_IndependentOfHCLParserDetails`, `TestSecretRedaction_DesiredStatePersistence`, `TestDesiredState_UnsupportedSchemaVersion`, `TestDesiredState_SchemaVersionZeroAccepted`; `pkg/model/secret_redaction_test.go` covers config/resource/plan redaction, direct JSON, aliases, and nested property values.
- `pkg/model/observed_test.go`: `TestObservedResource_IsPresent`, `TestObservedResource_IsOrphan`, `TestObservedState_Orphans`, `TestObservedState_CorrelateWithDesired`, `TestObservedState_PresentResources`, `TestObservedState_UnknownResources`, `TestProviderErrorNotDeletion`, `TestObservedState_JSONRoundTrip`.
- `pkg/model/resource_state_test.go`: `TestResourceState_Transition_Valid`, `TestResourceState_Transition_Invalid`, `TestResourceState_Transition_FailedRecovery`, `TestResourceState_Transition_UnknownRecovery`, `TestResourceState_DriftedPath`, `TestResourceState_RecordObservation`, `TestResourceStatus_IsActionable`, `TestClusterResourceState_ScopedIdentityCollision`, `TestClusterResourceState_RoundTrip`.
- `pkg/model/revision_test.go`: `TestConfigRevision_ServiceOrderIrrelevant`, `TestConfigRevision_MapOrderIrrelevant`, `TestConfigRevision_HealthcheckOrderIrrelevant`, `TestConfigRevision_AllHealthchecksDeterministic`, `TestConfigRevision_FormattingOnlyNoChange`, `TestResourceRevision_IgnoresRuntimeState`, `TestResourceRevision_IncludesResourceType`, `TestResourceRevision_IncludesProperties`, `TestResourceRevision_IncludesScope`, `TestResourceRevision_IncludesHealthcheckResourcesBuildContextAndTags`, `TestResourceRevision_IncludesEveryHealthcheck`, `TestResourceRevision_PropertyTypesAreDistinct`, `TestResourceRevision_PropertyNumericTypesCanonicalize`, `TestResourceRevision_JSONRoundTripStable`, `TestResourceRevisionForDesired_CompleteAndDeterministic`, `TestResourceRevisionForDesired_IncludesAllHealthchecks`, `TestHashProvider_LegacyDefaultCompatibility`, `TestConfigRevision_PreHELIOS301DefaultProviderCompatibility`, `TestConfigRevision_NonDefaultProviderOneTimeRevisionChange`, `TestConfigRevision_ProviderOnlyChangeDiffers`, `TestConfigRevision_DefaultProviderEquivalentToDocker`, `TestResourceRevisionForDesired_PreHELIOS301DefaultProviderCompatibility`, `TestResourceRevisionForDesired_NonDefaultProviderOneTimeRevisionChange`, `TestResourceRevisionForDesired_ProviderOnlyChangeDiffers`, `TestResourceRevisionForDesired_DefaultProviderEquivalentToDocker`.
- `pkg/model/convergence_test.go`: `TestComputeConvergence_NilInputs`, `TestComputeConvergence_DesiredOnlyAllMissing`, `TestComputeConvergence_AllConverged`, `TestComputeConvergence_MissingResource`, `TestComputeConvergence_OrphanedResource`, `TestComputeConvergence_UnhealthyResource`, `TestComputeConvergence_UnknownObservation`, `TestComputeConvergence_StaleObservation`, `TestComputeConvergence_DriftedResource`, `TestComputeConvergence_FailedResource`, `TestComputeConvergence_OrphanedTerminalSkipped`, `TestComputeConvergence_MixedStates`, `TestComputeConvergence_NotFoundObservation`, `TestComputeConvergence_PendingResource`.
- `pkg/model/compute/node_test.go`: `TestNewNodeDefaults`, `TestNode_EffectiveType_DefaultsToContainer`, `TestResourceType_IsStartable`, `TestResourceType_LifecycleCategory`, `TestValidTransitions_FullLifecycle`, `TestValidTransitions_CreateOnlyLifecycle`, `TestIsValidTransition_ErrorRecovery`, `TestNode_JSONRoundTrip`.
- `pkg/model/operation_test.go`: `TestOperation_ValidTransitions`, `TestOperation_InvalidTransitions`, `TestOperation_Timestamps`, `TestOpStatus_IsTerminal`, `TestOpStatus_IsRetryable`, task transition tests, and clone tests.
- `pkg/model/state_test.go`: `TestMigrateStateContextStopsBeforeWritesWhenCancelled`, `TestMigrateStateContextDoesNotRemoveSourceAfterCancelledWrite`, `TestMigrateStateContextRemovesSourceAfterSuccessfulWrite`, `TestMigrateStateUsesDestinationContextStore`; `pkg/model/errors/errors_test.go` covers `InvalidNodeStatus` formatting and the unused `BaseError` helper.
- `pkg/infra/planner.go` uses the per-resource revision and unknown-observation safeguard; `pkg/infra/observer.go` turns observation failures into `unknown` and `pkg/infra/observer_test.go` covers `TestObserver_ProviderError_RecordsUnknown` and `TestObserver_Timeout`. `pkg/infra/planner_test.go` covers the `InfraOpUnknown` branch and per-resource revision isolation plus the merged provider migration cases: `TestPlanner_PreHELIOS301DefaultProviderStateNoopAcrossUpgrade`, `TestPlanner_PreHELIOS301NonDefaultProviderStateOneTimeUpdate`, `TestPlanner_PreHELIOS301NonDefaultToDefaultProviderUpdatesDespiteLegacyHash`, `TestPlanner_SyntheticRevisionCompatibilityIgnoresProvider`, `TestPlanner_ProviderOnlyChangeUpdatesWithSHARevision`, and `TestPlanner_SameProviderUnchangedNoopWithSHARevision`. `pkg/infra/operation_executor_test.go` covers failed/interrupted operation recording and resume behavior, and `pkg/infra/recovery_test.go` covers `TestRecovery_UncertainTaskNeedsIntervention` and `TestRecovery_FailedOpResumed`; `pkg/infra/operation_executor.go` / `pkg/infra/recovery.go` own those runtime paths. `pkg/infra/drift.go` / `drift_test.go` establish that absent attr keys are not drift. `pkg/provider/docker/provider.go` independently builds the translated node and `pkg/provider/docker/provider_test.go` covers `TestProviderTranslatePreservesServiceSpec` and `TestProviderTranslatePreservesAllHealthchecks`; `TestProviderInspectPopulatesDockerAttrs`, `TestProviderInspectOmitsEmptyImage`, `TestProviderInspectImageDriftDefaultComparator`, and `TestProviderInspectPortsAndEnvAreIntentionallyAbsent` establish current-master observation attrs and secret-safe absent-port/env behavior. `pkg/controller/compute/docker.go` implements the single `inspectContainer`/`ContainerInspect` path, `dockerNodeStatus`, and `Container.Config.Image` selection; `pkg/controller/compute/docker_test.go` covers `TestDockerCtrlInspectNodeUsesConfiguredImage` and `TestDockerCtrlInspectNodeAndNodeStatusParity`. `pkg/infra/executor.go` applies the executor's own `mergeDesiredService` alignment copy and `TestExpandPlanExecute_DockerServiceFieldsAndOutputs` exercises that path. These parallel conversion paths, rather than a single shared production conversion, keep runtime input aligned with the canonical revision input. `pkg/service/core/healthcheck_agreement_test.go` verifies all healthchecks through expansion and service registration. `pkg/infra/secret_resolver_test.go` verifies execution-boundary resolution without plan/state writeback. `pkg/controller/compute/compute.go` enforces legacy node action/status guardrails; `pkg/service/leader/leader.go` invokes `ComputeConvergence`.

## Forward canonical-note handoffs

The following canonical notes are not present in this HELIOS-270-based branch, so this note intentionally uses plain-text ownership references rather than broken links. HELIOS-295 should add the links when the target notes land:

| Subject deferred here | Canonical owner and story | Integration handoff |
|---|---|---|
| Scope, canonical resource keys, references, outputs, expansion, lifecycle categories | **Constructs and Resource Identity** — HELIOS-276 | Link the identity and outputs paragraphs to the concept note. |
| Graph topology, dependency ordering, legacy diffs | **Graph and Planning** — HELIOS-275 | Link the `DependencyMap`/bridge mention; keep graph algorithms out of this note. |
| Store ownership, hydration, revision pointers, cross-store consistency | **State Ownership and Consistency** — HELIOS-277 | Link the persistence and state-boundary sections. |
| Operation lifecycle, idempotency, fencing, retries, recovery | **Operations and Fencing** — HELIOS-278 | Link the operation section; retain only the model-relationship summary here. |
| Provider contracts and composition | **Provider System** — HELIOS-283 | Link provider-default and lifecycle-guard context. |
| Legacy controller guardrails | **Compute and Storage Controllers** — HELIOS-282 | Link the `InvalidNodeStatus` and action-guard discussion. |
| Planning, revision comparison, execution side effects | **Planning and Execution** — HELIOS-280 | Link the per-resource revision and `InfraOpUnknown` boundaries. |
| Reconciliation-time `DriftReport` and recovery | **Reconciliation and Recovery** — HELIOS-281 | Link the observed/error discussion without duplicating drift semantics. |
| Convergence request/response wire messages | **API and Messaging** — HELIOS-288 | Link the leader convergence boundary only. |
| Consul key layout, CAS, retention | **Consul KV** — HELIOS-287 | Link the store-contract section. |
| HCL schema and evaluation | **HCL Schema** — HELIOS-273; **Configuration and HCL Evaluation** — HELIOS-274 | Link the `HCluster` input boundary. |
| Consolidated source defects | **Known Issues** — HELIOS-294; existing `docs/known-issues.md` | Record HELIOS-265 / PR #127 as closing multi-healthcheck revision coverage. Record HELIOS-301 / [#140](https://github.com/KyloRilo/helios/issues/140) / [PR #157](https://github.com/KyloRilo/helios/pull/157) as merged current-master provider revision behavior, retaining the legacy-hash migration boundary and the planner's recorded-provider discriminator. Record HELIOS-302 / [#141](https://github.com/KyloRilo/helios/issues/141) / [PR #158](https://github.com/KyloRilo/helios/pull/158) as merged current-master Docker observation behavior; `ports`/`env` remain intentionally absent and absent attrs are not drift. Carry these merged states and remaining limitations to HELIOS-281's reconciliation documentation and HELIOS-294's index; do not describe either gap as open, unassigned, or pending. |

Legacy sources mined for this note were `docs/model.md` and `docs/architecture-baseline.md`. Current-state claims above were re-checked against the source and tests listed here; stale legacy statements were not treated as authoritative.
