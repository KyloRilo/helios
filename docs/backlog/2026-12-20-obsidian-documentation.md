# Helios Obsidian Documentation Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-20  
**Scope:** Systematically investigate the repository and replace the overlapping legacy documentation with a bounded, source-verified Obsidian knowledge vault.

## Goal

Create a new documentation system that gives each major subject one canonical, navigable home. Work proceeds through individual investigation stories: every story examines its assigned source area and relevant legacy documents, resolves contradictions against the implementation, and produces its assigned note or reference. The existing `docs/` tree remains available during the work and is retired only after the replacement has been reviewed.

The target vault is `knowledge/`, with `Home.md` as its primary map of content. This batch does not move `docs/backlog/` or change backlog synchronization; those automation inputs remain in place.

## Review baseline

Confirmed against the working tree on 2026-12-20:

- The current documentation contains overlapping architecture, model, compute, service, clustering, HCL, and operational summaries. The same subjects often have different levels of freshness.
- Source boundaries now include the legacy compute-controller stack, the newer infrastructure/provider runtime, durable operation and reconciliation libraries, and multiple coordination implementations. Documentation must distinguish wired behavior from helpers and planned work.
- The next unused story IDs are HELIOS-270 through HELIOS-296. Existing batch files use the reviewed-story format parsed by `scripts/backlog/sync_issues.py`.
- `docs/backlog/` is an automation boundary. This batch adds one new batch file but does not relocate or rewrite existing batches.
- The work is documentation-only. Source defects discovered during investigation belong in `Known Issues.md` and, where appropriate, existing or new GitHub issues rather than being fixed inside documentation stories.

### Priority definitions

- **P0 — Blocking:** Establishes the vault or documents the primary architecture and workflows needed for the replacement to be usable.
- **P1 — Required for the iteration:** Completes subsystem, concept, and operational coverage after the core navigation is established.
- **P2 — Hardening:** Preserves useful historical or secondary material and improves navigation without blocking the main documentation path.

### Definition of done for this batch

A story is complete only when:

1. Its claims have been checked against the assigned source paths and tests, not copied uncritically from legacy documentation.
2. Implemented, partially wired, planned, deferred, and historical behavior are explicitly distinguished.
3. The note has a distinct subject boundary, source anchors, intentional links, and no duplicate canonical explanation of another story's subject.
4. Relevant legacy material has been mined, consolidated, preserved, or explicitly marked for retirement.
5. Source paths, note properties, links, and examples have been reviewed, and any discovered defects are recorded rather than silently documented as intended behavior.
6. The note is reachable from `Home.md` or another approved hub. GitHub Issues remains the source of truth for completion state.
7. Findings, issue/story references, and forward-link handoffs are recorded when discovered; batch-end stories consolidate rather than serve as the first capture point.
8. A link to a not-yet-created canonical note is recorded as a HELIOS-295 integration handoff. It must not create an empty placeholder, broken canonical link, or reverse dependency.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-270 | Establish the documentation vault and ownership model | P0 | — |
| HELIOS-271 | Document system architecture and manifest boundaries | P0 | HELIOS-270 |
| HELIOS-272 | Document the domain model and resource state | P1 | HELIOS-270 |
| HELIOS-273 | Document the HCL configuration schema | P0 | HELIOS-270 |
| HELIOS-274 | Document HCL evaluation and configuration loading | P0 | HELIOS-270, HELIOS-273 |
| HELIOS-275 | Document graph management and legacy plan diffs | P1 | HELIOS-270, HELIOS-272 |
| HELIOS-276 | Document constructs and resource identity | P1 | HELIOS-270, HELIOS-272 |
| HELIOS-277 | Document state ownership and consistency | P0 | HELIOS-270, HELIOS-272, HELIOS-276 |
| HELIOS-278 | Document operation lifecycle and fencing | P1 | HELIOS-270, HELIOS-272, HELIOS-277 |
| HELIOS-279 | Document the infrastructure runtime | P0 | HELIOS-270, HELIOS-276 |
| HELIOS-280 | Document infrastructure planning and execution | P1 | HELIOS-270, HELIOS-275, HELIOS-279 |
| HELIOS-281 | Document reconciliation drift and recovery | P1 | HELIOS-270, HELIOS-278, HELIOS-280 |
| HELIOS-282 | Document the compute and storage controllers | P1 | HELIOS-270 |
| HELIOS-283 | Document the provider system and composition | P0 | HELIOS-270, HELIOS-279, HELIOS-282 |
| HELIOS-284 | Document service orchestration | P0 | HELIOS-270, HELIOS-279, HELIOS-283 |
| HELIOS-285 | Document health checks and recovery | P1 | HELIOS-270, HELIOS-273, HELIOS-284 |
| HELIOS-286 | Document cluster coordination | P1 | HELIOS-270, HELIOS-277 |
| HELIOS-287 | Document Consul KV state and guarantees | P1 | HELIOS-270, HELIOS-277, HELIOS-286 |
| HELIOS-288 | Document API and actor messaging contracts | P1 | HELIOS-270, HELIOS-284, HELIOS-286 |
| HELIOS-289 | Document CLI commands and entrypoints | P0 | HELIOS-270, HELIOS-274, HELIOS-284 |
| HELIOS-290 | Document the terminal user interface | P2 | HELIOS-270, HELIOS-289 |
| HELIOS-291 | Document build test and CI workflows | P0 | HELIOS-270 |
| HELIOS-292 | Document local cluster operations | P0 | HELIOS-270, HELIOS-285, HELIOS-289, HELIOS-291 |
| HELIOS-293 | Preserve the Raft scope decision record | P2 | HELIOS-270, HELIOS-277 |
| HELIOS-294 | Reconcile known issues and tracking references | P1 | HELIOS-270, HELIOS-271, HELIOS-281, HELIOS-287, HELIOS-288, HELIOS-290, HELIOS-292, HELIOS-293 |
| HELIOS-295 | Integrate and validate the documentation vault | P0 | HELIOS-294 |
| HELIOS-296 | Retire legacy documentation and update repository guidance | P1 | HELIOS-295 |

---

# Phase 16 — Documentation foundation

## HELIOS-270: Establish the documentation vault and ownership model

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Foundation

### Current gap

The repository has no bounded documentation structure that prevents the same subject from being rewritten in multiple files. A new directory alone would not solve the duplication problem.

### Scope

Create the initial vault skeleton and the rules that all subject stories will follow. Investigate current documentation links, source-comment references, backlog automation boundaries, and Obsidian's core-plugin behavior before fixing the structure.

### Deliverables

- `knowledge/Home.md`
- `knowledge/Migration Map.md` as a working old-to-new disposition tracker
- The approved top-level folders for modules, concepts, reference, operations, decisions, and assets
- Minimal shared Obsidian configuration where useful, without community-plugin dependencies or machine-specific workspace state
- A short documentation charter in `Home.md` covering canonical ownership, note creation, source verification, and linking

