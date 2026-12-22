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
  - pkg/api/proto/helios.proto
  - bin/helios
  - docs/design.md
  - docs/architecture-baseline.md
  - docs/infra-design.md
  - docs/requirements.md
verified: 2026-12-22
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
- `pkg/service/core.NewCoreService` wires `ResourceController`, `ClusterObserver`, `InfraPlanner`, `PlanExecutor`, `OperationExecutor`, and `Reconciler` from the supplied registry and expander registry.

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
| `bin/helios/local.cluster.hcl` | An older/smaller local profile with Consul, LocalStack, a leader-like `core`, a worker, and an `api` service. Some paths referenced by this file are historical and must be checked before use. |

The bootstrap manifest is consumed by the **CLI**. The internal cluster manifest is mounted at `/helios/manifest/cluster.hcl` and consumed by the **ephemeral leader process** started from the bootstrap service. The `LeaderConfig` mounted alongside it is a separate HCL type, not an `HCluster` manifest.

### Workload manifests

Workload manifests use the same `HManifest → HCluster → HService` types. `bin/helios/integration.cluster.hcl`, for example, describes Redis, Consul, and an nginx service. A user-facing manifest is loaded by the CLI, then either used to build a direct Core operation or evaluated into a desired-state snapshot for the running leader. The legacy manifest-only request form can still pass a path for the leader to read.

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
    CLI -->|up/down direct path| Runtime
    CLI -->|apply/status/ops/convergence| Actor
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
6. Normal leader processes wait for that lock, form the Raft cluster through a Consul CAS race, start their actor cluster and health monitor, and serve grain requests.

There are thus **two distinct create/start mechanisms** in current code: Core's desired-state/reconciler path used by `helios up`, and the bootstrap-specific service classification/graph path in `LeaderService.Bootstrap`. They share `NodeFromService`, provider, graph, and state helpers, but they are not one interchangeable lifecycle.

Worker and leader images are prebuilt on the current bootstrap path: `createBootstrapWorker` and the leader loop clear `Build`, set `Image` to `helios:local`, and call `Core.CreateAndStartNode`. A worker grain can handle `BuildImageRequest`, and `LeaderService` defines a `delegateBuild` helper, but that helper has no caller in the current bootstrap path. Build delegation therefore remains an unwired capability, not a bootstrap step; the source comment describing it as one overstates current wiring.

## Workload validate, plan, apply, and teardown

### Validate and graph

`helios validate` performs local manifest evaluation and cluster/dependency validation only. `helios graph` either renders the legacy service dependency graph or, with `--infra`, expands services through explicit Docker and AWS expanders and renders the infrastructure graph. Neither command requires a running leader, and neither proves provider readiness.

### Plan

There are two plan implementations:

| Path | Implementation | State source |
|---|---|---|
| `helios plan <current> <desired>` | Legacy `graph.Diff` over a reduced `buildClusterGraph` node shape | Two manifests supplied on the command line; no live provider inspection |
| Leader `PlanUpdateRequest` | `CoreService.PlanUpdate` → `InfraPlanner.Plan` | The CLI's desired-state snapshot plus the leader's current `ClusterResourceState`; legacy manifest-only callers are read by the leader |

These paths are not currently guaranteed to produce identical actions. HELIOS-269 tracks aligning the standalone CLI preview with leader apply planning. Snapshot binding fixed a different part of the problem: plan and apply now share one desired configuration, but the separate `helios plan` command still uses the legacy diff.

### Apply

1. The CLI evaluates the workload manifest with its variable overrides, creates an immutable `DesiredState` snapshot, and sends `PlanUpdateRequest{DesiredState, DesiredRevision, SnapshotSha256}` to the `Leader` grain. The production request omits the manifest path.
2. `LeaderService.handlePlanUpdate` validates the snapshot (including digest, revision, and cluster identity) and calls `PlanUpdate` on the leader. It is leader-gated by Raft. Planning failures populate `PlanUpdateResponse.error`; the CLI validates the error, revision, and digest before presenting a plan, and exits non-zero rather than printing "No changes" for a failed plan.
3. After preview, the CLI sends `ApplyPlanRequest` with the same snapshot, revision, and digest. The leader validates it again, recomputes the plan, persists desired state to Consul when configured, and calls `CoreService.ApplyPlan`. Apply is therefore bound to the reviewed snapshot even though this is not a server-side plan cache.
4. `ApplyPlan` expands desired state again, preserves service-level config, persists desired intent before provider mutation, and invokes `OperationExecutor.ExecuteWithOperation`. The executor runs dependency-ordered provider actions and updates resource state; Core persists resource state before returning.
5. Core registers active nodes, and the leader prunes old desired-state revisions when a store is configured. `OperationResponse` echoes the applied revision and digest, and the CLI validates them before reporting success.

