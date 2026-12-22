---
type: migration
status: current
source_paths:
  - docs
  - README.md
  - AGENTS.md
  - pkg/provider/composition_example_test.go
  - .github/workflows/backlog-issues.yml
  - scripts/backlog/sync_issues.py
  - docs/backlog/2026-12-20-obsidian-documentation.md
verified: 2026-12-22
tags:
  - migration
  - navigation
---

# Documentation Migration Map

> Working disposition for HELIOS-270. Legacy `docs/` remains authoritative and unchanged until the HELIOS-296 cutover. Final dispositions must be reviewed in HELIOS-295 before any file is removed.

This map accounts for every path tracked under `docs/` as of 2026-12-20. It records where knowledge should live, which repository-owned references need attention, and what must remain intact. The tag comparison baseline and final review state will be filled by HELIOS-295/296.

## Vault-root integration handoff (pending decision)

**HELIOS-295 owns integration of a concrete path conflict; this map does not resolve it.** This PR uses `HeliosKB/`, while the merge target retains `knowledge/Home.md` and `knowledge/Migration Map.md` from the merged HELIOS-270 foundation. The retained backlog and [HELIOS-271 (#87)](https://github.com/KyloRilo/helios/issues/87) name `knowledge/System Architecture.md`; [PR #121](https://github.com/KyloRilo/helios/pull/121) adds `knowledge/modules/Domain Model.md`. The branch's current vault-internal relative links resolve inside `HeliosKB/`, but merging two roots would leave the canonical location ambiguous.

The exact question pending with Sol is: **should PR #114 restore `knowledge/` before merge, or is `HeliosKB/` approved as a global rename requiring owner-approved reconciliation?** The story planner's disposition recommends restoring `knowledge/` before merge and confirms that this mismatch belongs to HELIOS-271 rather than a new story. That recommendation is planning input, **not Sol's approval or a root decision**, so this PR remains on `HeliosKB/` with the decision pending. If `knowledge/` is selected, restore that root and verify no `HeliosKB/`-only paths remain. If a global rename is approved, reconcile the backlog, merged-foundation references, affected subject branches, links, and automation under owner approval. In either case, do not treat this note as the decision. [HELIOS-295 (#111)](https://github.com/KyloRilo/helios/issues/111) must verify the single root and [HELIOS-296 (#112)](https://github.com/KyloRilo/helios/issues/112) must apply any approved cutover updates together; historical merged backlog text stays unchanged absent an approved migration.

## Disposition rules

| Disposition | Meaning |
|---|---|
| **Mine → retire candidate** | Extract verified facts into the listed successor notes; do not copy prose wholesale. The legacy file is removed only after HELIOS-295 confirms its content and links are accounted for. |
| **Preserve → historical** | Migrate the durable record with its historical nature intact, then retire the old path after cutover review. |
| **Retain in place** | Keep the operational source where it is. No vault migration and no deletion. Historical text in merged batches is not rewritten. |
| **Audit → keep or archive** | Review whether the artifact still represents current knowledge. Keep it as a maintained vault asset or leave it in the legacy Git baseline; do not copy it automatically. |
| **Archive candidate** | Do not create a current-state successor. Retire after review unless the migration review identifies knowledge that must be preserved elsewhere. |

“Successor” entries are targets, not links to empty notes. They are created by their assigned story and linked only when available. “Historical” references to paths under `docs/backlog/**` are allowlisted and must not be rewritten during cutover.

## Legacy file dispositions

| Legacy path | Disposition | Target owner(s) | Live references and migration treatment |
|---|---|---|---|
| `docs/design.md` | Mined by HELIOS-271; retire candidate | HELIOS-271 [System Architecture](System%20Architecture.md); HELIOS-277 `State Ownership and Consistency.md`; HELIOS-284 `Service Orchestration.md`; HELIOS-289 `CLI and Entrypoints.md` | Linked from `AGENTS.md` and `README.md`; legacy links from `clustering.md` and into service/CLI docs. The `#architecture-principles` anchor used by `clustering.md` maps to System Architecture's “Design principles that still guide changes” section. Update live links at cutover; consolidate legacy links into the vault. |
| `docs/model.md` | Mine → retire candidate | HELIOS-272 `Domain Model.md`; HELIOS-274 `Configuration and HCL Evaluation.md`; HELIOS-275 `Graph and Planning.md`; HELIOS-276 `Constructs and Resource Identity.md`; HELIOS-273 `HCL Schema.md` | Linked from `AGENTS.md`; links to `hcl-config.md`. Revalidate issue lists rather than copying them; HELIOS-294 owns their consolidated index. |
| `docs/hcl-config.md` | Mine → retire candidate | HELIOS-273 `HCL Schema.md`; HELIOS-274 `Configuration and HCL Evaluation.md`; HELIOS-285 `Health Checks and Recovery.md`; HELIOS-292 `Local Cluster Operations.md` | Linked from `AGENTS.md` and `README.md`; linked by `model.md` and `cli-tui.md`. The `#variables` anchor maps to the canonical variable/precedence section in `Configuration and HCL Evaluation.md`, with schema details in `HCL Schema.md`. |
| `docs/cli-tui.md` | Mine → retire candidate | HELIOS-289 `CLI and Entrypoints.md`; HELIOS-290 `Terminal UI.md`; HELIOS-292 `Local Cluster Operations.md` | Linked from `AGENTS.md` and `README.md`; links to `hcl-config.md#variables` and references `service-orchestration.md` textually. Update live links at cutover; consolidate internal legacy links. |
| `docs/development.md` | Mine → retire candidate | HELIOS-291 `Build Test and CI.md`; HELIOS-292 `Local Cluster Operations.md` | Linked from `AGENTS.md` and `README.md`; references `docs/backlog/` operationally. Preserve the retained backlog boundary and reconcile Makefile/workflow claims against current source. |
| `docs/compute-controller.md` | Mine → retire candidate | HELIOS-279 `Infrastructure Runtime.md`; HELIOS-282 `Compute and Storage Controllers.md`; HELIOS-283 `Provider System.md`; HELIOS-280 `Planning and Execution.md`; HELIOS-281 `Reconciliation and Recovery.md` | Linked from `AGENTS.md` and `README.md`; live source comment in `pkg/provider/composition_example_test.go`; links to `infra-design.md`. Update the source comment during HELIOS-296. Preserve the link to the compile-checked composition example instead of copying it. |
| `docs/service-orchestration.md` | Mine → retire candidate | HELIOS-284 `Service Orchestration.md`; HELIOS-285 `Health Checks and Recovery.md`; HELIOS-288 `API and Messaging.md`; HELIOS-275 `Graph and Planning.md` | Linked from `AGENTS.md` and `README.md`; linked by `design.md`, `cli-tui.md`, and `compute-controller.md` material. Verify contradictory test-stub claims before retaining them. |
| `docs/clustering.md` | Mine → retire candidate | HELIOS-286 `Cluster Coordination.md`; HELIOS-287 `Consul KV.md`; HELIOS-288 `API and Messaging.md`; HELIOS-292 `Local Cluster Operations.md` | Linked from `AGENTS.md` and `README.md`; links to `design.md#architecture-principles` and `architecture-baseline.md#31-raft--boltdb`. Map the former to architecture principles and the latter to the Raft/BoltDB section in `Cluster Coordination.md`, with consistency ownership linked to HELIOS-277. |
| `docs/architecture-baseline.md` | Mine → retire candidate | HELIOS-271 `System Architecture.md`; HELIOS-277 `State Ownership and Consistency.md`; HELIOS-278 `Operations and Fencing.md`; HELIOS-285 `Health Checks and Recovery.md`; HELIOS-281 `Reconciliation and Recovery.md` | Linked from `AGENTS.md`; linked by `clustering.md`, `consul-kv-guarantees.md`, and several legacy subject notes. Split its material by canonical owner, revalidate against newer runtime code, and avoid copying duplicated diagrams. |
| `docs/consul-kv-guarantees.md` | Mine → retire candidate | HELIOS-287 `Consul KV.md`; HELIOS-277 `State Ownership and Consistency.md`; HELIOS-286 `Cluster Coordination.md` | Linked from `AGENTS.md`; references `architecture-baseline.md` and the Raft ADR. Separate current guarantees from future key-schema proposals and superseded recommendations. |
| `docs/infra-design.md` | Mined by HELIOS-271; retire candidate | HELIOS-271 [System Architecture](System%20Architecture.md); HELIOS-276 `Constructs and Resource Identity.md`; HELIOS-279 `Infrastructure Runtime.md`; HELIOS-280 `Planning and Execution.md`; HELIOS-282 `Compute and Storage Controllers.md` | Linked from `AGENTS.md` and `compute-controller.md`. System Architecture's “Historical design context” treats its target layout and migration path as historical; verify the implemented boundaries against `pkg/infra` before carrying them forward. |
| `docs/known-issues.md` | Mine → retire candidate | HELIOS-294 `Known Issues.md`, informed by findings from every subject story | Linked from `AGENTS.md` and `README.md`; referenced as a deferred parity roadmap in the merged execution-foundations batch. Preserve that backlog text as historical. Rebuild the active index from source and current issue state rather than copying old checklists. |
| `docs/requirements.md` | Mined by HELIOS-271; retire candidate | HELIOS-271 [System Architecture](System%20Architecture.md) as historical product context; divergences routed to HELIOS-294 `Known Issues.md` | Referenced by `docs/known-issues.md` and the merged execution-foundations batch. Preserve the backlog reference as historical. System Architecture explicitly distinguishes implemented behavior from original multi-cluster, AI, and TUI requirements. |
| `docs/adr-raft-scope.md` | Preserve → historical | HELIOS-293 `ADR-001 Raft Scope and State Ownership.md`; linked from HELIOS-271, HELIOS-277, and HELIOS-278 | Linked from `AGENTS.md`; linked from `consul-kv-guarantees.md`. Preserve the decision record and add current-context links without rewriting its original decision. |
| `docs/Helios.excalidraw` | Audit → keep or archive | HELIOS-295 for asset review; maintained diagrams may move under `HeliosKB/assets/diagrams/` | No live repository references found in the current tree. Review before reuse; do not create parallel PNG/SVG copies or require the Excalidraw community plugin. If unmaintained, leave in the legacy Git baseline. |
| `docs/helios.code-workspace` | Archive candidate | None, unless HELIOS-295 identifies a reusable non-personal configuration | Personal IDE configuration with sibling-workspace assumptions, not documentation. Do not put machine-specific workspace state in the vault. |
| `docs/backlog/README.md` | Retain in place | Existing backlog automation and documentation | Live operational references in `AGENTS.md`, `docs/development.md`, `.github/workflows/backlog-issues.yml`, and `scripts/backlog/`. Keep the parser-facing contract stable. |
| `docs/backlog/2026-12-13-execution-foundations.md` | Retain in place | Existing backlog batch and GitHub Issues | Historical references to `requirements.md` and `known-issues.md` stay unchanged. Existing GitHub issue markers and story identities must not be rewritten by documentation cutover. |
| `docs/backlog/2026-12-13-techdebt.md` | Retain in place | Existing backlog batch and GitHub Issues | Historical references to `development.md` and `compute-controller.md` stay unchanged. They are reviewed as historical evidence, not live links that require batch rewrites. |
| `docs/backlog/2026-12-20-obsidian-documentation.md` | Retain in place | This documentation effort and GitHub Issues | Source of story scope, dependencies, and acceptance criteria. Keep it as the provenance for this effort; completion remains in GitHub Issues. |

## Repository-owned live reference inventory

These references are updated only during HELIOS-296 unless a subject story explicitly owns a harmless forward handoff. The old paths must continue working throughout investigation.

| Reference owner | Current targets | Cutover action |
|---|---|---|
| `AGENTS.md` | The full legacy documentation index and `docs/backlog/` | Replace the legacy table with `HeliosKB/Home.md` and a small set of high-use notes; keep `docs/backlog/` linked as the automation source. Preserve the requirement to update the canonical owner. |
| `README.md` | `hcl-config.md`, `cli-tui.md`, `development.md`, `design.md`, `service-orchestration.md`, `compute-controller.md`, `clustering.md`, `known-issues.md` | Point user-facing HCL, CLI, and development links to their successors; replace the documentation table with the vault entry point and a bounded set of high-use notes. |
| `pkg/provider/composition_example_test.go` | Comment reference to `docs/compute-controller.md` | Update to the provider note or stable source comment target. This is source-comment guidance, not a compiled code dependency. |
| `.github/workflows/backlog-issues.yml` | `docs/backlog/**` | No change: the path remains the automation trigger. |
| `scripts/backlog/sync_issues.py` | Default `docs/backlog`, milestone description, and legacy marker recognition | No change: preserve default paths and historical marker compatibility. |
| `scripts/backlog/sync_pr_milestone.py` | Backlog/issue synchronization boundaries | Review at cutover; no path move is planned for this batch. |
| `docs/development.md` | `docs/backlog/` operational instructions | Preserve while mining build/operations content. Backlog references remain valid after the other development material moves. |
| `docs/backlog/**` | Historical `docs/` and source references | Allowlist. Never rewrite merged batch provenance merely because a current documentation path changes. |

## Legacy-to-legacy link consolidation

The old notes form a separate link graph. Those links are research hints, not a requirement to preserve every old path. During each subject story, extract the target concept and link to its canonical owner instead.

| Legacy source | Legacy target or anchor | Canonical interpretation |
|---|---|---|
| `docs/cli-tui.md` | `hcl-config.md#variables` | HCL variable sources, precedence, and `.hevars` handling belong to HELIOS-274, with schema fields in HELIOS-273. |
| `docs/clustering.md` | `design.md#architecture-principles` | Dependency and package-boundary rules belong to HELIOS-271 [System Architecture](System%20Architecture.md#design-principles-that-still-guide-changes). |
| `docs/clustering.md` | `architecture-baseline.md#31-raft--boltdb` | Raft persistence and FSM boundaries belong to HELIOS-286; state ownership/failure semantics belong to HELIOS-277. |
| `docs/design.md` | `service-orchestration.md`, `cli-tui.md`, `clustering.md` | Component summaries link to the service, CLI, and coordination owners rather than preserving one-to-one duplicates. |
| `docs/compute-controller.md` | `infra-design.md` | Historical construct-to-runtime evolution is mined into HELIOS-271 [System Architecture](System%20Architecture.md#historical-design-context), HELIOS-276, and HELIOS-279; only current implemented boundaries remain canonical. |
| `docs/consul-kv-guarantees.md` | `architecture-baseline.md`, `adr-raft-scope.md` | Current KV guarantees belong to HELIOS-287; ownership belongs to HELIOS-277; decision history belongs to HELIOS-293. |
| `docs/model.md` | `hcl-config.md` | Schema belongs to HELIOS-273; evaluator internals belong to HELIOS-274. |

## Cutover checklist state

- [x] Enumerate every tracked `docs/` path, including retained backlog files and assets.
- [x] Assign an initial disposition and story owner.
- [x] Inventory repository-owned live references outside `docs/backlog/**`.
- [x] Identify legacy-to-legacy links and canonical destinations.
- [ ] Subject stories confirm that useful knowledge has been mined and record any unresolved handoffs.
- [ ] HELIOS-294 consolidates findings and issue/story tracking references.
- [ ] HELIOS-295 reviews all dispositions, verifies links/orphans, records GO/NO-GO, and establishes the pre-migration tag baseline.
- [ ] HELIOS-296 updates live references, removes only approved files, and verifies the cutover.

The pre-migration commit and tag are intentionally not recorded as facts in this foundation story. They are release-gate outputs of HELIOS-295 and preconditions for HELIOS-296.