### Acceptance criteria

- [ ] `knowledge/` is the only new documentation root introduced by this story; existing `docs/` content remains untouched.
- [ ] `docs/backlog/`, its workflow path filter, and `scripts/backlog/sync_issues.py` remain unchanged.
- [ ] `Home.md` distinguishes start-here paths for users, contributors, and operators and links to the approved subject map.
- [ ] The charter requires a distinct source boundary or user task before a new note is created and identifies where cross-cutting subjects live.
- [ ] GitHub-compatible relative Markdown links are used for vault-internal navigation unless a repository-wide decision records why another convention is required. Links must remain readable on GitHub and in ordinary editors.
- [ ] Note properties and a small controlled tag vocabulary are defined without requiring Dataview or other community plugins.
- [ ] Source references use repository paths and symbols rather than unresolved wikilinks to Go files.
- [ ] `Migration Map.md` contains one row for every tracked `docs/` path, including assets and retained backlog files, with disposition, successor and section or archive rationale, live-reference inventory, and review state.
- [ ] `Home.md` labels the vault as migration-in-progress until HELIOS-296, while legacy `docs/` remains the authoritative guidance. Note verification metadata is not a story-completion status.
- [ ] `Home.md` contains a compact maintenance rule and subject-to-canonical-note/source map. Source-changing PRs update affected notes or record a HELIOS-295 handoff through normal PR review; per-topic people/team notification rosters and a second dependency index are not introduced.
- [ ] Notes are readable and navigable as plain Markdown without Obsidian. Obsidian graph/backlink views are an optional convenience; community plugins and machine-specific workspace state are not required.
- [ ] No empty placeholder notes or orphan drafts are introduced.

### Verification

```text
Open knowledge/ as an Obsidian vault and navigate from Home.md.
Confirm no community plugin is required for basic navigation.
Verify all legacy documentation files are represented in the migration map.
```

---

# Phase 17 — System, configuration, and domain

## HELIOS-271: Document system architecture and manifest boundaries

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Architecture

### Current gap

Architecture principles, manifest scopes, component relationships, and current execution paths are spread across `design.md`, `architecture-baseline.md`, `infra-design.md`, and several subsystem documents.

### Scope

Investigate the major package boundaries and the internal cluster-infrastructure manifest versus user-workload manifest split. Produce the canonical architecture note and one maintainable system diagram.

### Source investigation

- `pkg/model`, `pkg/controller`, `pkg/infra`, `pkg/provider`, `pkg/service`, `cmd`
- `bin/helios/*.hcl`
- `docs/design.md`, `docs/architecture-baseline.md`, `docs/infra-design.md`, `docs/requirements.md`
- `README.md`

### Deliverable

`knowledge/System Architecture.md`

### Acceptance criteria

- [ ] The note explains current package/layer direction and cross-package ownership without listing every Go file.
- [ ] Both manifest scopes and their relationship are explained with source-backed examples.
- [ ] The primary validate, plan, apply, observe, and teardown paths are shown at a high level, with detailed ownership delegated to module notes.
- [ ] Cohesion, coupling, state ownership, and error-handling principles are retained only where they guide current code changes.
- [ ] The diagram reflects current wired composition and does not present planned constructs or observability as implemented.
- [ ] Historical design proposals are labeled and linked rather than copied into current-state sections.
- [ ] Original product requirements from `docs/requirements.md` are treated as historical input, not current-state truth. Unimplemented or divergent requirements are labeled historical/planned or routed to Known Issues rather than silently documented as implemented.

### Verification

```text
Trace one CLI apply path through its composition root and core service.
Cross-check package arrows and manifest examples against source.
```

---

## HELIOS-272: Document the domain model and resource state

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Domain model

### Current gap

`docs/model.md` combines configuration, graph, node, revision, operation, and state material. Those subjects now have different owners and need a focused domain map.

### Scope

Investigate the domain types used for desired state, observed state, resource state, convergence, revisions, compute nodes, and errors. Explain relationships and invariants without absorbing the dedicated identity, operation, graph, or state-ownership notes.

### Source investigation

- `pkg/model/model.go`, `desired.go`, `observed.go`, `resource_state.go`, `revision.go`, `convergence.go`, `state.go`
- `pkg/model/compute/node.go`, `identity.go`
- `pkg/model/errors/errors.go`
- Associated tests
- `docs/model.md`, `docs/architecture-baseline.md`

### Deliverable

`knowledge/modules/Domain Model.md`

### Acceptance criteria

- [ ] A reader can identify the purpose and lifecycle of each major domain type without a type-by-type API dump.
- [ ] Desired, observed, resource, and operation state are distinguished clearly.
- [ ] Node lifecycle and error semantics link to the canonical provider or operation notes where appropriate.
- [ ] Revision inputs and exclusions are summarized accurately, with implementation discrepancies routed to `Known Issues.md`.
- [ ] Scope, identity, graph topology, and cross-store consistency are linked to their canonical concept notes rather than redefined.
- [ ] Canonical `model.ComputeConvergence` report/status, staleness, and orphan semantics are owned here; reconciliation-time `DriftReport` behavior links to HELIOS-281 and convergence wire messages link to HELIOS-288 rather than receiving a second definition.
- [ ] Tests used to establish important invariants are listed as source anchors.

### Verification

```text
grep or inspect source declarations for each documented domain relationship.
Run the relevant model tests if behavior needs confirmation.
```

---

## HELIOS-273: Document the HCL configuration schema

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Configuration

### Current gap

The existing HCL reference mixes schema, evaluation internals, examples, and historical behavior, making it difficult to use as a lookup reference.

### Scope

Investigate the manifest schema and sample manifests. Produce a task-oriented schema reference and leave parsing and evaluation mechanics to HELIOS-274.

### Source investigation

- `pkg/model/config.go`
- `pkg/model/config_test.go`
- `bin/helios/bootstrap.cluster.hcl`
- `bin/helios/local.cluster.hcl`
- `bin/helios/local-dev.cluster.hcl`
- `bin/helios/integration.cluster.hcl`
- `docs/hcl-config.md`

### Deliverable

`knowledge/reference/HCL Schema.md`

### Acceptance criteria

- [ ] Cluster, service, build, healthcheck, dependency, variable, object, and related supported blocks are covered with accurate field names and types.
- [ ] Internal infrastructure and user-workload manifest examples are clearly separated.
- [ ] Required, optional, defaulted, repeated, and provider-specific fields are distinguished from source behavior.
- [ ] Variable files and overrides are described at the user-facing level without duplicating evaluator internals.
- [ ] Examples are checked against current parsers and sample manifests and contain no secrets.
- [ ] Unsupported or partially implemented fields are labeled and routed to `Known Issues.md` where needed.

### Verification

