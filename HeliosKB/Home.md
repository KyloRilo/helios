---
type: moc
status: current
source_paths:
  - AGENTS.md
  - docs
  - docs/backlog/2026-12-20-obsidian-documentation.md
verified: 2026-12-22
tags:
  - navigation
  - governance
---

# Helios Knowledge Base

> **Migration in progress:** the legacy [`docs/`](../docs/) tree remains the authoritative repository guidance until HELIOS-296 completes cutover. This vault currently contains its foundation only, not the completed subject documentation.

> **Vault-root integration handoff (HELIOS-295):** this PR uses `HeliosKB/`, while the merge target still has `knowledge/Home.md` and `knowledge/Migration Map.md` from HELIOS-270. The retained backlog and [HELIOS-271 (#87)](https://github.com/KyloRilo/helios/issues/87) name `knowledge/System Architecture.md`, and open [PR #121](https://github.com/KyloRilo/helios/pull/121) adds `knowledge/modules/Domain Model.md`. These are parallel roots, not a decision made by this note. The root decision is pending with Sol: either this PR restores `knowledge/` before merge, or an owner-approved global `HeliosKB/` rename reconciles the backlog, merged foundation, affected subject branches, links, and automation. Current vault-internal links resolve within this branch's `HeliosKB/` tree. When the decision lands, [HELIOS-295 (#111)](https://github.com/KyloRilo/helios/issues/111) and [HELIOS-296 (#112)](https://github.com/KyloRilo/helios/issues/112) must verify one final root and update this Home, System Architecture, and Migration Map together.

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

This is an index of the main areas, not a list of every file in the vault. The subject titles below are **planned** destinations and are linked only when their assigned stories create them. Source boundaries, story dependencies, and legacy dispositions live in the [Migration Map](Migration%20Map.md) and [documentation backlog](../docs/backlog/2026-12-20-obsidian-documentation.md).

### `HeliosKB/`

The vault root holds navigation, architecture, and the consolidated issue index.

- [System Architecture](System%20Architecture.md) — package direction, system flows, and the split between internal infrastructure and user-workload manifests.
- **Known Issues and Tracking References** — the single revalidated index of implementation gaps, deferred work, and source/backlog links.

### `HeliosKB/modules/`

Implementation-oriented notes for the major subsystems.

- **Domain Model** — desired, observed, resource, convergence, revision, compute, and error types.
- **Configuration and HCL Evaluation** — evaluation order, variables, locals, functions, dynamic blocks, and configuration loading.
- **Graph and Planning** — graph topology, dependency ordering, serialization, inspection, and legacy plan diffs.
- **Infrastructure Runtime** — provider contracts, registries, controllers, builders, construction, expansion, and translation.
- **Planning and Execution** — infrastructure plan actions, lifecycle execution, operation execution, and concurrency.
- **Reconciliation and Recovery** — observation, drift, report/correction behavior, retry, recovery, and runtime signals.
- **Compute and Storage Controllers** — the legacy controller delegation chain, Docker implementation, cloud shims, and storage status.
- **Provider System and Composition** — provider capabilities, Docker/AWS support, registration, translation, expansion, and credentials.
- **Service Orchestration** — Core, leader, and worker responsibilities, bootstrap, lifecycle, and the boundary between wired and unwired build handling.
- **Cluster Coordination** — Proto.Actor, Consul lifecycle, Raft services/FSM, Vault, and coordination topology.
- **API and Messaging** — protobuf message groups, actor grain contracts, and request/response flows.
- **CLI and Entrypoints** — commands, flags, CLI composition, leader/worker startup, and execution modes.
- **Terminal UI** — Bubble Tea screens, model/update flow, controls, live data, and mock-driven limitations.

### `HeliosKB/concepts/`

Cross-cutting rules that several modules need to reference without duplicating.

- **Constructs and Resource Identity** — scope, canonical keys, references, outputs, expansion, and lifecycle categories.
- **State Ownership and Consistency** — the canonical map of durable and in-memory state, consistency boundaries, and failure windows.
- **Operations and Fencing** — operation/task states, idempotency, ownership generations, retries, and worker fencing.
- **Health Checks and Recovery** — healthcheck translation, monitoring, restart decisions, observation failures, and recovery behavior.

### `HeliosKB/reference/`

Concise lookup material rather than architectural narrative.

- **HCL Schema** — blocks, fields, defaults, examples, and manifest-scope differences.
- **Consul KV** — current keys, state semantics, consistency, CAS, sessions, migration, and guarantees.

### `HeliosKB/operations/`

Task-oriented workflows for developers and operators.

- **Build Test and CI** — Makefile targets, test categories, toolchain, generated code, and CI workflows.
- **Local Cluster Operations** — prerequisites, sample manifests, command recipes, topology, state paths, and cleanup.

### `HeliosKB/decisions/`

Historical decision records with links to the current implementation.

- **ADR-001 Raft Scope and State Ownership** — the original Raft scope options, decision, and consequences.

### `HeliosKB/assets/`

Maintained diagrams and other supporting material only. Assets are not copied automatically from legacy docs and must have a current purpose.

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