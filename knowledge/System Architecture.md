---
type: architecture
status: current
source_paths:
  - cmd/cli
  - cmd/leader
  - cmd/worker
  - pkg/model
  - pkg/infra
  - pkg/provider
  - pkg/service
  - pkg/controller
  - pkg/secret
  - pkg/api/proto/helios.proto
  - bin/helios
  - docs/design.md
  - docs/architecture-baseline.md
  - docs/infra-design.md
  - docs/requirements.md
verified: 2026-12-23
verification: source-verified
tags:
  - architecture
  - configuration
  - providers
  - state
---

# System Architecture

> **Current-state note.** Helios is a work in progress. The paths below distinguish the runtime that is wired today from helpers and designs that are present but not yet connected. The legacy [design](../docs/design.md) and [infrastructure design](../docs/infra-design.md) remain available during migration.

## Purpose and design philosophy

Helios is a Go-based Docker/compute orchestrator. It reads an HCL manifest, validates and evaluates it, constructs a desired resource model, and reconciles that model through a provider registry. A CLI starts ephemeral bootstrap infrastructure and talks to a running leader over Proto.Actor for workload operations. Consul supplies service discovery and state storage, Raft supplies leader election and an operation FSM, and Docker is the default registered provider. AWS is an explicit, opt-in provider rather than part of the default registry.

At a high level, Helios is trying to make a manifest the reviewable statement of intent for a cluster while keeping provider side effects behind a narrow, observable execution boundary. Its design favors explicit composition roots, scoped resource identity, and distinguishable bootstrap, workload, observation, and recovery paths over a single opaque "deploy" loop. That goal does not make every path equally complete: the CLI has both direct/local and leader-backed workflows, some helper subsystems are not yet wired into production, and original multi-cluster, AI-diagnostics, and TUI requirements remain historical or planned rather than current guarantees. This note therefore describes the architecture as implemented and calls out the gaps that a reader must not mistake for finished behavior.

The architecture has two execution paths that share domain and runtime types but are not the same workflow:

1. **Bootstrap/control-plane path:** `helios up` creates an ephemeral bootstrap cluster, which starts the permanent control plane and exits.
2. **Workload path:** `helios apply` asks the elected leader to plan and execute changes to a running cluster.

## Layer boundaries

The old model → controller → service → command direction is still useful, but the current tree adds an infrastructure runtime and concrete provider adapters. The important rule is not that every import follows a perfect stack; it is that each layer owns a distinct responsibility and does not bypass the provider or state boundaries.

| Layer | Main packages | Owns | Must not be confused with |
|---|---|---|---|
| Domain | `pkg/model`, `pkg/model/compute`, `pkg/model/graph`, `pkg/model/eval` | HCL decoding, validation, desired/observed/resource/operation models, identity, revisions, convergence, graph and evaluation logic | Provider API calls or cluster orchestration |
| Infrastructure runtime | `pkg/infra` | Provider contracts, registry and capability dispatch, constructs and expansion, references, translation, planning, execution, observation, reconciliation, recovery | A single cloud SDK or the legacy controller shims |
| Providers and controllers | `pkg/provider`, `pkg/controller` | Docker/AWS adaptation, infrastructure service clients, Consul, Raft, Proto.Actor, Vault and legacy compute/storage controllers | Desired-state ownership or workflow orchestration |
| Services | `pkg/service/core`, `pkg/service/leader`, `pkg/service/worker` | Core lifecycle composition, leader-gated requests, bootstrap/self-organization, worker build handling and health monitoring | HCL schema or provider-specific API implementations |
| Entrypoints | `cmd/cli`, `cmd/leader`, `cmd/worker`, `cmd/ui` | Flag/config loading, composition, user output, process lifecycle | Business rules that belong in model/infra/service packages |

Current production composition roots are intentionally explicit:

- `cmd/cli/main.go` builds a registry with `provider.NewRegistryFromFactory`, creates `core.CoreService`, and selects the local/direct path or the actor-client path.
- `cmd/leader/leader.go` builds a registry and calls `leader.NewLeader`; the leader constructs its own Core service.
- `pkg/provider.NewDefaultRegistry` registers Docker only. `NewDefaultExpanderRegistry` also enables only the Docker expander. The AWS provider and expander are available to callers that explicitly construct them.
- `pkg/service/core.NewCoreService` wires `ResourceController`, `ClusterObserver`, `InfraPlanner`, `PlanExecutor`, `OperationExecutor`, and `Reconciler` from the supplied registry and expander registry. Optional operation-coordinator and secret-resolver arguments are connected to those executors; `SetOperationCoordinator` also propagates the coordinator to the reconciler.

The remaining concrete controller/service coupling is a pragmatic WIP boundary, not proof that the old ideal layering is fully enforced. Consul and Raft are composed by `LeaderService`; provider implementations are selected by the composition roots.

## One schema, two manifest scopes

All HCL entry points decode the same structural family but into different top-level types:

```text
ReadManifestFile / ReadClusterConfigFile
    -> eval.BuildEvalContext
    -> gohcl.DecodeBody
    -> HManifest / HCluster / HService

ReadLeaderConfigFile  -> LeaderConfig
ReadWorkerConfigFile  -> WorkerConfig
```

`HManifest` contains up to one `HCluster`; `HCluster` requires a name, at least one service, valid services, and a valid dependency graph. Each `HService` must choose exactly one of `image` or `build`. The same manifest parser can therefore describe both the control plane and user workloads; the distinction is **which file is being consumed, by which process, and at which point in the lifecycle**.

### Internal control-plane manifests

These are deployment profiles for Helios itself. They are not a separate HCL schema.

| Example | Purpose |
|---|---|
| `bin/helios/bootstrap.cluster.hcl` | Defines the ephemeral bootstrap service that mounts a user/cluster manifest, leader config, host project directory, and Docker socket. It sets `HELIOS_BOOTSTRAP=true`. |
| `bin/helios/local-dev.cluster.hcl` | Defines Vault, an OTel collector, Consul servers, leader services, and worker services using variables, locals, objects, and dynamic service blocks. |
| `bin/helios/local.cluster.hcl` | A local profile with Consul, LocalStack, a leader-like `core`, and a worker. Its current Dockerfiles are `bin/docker/leader.Dockerfile` and `bin/docker/worker.Dockerfile`. |

The bootstrap manifest is consumed by the **CLI**. The internal cluster manifest is mounted at `/helios/manifest/cluster.hcl` and consumed by the **ephemeral leader process** started from the bootstrap service. The `LeaderConfig` mounted alongside it is a separate HCL type, not an `HCluster` manifest.

### Workload manifests

Workload manifests use the same `HManifest → HCluster → HService` types. `bin/helios/integration.cluster.hcl`, for example, describes Redis, Consul, and an nginx service. The CLI uses a local manifest directly only for local operations such as `helios up` bootstrap; `plan` and `apply` evaluate the workload into a desired-state snapshot for the running leader, while `down` reads the cluster identity and asks the leader to tear it down. The legacy manifest-only request form can still pass a path for the leader to read.

The production `apply` path sends an immutable snapshot rather than asking the leader to re-read the CLI's file. The CLI evaluates the manifest with its variable overrides, builds `DesiredState`, and sends serialized snapshot bytes plus the desired revision and a SHA-256 snapshot digest in both `PlanUpdateRequest` and `ApplyPlanRequest`. The leader treats that snapshot as authoritative and validates its shape, revision, digest, and cluster identity. Plan and apply therefore use the same reviewed desired configuration, including CLI overrides; this is the HELIOS-207 behavior delivered in [PR #65](https://github.com/KyloRilo/helios/pull/65). A legacy manifest-only request path still exists for compatibility: there the leader reads `manifest_path`, so CLI overrides and file-relative evaluation context are not guaranteed to cross the boundary. The two request forms must not be documented as equivalent.