```text
Compare every documented block and attribute with config structs and tests.
Run validate against the checked-in sample manifests where applicable.
```

---

## HELIOS-274: Document HCL evaluation and configuration loading

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Configuration

### Current gap

Evaluation order, variable/local handling, function behavior, dynamic expansion, and configuration loading are buried in broad model and HCL documents.

### Scope

Investigate the evaluation engine and loading path from files and CLI overrides to evaluated configuration. Explain precedence and failure behavior precisely.

### Source investigation

- `pkg/model/eval/eval.go` and tests
- `pkg/model/config.go` and tests
- CLI configuration-loading call sites
- `.hevars` or variable-file examples present in the repository
- `docs/hcl-config.md`, `docs/model.md`, `docs/cli-tui.md`

### Deliverable

`knowledge/modules/Configuration and HCL Evaluation.md`

### Acceptance criteria

- [ ] Parse, evaluation, variable/local resolution, object construction, functions, and dynamic-block expansion are explained in their actual order.
- [ ] Variable sources and precedence are reconciled with the current source, including any discrepancy with legacy claims.
- [ ] Error behavior identifies where diagnostics originate and whether evaluation is side-effect free.
- [ ] The function inventory is accurate but does not create one note or large section per function.
- [ ] Schema details link to `HCL Schema.md` rather than being repeated.
- [ ] Tests or executable examples support precedence and failure claims.

### Verification

```text
go test ./pkg/model/...
Check all documented precedence rules against tests or targeted existing behavior.
```

---

## HELIOS-275: Document graph management and legacy plan diffs

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Graph

### Current gap

The legacy graph and plan/diff engine is documented alongside the newer revision-based infrastructure planner, which obscures which path each command uses.

### Scope

Investigate graph construction, dependency levels, serialization, visualization, and the legacy plan/diff implementation. Make the relationship and differences from `InfraPlanner` explicit.

### Source investigation

- `pkg/model/graph/graph.go`, `cluster.go`, `plan.go`, `errors.go`
- Graph tests
- `pkg/infra/graph_inspect.go`
- CLI `graph` and `plan` call sites
- `docs/model.md`, `docs/service-orchestration.md`, `docs/cli-tui.md`

### Deliverable

`knowledge/modules/Graph and Planning.md`

### Acceptance criteria

- [ ] Graph topology, dependency ordering, cycle handling, serialization, and inspection are covered at module level.
- [ ] Legacy graph-diff behavior and its field coverage are distinguished from revision-based infrastructure planning.
- [ ] Current CLI plan and apply paths are described accurately, with discrepancies cross-linked to known issues or HELIOS-269 as applicable.
- [ ] Visualization behavior and failure cases are documented without implying unsupported graph guarantees.
- [ ] The note does not duplicate the detailed `InfraPlanner` explanation owned by HELIOS-280.

### Verification

```text
go test ./pkg/model/graph ./pkg/infra
Trace CLI graph and plan call sites to their implementations.
```

---

## HELIOS-276: Document constructs and resource identity

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Constructs

### Current gap

Construct scope, canonical resource keys, references, outputs, and expansion relationships are repeated across model, compute, infrastructure, and design documents with inconsistent terminology.

### Scope

Investigate the construct model and identity rules. Produce the canonical concept note for resource naming, scope, references, lifecycle categories, and outputs.

### Source investigation

- `pkg/infra/construct.go`, `cluster.go`, `reference.go`, `expand.go`, `identity_test.go`
- `pkg/model/compute/identity.go`, `node.go`
- Relevant model and provider expansion tests
- `docs/infra-design.md`, `docs/model.md`, `docs/compute-controller.md`

### Deliverable

`knowledge/concepts/Constructs and Resource Identity.md`

### Acceptance criteria

- [ ] Cluster, construct scope, display name, provider-native identity, and canonical scoped keys are defined unambiguously.
- [ ] Reference extraction, dependency inference, resolution, and output behavior are explained across supported nested values.
- [ ] Construct lifecycle categories and reuse constraints are described from current code.
- [ ] Expansion is explained at the concept level; provider-specific expansion belongs to the provider note.
- [ ] Duplicate leaf names, ambiguous bare-name lookup, and serialization stability are covered.
- [ ] Any mismatch between intended design and implementation is recorded in `Known Issues.md` rather than normalized into a false rule.

### Verification

```text
go test ./pkg/infra ./pkg/model/...
Check examples for two constructs containing same-named resources.
```

---

## HELIOS-277: Document state ownership and consistency

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / State

### Current gap

State ownership is central to the system but is described differently across the architecture baseline, Consul guarantees, Raft ADR, and newer operation/reconciliation implementations.

### Scope

Investigate every durable and in-memory state owner. Produce the canonical ownership matrix and explain consistency and failure boundaries without promising transactional guarantees the code does not provide.

### Source investigation

- `pkg/model` desired, observed, resource, and operation state
- `pkg/controller/consul`, `pkg/controller/raft`
- `pkg/controller/vault/vault.go` for the durable/in-memory state and secret-ownership boundary; authentication and token flow remain owned by HELIOS-286
- `pkg/service/leader`, `pkg/service/core`
- `pkg/infra` observer, executor, operation executor, reconciler, recovery
- Local state-file and Docker inspection paths
- `docs/architecture-baseline.md`, `docs/consul-kv-guarantees.md`, `docs/adr-raft-scope.md`, `docs/infra-design.md`

### Deliverable

`knowledge/concepts/State Ownership and Consistency.md`

### Acceptance criteria

- [ ] Docker, Consul KV, Raft/BoltDB, leader memory, local files, and any Vault-held data have explicit ownership descriptions.
- [ ] Desired, observed, resource, operation, idempotency, fencing, and health state are mapped to their actual stores.
- [ ] Read/write timing, hydration, revision pointers, and cross-store update boundaries are described accurately.
- [ ] Election-only, operation coordination, and any planned consensus behavior are distinguished.
- [ ] Split-brain, stale observation, partial persistence, and recovery windows are stated without claiming atomicity across stores.
- [ ] Other notes link here for consistency claims instead of maintaining their own matrices.

### Verification

```text
Trace representative create, restart, health-update, and operation-persistence paths.
Cross-check every matrix row against source declarations and tests.
```

---

## HELIOS-278: Document operation lifecycle and fencing

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Operations

### Current gap

Operation and task state machines, idempotency, ownership generations, retries, and worker fencing are distributed across model, Raft, executor, recovery, and backlog documents.

### Scope

Investigate the operation state model and coordination semantics. Produce the canonical lifecycle and fencing concept note, leaving storage mechanics and recovery sequencing to their dedicated notes.

### Source investigation

- `pkg/model/operation.go`, `operation_clone.go`, tests
- `pkg/controller/raft/fsm.go`, `raft.go`, tests
- `pkg/infra/operation_executor.go`, `recovery.go`, `retry.go`, `worker_guard.go`
- `pkg/service/core/core.go`
- `docs/architecture-baseline.md`, `docs/adr-raft-scope.md`, relevant backlog stories

