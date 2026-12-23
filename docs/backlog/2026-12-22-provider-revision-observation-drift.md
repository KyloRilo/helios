# Helios Provider Revision and Observation Drift Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-22  
**Scope:** Close two focused correctness gaps found during PR #121 review: provider-only changes are absent from revision identity, and Docker observations omit deployment attributes needed for drift detection.

## Review baseline

Checked against `origin/master` at `0fa4d3e`, the canonical backlog, all GitHub issues and pull requests, and the PR #121 review evidence:

- [PR #121 exact-head owner review](https://github.com/KyloRilo/helios/pull/121#issuecomment-7958391435) confirmed that a provider-only change alters neither `ConfigRevision` nor `ResourceRevisionForDesired`; the earlier exact-head review is [6463732688](https://github.com/KyloRilo/helios/pull/121#pullrequestreview-6463732688), with [6463765361](https://github.com/KyloRilo/helios/pull/121#pullrequestreview-6463765361) correcting only unrelated review drafts.
- `ConfigRevision` normalizes services without `Provider`, and `ResourceRevisionForDesired` hashes `DesiredResource.CanonicalNode()` whose `ToNode()` conversion omits `Provider`. `InfraPlanner` compares per-resource desired revisions and can therefore produce `InfraOpNoop` for a provider-only routing change.
- [PR #121 owner comment 7958659051](https://github.com/KyloRilo/helios/pull/121#issuecomment-7958659051) confirmed that Docker `Provider.Inspect` emits only `status`, while `DefaultComparator` skips absent keys and therefore cannot detect image drift from current Docker observations.
- HELIOS-265 retains ownership of multi-healthcheck revision and runtime/Consul coverage; these stories do not include that scope. HELIOS-294 is the documentation index for the findings, not an implementation owner.
- No existing open or closed issue, backlog story, branch, or PR owns either implementation gap. HELIOS-301 and HELIOS-302 are the next unused story IDs.

### Definition of done for this batch

A story is complete only when:

1. The production path is fixed or a provider/attribute limitation is explicitly rejected or documented with a reason.
2. Regression tests demonstrate the corrected behavior and preserve the intended no-op or compatibility behavior.
3. Source anchors, impact, and any remaining unsupported behavior are recorded on the GitHub issue.
4. Relevant documentation and known-issue references match the implementation without duplicating other stories' ownership.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-301 | Include provider in resource revision identity | P1 | HELIOS-203, HELIOS-205 |
| HELIOS-302 | Populate Docker observation attributes for drift detection | P1 | HELIOS-201 |

---

# Phase 13 — Harden and verify the platform

## HELIOS-301: Include provider in resource revision identity

**Priority:** P1  
**Issue type:** Bug  
**Type:** Planning / Identity

### Current gap

`ConfigRevision` normalizes `HService` without `Provider`. `ResourceRevisionForDesired` hashes `DesiredResource.CanonicalNode()`, and `ToNode()` does not copy `DesiredResource.Provider` into the canonical node. A provider-only routing change can therefore leave both revisions unchanged. When the cluster revision is SHA-based, `InfraPlanner` compares the unchanged per-resource revision with the recorded `ResourceState.DesiredRev` and can emit `InfraOpNoop`, silently skipping a deployment whose provider routing changed.

HELIOS-205 is closed and claims that every deployment-relevant field contributes to the resource revision. That claim must be qualified: provider identity is not covered. HELIOS-265 owns multi-healthcheck revision coverage, which is a different missing input. HELIOS-269 owns plan/apply alignment rather than provider revision coverage, and HELIOS-294 indexes the documentation finding without owning the fix.

### Scope

Include provider identity in revision calculation, or reject provider-only changes before planning if a safe transition cannot be supported. Preserve deterministic and canonical revision behavior, existing provider defaults, and the intentional no-op when nothing about the resource changes. Qualify HELIOS-205's completed claim so it no longer asserts that provider changes are covered.

This story owns provider-only revision identity and its planner regression. Multi-healthcheck revision coverage remains with HELIOS-265, and generic documentation consolidation remains with HELIOS-294.

### Acceptance criteria

- [ ] `ConfigRevision` and `ResourceRevisionForDesired` either change when only the provider changes or the system explicitly rejects the provider-only change before planning with an actionable error.
- [ ] A planner regression proves that a provider/routing-only change cannot silently produce `InfraOpNoop` when an update or explicit rejection is required.
- [ ] Tests cover both revision functions and assert the planner behavior for provider changes using a SHA-based cluster revision.
- [ ] Same-provider plans with unchanged inputs remain no-op and preserve the existing plan shape.
- [ ] Default provider selection (`docker`) remains deterministic and does not introduce spurious revision changes.
- [ ] Provider identity is treated as deployment-relevant without changing runtime-only fields or revision inputs owned by other stories.
- [ ] HELIOS-205's completed claim is qualified in the relevant documentation/handoff to identify the provider-only gap until this story is fixed.
- [ ] The [PR #121 owner review](https://github.com/KyloRilo/helios/pull/121#issuecomment-7958391435), [exact-head review 6463732688](https://github.com/KyloRilo/helios/pull/121#pullrequestreview-6463732688), and [follow-up 6463765361](https://github.com/KyloRilo/helios/pull/121#pullrequestreview-6463765361) are linked as evidence.

### Verification

```text
go test ./pkg/model ./pkg/infra
Run the provider-only revision and planner regressions.
Check that same-provider no-op plans remain stable.
```

---

## HELIOS-302: Populate Docker observation attributes for drift detection

**Priority:** P1  
**Issue type:** Bug  
**Type:** Docker / Reconciliation

### Current gap

`Provider.Inspect` builds a found Docker observation with only `map[string]string{"status": string(status)}`. The generic `ObservedResource.Attrs` contract mentions Docker `image`, `ports`, and `env`, but the production Docker observer does not populate them. `DefaultComparator` only compares keys that are present and treats an absent key as no drift. Consequently, changing the desired image can go undetected through current Docker observations because the observation has no `image` key.

Existing tests check observation status/health but do not assert `Attrs` contents. `TestDriftDetector_AttrKeyNotPresentNotDrift` intentionally preserves the generic comparator's absent-key behavior; the fix should supply the missing provider evidence rather than silently changing unrelated comparator semantics.

### Scope

Populate deployment-relevant Docker observation attributes from the existing inspected container data, at least `image`, and make explicit decisions for `ports` and `env`. Document which keys are supported, which are intentionally absent, and any normalization required for deterministic comparison. Ensure image drift is exercised through the real `Provider.Inspect` result and the existing drift-detection path.

The story does not change multi-healthcheck revision handling (HELIOS-265), general reconciliation scheduling/safety (HELIOS-222), or broad Known Issues consolidation (HELIOS-294). Preserve `DefaultComparator`'s existing behavior for genuinely unsupported or absent keys unless a change is explicitly justified.

### Acceptance criteria

- [ ] Docker `Provider.Inspect` populates deployment-relevant `Attrs`, including `image`, from the inspected container rather than only `status`.
- [ ] `ports` and `env` are either populated with a documented representation or explicitly marked unsupported/absent with a reason; their absence is not mistaken for a drift check.
- [ ] A regression through `Provider.Inspect` and `DefaultComparator`/`DriftDetector` proves an image change is reported as drift.
- [ ] Tests assert supported attributes are present and intentionally unsupported/absent attributes are documented or handled without false drift.
- [ ] Attribute values use stable formatting and avoid leaking secret environment values into observations, logs, or drift output.
- [ ] Existing absent-key comparator semantics remain unchanged unless explicitly justified; tests distinguish supported missing keys from intentionally absent keys.
- [ ] The final documentation distinguishes generic `ObservedResource.Attrs` examples from Docker's actual emitted keys and links the [PR #121 owner comment](https://github.com/KyloRilo/helios/pull/121#issuecomment-7958659051).
- [ ] HELIOS-294's Known Issues handoff records the corrected or remaining Docker observation coverage without claiming multi-healthcheck coverage from HELIOS-265.

### Verification

```text
go test ./pkg/provider/docker ./pkg/infra
Run the image-drift regression through Provider.Inspect and DefaultComparator.
Check any environment/port attribute output for stable formatting and no secret leakage.
```

---

## Relationship to existing work

| Existing story | Relationship |
|---|---|
| HELIOS-201 | Establishes the production Docker provider baseline used by HELIOS-302. |
| HELIOS-203 | Preserves desired resources through planning and execution; HELIOS-301 builds on that path. |
| HELIOS-205 | Claims complete revision coverage but omits Provider; this batch qualifies that claim while fixing only the provider edge. |
| HELIOS-222 | Owns reconciliation scheduling and safety, not Docker observation attribute population. |
| HELIOS-257 | Owns coordinator failure injection, not observation attribute coverage. |
| HELIOS-265 | Retains multi-healthcheck revision and runtime/Consul coverage. |
| HELIOS-269 | Owns plan/apply alignment, not provider revision inputs. |
| HELIOS-281 | Documents reconciliation and recovery; implementation remains separate. |
| HELIOS-294 | Indexes both findings without owning implementation. |

## Out of scope

- Multi-healthcheck revision/runtime handling, which remains with HELIOS-265.
- Changing generic absent-key drift semantics without an explicit compatibility decision.
- Broad planner, provider, or reconciliation refactors beyond the two identified gaps.
- Rewriting merged historical backlog acceptance text or unrelated stories.