---
type: moc
status: current
source_paths:
  - AGENTS.md
  - docs
  - docs/backlog/2026-12-20-obsidian-documentation.md
verified: 2026-12-20
tags:
  - navigation
  - governance
---

# Helios Knowledge Base

> **Migration in progress:** the legacy [`docs/`](../docs/) tree remains the authoritative repository guidance until HELIOS-296 completes cutover. This vault currently contains its foundation only, not the completed subject documentation.

Helios is a Go proof-of-concept for orchestrating container and compute workloads from HCL manifests. This vault is being built as a source-verified, maintainable map of the implementation. It is designed to work as plain Markdown in GitHub or an ordinary editor; Obsidian graph, backlink, and property views are optional conveniences.

## Start here

| Audience | Current path during migration |
|---|---|
| New contributor | Read the legacy [design](../docs/design.md) and [development](../docs/development.md) guides, then use the [documentation backlog](../docs/backlog/2026-12-20-obsidian-documentation.md) to see where their canonical replacements are being built. |
| Manifest author | Use the legacy [HCL configuration reference](../docs/hcl-config.md) until HELIOS-273 and HELIOS-274 publish the replacement schema and evaluation notes. |
| Operator | Use the legacy [CLI/TUI](../docs/cli-tui.md), [development](../docs/development.md), and [clustering](../docs/clustering.md) material until HELIOS-289 through HELIOS-292 publish the replacement command and local-operations notes. |
| Documentation contributor | Start with the backlog, this charter, and the [Migration Map](Migration%20Map.md). Work one subject at a time and do not create duplicate summaries. |
| Maintainer | Use GitHub Issues and the milestone `2026-12-20-obsidian-documentation` for completion state. This vault does not track story completion. |

## Canonical subject map

The “target note” column is the **planned** destination, not a claim that the note exists yet. Notes are created by their assigned story and linked from this page only when they exist. Source paths in backticks are investigation anchors, not file links.

| Subject | Target note | Source boundary | Story |
|---|---|---|---|
| System architecture and manifest scopes | `knowledge/System Architecture.md` | `pkg/model`, `pkg/controller`, `pkg/infra`, `pkg/provider`, `pkg/service`, `cmd`, `bin/helios/*.hcl` | HELIOS-271 |
| Domain model and resource state | `knowledge/modules/Domain Model.md` | `pkg/model` desired, observed, resource, convergence, revision, compute, and error types | HELIOS-272 |
| HCL schema | `knowledge/reference/HCL Schema.md` | `pkg/model/config.go`, configuration tests, `bin/helios/*.hcl` | HELIOS-273 |
| HCL evaluation and loading | `knowledge/modules/Configuration and HCL Evaluation.md` | `pkg/model/eval`, configuration parsing and CLI loading paths | HELIOS-274 |
| Graph management and legacy diffs | `knowledge/modules/Graph and Planning.md` | `pkg/model/graph`, graph inspection and CLI graph/plan call sites | HELIOS-275 |
| Constructs and resource identity | `knowledge/concepts/Constructs and Resource Identity.md` | `pkg/infra/construct.go`, `cluster.go`, `reference.go`, `expand.go`, compute identity | HELIOS-276 |
| State ownership and consistency | `knowledge/concepts/State Ownership and Consistency.md` | Model state, Consul, Raft, Vault, leader/core services, Docker/local state | HELIOS-277 |
| Operations and fencing | `knowledge/concepts/Operations and Fencing.md` | Operation model, Raft FSM, operation executor, recovery, retry, worker guard | HELIOS-278 |
| Infrastructure runtime | `knowledge/modules/Infrastructure Runtime.md` | `pkg/infra` contracts, registry, controller, builder, construction, expansion, translation | HELIOS-279 |
| Infrastructure planning and execution | `knowledge/modules/Planning and Execution.md` | `pkg/infra/planner.go`, `executor.go`, `operation_executor.go` | HELIOS-280 |
| Reconciliation, drift, and recovery | `knowledge/modules/Reconciliation and Recovery.md` | Observer, drift, reconciler, recovery, retry, metrics, logger, worker guard | HELIOS-281 |
| Legacy compute and storage controllers | `knowledge/modules/Compute and Storage Controllers.md` | `pkg/controller/compute`, `pkg/controller/storage` | HELIOS-282 |
| Provider system and composition | `knowledge/modules/Provider System.md` | `pkg/infra` provider contracts plus `pkg/provider` Docker/AWS adapters and registry | HELIOS-283 |
| Service orchestration | `knowledge/modules/Service Orchestration.md` | `pkg/service/core`, `leader`, `worker` and service entrypoints | HELIOS-284 |
| Health checks and recovery | `knowledge/concepts/Health Checks and Recovery.md` | HCL healthchecks, Docker translation, Consul registration, health monitor | HELIOS-285 |
| Cluster coordination | `knowledge/modules/Cluster Coordination.md` | Proto.Actor, Consul lifecycle, Raft service/FSM, Vault and container topology | HELIOS-286 |
| Consul KV state and guarantees | `knowledge/reference/Consul KV.md` | Consul state store, migration, service registration and KV tests | HELIOS-287 |
| API and actor messaging | `knowledge/modules/API and Messaging.md` | `pkg/api/proto/helios.proto`, actor grains, service message call sites | HELIOS-288 |
| CLI and binary entrypoints | `knowledge/modules/CLI and Entrypoints.md` | `cmd/cli`, `cmd/leader`, `cmd/worker` and provider composition roots | HELIOS-289 |
| Terminal UI | `knowledge/modules/Terminal UI.md` | `cmd/ui` model, views, styles, mock data and launch path | HELIOS-290 |
| Build, test, and CI | `knowledge/operations/Build Test and CI.md` | Makefile, scripts, Go toolchain, workflows, setup action and tests | HELIOS-291 |
| Local cluster operations | `knowledge/operations/Local Cluster Operations.md` | Sample manifests, Dockerfiles/entrypoints, CLI workflows, integration tests | HELIOS-292 |
| Raft scope decision | `knowledge/decisions/ADR-001 Raft Scope and State Ownership.md` | Legacy Raft ADR plus current Raft/state context | HELIOS-293 |
| Known issues and tracking | `knowledge/Known Issues.md` | Findings from subject investigations, current source, GitHub Issues and backlog references | HELIOS-294 |