### Deliverable

`knowledge/concepts/Operations and Fencing.md`

### Acceptance criteria

- [ ] Operation and task states, allowed transitions, terminal states, attempts, and timestamps are documented from source.
- [ ] Idempotency keys, operation identity, per-cluster ownership, active-operation records, and fencing generations are defined.
- [ ] Coordinator and worker validation semantics distinguish current wired behavior from unconnected helpers.
- [ ] Retryable, non-retryable, ambiguous, and needs-intervention outcomes are explained without duplicating executor internals.
- [ ] Snapshot/deep-copy and concurrent access invariants relevant to consumers are included.
- [ ] Relationships to HELIOS-210 through HELIOS-214, HELIOS-255, and HELIOS-256 are noted where they affect current-versus-planned claims.

### Verification

```text
go test ./pkg/model ./pkg/controller/raft ./pkg/infra
Check each documented transition against the transition guard or FSM command.
```

---

# Phase 18 — Runtime, providers, and coordination

## HELIOS-279: Document the infrastructure runtime

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Infrastructure

### Current gap

`pkg/infra` has grown from a design proposal into the main runtime, while older documentation still describes it as a migration target.

### Scope

Investigate the runtime's composition and contracts. Produce a module orientation that explains how construction, expansion, translation, references, providers, controllers, and execution fit together, with detailed algorithms delegated to subject notes.

### Source investigation

- `pkg/infra/provider.go`, `registry.go`, `controller.go`, `builder.go`, `construct.go`, `cluster.go`
- `pkg/infra/expand.go`, `reference.go`, `translate.go`, `identity_test.go`, `graph_inspect.go`
- `pkg/infra/testfixtures.go` and representative tests
- `docs/infra-design.md`, `docs/compute-controller.md`, `docs/service-orchestration.md`

### Deliverable

`knowledge/modules/Infrastructure Runtime.md`

### Acceptance criteria

- [ ] The note gives a readable map of the runtime without repeating the full package file list.
- [ ] Provider contracts, optional capabilities, registries, controller responsibilities, and builder/composition seams are explained.
- [ ] The desired-state-to-plan-to-execution path identifies which components own each phase.
- [ ] Construct, identity, planning, execution, provider, and reconciliation details link to their canonical notes.
- [ ] Test fixtures and extension seams are described for contributors.
- [ ] Legacy migration narrative and obsolete target package layouts are not presented as current architecture.

### Verification

```text
go test ./pkg/infra
Trace one desired resource from construction through provider dispatch.
```

---

## HELIOS-280: Document infrastructure planning and execution

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Planning

### Current gap

Planning, lifecycle execution, concurrency, revision comparison, and durable operation execution are spread across multiple files and stale design descriptions.

### Scope

Investigate `InfraPlanner`, `PlanExecutor`, and `OperationExecutor`. Explain action selection, safety checks, lifecycle order, state updates, concurrency, and operation coordination.

### Source investigation

- `pkg/infra/planner.go`, `executor.go`, `operation_executor.go`
- Associated unit and lifecycle tests
- `pkg/model/revision.go`, resource state types
- `pkg/service/core/core.go` call sites
- `docs/compute-controller.md`, `docs/architecture-baseline.md`, `docs/infra-design.md`

### Deliverable

`knowledge/modules/Planning and Execution.md`

### Acceptance criteria

- [ ] Create, update, replace, delete, start, stop, and no-op decisions are explained from current planning behavior.
- [ ] Revision comparison and unknown-observation safeguards are covered accurately.
- [ ] Create/start/active and create/destroy-only lifecycles, provider IDs, desired revisions, and operation metadata are documented.
- [ ] Locking, deep-copy, dependency ordering, partial failure, and same-resource versus independent-resource concurrency are covered.
- [ ] Durable operation submission and resume are distinguished from in-memory plan execution and linked to operation/recovery notes.
- [ ] The note explains current side effects and does not claim a stronger transaction boundary than the code implements.

### Verification

```text
go test ./pkg/infra
go test -race ./pkg/infra
Trace planner and executor tests for representative lifecycle cases.
```

---

## HELIOS-281: Document reconciliation drift and recovery

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Reconciliation

### Current gap

Observation, drift detection, reconciliation, retry, recovery, metrics, and logging are described in separate stale snapshots and are often confused with operation execution.

### Scope

Investigate the observe-plan-act loop and its recovery controls. Document current wiring, policies, safety behavior, and observability surfaces.

### Source investigation

- `pkg/infra/observer.go`, `drift.go`, `reconciler.go`, `recovery.go`, `retry.go`
- `pkg/infra/metrics.go`, `logger.go`, `worker_guard.go`
- Associated tests, especially concurrency and recovery tests
- `pkg/service/core/health_monitor.go` only at the boundary with health monitoring
- `docs/architecture-baseline.md`, `docs/compute-controller.md`, `docs/service-orchestration.md`

### Deliverable

`knowledge/modules/Reconciliation and Recovery.md`

### Acceptance criteria

- [ ] Observation sources, drift categories, report-only behavior, auto-correction, pause/resume, and backoff are explained from current code.
- [ ] Unknown or stale observations and their effect on destructive actions are explicit.
- [ ] Leader gating, scheduling, shutdown, and recovery barriers distinguish wired paths from intended behavior.
- [ ] Recovery decisions, resumed work, worker fencing, and observation-before-retry ownership are cross-linked without duplicating their concept notes.
- [ ] Metrics and logs identify concrete signal names or shapes and whether production export is wired.
- [ ] Race-sensitive state and concurrency guarantees are documented from tests and source.

### Verification

```text
go test ./pkg/infra
go test -race ./pkg/infra
Trace a reconciliation pass from observation through any corrective action.
```

---

## HELIOS-282: Document the compute and storage controllers

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Legacy controllers

### Current gap

The legacy `CtrlShim`/`CompImpl` delegation pattern, Docker controller, AWS shim, GCP placeholder, and commented storage code are mixed with the newer provider abstraction.

### Scope

Investigate the legacy controller package and its remaining role. Document its contracts, lifecycle guardrails, status, and relationship to provider adapters without implying it is the only execution path.

### Source investigation

- `pkg/controller/compute/compute.go`, `docker.go`, `aws.go`, `gcp.go`
- `pkg/controller/storage/storage.go`, `aws.go`, `gcp.go`
- Compute tests
- `pkg/provider/docker`, `pkg/provider/aws` at adapter boundaries
- `docs/compute-controller.md`, `docs/clustering.md`, `docs/infra-design.md`

### Deliverable

`knowledge/modules/Compute and Storage Controllers.md`

### Acceptance criteria