The legacy requirement that a user manifest be “future” is historical: an apply path now exists. Other requirements—multiple clusters in one control plane, AI-driven read-only diagnostics, a fully live management TUI, and transparent multi-leader resilience—must not be inferred from the shared schema or from library code.

## Runtime flow

```mermaid
flowchart LR
    subgraph Entry["Entry and composition"]
        CLI["helios CLI"]
        LeaderMain["leader process"]
        WorkerMain["worker process"]
    end

    subgraph Domain["Domain"]
        HCL["HCL evaluation and validation"]
        Desired["Desired state"]
        Graph["Graph and revisions"]
        State["Resource and operation state"]
    end

    subgraph Runtime["Infrastructure runtime"]
        Expand["Service expansion"]
        Plan["Infra planner"]
        Exec["Plan and operation executors"]
        Observe["Observer and reconciler"]
        Registry["Provider registry and controller"]
    end

    subgraph Providers["Providers"]
        Docker["Docker provider"]
        AWS["AWS provider - opt-in"]
        Legacy["Legacy compute controllers"]
    end

    subgraph Coordination["Coordination"]
        Actor["Proto.Actor leader grain"]
        Consul["Consul discovery and KV"]
        Raft["Raft election and operation FSM"]
        Vault["Vault integration"]
    end

    CLI --> HCL
    CLI -->|up direct path| Runtime
    CLI -->|plan/apply/down/status/ops/convergence| Actor
    LeaderMain --> Actor
    LeaderMain --> Consul
    LeaderMain --> Raft
    LeaderMain --> Vault
    Actor --> Runtime
    WorkerMain --> Actor
    HCL --> Desired
    Desired --> Graph
    Desired --> Expand
    Expand --> Plan
    Plan --> Exec
    Exec --> Registry
    Registry --> Docker
    Registry --> AWS
    Docker --> Legacy
    Exec --> State
    Observe --> Registry
    Observe --> State
    Actor --> State
    Actor --> Consul
    Actor --> Raft
```

The arrows describe composition and data flow at a high level, not a claim that all state updates are atomic or that the reconciler is continuously scheduled.

## Bootstrap path

`helios up <bootstrap-manifest>` is the local/direct bootstrap path.

