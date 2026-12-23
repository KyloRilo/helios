# Consul KV Consistency and Transaction Guarantees

> **HELIOS-060** — Document the consistency and atomicity guarantees of the current Consul KV design, so that operation ownership and state transitions rely only on guarantees the store actually provides.

---

## 1. Consul deployment context

Helios runs its own Consul cluster (typically 3 servers) as part of the managed infrastructure. The Consul client library version is `v1.26.1`. All Helios components (leaders, workers, CLI) connect to the same Consul cluster. The Consul cluster uses Raft internally for its own consensus — this is a **separate** Raft cluster from the Helios leadership Raft.

---

## 2. Current read/write consistency modes

### Reads

**All Helios reads use Consul's default consistency mode.** No `QueryOptions` are set on any KV `Get`, `List`, or `Health().Service()` call — `nil` is passed in every case.

Consul's default consistency mode is **leader-forwarded** (sometimes called "default" or "consistent-by-default" in newer Consul versions). The read is served by the Consul leader or forwarded to it. This means:

- Reads reflect the latest committed write as of the Consul leader's log.
- Reads are linearizable with respect to Consul's own Raft log.
- During a Consul leader election, reads may temporarily fail (not stale — they error rather than return outdated data).

**Implication for Helios:** Current reads are safe. They will not return stale data under normal operation. The tradeoff is that they add load to the Consul leader and will fail during Consul leader transitions rather than returning potentially-stale results.

For high-frequency read paths (health monitoring), `stale` reads would reduce Consul leader load at the cost of bounded staleness (typically milliseconds). This is not currently used but would be acceptable for health observations.

### Writes

**All Helios writes (except one) are unconditional `Put` operations.** They succeed as long as Consul is available, regardless of the key's current value or version.

The single exception is `CASKey()` (`consul.go:123-133`), which uses `ModifyIndex: 0` for create-if-not-exists semantics during Raft bootstrap coordination.

---

## 3. CAS and transaction capabilities

### Compare-and-Set (CAS)

Consul KV supports CAS on individual keys via the `ModifyIndex` field. Every KV pair returned by Consul includes a `ModifyIndex` — a monotonically increasing value that changes on every write to that key. A CAS write succeeds only if the key's current `ModifyIndex` matches the value provided.

**Current usage:** One CAS call exists (`CASKey` with `ModifyIndex: 0`), used only for the Raft bootstrap race.

**Available but unused:**
- Read-modify-write: `Get` returns `ModifyIndex`, then `CAS` with that index ensures no concurrent modification.
- Optimistic concurrency control: Multiple writers can safely compete; losers receive `false` and can retry.

### KV Transactions

Consul supports multi-key transactions via `Txn()` (up to 64 operations per transaction). Operations within a transaction are atomic — all succeed or all fail. Transaction operations support:

- `KVSet` — unconditional write
- `KVGet` — read (within the transaction's snapshot)
- `KVCAS` — conditional write (CAS within the transaction)
- `KVDelete` / `KVDeleteCAS` — conditional or unconditional delete
- `KVDeleteTree` — prefix delete
- `KVCheckIndex` — assert a key's `ModifyIndex` without writing (guard clause)
- `KVCheckNotExists` — assert a key does not exist

**This is the mechanism for atomic multi-key updates.** For example, creating an operation record and updating a cluster's "active operation" pointer in one atomic transaction.

**Current usage:** None. No transactions are used anywhere in the codebase.

### Sessions and Locks

Consul sessions provide distributed locking with automatic release on failure. A session is tied to a node's health check — if the node becomes unhealthy, Consul invalidates the session and releases all associated locks.

Session-based locks provide:
- **Automatic release on failure.** If the lock holder crashes, the session TTL expires and the lock is released.
- **Lock-delay.** Configurable delay before a released lock can be reacquired (protects against split-brain during brief network partitions).
- **Explicit invalidation.** The session can be explicitly destroyed.

**Current usage:** The bootstrap lock uses `ConsulController.AcquireBootstrapLock` with a 15-second session TTL, `release` behavior, and a 1-second lock-delay. The session is renewed while the bootstrap leader is healthy; if it crashes, TTL expiry releases the lock automatically. `InspectBootstrapLock` distinguishes held, expired/released, malformed legacy keys, and query failures.

---

## 4. Behavior during partitions and leader failover

### Consul leader failover

When the Consul Raft leader steps down:
- **Writes fail** until a new leader is elected (typically 1-5 seconds with default settings).
- **Default/consistent reads fail** during the election window.
- **Stale reads** continue to work from followers (bounded staleness).
- No data is lost — committed writes survive leader transitions.

### Network partitions

If a Helios leader is partitioned from the Consul cluster:
- All KV operations (reads and writes) fail with network errors.
- Consul will not serve stale data to a partitioned client using default consistency.
- If the Helios leader uses a session-based lock, the session may be invalidated after the TTL expires, allowing another leader to acquire ownership.
- Without sessions (current state), there is no automatic ownership transfer on partition — the KV state simply becomes inaccessible.

### Helios Raft vs Consul Raft

These are independent clusters with no coordination between them. It is possible for:
- The Helios Raft leader to differ from the node that holds a Consul session lock.
- A Helios Raft leader transition to occur while Consul is healthy, or vice versa.
- Both Raft clusters to undergo leader election simultaneously.

**There is no mechanism to atomically coordinate across both Raft clusters.** Any design that requires a Helios Raft decision and a Consul KV write to form one atomic operation is incorrect. They must be treated as separate operations with explicit ordering and failure handling.

---

## 5. Data size and operational limits

| Limit | Value | Relevance |
|---|---|---|
| Max KV value size | 512 KB (default) | Sufficient for operation records and state snapshots. A cluster with hundreds of services would still serialize well under this. |
| Max transaction operations | 64 per txn | Sufficient for atomic operation creation (record + ownership + a few metadata keys). Not sufficient for atomically writing hundreds of individual node states in one txn. |
| Watch/blocking query | Supported on KV | Could be used for leader-to-worker coordination or state change notification, but not currently used. |
| Session TTL | 10s minimum, configurable | Affects lock release latency after holder failure. |
| Lock delay | 15s default, configurable | Prevents rapid lock re-acquisition during instability. |

---

## 6. Mapping required operations to Consul capabilities

> **Revised (HELIOS-020/021/023):** Operation records, per-cluster serialization, and fencing tokens are now implemented in the Helios Raft FSM (`pkg/controller/raft/fsm.go`), not in Consul KV. This eliminates the cross-store atomicity problem — operation acceptance and leadership live in the same consensus group. The mappings below are retained for reference but marked as superseded where applicable.

### Operation records (HELIOS-020) — **SUPERSEDED: now in Raft FSM**

Operation records are stored in the Raft FSM via `CmdSubmitOperation` / `CmdCreateOperation` / `CmdUpdateOperation` / `CmdUpdateTask` commands. State machine transitions are enforced in the FSM apply path, and fenced mutations require the operation's active generation. The Consul KV mappings below are no longer planned:

| ~~Requirement~~ | ~~Consul mechanism~~ | ~~Notes~~ |
|---|---|---|
| ~~Create operation record atomically~~ | ~~`Txn` with `KVCheckNotExists`~~ | ~~Superseded by Raft FSM~~ |
| ~~Update operation status~~ | ~~`KVCAS`~~ | ~~Superseded by Raft FSM~~ |
| ~~Update task progress~~ | ~~`KVCAS` on task key~~ | ~~Superseded by Raft FSM~~ |
| ~~Query operations by cluster~~ | ~~`List` with prefix~~ | ~~Superseded by FSM read queries~~ |

### Per-cluster operation serialization (HELIOS-021) — **SUPERSEDED: now in Raft FSM**

Per-cluster serialization is enforced by the Raft FSM. `submit_operation` atomically persists a new operation and its active ownership or returns `ErrClusterBusy` without persisting an orphan; `CmdSetActiveOp` / `CmdClearActiveOp` remain exact-operation/token primitives for recovery. The `ActiveOp` struct tracks which operation owns a cluster with a monotonically increasing fencing token. No Consul sessions or CAS-guarded keys are needed.

### Coordinator fencing (HELIOS-023) — **SUPERSEDED: now in Raft FSM**

Fencing tokens are allocated inside the Raft FSM apply path by `submit_operation` and `acquire_operation`, with a per-cluster generation counter persisted in snapshots so tokens remain monotonic after ownership is cleared. `SetActiveOp` continues to reject any proposed token ≤ the active token for that cluster. No separate Consul generation counter or read-then-propose step is needed.

### Desired-state snapshots (HELIOS-013)

| Requirement | Consul mechanism | Notes |
|---|---|---|
| Store immutable snapshot | `Put` with content-hash key (key contains the hash → naturally immutable) | No CAS needed — identical content produces identical key. |
| Retrieve by revision | `Get` on `helios/desired/<cluster>/<revision>` | Direct lookup. |
| Retention / cleanup | `DeleteTree` for expired revisions | Requires background sweep. |

### Observed state (HELIOS-011)

| Requirement | Consul mechanism | Notes |
|---|---|---|
| Write observation snapshot | `Put` (unconditional, or CAS for read-modify-write) | Observations are "latest wins" — CAS not strictly required unless we want to prevent an older observation from overwriting a newer one. |
| Distinguish stale from current | Store observation timestamp in the value | Reader checks age. |
| Read latest observation | `Get` on `helios/observed/<cluster>/latest` | Direct lookup. |

---

## 7. Guarantees not available from Consul KV

1. **Cross-store atomicity.** There is no way to atomically write to Consul KV and commit to the Helios Raft log. These must be separate operations.

2. **Exactly-once delivery.** Consul KV is a state store, not a message queue. It does not guarantee that a watch notification fires exactly once or that a write triggers exactly one reader response.

3. **Ordering across different keys.** Two independent `Put` calls to different keys may be observed in a different order by concurrent readers. Use transactions for multi-key ordering guarantees.

4. **Value-conditional writes.** CAS operates on `ModifyIndex`, not on value content. To conditionally write based on the current value, you must `Get` (read value + index), check the value, then `CAS` with the index. This is a read-modify-write pattern, not an atomic value-conditional write.

5. **Automatic expiry of KV values.** Consul KV does not support TTL on individual keys. Session-based locks have TTL behavior, but ordinary KV values persist until explicitly deleted.

6. **Unbounded transaction size.** The 64-operation limit per transaction means that a cluster with more than ~60 nodes cannot have all node states written atomically in a single transaction. For large clusters, batch writes must accept partial-write failure risk.

---

## 8. Recommendations

### For operation records, ownership, and fencing (HELIOS-020, 021, 023) — IMPLEMENTED

**Operations, per-cluster serialization, and fencing tokens are now in the Helios Raft FSM.** This was chosen over Consul KV because:

- Operation acceptance and leadership are in the same consensus group — no cross-store atomicity problem.
- Fencing tokens are allocated from per-cluster generation counters inside the Raft FSM apply path and survive snapshots, so no separate CAS counter or pre-proposal read is required.
- Recovery is simplified: a new leader replays the FSM and knows exactly which operations were committed and which are in-flight.

Consul KV remains authoritative for cluster infrastructure state (node metadata, service registration, bootstrap coordination). See Section 9 for the revised key schema.

### For desired-state snapshots (HELIOS-013)

**Use content-addressed keys.** Store snapshots at `helios/desired/<cluster>/<revision-hash>`. Since the key includes the content hash, writes are naturally idempotent. No CAS needed. Add a "latest" pointer at `helios/desired/<cluster>/latest` updated with CAS after the snapshot is confirmed written.

### For observed state (HELIOS-011)

**Use unconditional Put with embedded timestamps.** Observed state is "last writer wins" — a newer observation should always overwrite an older one. If ordering protection is needed (prevent an old observation from overwriting a newer one), use CAS. Store at `helios/observed/<cluster>/<resource-id>` with a cluster-level summary at `helios/observed/<cluster>/summary`.

### Do not use

- **Session-based locks for operation coordination.** While sessions provide automatic release, they add operational complexity (session management, TTL tuning, lock-delay configuration) and don't compose well with the generation-based fencing model. CAS-based coordination with explicit fencing is simpler and more testable.
- **Consul watches for critical coordination.** Watches are useful for optimization (avoid polling) but must not be the sole mechanism for detecting state changes — they can miss events under load. Use watches as hints, not as reliable event delivery.

---

## 9. Key schema evolution

The current key schema (from architecture-baseline.md Section 10) needs extension for the control-plane stories. Recommended future schema:

```
helios/
├── clusters/
│   └── <cluster>/
│       ├── state                     # ClusterMeta (existing)
│       └── nodes/<name>              # NodeState (existing)
├── bootstrap/                        # (existing, unchanged)
│   └── <cluster>/
│       ├── lock
│       └── raft-bootstrapped
├── desired/
│   └── <cluster>/
│       ├── latest                    # Pointer to current revision
│       └── <revision-hash>           # Immutable config snapshot (HELIOS-013)
└── observed/
    └── <cluster>/
        ├── summary                   # Cluster-level observation summary
        └── resources/<resource-id>   # Per-resource observed state (HELIOS-011)

# Moved to Helios Raft FSM (not in Consul KV):
#   - Operation records (HELIOS-020)
#   - Per-cluster active-op serialization (HELIOS-021)
#   - Fencing tokens (HELIOS-023)
```

---

## 10. What this document does not decide

- Whether Helios Raft should take on cluster infrastructure state replication beyond operations (deferred to HELIOS-061).
- Whether session-based locking might be reintroduced for specific future use cases.
- Consul ACL policy for protecting these keys (relevant when ACLs are enabled).

**Resolved since initial writing:**
- Operation state machine is defined in `pkg/model/operation.go` (HELIOS-012).
- Operation records, fencing, and serialization are in Raft FSM, not Consul KV (HELIOS-020/021/023).
