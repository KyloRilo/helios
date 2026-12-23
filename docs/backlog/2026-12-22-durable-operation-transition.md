# Helios Durable Operation Transition Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-22  
**Scope:** Document the durable Raft operation flow and the supported transition between today's in-memory execution and the incrementally wired durable path, using the PR #116 review feedback as the source.

## Review baseline

Checked against `origin/master` at `0fa4d3e`, the canonical backlog, all GitHub issues, open PRs, and PR #116 at head `2b6991a6ca8eddac48f7445da4719faca8aadb02`:

- [PR #116](https://github.com/KyloRilo/helios/pull/116) adds durable coordination primitives through the Raft FSM. At that head, `submit_operation` atomically persists an accepted operation, deduplicates its idempotency key, allocates a per-cluster fencing generation, and records active ownership; `acquire_operation` establishes ownership for recovery/resume; `start_operation` starts accepted work; fenced task/operation updates require the active operation ID and token; and `complete_operation` applies the outcome and releases ownership atomically.
- PR #116 has since merged as `c9c1a99`, and its durable coordinator implementation is present at the current `origin/master` baseline `0fa4d3e`. The source-branch head is retained for reviewing the original feedback; the guide must verify claims against the merged source and note any later changes.
- `OperationExecutor.ExecuteDurable` submits before provider mutation, starts the operation, validates the lease before each provider action, persists task progress, and completes through `infra.OperationCoordinator`. The adapter in `pkg/controller/raft` keeps `pkg/infra` and `pkg/service` free of a controller import.
- PR #116 explicitly leaves Core apply/teardown, reconciliation, recovery invocation/resume, worker fencing, and timeout/retry/intervention wiring to HELIOS-255, HELIOS-222, HELIOS-212/256, HELIOS-213, and HELIOS-214. The documentation must distinguish available primitives from supported end-to-end behavior.
- HELIOS-278 owns the canonical operation/fencing note, HELIOS-280 owns planning/execution, and HELIOS-271 owns system architecture. They do not require one end-to-end durable flow or a migration/versioning guide. HELIOS-288 versioning concerns actor/protobuf contracts, and HELIOS-224 concerns Consul migration; neither covers this transition.
- The source feedback is [PR #116 comment 7956348649](https://github.com/KyloRilo/helios/pull/116#issuecomment-7956348649), which requests Raft operation-flow diagrams, and [comment 7956726417](https://github.com/KyloRilo/helios/pull/116#issuecomment-7956726417), which requests transition and versioning guidance for users who do not adopt the full coordination model at once.
- HELIOS-300 is the next unused story ID; no issue, branch, or backlog file allocates it.

### Validation and environment limits

This batch requires source-level verification before the story can be marked complete. CI parsing checks batch structure and dependencies; it does not verify the story's source-behavior claims or render diagrams. Passing CI is not evidence that a behavioral claim, rollback guarantee, or Mermaid diagram has been validated. The current Windows workspace has no usable Python launcher: `python3` and `py` do not run `scripts/backlog/sync_issues.py`. Local parser validation therefore remains unrun here and must be performed elsewhere or after Python installation. No unrun check may be reported as passing.

### Definition of done for this batch

A story is complete only when:

1. Diagrams and claims are checked against the named source revision and tests, with PR-branch, merged, and planned behavior clearly labeled.
2. The guide explains failure windows and compatibility without claiming guarantees the implementation does not provide.
3. Related stories retain ownership of their implementation and documentation subjects; this guide links rather than duplicates them.
4. Source links, issue references, diagrams, and navigation are reviewable in plain Markdown.
5. Verification evidence, including any unavailable checks, is recorded on the GitHub issue.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-300 | Document durable operation flow and transition guidance | P1 | HELIOS-210, HELIOS-271, HELIOS-277, HELIOS-278, HELIOS-280 |

---

# Phase 18 — Runtime, providers, and coordination

## HELIOS-300: Document durable operation flow and transition guidance

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Distributed operations

### Current gap

The durable coordinator has a multi-step lifecycle spanning Core/planning, `infra.OperationExecutor`, the `OperationCoordinator` boundary, Raft proposal/apply, the operation FSM, provider side effects, and recovery. Existing documentation describes individual primitives but does not provide a source-verified end-to-end flow that shows what is persisted, when leadership/fencing is checked, and which failures can leave provider effects requiring observation.

At the same time, the system has two operation-execution paths. `ExecuteWithOperation` creates and tracks in-memory operation records through `PlanExecutor`; Core apply/teardown and reconciliation use this path on `origin/master`. `ExecuteDurable` is available on `origin/master` after the PR #116 merge and requires a coordinator, but it is not wired into those Core workflows. Without explicit transition guidance, readers can mistake the existence of durable primitives for an end-to-end durable apply guarantee or assume behavior during mixed/hybrid states that the code does not define.

### Scope

Produce the canonical durable-operation flow and transition guide using PR #116's implementation and tests as the source baseline. Use a small set of focused Mermaid diagrams in plain Markdown rather than one exhaustive diagram: a submit-to-completion sequence, a concise cancellation/failure flow, and an acquisition/leadership-recovery flow. Split or simplify any diagram that obscures the essential steps. Cover task progress and cancellation/failure without duplicating every primitive; link to source anchors for detail. Explain exactly where FSM/Raft persistence and fencing stop, where provider side effects occur, and why already-dispatched effects cannot be rolled back by a fencing token.

Document current `ExecuteWithOperation` and `ExecuteDurable` coexistence, which workflows use each path, and what remains unavailable until the named follow-on stories land. Add transition and compatibility notes for operation records, snapshots, idempotency keys/payload fingerprints, fencing generations, rollback/fallback, and mixed-version or partially wired deployments. State only guarantees established by source or tests; label undecided behavior as a decision or handoff rather than inventing a compatibility promise.

This story is documentation-only. It does not implement missing wiring, recovery, worker fencing, migration, retries, or compatibility behavior. Implementation belongs to HELIOS-255, HELIOS-222, HELIOS-212, HELIOS-213, HELIOS-214, and HELIOS-256. Canonical state/fencing definitions remain with HELIOS-278, execution mechanics with HELIOS-280, architecture with HELIOS-271, and actor/protobuf versioning with HELIOS-288.

### Source investigation

- PR #116 head `2b6991a6ca8eddac48f7445da4719faca8aadb02`: `pkg/controller/raft/fsm.go`, `operation_coordinator.go`, `raft.go`, `pkg/infra/operation_executor.go`, `operation_coordinator.go`, `executor.go`, `pkg/model/operation.go`, `operation_clone.go`, and associated tests
- Current merged implementations and call sites under `pkg/service/core`, `pkg/service/leader`, `pkg/infra`, and `pkg/controller/raft`
- `docs/architecture-baseline.md`, `docs/adr-raft-scope.md`, `docs/clustering.md`, `docs/compute-controller.md`, `docs/service-orchestration.md`, and `docs/backlog/2026-12-13-execution-foundations.md` at their respective revisions
- Both source PR comments, plus the PR's acceptance-criteria verification, follow-on list, and residual-risk notes
- HELIOS-271, HELIOS-277, HELIOS-278, HELIOS-280, HELIOS-288, HELIOS-255, HELIOS-222, HELIOS-212, HELIOS-213, HELIOS-214, HELIOS-256, and HELIOS-224

### Deliverables

- `knowledge/concepts/Operations and Fencing.md` additions owned with HELIOS-278, or a distinctly scoped canonical transition note under `knowledge/operations/` if the vault ownership review assigns it there
- A concise "Supported and unsupported paths" section near the top of the guide, visible before the detailed diagrams, explicitly covering in-memory-only Core workflows, durable primitives without end-to-end wiring, automatic migration, mixed-path coordination, downgrade/rollback, and any compatibility guarantee not established by source. Include concrete supported examples and explicitly unsupported examples, including "no provider side-effect rollback by fencing" and "no automatic mixed-path coordination"
- A compact story/dependency table for HELIOS-210, 212, 213, 214, 255, 256, 222, 271, 277, 278, 280, 288, and 224 with each owner’s role, linked from the transition section for navigability
- Mermaid submit-to-completion, cancellation/failure, and acquisition/leadership-recovery diagrams kept deliberately small, plus an explicit transition/compatibility matrix
- A "Common transition pitfalls and recovery" section covering deployment/switching considerations, backward compatibility, unexpected operation states, and recovery/error handling, linked to the relevant owner instead of duplicating implementation details
- Links from the relevant architecture/operations notes without duplicating their canonical content
- The two source-feedback links and a source-revision note separating merged behavior, PR #116 behavior, and future wiring

### Acceptance criteria

- [ ] A Mermaid sequence or flow diagram traces submit, deduplicate, fencing-generation allocation, active-ownership persistence, acquire, start, task progress, completion, and ownership release through the coordinator/FSM/provider boundaries.
- [ ] Cancellation and retryable failure paths show when accepted or running records remain, when ownership is released, and which terminal outcomes are committed; unpersisted or uncertain outcomes are labeled rather than implied.
- [ ] A leadership-change/recovery diagram distinguishes leader verification, stale-token rejection, already-dispatched provider effects, snapshot restoration, `acquire_operation`, and the observation/resume work still owned by HELIOS-212/213/256.
- [ ] Every arrow identifies the actual caller and callee, and claims distinguish Raft log/proposal behavior, FSM apply behavior, in-memory queries, provider side effects, and Consul desired/resource state.
- [ ] A transition matrix identifies which current workflows call `ExecuteWithOperation`, which callers can invoke `ExecuteDurable`, what prerequisites each path has, and which paths remain unwired on the source revision. It explicitly separates Core apply/teardown and reconciliation integration from direct executor callers, links each divergence to its implementation owner, and gives concrete migration/placeholder guidance until the follow-on wiring lands.
- [ ] Coexistence and rollback/fallback guidance states what is actually supported and explicitly lists unsupported guarantees, including the absence of automatic migration or mixed-path coordination unless source establishes it; it never implies that an in-memory operation becomes durable by changing only its display status. Unknown downgrade, mixed-version, and rollback behavior is labeled unsupported or undecided rather than left implicit.
- [ ] Operation-record and snapshot compatibility notes cover supported schema versions, generation counters, idempotency keys/payload fingerprints, exact completion retries, terminal records, and unknown/future versions using only source-backed behavior.
- [ ] Operator and developer guidance identifies which follow-on story owns each missing transition: Core apply/teardown and history (HELIOS-255), reconciliation (HELIOS-222), leader recovery (HELIOS-212), resume/observation (HELIOS-256), worker fencing (HELIOS-213), and timeout/retry/intervention policy (HELIOS-214).
- [ ] Both PR #116 source comments are linked, and every behavioral claim is checked against the named source revision and an exact source or test anchor before publication; any claim that cannot be verified is removed or explicitly marked unverified/undecided.
- [ ] The guide does not redefine HELIOS-278's operation/fencing model, HELIOS-280's execution mechanics, HELIOS-288's protobuf compatibility, or HELIOS-224's Consul migration; it links to those owners.
- [ ] Mermaid renders in a GitHub-compatible Markdown preview with syntax validated by an available Mermaid parser or the GitHub preview, internal links resolve, the chosen canonical location has inbound navigation, and no secrets or environment-specific credentials appear. A renderer-unavailable result is recorded as a verification limitation rather than a pass.
- [ ] Any mismatch between source, tests, and existing documentation is recorded as a finding for the proper implementation/documentation owner rather than silently documented as intended behavior.

### Verification

```text
Trace each diagram against the named PR #116 head and current master source.
Run the focused Raft/executor tests when a suitable Go toolchain is available.
Check Mermaid rendering, links, story references, and source-revision labels.
python3 scripts/backlog/sync_issues.py --list
```

Environment note: in the current Windows workspace `python3` and `py` resolve only to an unavailable Microsoft Store alias, so the backlog parser must be validated elsewhere or after Python is installed; an unrun check must not be reported as passing. CI parsing validates batch structure and dependencies, not the story's source-behavior claims. This backlog file contains no Mermaid code blocks yet, so Mermaid rendering is verified during story implementation with an available parser or GitHub preview, not by the backlog parser.