1. The CLI loads the bootstrap manifest with variable overrides and validates the single cluster.
2. `newCoreService` constructs a default provider registry and a Core service. If Consul is available, the CLI attaches its registration adapter.
3. `CoreService.CreateCluster` validates the cluster, builds and expands desired state, initializes resource state, creates the `helios-<cluster>` network through the provider's network capability, and runs one `Reconciler.Reconcile` pass. Core then starts resources through `StartCluster` and registers active nodes.
4. The CLI waits for the first bootstrap service to exit and tears the ephemeral bootstrap resources down.
5. Inside the ephemeral leader container, `cmd/leader` sees `ManifestPath`. `LeaderService.Bootstrap` reads the **internal cluster manifest**, classifies services into infrastructure, leaders, and workers, creates the network, starts infrastructure in graph order, waits for Consul, acquires the bootstrap lock, starts workers and leaders from the prebuilt `helios:local` image, persists state, migrates state to Consul, and releases the lock.
6. Normal leader processes wait for that lock, form the Raft cluster through a Consul CAS race, then hydrate Core from durable desired state, resource state, and leader-config snapshot **before** `SpinUp` starts the actor cluster and health monitor. `NewLeader` marks a normal leader (`Conf != nil`, no bootstrap `ManifestPath`) as `HydrationRequired` and `RequireOperationCoordinator`, installs the Raft operation coordinator, and configures the Consul state stores. A failed hydration leaves the process running degraded: status explains the failure, while planning and mutations remain gated by `requireReady`. Successful hydration validates cluster identity/revisions and registers active nodes; `SpinUp` then re-attaches the same Consul stores without replacing the hydrated state. HELIOS-221 ([issue #34](https://github.com/KyloRilo/helios/issues/34)) delivered this startup contract.

There are thus **two distinct create/start mechanisms** in current code: Core's desired-state/reconciler path used by `helios up`, and the bootstrap-specific service classification/graph path in `LeaderService.Bootstrap`. They share `NodeFromService`, provider, graph, and state helpers, but they are not one interchangeable lifecycle.

Worker and leader images are prebuilt on the current bootstrap path: `createBootstrapWorker` and the leader loop clear `Build`, set `Image` to `helios:local`, and call `Core.CreateAndStartNode`. The bootstrap sequence starts the actor cluster *before* creating the worker "so we can delegate builds", and later waits for the worker to join, but no bootstrap caller invokes `LeaderService.delegateBuild`; a worker grain can handle `BuildImageRequest` if another caller sends one. Build delegation therefore remains an available but unwired capability, not a bootstrap step; the source comment describing it as one overstates current wiring.

## Workload validate, plan, apply, and teardown

### Validate and graph

`helios validate` performs local manifest evaluation and cluster/dependency validation only. `helios graph` either renders the legacy service dependency graph or, with `--infra`, expands services through explicit Docker and AWS expanders and renders the infrastructure graph. Neither command requires a running leader, and neither proves provider readiness.

### Plan

Both `helios plan <current> <desired>` and the planning phase of `helios apply` send a snapshot-bound `PlanUpdateRequest` to the leader. `runPlan` evaluates both CLI inputs locally and requires matching cluster names; the `current` manifest is a local consistency check, while only the desired manifest is serialized into the snapshot. The leader's `handlePlanUpdate` validates the snapshot and calls `LeaderService.PlanUpdate` → `CoreService.PlanUpdate` → `InfraPlanner.Plan` against the leader's hydrated `ClusterResourceState`, then renders the same `InfraPlan` action/level vocabulary used by apply. It does not persist state or mutate providers.

The older `graph.Diff` API over `DesiredState.DiffTargets()` remains in `pkg/model/graph` as a compatibility/library surface, but it is **not** the standalone CLI preview path and must not be used to describe current plan behavior. HELIOS-269 ([issue #82](https://github.com/KyloRilo/helios/issues/82)) is closed: [PR #134](https://github.com/KyloRilo/helios/pull/134) aligned the CLI preview with leader/apply planning, and [PR #135](https://github.com/KyloRilo/helios/pull/135) recorded the corresponding legacy documentation. Snapshot binding and plan/action parity are distinct guarantees: HELIOS-207 binds reviewed bytes, while HELIOS-269 made both plan entry points use the leader's `InfraPlanner`.

### Apply

1. The CLI evaluates the workload manifest with its variable overrides, creates an immutable `DesiredState` snapshot, and sends `PlanUpdateRequest{DesiredState, DesiredRevision, SnapshotSha256}` to the `Leader` grain. The production request omits the manifest path.
2. `LeaderService.handlePlanUpdate` validates the snapshot (including digest, revision, and cluster identity) and calls `PlanUpdate` on the leader. It is leader-gated by Raft. Planning failures populate `PlanUpdateResponse.error`; the CLI validates the error, revision, and digest before presenting a plan, and exits non-zero rather than printing "No changes" for a failed plan.
3. After preview, the CLI sends `ApplyPlanRequest` with the same snapshot, revision, and digest. The leader validates it again, recomputes the plan, persists desired state to Consul when configured, and calls `CoreService.ApplyPlan`. Apply is therefore bound to the reviewed snapshot even though this is not a server-side plan cache.
4. `ApplyPlan` expands desired state again, preserves service-level config, and persists desired intent plus the effective leader-config snapshot before provider mutation. It executes through `CoreService.executeDurable`, which uses the configured Raft-backed `OperationCoordinator` on normal leaders (and fails closed when one is required but absent). The executor runs dependency-ordered provider actions, persists task progress/fencing through the coordinator, and updates resource state; Core persists resource state before returning.
5. Core registers active nodes and prunes old desired-state revisions when a store is configured. `OperationResponse` echoes the applied revision and digest, and the CLI validates them before reporting success.

The legacy manifest-only request form remains supported: without snapshot bytes, the leader reads `manifest_path` and does not require an echoed snapshot digest. That compatibility path does not preserve CLI variable overrides and must not be confused with the production snapshot-bound flow. Snapshot binding was introduced by HELIOS-207 ([issue #27](https://github.com/KyloRilo/helios/issues/27), [PR #65](https://github.com/KyloRilo/helios/pull/65)); HELIOS-269 ([issue #82](https://github.com/KyloRilo/helios/issues/82), [PR #134](https://github.com/KyloRilo/helios/pull/134)) subsequently made the standalone `helios plan` preview use this same leader planning path.

### Teardown

`helios down` is a leader-backed actor operation, not a direct local Core teardown. The CLI evaluates the manifest only to obtain the cluster name, requires Consul, sends `TeardownClusterRequest` to the leader grain, and reports the leader's result. `LeaderService.handleTeardownCluster` is leader-gated and readiness-gated; on a normal leader it therefore requires successful hydration. Core builds a destroy plan and executes it through the same `executeDurable` path as apply, using the configured Raft operation coordinator and failing closed if a required coordinator is absent. It persists resource state, removes the network, and deletes durable desired/resource/leader-config state only after successful cleanup. Failed resource or network cleanup preserves durable state for a later retry. The separate direct Core `TeardownCluster` call made by the CLI's `helios up` finally tears down only the ephemeral bootstrap cluster.

## Observation and convergence

Observation and reconciliation are related but not identical:

- `infra.ClusterObserver` inspects each non-terminal resource through `ResourceController`, creates provider observations, and can update `ResourceState.LastObservation`. Provider inspection errors become **unknown**, not proof of absence.
- `infra.Reconciler` performs one observe → drift-detect → plan → optional execute pass. Unknown observations block auto-corrective execution. Core currently invokes it directly during `CreateCluster`; the reconciler is not started as a periodic leader-owned loop in `SpinUp`.
- `helios convergence` does not run the observer. After `requireReady` and a Consul-availability check, `LeaderService.handleConvergence` reads the hydrated `CoreService.DesiredState()` and `CoreService.ResourceState()` in leader memory and calls `model.ComputeConvergence`. It does not re-read both records from Consul on each request. The report therefore reflects hydration plus the last persisted/in-memory resource state and observation timestamps, not fresh provider contact; missing hydrated state returns `leader state is not hydrated`.

## State ownership, at the architecture level

Detailed ownership and consistency semantics belong to **State Ownership and Consistency**. The architectural boundaries are:

- **Desired/resource state:** `CoreService` owns the in-memory working copies after hydration. `DesiredState`, `ClusterResourceState`, and `LeaderConfigSnapshot` are persisted through their model store interfaces; Consul is the normal leader's production implementation. The CLI's legacy cluster/node state uses `model.StateStore`, with file state as a local fallback. Hydration validates the durable records and atomically installs them in Core; it is read-only and does not repair missing/corrupt state.
- **Provider actuals:** Docker/AWS own the real resources. Helios stores provider IDs and observation snapshots; a provider inspection is the authority for fresh observed state.
- **Operation state:** `infra.OperationExecutor` builds operation/task records. With a coordinator configured, `ExecuteDurable` submits/starts/fences/completes them through the Raft FSM and records task progress; without one, legacy/unit-test constructions use `ExecuteWithOperation` in memory. `ops` reads the leader's Raft FSM history directly. Normal leaders require and install the Raft coordinator before they can mutate.
- **Leader election and operation log:** Raft owns election and the replicated operation FSM/snapshots, not the HCL schema or the entire desired/resource database.
- **Service discovery/health:** Consul owns registrations, catalog state, health queries, and its KV state store.
- **Secret material:** Vault is an optional leader integration. A normal leader installs a `secret.Resolver` into Core's execution boundary when Vault is available, so `vault:<path>#<field>` references resolve only while constructing provider-bound nodes. Desired-state JSON defensively redacts sensitive literals to `[REDACTED]` while preserving Vault references; leader-config snapshots redact all non-reference env/build-arg values; CLI/Core errors and operation output apply redaction. This is not yet the first-class secret-resource workflow tracked separately.

### Current wiring gaps to preserve in the model

These are not architecture goals; they are current boundaries that the subject notes must not accidentally “complete” on paper:

- Normal-leader hydration is startup wiring, not an election/re-election loop. `cmd/leader` calls `Hydrate` once after `WaitAndOrganize` and before `SpinUp`; no leader-change callback re-runs it. A process whose durable state is missing or corrupt still reaches `SpinUp` in degraded mode, but `requireReady` blocks plan/apply/teardown/convergence and the health monitor skips mutation until hydration succeeds.
- `LeaderService.SpinUp` starts the actor cluster and health monitor, but it does not start a periodic reconciler loop. Reconciliation runs in `CreateCluster`, and `ShouldReconcile` is available for callers to invoke explicitly. HELIOS-222 ([issue #35](https://github.com/KyloRilo/helios/issues/35)) remains the leader-owned reconciliation/recovery-barrier work.
- Durable apply/teardown/reconciliation is wired when a coordinator is configured, and normal leaders require the Raft coordinator. Recovery is *not* fully wired: `infra.OperationRecovery`, `OperationExecutor.ResumeOperation`, and the coordinator's `Acquire` primitive have no non-test production caller, so a newly elected leader does not automatically invoke recovery decisions or execute a resume work set. HELIOS-212 ([issue #30](https://github.com/KyloRilo/helios/issues/30)) and HELIOS-256 ([issue #69](https://github.com/KyloRilo/helios/issues/69)) own those remaining invocation/resume paths. Do not equate durable submission with automatic crash recovery.
- The health monitor persists node state through a leader adapter, but Consul query failures and freshness are distinct from a fresh provider observation. Health details belong to the health note.

## Design principles that still guide changes

The legacy cohesion/connascence guidance remains useful when it maps to current boundaries:

1. **Keep provider APIs behind provider/controller boundaries.** `ResourceController` resolves a provider from `Registry`, validates capability and status, then delegates. Do not let Core or a CLI construct Docker/AWS SDK calls for a resource operation.
2. **Keep schema, desired state, and runtime actuals separate.** HCL types decode intent; `DesiredState` carries the revision-relevant resource definition; provider/observed state is runtime information. A round trip through one must not silently erase provider or type information.
3. **Preserve scope and type through execution.** A resource is identified by its scoped identity, not just its display name; translation should preserve provider, resource type, build/image, healthchecks, dependencies, properties, and outputs.
4. **Return errors to the composition root.** Libraries should return contextual errors rather than terminate the process; `cmd/leader` and `cmd/cli` are the fatal boundaries. Provider registry construction uses a fail-closed factory and must not hand Core a nil/partial registry.
5. **Do not claim cross-store transactions or continuous reconciliation.** A plan, operation record, provider side effect, Consul state save, and leader memory update cross several ownership boundaries. Document the actual order and failure windows.
6. **Add new behavior to the canonical path, not a parallel dead path.** `pkg/infra` is the current runtime for heterogeneous resources, while legacy compute shims remain compatibility/support surfaces. New docs and code should state which path is wired before extending either.

## Historical design context

The HELIOS-100 infrastructure design explains how constructs, provider translation, and resource execution evolved. Its package layout and “future” language are historical; the current `pkg/infra` package is already a flat runtime with many of the described types. Likewise, the original requirements describe multi-cluster management, AI diagnostics, and a TUI as goals, not implemented guarantees.

Use those documents for motivation and traceability, not as evidence that a feature is wired. Concrete questions about current behavior should resolve to the code paths and the subject notes listed below.

### Plan/apply contract evolution

The current plan/apply contract is itself a migration. Before HELIOS-207, planning errors were returned only through `PlanUpdateResponse.summary` while `has_changes` remained false, and the CLI could interpret a failure as "No changes detected." The CLI also sent only a manifest path, so the leader could evaluate different content from the configuration the user had just reviewed. HELIOS-207 ([issue #27](https://github.com/KyloRilo/helios/issues/27), completed by [PR #65](https://github.com/KyloRilo/helios/pull/65)) introduced the explicit error field, desired-state snapshot, revision, and SHA-256 digest binding described in [Apply](#apply). That makes the reviewed plan and apply input the same bytes and preserves CLI variable overrides.

HELIOS-269 ([issue #82](https://github.com/KyloRilo/helios/issues/82), closed by [PR #134](https://github.com/KyloRilo/helios/pull/134)) then removed that earlier plan/apply seam: the standalone `helios plan <current> <desired>` command now uses the same leader `InfraPlanner` path as apply, with only the desired snapshot sent as the plan input. This remains distinct from HELIOS-207's snapshot binding: the former aligns the action computation, while the latter binds the reviewed bytes. `graph.Diff` survives only as a legacy compatibility API and is not the CLI plan implementation.

## Related notes

These notes are being produced by the documentation backlog. Links are added as they land.

- **Domain Model** — type relationships, revisions, convergence, and validation.
- **Configuration and HCL Evaluation** — evaluation order, variables, objects, functions, and dynamic blocks.
- **Graph and Planning** — legacy graph diffs and how they differ from `InfraPlanner`.
- **Infrastructure Runtime** — provider contracts, registry, constructs, expansion, and translation.
- **Planning and Execution** — action selection, lifecycle order, operation execution, and concurrency.
- **Service Orchestration** — Core, leader, worker, bootstrap, and self-organization.
- **State Ownership and Consistency** — the complete durable/in-memory ownership matrix.
- **Provider System and Composition** — default Docker versus opt-in AWS and provider capabilities.

## Source anchors

- Entrypoints and composition: `cmd/cli/main.go`, `cmd/leader/leader.go`, `cmd/worker/worker.go`, `pkg/provider/registry.go`
- HCL and validation: `pkg/model/config.go`, `pkg/model/eval/eval.go`, `pkg/model/graph`
- Desired/runtime state and execution: `pkg/model/desired.go`, `pkg/model/resource_state.go`, `pkg/model/convergence.go`, `pkg/model/config_snapshot.go`, `pkg/infra/planner.go`, `pkg/infra/executor.go`, `pkg/infra/operation_executor.go`, `pkg/infra/reconciler.go`, `pkg/infra/recovery.go`
- Service composition: `pkg/service/core/core.go`, `pkg/service/core/hydration.go`, `pkg/service/leader/leader.go`, `pkg/service/worker/worker.go`
- Secret boundary: `pkg/secret`, `pkg/controller/vault`; execution-boundary resolver installation in `pkg/service/leader/leader.go`
- Manifest examples: `bin/helios/bootstrap.cluster.hcl`, `bin/helios/local-dev.cluster.hcl`, `bin/helios/local.cluster.hcl`, `bin/helios/integration.cluster.hcl`
- Verification anchors: `cmd/cli/main_test.go`, `pkg/service/core/core_test.go`, `pkg/service/core/hydration_test.go`, `pkg/service/leader/leader_test.go`, `pkg/service/leader/hydration_test.go`, `pkg/service/leader/plan_apply_test.go`, `pkg/service/leader/operation_history_test.go`, `pkg/infra/reconciler_test.go`, `pkg/infra/concurrency_test.go`, `pkg/infra/recovery_test.go`