The legacy manifest-only request form remains supported: without snapshot bytes, the leader reads `manifest_path` and does not require an echoed snapshot digest. That compatibility path does not preserve CLI variable overrides and must not be confused with the production snapshot-bound flow. Snapshot binding was introduced by HELIOS-207 ([issue #27](https://github.com/KyloRilo/helios/issues/27), [PR #65](https://github.com/KyloRilo/helios/pull/65)); the separate `helios plan` preview alignment remains open as HELIOS-269 ([issue #82](https://github.com/KyloRilo/helios/issues/82)).

### Teardown and direct down

`helios down` is a direct CLI/Core workflow, not an actor apply. It loads state from Consul or the file fallback, reconstructs a resource graph, builds Core state, stops resources, saves state, runs `TeardownCluster`, and removes stored cluster state. `LeaderService.TeardownCluster` is a separate leader-gated operation path that uses Core's destroy plan and operation executor.

## Observation and convergence

Observation and reconciliation are related but not identical:

- `infra.ClusterObserver` inspects each non-terminal resource through `ResourceController`, creates provider observations, and can update `ResourceState.LastObservation`. Provider inspection errors become **unknown**, not proof of absence.
- `infra.Reconciler` performs one observe → drift-detect → plan → optional execute pass. Unknown observations block auto-corrective execution. Core currently invokes it directly during `CreateCluster`; the reconciler is not started as a periodic leader-owned loop in `SpinUp`.
- `helios convergence` does not run the observer. `LeaderService.handleConvergence` loads desired and resource state from Consul and calls `model.ComputeConvergence`, which compares desired resource state with stored resource state and marks stale observations. It can therefore report stored state without proving fresh provider contact.

## State ownership, at the architecture level

Detailed ownership and consistency semantics belong to **State Ownership and Consistency**. The architectural boundaries are:

- **Desired/resource state:** `CoreService` owns the in-memory working copies. `DesiredState` can be saved and loaded through `model.DesiredStateStore`; Consul is the production implementation, with file state available in some CLI paths.
- **Provider actuals:** Docker/AWS own the real resources. Helios stores provider IDs and observation snapshots; a provider inspection is the authority for fresh observed state.
- **Operation state:** `infra.OperationExecutor` creates in-memory operation/task records for execution. Core does not currently submit them to a Raft-backed coordinator; `ops` reads the leader's Raft FSM directly. Do not confuse execution's in-memory operation records with the replicated FSM history.
- **Leader election and operation log:** Raft owns election and the replicated operation FSM/snapshots, not the HCL schema or the entire desired/resource database.
- **Service discovery/health:** Consul owns registrations, catalog state, health queries, and its KV state store.
- **Secret material:** Vault is an optional leader integration; its presence is not a reason to copy secret values into desired state or documentation.

### Current wiring gaps to preserve in the model

These are not architecture goals; they are current boundaries that the subject notes must not accidentally “complete” on paper:

- A normal `cmd/leader` starts with `CoreArgs.Conf` set to `nil` and does not hydrate Core's desired/resource state before serving requests. `PlanUpdate` requires current resource state and returns an error when it is nil. This is the subject of HELIOS-221.
- `LeaderService.SpinUp` starts the actor cluster and health monitor, but it does not start a periodic reconciler loop. Reconciliation runs in `CreateCluster`, and `ShouldReconcile` is available for callers to invoke explicitly.
- Core's `OperationExecutor` is constructed without an explicit Raft-backed coordinator in `NewCoreService`; durable coordination, recovery, and history wiring are being addressed by the operation backlog stories. Do not equate the existence of Raft FSM methods with an end-to-end durable apply guarantee.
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

HELIOS-269 ([issue #82](https://github.com/KyloRilo/helios/issues/82)) remains open because it addresses a different seam: the standalone `helios plan <current> <desired>` command still uses legacy `graph.Diff`, while leader apply uses `InfraPlanner`. Snapshot binding does not align those two diff implementations. Readers should therefore distinguish **snapshot-bound plan/apply correctness** (delivered) from **CLI preview versus apply-action parity** (still tracked by HELIOS-269).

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
- Desired/runtime state and execution: `pkg/model/desired.go`, `pkg/model/resource_state.go`, `pkg/model/convergence.go`, `pkg/infra/planner.go`, `pkg/infra/executor.go`, `pkg/infra/operation_executor.go`, `pkg/infra/reconciler.go`
- Service composition: `pkg/service/core/core.go`, `pkg/service/leader/leader.go`, `pkg/service/worker/worker.go`
- Manifest examples: `bin/helios/bootstrap.cluster.hcl`, `bin/helios/local-dev.cluster.hcl`, `bin/helios/integration.cluster.hcl`
- Verification anchors: `pkg/service/core/core_test.go`, `pkg/service/leader/leader_test.go`, `pkg/infra/reconciler_test.go`, `pkg/infra/concurrency_test.go`