- [ ] The delegation/embedding chain and status-enforcement behavior are explained, including known panic or unsupported paths.
- [ ] Docker pull/build/lifecycle behavior and configuration are covered at module level.
- [ ] Legacy AWS shim and SDK provider are clearly separated; GCP and storage support status is explicit.
- [ ] The relationship between legacy controllers and newer provider adapters is shown without duplicating provider composition details.
- [ ] Test seams, including stub embedding patterns, are documented for contributors.
- [ ] Dead, commented, or placeholder code is labeled rather than given feature documentation.

### Verification

```text
go test ./pkg/controller/compute ./pkg/provider/...
Check support-status claims against constructors and call sites.
```

---

## HELIOS-283: Document the provider system and composition

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Providers

### Current gap

Provider contracts, default versus opt-in registration, Docker and AWS support, translation, expansion, and credentials are split across docs and the compile-checked composition example.

### Scope

Investigate the provider abstraction and production composition roots. Produce the canonical provider note with accurate support status and safe configuration guidance.

### Source investigation

- `pkg/infra/provider.go`, `registry.go`, `translate.go`
- `pkg/provider/registry.go`, `composition_example_test.go`
- `pkg/provider/docker`, `pkg/provider/aws`
- CLI and leader registry construction
- `docs/compute-controller.md`, `README.md`, HELIOS-254

### Deliverable

`knowledge/modules/Provider System.md`

### Acceptance criteria

- [ ] Required provider interfaces and optional capabilities are explained, including how capability absence is handled.
- [ ] Default Docker registration and explicitly configured AWS registration are distinguished accurately.
- [ ] AWS credentials, region/endpoints/emulator options, and secret-safe configuration are documented without embedding credentials.
- [ ] Translation, expansion, supported resource types, and provider-native outputs are covered for each implemented provider.
- [ ] The compile-checked composition example is linked rather than duplicated in full.
- [ ] Support status distinguishes implemented/default, implemented/opt-in, legacy, placeholder, and planned providers.
- [ ] Initialization failure behavior and test seams are documented.

### Verification

```text
go test ./pkg/provider/... ./pkg/infra/...
Verify all API names and support claims against source and tests.
```

---

## HELIOS-284: Document service orchestration

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Services

### Current gap

Core, leader, and worker service behavior is documented through several historical lifecycle descriptions, with bootstrap and grain topology mixed into clustering material.

### Scope

Investigate the service composition roots and primary workflows. Document lifecycle orchestration, bootstrap, leadership handoff, worker build delegation, and service boundaries.

### Source investigation

- `pkg/service/core/core.go`
- `pkg/service/leader/leader.go`
- `pkg/service/worker/worker.go`
- Associated tests
- `cmd/leader`, `cmd/worker`
- `docs/service-orchestration.md`, `docs/clustering.md`, `docs/architecture-baseline.md`

### Deliverable

`knowledge/modules/Service Orchestration.md`

### Acceptance criteria

- [ ] Core create, start, stop, apply, update, and teardown responsibilities are explained at a high level.
- [ ] Leader bootstrap, normal startup, composition, state hydration, and handoff behavior distinguish current code from open backlog work.
- [ ] Worker registration, build delegation, and result handling are covered at the service boundary.
- [ ] Health monitoring and operation recovery are linked to their canonical notes rather than fully re-explained.
- [ ] Service ownership of provider registries, state stores, actors, Consul, and Raft is explicit.
- [ ] Test doubles and composition seams are documented, including any stale `CoreArgs.Stub` claims that need correction.

### Verification

```text
go test ./pkg/service/... ./cmd/...
Trace bootstrap and one apply or teardown path across service boundaries.
```

---

## HELIOS-285: Document health checks and recovery

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Health

### Current gap

Manifest healthcheck fields, Docker and Consul registration, health monitoring, restart behavior, and observation failures are split across HCL, compute, service, and known-issue documents.

### Scope

Investigate healthcheck translation and the monitoring/recovery loop. Produce one end-to-end health note covering current behavior and explicit failure semantics.

### Source investigation

- Healthcheck configuration types and validation
- Docker provider healthcheck translation
- Consul service registration and health queries
- `pkg/service/core/health_monitor.go` and tests
- `pkg/controller/consul` health/state paths
- `docs/hcl-config.md`, `docs/service-orchestration.md`, `docs/architecture-baseline.md`, HELIOS-263

### Deliverable

`knowledge/concepts/Health Checks and Recovery.md`

### Acceptance criteria

- [ ] Manifest healthcheck configuration flows through validation to Docker and Consul representations.
- [ ] Supported versus unsupported healthcheck combinations and multiple-healthcheck behavior are accurate.
- [ ] Monitoring source selection, Consul/Docker fallback, restart decisions, backoff, and circuit-breaker behavior are explained from source.
- [ ] Observation errors, empty or stale results, and freshness are not mislabeled as healthy.
- [ ] Health state persistence and interaction with reconciliation or operations are cross-linked rather than duplicated.
- [ ] Known limitations link to HELIOS-263, HELIOS-265, or `Known Issues.md` as appropriate.

### Verification

```text
go test ./pkg/service/core ./pkg/controller/compute ./pkg/controller/consul ./pkg/provider/docker
Trace one healthcheck from HCL to runtime registration.
```

---

## HELIOS-286: Document cluster coordination

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Coordination

### Current gap

Proto.Actor, Consul, Raft, Vault, ports, membership, and observability setup are spread across clustering and baseline documents with uneven test-status claims.

### Scope

Investigate the coordination implementations and their actual lifecycle. Document topology, responsibilities, startup/shutdown, failure boundaries, and test seams.

### Source investigation

- `pkg/controller/actor/actor.go`, `otel.go`
- `pkg/controller/consul/consul.go`, `service_registration.go`, `migration.go`
- `pkg/controller/raft/raft.go`, `fsm.go`
- `pkg/controller/vault/vault.go`
- `bin/docker` and Consul configuration where present
- `docs/clustering.md`, `docs/architecture-baseline.md`, `docs/consul-kv-guarantees.md`

### Deliverable

`knowledge/modules/Cluster Coordination.md`

### Acceptance criteria

- [ ] Actor cluster setup, membership, grain hosting, and OTel wiring are explained at module level.
- [ ] Consul registration, health, catalog, and migration responsibilities are distinguished from state-store details owned by HELIOS-287.
- [ ] Raft service lifecycle, election role, FSM boundary, persistence directories, and snapshot responsibilities are covered.
- [ ] Vault authentication and token flow are documented without exposing secrets.
- [ ] Ports and local/cluster topology are accurate and linked to the operations note rather than repeated there.
- [ ] Concrete structs versus interfaces, actual test coverage, and known test gaps are stated accurately.
- [ ] Operation/fencing semantics and message payload details link to their dedicated notes.

### Verification

```text
go test ./pkg/controller/actor ./pkg/controller/consul ./pkg/controller/raft ./pkg/controller/vault
Cross-check topology and port claims against source and container configuration.
```

