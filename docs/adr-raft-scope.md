# ADR: Raft Log Scope and State Ownership

> **HELIOS-061** — Evaluate whether orchestration decisions belong in the Helios Raft log.

**Status:** Accepted  
**Date:** 2026-11-24

---

## Context

Helios uses HashiCorp Raft for leader election and Consul KV for state persistence. As the control plane evolved through HELIOS-020/021/022/023, the Raft FSM gained responsibility for operation records, per-cluster serialization, fencing tokens, and idempotency. The question is whether cluster infrastructure state (desired state, observed state, resource state) should also be replicated through Raft.

---

## Options evaluated

### Option 1: Raft for election only; Consul for all application state

Raft provides leader election. All state — operations, desired, observed, resource — lives in Consul KV.

**Pros:**
- Simplest architecture — one state store
- Consul KV is already production-proven with CAS, transactions, and 64-op atomic batches
- No snapshot/restore complexity beyond Consul's own backups
- Schema changes are just KV key changes

**Cons:**
- Operation acceptance and ownership (the "who is doing what" question) requires CAS races rather than consensus
- No fencing guarantee between leader transitions — a stale leader could CAS-write an operation that the new leader doesn't know about
- Split-brain scenario: two nodes both believe they're leader and both write to Consul (Consul accepts both; Raft would reject the stale one)

### Option 2: Raft for operations/coordination; Consul for resource/observed state (Recommended)

Raft FSM owns authoritative coordination decisions: operation lifecycle, per-cluster serialization (active-op locks), fencing tokens, and idempotency. Consul KV owns resource state: desired state snapshots, observed state, node metadata, service registration.

**Pros:**
- Fencing tokens from persisted per-cluster Raft FSM generations provide monotonic ordering that survives leader transitions
- Operation acceptance is atomic through Raft consensus — no CAS races
- Idempotency dedup is consistent across the cluster (all replicas see the same operations)
- Observed/desired state stays in Consul where it benefits from KV features (prefix listing, watch, TTL)
- The boundary maps to a natural split: "what the system is doing" (Raft) vs "what exists in the world" (Consul)

**Cons:**
- Two state stores to understand and operate
- Raft snapshot/restore adds operational complexity
- Schema migration requires Raft log forward-compatibility (handled by `SchemaVersion`)

### Option 3: Consul as sole authority, remove Helios Raft

Replace Raft election with Consul session-based leader election. All state in Consul KV.

**Pros:**
- One fewer dependency — no separate Raft cluster
- Consul sessions provide automatic leader failover with TTL
- Simpler deployment (fewer ports, no Raft data directory)

**Cons:**
- Consul sessions have coarser granularity than Raft for fencing — no equivalent of a monotonically increasing log index for fencing tokens
- No replicated operation log — operation state would need Consul KV watches or polling for leader recovery
- Consul KV CAS (ModifyIndex-based) doesn't compose as cleanly as Raft's linearizable log for multi-step coordination
- Proto.Actor already integrates with Consul for service discovery; swapping Raft for Consul sessions would require a different cluster membership model

---

## Decision

**Option 2: Raft for operations/coordination; Consul for resource/observed state.**

This is the selected architecture. The Raft FSM provides operation/coordination primitives; production workflow wiring is delivered incrementally (HELIOS-210 provides submit/acquire/fencing/complete primitives, with Core/reconciliation/recovery integration in HELIOS-255, 222, 212, and 256).

---

## Rationale

### Election safety vs application-state consistency

Leader election safety is provided by Raft's consensus protocol — only one leader at a time, and leadership transitions are atomic. This is distinct from application-state consistency.

Application state divides into two categories with different consistency requirements:

1. **Coordination state** (operations, fencing, serialization) — requires linearizability. A stale leader must not accept new operations or complete in-progress ones after a new leader is elected. A per-cluster generation counter persisted in the Raft FSM provides the fencing token that makes this safe. The counter is advanced inside the FSM apply path, not by reading the Raft log index before proposing.

2. **Resource state** (desired, observed, resource lifecycle) — requires consistency but not linearizability. CAS with ModifyIndex is sufficient. A desired-state write that arrives slightly late is harmless — the reconciler will process it on the next pass. An observed-state write from a stale observation is timestamped and detected as stale.

### Minimum state requiring consensus

Only these records require Raft consensus:

| Record | Why consensus is needed |
|---|---|
| Operation creation | Dedup via idempotency key; must be consistent across all replicas |
| Operation status transitions | A new leader recovering must see the same operation states the old leader committed |
| Task status updates | Partial completion must be visible to the recovering leader |
| Active-op lock (per-cluster) | Serialization of mutating operations; must survive leader transitions |
| Fencing token | Monotonically increasing per cluster; allocated atomically inside the FSM apply path and preserved in snapshots |

Everything else — desired state snapshots, observed state, resource state, node metadata, service registration, bootstrap coordination — lives safely in Consul KV with CAS concurrency control.

### Consul KV sufficiency for resource state

Consul KV's features match resource-state requirements:

- **CAS with ModifyIndex** — optimistic concurrency for single-resource updates (used by `SaveSingleResource`)
- **64-op transactions** — batch atomic writes for multi-resource state updates
- **Prefix listing** — enumerate all resources for a cluster (`helios/clusters/{name}/resources/items/`)
- **512KB value limit** — per-resource storage keeps values small; cluster-wide snapshots may need key-per-resource rather than one blob
- **Default consistency mode** — leader-forwarded reads are strongly consistent without requiring Raft replication overhead

### Failure semantics

**Leader crash during operation:**
- Raft FSM contains the operation record with current task states. New leader reads FSM, sees non-terminal operation, can resume via `OperationExecutor.ResumeOperation()`.
- Fencing token prevents the crashed leader from completing stale writes if it restarts as a follower. New leadership acquisition/resume and worker-side enforcement are separate follow-on work (HELIOS-212/213/256).

**Consul unavailability:**
- Leader can still accept operations (Raft is independent). Desired-state persistence to Consul fails, but the operation proceeds.
- Observed state is unavailable — reconciliation blocks (unknown observations prevent destructive actions).
- Recovery: when Consul returns, reconciliation resumes. No data loss if operations were committed to Raft.

**Network partition:**
- Raft minority cannot accept operations. Raft majority elects a new leader.
- Consul follows its own partition behavior (documented in consul-kv-guarantees.md).
- Fencing tokens prevent stale-leader outcome writes on reunion. They cannot roll back a provider side effect already dispatched before the old leader observed the partition; recovery must observe and reconcile that work.

### Why not expand Raft further

High-volume data should not go into the Raft log:

- **Observed state** — written every reconciliation cycle (potentially every 30 seconds per cluster). Raft log compaction would be frequent.
- **Health observations** — per-resource, per-check. Volume scales with resource count × check frequency.
- **Resource attributes** — provider-specific, variable-size. Would bloat Raft snapshots.

Consensus protects *decisions*, not *observations*. An observed-state snapshot that's 2 seconds stale is operationally identical to one that's 0 seconds stale — the reconciler re-observes on the next pass regardless.

---

## Consequences

1. Two state stores require operational documentation for backup/restore procedures.
2. Raft FSM schema changes require forward-compatible serialization (JSON with `SchemaVersion`).
3. Consul KV key schema should be designed for per-resource granularity to stay under the 512KB limit (already done: `helios/clusters/{name}/resources/items/{resource}`).
4. No implementation migration is needed — this ADR codifies the current architecture.
5. Future work (HELIOS-072) should ensure existing Consul KV records are compatible with the documented schema.
