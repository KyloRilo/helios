# Helios Bootstrap Reliability Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-21  
**Scope:** Follow-up verification and operability work identified by the Helios AI review of PR #84 after the crash-safe bootstrap implementation in HELIOS-262. These stories extend, rather than duplicate, the existing persistence and observability batches.

## Review baseline

Checked against the working tree and open backlog on 2026-12-21:

- HELIOS-262 adds session-backed bootstrap locking, bounded transient acquisition retries, renewal-loss propagation, and session-fenced Consul state writes.
- Unit tests cover retry classification, retry exhaustion, lock/session loss propagation, and per-key fencing. They do not exercise real network latency, Consul failover, or partition behavior.
- HELIOS-257 and HELIOS-258 own general coordination/state-store failure-injection and release-readiness verification; this batch is limited to bootstrap lock/session behavior.
- HELIOS-243 and HELIOS-246 own general metrics and operational views. This batch defines the bootstrap-lock signals and operator guidance those stories must expose.
- Retry/backoff behavior is already implemented and documented as three attempts with 250ms/500ms bounded backoff, so it does not warrant a standalone story.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this batch

A story is complete only when:

1. The behavior is verified through the production bootstrap/Consul path, not only through an isolated helper.
2. Failure modes have actionable, secret-free diagnostics and do not permit stale-owner writes or unsafe recovery.
3. Tests are deterministic, bounded, and distinguish product failure from environment failure.
4. Relevant docs and operational guidance match the verified behavior.
5. Verification evidence is recorded on the GitHub issue.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-298 | Verify bootstrap lock behavior under degraded Consul conditions | P1 | HELIOS-262 |
| HELIOS-299 | Expose bootstrap lock health and document recovery | P1 | HELIOS-240, HELIOS-243, HELIOS-246, HELIOS-262 |

---

# Phase 17 — Bootstrap reliability

## HELIOS-298: Verify bootstrap lock behavior under degraded Consul conditions

**Priority:** P1  
**Issue type:** Task  
**Type:** Testing / Consul / Reliability

### Current gap

The session-backed bootstrap lock has unit coverage for acquisition retries, renewal-loss propagation, session expiry, and write fencing, but no repeatable verification against real Consul behavior under latency, failover, or partitions. The safety boundary depends on timing assumptions that mocks cannot prove: whether renewal stops before the TTL/lock-delay boundary, whether a stale owner is fenced after another owner acquires the lock, and whether normal leaders recover once the lock is released or expires.

### Scope

Add bounded, repeatable integration coverage for bootstrap lock behavior against a real Consul test topology. Exercise production lock acquisition, renewal, lease-loss cancellation, session-fenced state writes, and recovery under controlled latency, Consul failover, and network interruption. Keep general state-store and coordinator failure-injection ownership with HELIOS-257 and HELIOS-258.

### Acceptance criteria

- [ ] A test topology can inject measurable network latency between the bootstrap owner and Consul without modifying production behavior.
- [ ] Slow renewal and Consul leader/agent failover verify that the lease is lost before any post-loss state write succeeds.
- [ ] A partitioned stale owner cannot write cluster, node, desired, or resource state after a replacement owner acquires the lock.
- [ ] Session-fenced writes succeed while the lease is healthy and fail with `ErrBootstrapLockLost` after the session is invalidated.
- [ ] Lock expiry and lock-delay behavior allow normal leaders to resume after owner loss without manual KV deletion.
- [ ] Transient acquisition failures respect the documented bounded retry/backoff and permanent failures do not retry.
- [ ] Tests assert both no stale writes and eventual recovery, with bounded timeouts and cleanup of sessions, keys, containers, and network state.
- [ ] Test output distinguishes product failures from Consul/environment setup failures and is suitable for CI or an explicit release gate.

### Verification

```text
Run the new bootstrap Consul fault-injection suite repeatedly.
Run affected package tests with -race where supported.
Record environment, injected failures, and recovery evidence on the issue.
```

---

## HELIOS-299: Expose bootstrap lock health and document recovery

**Priority:** P1  
**Issue type:** Task  
**Type:** Observability / Operations

### Current gap

The bootstrap lock now depends on session renewal and loss detection, but its operational signals are limited to logs. Renewal failures, retry exhaustion, lease loss, and lock wait behavior are not exposed consistently for alerting or operator diagnosis. Retry/backoff and lock semantics are documented, but recovery guidance is split across implementation notes rather than presented as an operator workflow.

### Scope

Define bootstrap-lock health signals and a concise operator recovery guide, then wire those signals into the observability architecture owned by HELIOS-240/243/246. Keep general telemetry backend, dashboard, and workload observability implementation in those stories.

### Acceptance criteria

- [ ] Session creation, lock acquisition attempts, transient retries, retry exhaustion, renewal failures, lease loss, and lock wait duration are emitted as structured, secret-free signals.
- [ ] Metrics use stable names/units and bounded labels; owner IDs, session IDs, and cluster identifiers are not high-cardinality metric labels.
- [ ] Permanent failures and cancellation are distinguishable from transient Consul failures in diagnostics.
- [ ] An operator guide maps `InspectBootstrapLock` states (free, held, expired/released, malformed) and `ErrBootstrapLockLost` to concrete recovery actions.
- [ ] The guide documents the 15-second TTL, 1-second lock-delay, 3-attempt acquisition policy, 250ms/500ms backoff, permanent-failure fail-fast, and the fact that already-written keys are not rolled back.
- [ ] Monitoring/alerting recommendations identify symptoms, safe checks, and the conditions under which manual intervention is or is not required.
- [ ] Documentation is consistent across clustering, architecture-baseline, and service-orchestration references, with the canonical key semantics linked to the Consul KV reference rather than duplicated.
- [ ] Tests or verification confirm the emitted signals for success, transient retry, retry exhaustion, renewal loss, permanent failure, and explicit release.

### Verification

```text
go test ./pkg/controller/consul ./pkg/service/leader
Verify documented signals and recovery steps against the implementation.
```