---

## HELIOS-287: Document Consul KV state and guarantees

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Reference

### Current gap

The Consul guarantees document mixes durable reference material with future recommendations, while current key schema and state-store behavior have evolved.

### Scope

Investigate actual Consul KV usage and guarantees. Produce a concise reference separating current behavior, operational constraints, historical recommendations, and future proposals.

### Source investigation

- `pkg/controller/consul/state_store.go`, `consul_state.go`, `migration.go`, `service_registration.go`
- `pkg/controller/consul/consul.go`
- State-store and migration tests
- `docs/consul-kv-guarantees.md`, `docs/clustering.md`, `docs/architecture-baseline.md`
- HELIOS-220, HELIOS-224, HELIOS-258

### Deliverable

`knowledge/reference/Consul KV.md`

### Acceptance criteria

- [ ] Current key/path shapes, value ownership, revision/current pointers, and legacy keys are documented from source.
- [ ] Default consistency, CAS/ModifyIndex, transactions, sessions/locks, partitioning, and value-size constraints are stated accurately.
- [ ] Current CAS/retry/error behavior and migration behavior are distinguished from recommendations that are not implemented.
- [ ] Backup, pruning, rollback, and partial-failure guarantees link to current limitations or backlog stories.
- [ ] The note avoids repeating the state-ownership narrative and links to its canonical concept note.
- [ ] Any proposed future key schema is clearly historical or planned and cannot be mistaken for deployed behavior.

### Verification

```text
go test ./pkg/controller/consul
Compare documented key formats and consistency claims with implementation and tests.
```

---

## HELIOS-288: Document API and actor messaging contracts

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / API

### Current gap

The proto file, generated types, actor grains, and service request/response flows are mentioned in multiple places without a clear statement of what API actually exists.

### Scope

Investigate the protobuf definitions and actor message flows. Document message ownership, request/response paths, serialization expectations, and the absence or presence of network services.

### Source investigation

- `pkg/api/proto/helios.proto`
- `pkg/controller/actor/actor.go` grain registrations and handlers
- `pkg/service/leader`, `pkg/service/worker`, `pkg/service/core` message call sites
- `cmd` request paths
- `docs/clustering.md`, `docs/service-orchestration.md`, `docs/cli-tui.md`

### Deliverable

`knowledge/modules/API and Messaging.md`

### Acceptance criteria

- [ ] The note documents the `.proto` source and meaningful message groups rather than generated `helios.pb.go` internals.
- [ ] Actor grain names, handlers, request/response payloads, and caller/callee ownership are mapped accurately.
- [ ] Leader, worker, build, plan, lifecycle, operation, and status message paths are covered where implemented.
- [ ] The note explicitly states whether a protobuf RPC service/gRPC server exists; actor messaging is not presented as a public network API.
- [ ] Generated-code regeneration expectations link to the build/development note rather than duplicating its workflow.
- [ ] Compatibility or versioning guarantees are claimed only where tests or source support them.

### Verification

```text
Compare documented messages with helios.proto and actor registration/handler call sites.
Confirm the presence or absence of protobuf service declarations and server implementations.
```

---

# Phase 19 — Interfaces, operations, and decisions

## HELIOS-289: Document CLI commands and entrypoints

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / CLI

### Current gap

Command coverage in `docs/cli-tui.md` lags newer lifecycle, status, operation, convergence, and graph paths, and does not always distinguish local from cluster-backed execution.

### Scope

Investigate command registration, flags, composition roots, and leader/worker entrypoints. Produce a command-oriented CLI note that links to canonical subject references.

### Source investigation

- `cmd/cli/main.go`
- `cmd/leader/leader.go`
- `cmd/worker/worker.go`
- Associated tests
- `pkg/provider` composition roots
- `docs/cli-tui.md`, `docs/development.md`, `docs/hcl-config.md`

### Deliverable

`knowledge/modules/CLI and Entrypoints.md`

### Acceptance criteria

- [ ] All registered commands and subcommands are covered, including validate, plan, graph, lifecycle, apply, status, convergence, and operations where present.
- [ ] Global and per-command flags, manifest selection, variable overrides, output formats, and exit behavior are accurate.
- [ ] Local/direct and leader/cluster-backed paths are distinguished for each command family.
- [ ] Provider initialization and failure behavior at CLI/leader composition roots is explained.
- [ ] Leader and worker binary startup modes and required configuration are documented.
- [ ] Command semantics link to the owning HCL, planning, operations, or service notes instead of reproducing their internals.
- [ ] The TUI has its own concise note and is linked rather than mixed into command internals.

### Verification

```text
go test ./cmd/...
go run ./cmd/cli --help
Check each documented command and flag against registered command definitions.
```

---

## HELIOS-290: Document the terminal user interface

**Priority:** P2  
**Issue type:** Task  
**Type:** Documentation / TUI

### Current gap

The Bubble Tea interface has screen and mock-data details spread across a few files but no focused explanation of what is interactive, what is mock-driven, and how it connects to real services.

### Scope

Investigate the TUI model, views, styling, update flow, and data source. Document current capabilities and limitations without turning it into a roadmap.

### Source investigation

- `cmd/ui/ui.go`, `model.go`, `views.go`, `styles.go`, `mock.go`
- Any CLI/TUI launch path
- `docs/cli-tui.md`
- Observability backlog stories only where needed to label future integration

### Deliverable

`knowledge/modules/Terminal UI.md`

### Acceptance criteria

- [ ] Screen/navigation structure, model updates, views, styling, and startup flow are explained at module level.
- [ ] Cluster-management and metrics screens identify which data is mock-driven and which is live.
- [ ] Keyboard controls and user-visible states are documented where stable.
- [ ] Integration with CLI or service APIs is described accurately without claiming unimplemented operational views.
- [ ] Mock limitations are linked to relevant known issues or observability backlog stories.

### Verification

```text
go test ./cmd/...
Inspect screen/model transitions and mock data sources against the note.
```

---

## HELIOS-291: Document build test and CI workflows

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Development

### Current gap

Build targets, test categories, toolchain setup, generated code, and workflows are described in several places, with older claims about prerequisites and integration behavior.

### Scope

Investigate the supported developer and CI workflows. Produce a task-oriented build/test reference with accurate prerequisites and mutation behavior.

### Source investigation

- `Makefile`, `scripts/test-makefile.sh`
- `.github/actions/setup-go/action.yml`
- `.github/workflows/ci.yml`, `docker-integration.yml`, `backlog-issues.yml`, `pr-milestones.yml`
- `scripts/backlog/` at the automation boundary
- `go.mod`, `test/integration`
- `docs/development.md`

### Deliverable

`knowledge/operations/Build Test and CI.md`

### Acceptance criteria