## Documentation charter

### One subject, one canonical home

- Search this subject map and the legacy migration map **before** creating a note. Update an existing owner instead of adding another summary.
- A new note needs a distinct source boundary or user task, a named canonical owner, and an entry in this map or another approved hub. “The document is getting long” is not by itself a reason to split; unclear audience or ownership can be.
- Hubs summarize and link. Concepts own cross-cutting rules. Modules explain code boundaries and flows. Reference notes answer lookup questions. Operations notes document executable workflows. Do not restate the same rule in each category.
- The [Migration Map](Migration%20Map.md) owns old-to-new disposition. The [backlog](../docs/backlog/README.md) owns story scope and dependencies. GitHub Issues owns completion state. Do not create parallel tracking tables.
- Generated protobuf internals, build artifacts, personal IDE state, secrets, and individual backlog stories are not standalone vault subjects.

### Source verification and status

- Every current technical note declares its source paths and uses a `verified` date only after its claims were checked against those paths and relevant tests. A metadata edit alone does not count as verification.
- Clearly distinguish **implemented**, **partially wired**, **planned**, **deferred**, and **historical** behavior. Link unconnected helpers and placeholders to their tracking item rather than describing them as production paths.
- Use `verification: unverified` while drafting and `verification: source-verified` only after technical review. This is content review state, not story completion.
- Source-changing PRs update the affected canonical notes, or record a handoff for HELIOS-295 while the migration is in progress. Use normal PR review; this repository does not maintain per-topic notification rosters or RACI matrices.

### Navigation and note hygiene

- Use relative Markdown links for vault-internal navigation. They work on GitHub, in plain editors, and in Obsidian. Do not mix in wikilinks as a second convention.
- Link source paths as code spans unless the file itself is documentation. Do not create unresolved pseudo-notes for Go files.
- Every published note needs an inbound link from this page or another approved hub, intentional related links where useful, and a short source-anchor section.
- A forward link to a note owned by another story is a HELIOS-295 integration handoff. It must not create an empty note, a broken link, or a reverse dependency.
- Do not copy legacy prose wholesale. Mine the facts, verify them, and preserve decisions and operational knowledge in their canonical home.
- Keep tags small and cross-cutting: `navigation`, `governance`, `configuration`, `state`, `providers`, `coordination`, `recovery`, and `operations`. Do not duplicate note type as a tag.

## Current migration rules

1. `docs/` remains authoritative until HELIOS-296; this vault is a visible work area, not a publish target.
2. Legacy files are mined by their assigned stories and remain intact during investigation. The [Migration Map](Migration%20Map.md) records their planned destinations and retained paths.
3. Findings, issue references, and handoffs are captured as each story completes. HELIOS-294 consolidates them rather than serving as the first capture point.
4. HELIOS-295 performs the non-destructive GO/NO-GO review, including link, orphan, source-coverage, and migration-map checks.
5. HELIOS-296 switches repository guidance and removes only approved legacy files in one revertible cutover PR. `docs/backlog/` remains in place with its automation.

## Working notes

- [Migration Map](Migration%20Map.md) — current old-to-new disposition and live-reference inventory for HELIOS-270.
- [Documentation backlog](../docs/backlog/2026-12-20-obsidian-documentation.md) — scope and dependencies for the full effort.
- [Backlog workflow](../docs/backlog/README.md) — issue synchronization and completion-state rules.