- [ ] Default, build, unit, race, integration-compile, integration, formatting, tidy, and generated-code workflows are covered as they exist.
- [ ] Target prerequisites and which commands mutate files versus only verify are explicit.
- [ ] Go toolchain source, module caching, and required local tools agree with `go.mod` and CI configuration.
- [ ] Unit, race, Docker-dependent, nightly, and manually dispatched verification are clearly separated.
- [ ] Test-double patterns and package/integration test conventions are summarized for contributors.
- [ ] Backlog automation is identified as an operational boundary without documenting every parser implementation detail.
- [ ] Verification claims distinguish commands run locally from the latest known CI result.
- [ ] Python 3 and authenticated `gh` are documented as backlog-automation prerequisites only, not Go build/test prerequisites. `sync_issues.py --list` is identified as offline parse/dependency validation; `--all --dry-run` is identified as requiring GitHub access through `gh`.
- [ ] Environment-limited checks are recorded as unrun or CI-verified; no local execution is claimed when the runtime is unavailable.

### Verification

```text
make build
make unit
make test-makefile
go test -run '^$' ./test/integration/...
Validate workflow YAML and reconcile documented triggers with source.
```

---

## HELIOS-292: Document local cluster operations

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Operations

### Current gap

Sample manifests, container topology, environment variables, CLI recipes, state paths, and integration setup are spread across README, development, HCL, clustering, and CLI documents.

### Scope

Investigate the runnable local workflows. Produce a practical operations note with prerequisites, manifest choices, command recipes, state locations, and cleanup/troubleshooting.

### Source investigation

- `bin/helios/*.hcl`
- `bin/docker/leader.Dockerfile`, `worker.Dockerfile`, entrypoints
- `bin/docker/api.dockerfile` and its Makefile/CI references
- `test/integration`
- CLI command definitions
- Local configuration/environment handling in source
- `README.md`, `docs/development.md`, `docs/clustering.md`, `docs/cli-tui.md`, `docs/hcl-config.md`

### Deliverable

`knowledge/operations/Local Cluster Operations.md`

### Acceptance criteria

- [ ] Prerequisites and the purpose of each checked-in sample manifest are explained.
- [ ] Validate, plan, graph, up, down, apply, status, convergence, and ops recipes use current command syntax.
- [ ] Local-dev leader/worker topology, ports, volumes/state paths, environment variables, and configuration loading are accurate.
- [ ] Docker-dependent integration setup, cleanup, and common failure diagnosis are covered.
- [ ] State persistence and destructive cleanup warnings are explicit and do not expose secrets.
- [ ] Command semantics and container internals link to their canonical notes rather than being repeated.
- [ ] `bin/docker/api.dockerfile` and its build/CI references are checked against current source and cross-linked to HELIOS-268; stale or unavailable targets are labeled rather than presented as runnable.

### Verification

```text
Check every command and path against source.
Run non-destructive local validation where possible.
Run Docker-dependent workflows only when Docker is available and record the result accurately.
```

---

## HELIOS-293: Preserve the Raft scope decision record

**Priority:** P2  
**Issue type:** Task  
**Type:** Documentation / Decision

### Current gap

The Raft scope ADR contains useful decision context but is indexed as a current architecture reference rather than a historical decision record.

### Scope

Preserve the ADR in the vault's decision area, add navigation and properties, and link it to current state and operation notes without rewriting history to match newer code.

### Source investigation

- `docs/adr-raft-scope.md`
- Current Raft, Consul, and operation implementations relevant to the decision
- `docs/architecture-baseline.md`, `docs/consul-kv-guarantees.md`

### Deliverable

`knowledge/decisions/ADR-001 Raft Scope and State Ownership.md`

### Acceptance criteria

- [ ] The original context, options, decision, rationale, and consequences remain identifiable.
- [ ] Properties mark the note as a historical decision and link to current-state notes.
- [ ] Material differences between the decision and current implementation are called out as follow-up context, not silently edited into the original decision.
- [ ] The note is reachable from `Home.md`, `System Architecture.md`, and `State Ownership and Consistency.md` where useful.
- [ ] No new ADRs are invented for legacy documents merely to give them successors.

### Verification

```text
Compare the migrated ADR with the Git-tracked source and current Raft/state implementations.
```

---

## HELIOS-294: Reconcile known issues and tracking references

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Maintenance

### Current gap

`docs/known-issues.md` combines active defects, dead code, historical concerns, and broad parity aspirations. Individual documents also maintain local issue lists that drift independently.

### Scope

Consolidate findings captured incrementally during the subject investigations into one concise issue index. Module notes do not maintain duplicate issue lists. Separate actionable defects from deferred ideas and historical observations.

### Source investigation

- Findings recorded by HELIOS-270 through HELIOS-293
- `docs/known-issues.md` and all legacy documents
- Open and closed GitHub issues
- Existing backlog batches

### Deliverable

`knowledge/Known Issues.md`

### Acceptance criteria

- [ ] Each active item has a source anchor, impact statement, and GitHub issue or explicit backlog story reference where available.
- [ ] Implemented-but-unwired helpers, placeholders, dead code, stale documentation, and actual runtime defects are distinguished.
- [ ] Closed issues and stale checklist items are not presented as active work.
- [ ] Module notes link to the canonical issue entry instead of maintaining copies of the same issue list.
- [ ] Compose/Kubernetes parity items are retained only as a clearly labeled deferred roadmap if still wanted; otherwise they are retired with the legacy document.
- [ ] Missing tracking is identified for maintainer triage without inventing issue completion state.
- [ ] Story IDs and issue/story references are valid without inferring completion state from the batch.
- [ ] The note remains an index and does not copy full issue bodies or backlog acceptance criteria.
- [ ] Migration-map completeness, vault link/orphan validation, and legacy cutover are owned by HELIOS-295/HELIOS-296, not this story.
- [ ] Findings arriving after consolidation are handed to HELIOS-295 for integration rather than silently omitted.

### Verification

```text
Cross-check every active item against current source and GitHub issue state.
Check all story IDs and issue links for validity.
```

---

# Phase 20 — Vault integration and legacy cutover

## HELIOS-295: Integrate and validate the documentation vault

**Priority:** P0  
**Issue type:** Task  
**Type:** Documentation / Verification

### Current gap

Individually correct notes can still produce a poor vault if links, properties, ownership, or navigation are inconsistent, or if legacy contradictions remain unresolved.

### Scope

Integrate all subject notes into a coherent vault, perform cross-note review, validate links and coverage, and finalize the migration dispositions before removing legacy documentation.

### Deliverables

- Finalized `knowledge/Home.md` and `knowledge/Migration Map.md`
- A standard-library-only documentation validation script and an explicit GO/NO-GO integration result
- A source-to-note and legacy-link coverage review
- Review evidence recorded on the GitHub issue

### Acceptance criteria

- [ ] Every major source area is represented by a note or an explicit exclusion for generated, placeholder, personal, or automation-only material.
- [ ] Every vault note has inbound navigation, valid properties where required, and intentional related links; no orphan drafts remain.
- [ ] Each cross-cutting subject has one canonical owner and other notes link to it rather than repeating it.
- [ ] Current-versus-planned labels are consistent across module, concept, operations, and known-issue notes.
- [ ] All cutover notes have `verification: source-verified`; the migration-in-progress notice remains until HELIOS-296.
- [ ] `Home.md` and hub notes contain concise annotations, not copied introductions from every linked note.
- [ ] Every forward-link handoff is resolved. No empty placeholders, broken canonical links, or reverse dependencies remain.
- [ ] The approved Markdown-link convention works in both plain repository views and Obsidian; repository/source links are valid.
- [ ] The migration map contains a reviewed row for every tracked `docs/` path, including assets and retained backlog files, with successor and section where applicable or an archive rationale.
- [ ] Relevant old sections and anchors have a mapped destination where a legacy document splits across notes. Repository-owned live links have update targets; legacy-to-legacy links are consolidated rather than left dependent on files scheduled for deletion.
- [ ] Historical references inside merged `docs/backlog/**` batches remain unchanged under a documented checker allowlist; retained operational paths are required to resolve.
- [ ] A standard-library-only checker, such as `scripts/docs/validate_docs.py`, validates migration-map completeness, note links/anchors and properties, Home reachability, unresolved handoffs, and non-allowlisted references to retiring paths.
- [ ] The checker has a post-cutover mode that verifies retired paths are absent, retained paths remain, successors resolve, notes are reachable, and stale live references are absent.
- [ ] A lightweight CI docs job runs the checker and `python3 scripts/backlog/sync_issues.py --list`. It does not require Docker, authenticated `gh`, or network access beyond checkout.
- [ ] Relevant Go tests and documentation checks pass, with any environment-limited verification stated explicitly.
- [ ] The integration result is explicitly GO or NO-GO. NO-GO leaves the repository in coexistence with legacy `docs/` authoritative and performs no deletion or README/AGENTS switch.
- [ ] GO records the legacy Git tag name, pre-migration commit, tag requirement before deletion, and rollback procedure. This story itself does not delete legacy files or retarget repository guidance.

### Verification

```text
Open knowledge/ directly as an Obsidian vault and exercise graph/backlink navigation.
python3 scripts/docs/validate_docs.py --pre-cutover
python3 scripts/backlog/sync_issues.py --list
make build
make unit
make test-makefile
Record GO/NO-GO and the baseline commit/tag on the GitHub issue.
```

---

## HELIOS-296: Retire legacy documentation and update repository guidance

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Cutover

### Current gap

Keeping both documentation systems after the vault is complete would reintroduce split ownership and allow stale legacy claims to remain discoverable as current guidance.

### Scope

Execute the reviewed cutover: update repository references, preserve the approved legacy baseline in Git, and remove only documents whose dispositions are complete. Keep backlog automation and any explicitly retained assets intact.

### Deliverables

- Updated `README.md` and `AGENTS.md`
- Updated source or workflow references to retired documentation paths
- Removed legacy documents approved for retirement
- Final cutover evidence on the GitHub issue

### Acceptance criteria

- [ ] HELIOS-295 records GO before work begins, and the pre-migration commit is tagged before deletion.
- [ ] The cutover is one focused, revertible PR. Reverting it restores both the legacy tree and repository guidance as one rollback unit.
- [ ] `README.md` points to `knowledge/Home.md` and a small set of high-use notes instead of the old document table.
- [ ] `AGENTS.md` directs contributors to the canonical vault and requires updating existing subject owners rather than creating duplicate summaries.
- [ ] References such as `pkg/provider/composition_example_test.go` no longer point to retired documents.
- [ ] `docs/backlog/` and its automation remain functional, and no story identity or completion state is changed by the cutover. Historical references inside merged backlog batches remain unchanged.
- [ ] Only documents marked retire/archive in the completed migration map are removed; the Git baseline remains the archive.
- [ ] No redirect-stub forest is created. Live repository-owned links are updated directly; the migration map plus legacy Git tag preserve historical navigation.
- [ ] `docs/Helios.excalidraw` and `docs/helios.code-workspace` receive explicit reviewed dispositions rather than being copied automatically.
- [ ] Post-cutover validation verifies retired paths are absent, retained paths remain, successor links resolve, notes are reachable, and no unintended references remain.
- [ ] The vault, relevant build/test checks, and merged backlog synchronization workflow still pass after cutover. Environment-limited local checks are not represented as passing.
- [ ] A material knowledge or navigation regression after merge triggers a full cutover-PR revert rather than piecemeal file restoration.

### Verification

```text
git diff --check
make build
make unit
python3 scripts/docs/validate_docs.py --post-cutover
python3 scripts/backlog/sync_issues.py --list
Review the final tree, link inventory, and migration map on the GitHub issue.
Verify the merged backlog synchronization workflow result before closing the issue.
```

---

## Relationship to other batches

| Existing story or batch | Relationship |
|---|---|
| HELIOS-231 | Lifecycle verification may establish behavior that the operations and known-issues notes must reflect; this batch does not replace that release gate. |
| HELIOS-240 through HELIOS-248 | Observability architecture remains owned by that product track. Documentation stories record current telemetry wiring without creating a premature observability platform note. |
| HELIOS-254 | The completed provider-composition example is a canonical source for the provider story rather than something to duplicate. |
| HELIOS-257 through HELIOS-269 | Open correctness, recovery, health, build, and CLI stories may change documented behavior. Subject notes must record current limitations and link to the relevant issue. |
| `2026-12-13-execution-foundations.md` | Provides historical scope and current-versus-planned context; GitHub Issues remains authoritative for completion state. |
| `2026-12-13-techdebt.md` | Provides CI/build/provider investigation context without making those stories part of this documentation batch. |

---

## Out of scope for this batch

- Fixing source-code defects discovered while documenting. Record them in `Known Issues.md` and route them to GitHub Issues or the appropriate implementation batch.
- Moving `docs/backlog/`, changing story IDs, or rewriting backlog synchronization and review automation.
- Creating one note per Go file, per exported type, per CLI command, or per backlog story.
- Copying the legacy tree into an in-vault archive or manufacturing ADRs for every old design document.
- Documenting generated `helios.pb.go` internals, personal IDE workspace files, build outputs, or secrets.
- Adding a documentation framework, generated API-doc pipeline, or required Obsidian community plugins.
- Making Python, `gh`, or documentation validation prerequisites for `make build` or `make unit`; vendoring a Python runtime or rewriting backlog automation for this documentation effort.
- Guaranteeing arbitrary external bookmarks through redirect stubs, or rewriting historical references in merged backlog batches.
- Claiming that Docker integration, nightly CI, or another environment-dependent verification ran when it did not.