# Architecture Baseline

> **HELIOS-001** — Document current orchestration and state ownership.
> This document establishes an accurate baseline of implemented behavior as of its writing date. It distinguishes what exists from what is planned. Do not refactor the architecture as part of this story.

---

## 1. System overview

Helios is a Go-based container orchestrator built on Proto.Actor (clustering), HashiCorp Raft (leader election), Consul (service discovery and state persistence), Vault (secrets), and Docker (compute). It reads HCL manifests and manages container lifecycle through a leader-coordinated, dependency-aware deployment model.

```
┌─────────────────────────────────────────────────────────────────────┐
│  CLI (cmd/cli)                                                      │
│    validate / plan / graph  → local HCL eval + graph operations     │
│    up / down                → local CoreService + Docker directly    │
│    apply / status           → Proto.Actor request → Leader grain    │
└────────────────────────────────┬────────────────────────────────────┘
                                 │ cluster.Request("Leader", msg)
                                 ▼
┌─────────────────────────────────────────────────────────────────────┐
│  Leader (pkg/service/leader)                                        │
│    Raft election  ← requireLeader() gate on every mutation          │
│    CoreService    ← orchestration engine                            │
│    HealthMonitor  ← 30s interval, restart unhealthy nodes           │
│    Proto.Actor    ← grain "Leader", receives protobuf messages      │
│    Consul         ← state persistence, service registration         │
│    Vault          ← secrets (consul token, certs)                   │
└──────────────┬──────────────────────────────────┬───────────────────┘
               │ compCtrl (Docker)                │ cluster.Request("Worker", msg)
               ▼                                  ▼
┌──────────────────────────┐    ┌─────────────────────────────────────┐
│  Docker Provider          │    │  Worker (pkg/service/worker)         │
│  (pkg/controller/compute) │    │    Proto.Actor grain "Worker"        │
│    pull / build / create  │    │    Handles BuildImageRequest only    │
│    start / stop / remove  │    │    Stateless per-request             │
│    inspect / list / wait  │    │    Uses same Docker provider         │
└──────────────────────────┘    └─────────────────────────────────────┘
```

---

## 2. Deployment lifecycle end-to-end

### 2.1 Two execution paths

The CLI has two fundamentally different execution paths:

**Local path (up/down):** The CLI instantiates CoreService directly in-process, talks to Docker without any cluster infrastructure. Used for development and standalone operation.

**Remote path (apply/status):** The CLI creates a Proto.Actor cluster client, discovers the Leader grain through Consul, and sends protobuf messages. The leader processes the request, coordinating Docker operations and optionally delegating builds to workers.

### 2.2 Bootstrap lifecycle

When a cluster is first created (`HELIOS_BOOTSTRAP=true` or manifest path provided), an ephemeral bootstrap leader runs `Bootstrap()` (`leader.go:486`) through these phases:

1. **Phase 1 — Infrastructure.** Parse and validate HCL manifest. Classify services into infra (consul, vault, otel — image-based), workers (Dockerfile + "worker" in name), and leaders (Dockerfile + "leader" in name). Create and start infra containers in topological order.

2. **Phase 2 — Consul init.** Wait for Consul to become healthy. Initialize ConsulController. Acquire the `helios/bootstrap/<cluster>/lock` key as an atomic, session-backed Consul lock with a 15-second TTL and 1-second lock-delay. Transient session-create and lock-acquisition failures retry up to 3 attempts with bounded 250ms/500ms backoff; permanent failures and context cancellation fail immediately. A crash stops session renewal, so Consul expires the session and releases the lock without manual KV cleanup.

3. **Phase 3 — Actor cluster.** Initialize Proto.Actor cluster, join as member.

4. **Phase 4 — Workers.** Create worker containers from the `helios:local` image. Poll the actor cluster via health check requests until a worker joins.

5. **Phase 5 — Leaders.** Create leader containers from the `helios:local` image. These become the permanent cluster leaders.

6. **Phase 7 — State migration.** Save the final in-memory state to the local file, then migrate it to Consul KV through `MigrateStateContext`. The destination store is fenced by the acquired bootstrap lease session: each state-key mutation is a Consul transaction that first checks `helios/bootstrap/{cluster}/lock` still belongs to that exact session. Losing the session or cancelling the bootstrap context prevents further writes; the cluster state spans multiple keys, so the overall migration is not one atomic transaction. Release the owned session-backed lock before shutdown; a deferred release also covers failure paths.

7. **Shutdown.** The bootstrap leader shuts down its actor cluster membership and exits. The permanent leaders take over.

### 2.3 Leader self-organization

After bootstrap, permanent leaders execute `WaitAndOrganize()` (`leader.go:785`):

1. Poll `InspectBootstrapLock()` until the bootstrap lock is free or its session has expired/released (up to 300s). Query failures are retried with the last error surfaced on timeout; malformed legacy ownership fails immediately.
2. Build a Raft server list from configured peers.
3. Race via `CASKey("helios/bootstrap/<cluster>/raft-bootstrapped", nodeID)` with `ModifyIndex: 0` (create-if-not-exists). The winner calls `BootstrapRaft(servers)`. Losers join as Raft followers.
4. After Raft election settles, call `SpinUp()` which starts the Proto.Actor cluster membership and the HealthMonitor.

### 2.4 Apply/deploy flow

When the CLI sends an `ApplyPlanRequest`:

1. **Leader receives** the message via `Receive()` → `handleApplyPlan()`.
2. **requireLeader()** checks `raft.State() == raft.Leader`. Rejects if not leader.
3. **Validate the caller's snapshot** — the CLI evaluates the manifest once and sends the serialized `DesiredState`, desired revision, and SHA-256 snapshot digest. The same values are sent to `PlanUpdateRequest`, so plan and apply share one immutable snapshot and CLI variable overrides are preserved. Legacy requests without a snapshot still read `manifest_path`. The snapshot's cluster name and deterministic cluster ID must match the receiving leader's configured cluster; a snapshot for another cluster is rejected before planning or persistence.
4. **Plan before persisting** — validate snapshot structure/revision/digest/cluster identity, expand and provider-validate the desired resources, then compute the plan. Validation or planning failures return `OperationResponse.error` without writing desired state.
5. **Acquire write lock** (`l.mtx.Lock()`) in `PlanUpdate`/`ApplyPlan`; persist the validated desired state.
6. **Apply plan** via `CoreService.ApplyPlan()` — iterates plan levels in topological order:
   - `OpCreate` → create container, start it, register with Consul.
   - `OpUpdate` → deregister old, stop old, remove old, create new, start new, register new. (Destroy-and-recreate; no in-place update.)
   - `OpDestroy` → deregister, stop, remove.
   - `OpNoop` → skip.
7. **Rebuild graph** from the desired config, merge node IDs and statuses from the applied nodes.
8. **Release lock**, respond to CLI.

Planning failures are returned in `PlanUpdateResponse.error` (not `summary`); the CLI exits non-zero and only prints “No changes” after a successful plan with no mutating actions. `PlanUpdateResponse.snapshot_sha256` is empty when no snapshot bytes were supplied (legacy manifest-only plan), and echoes the digest only for caller-supplied snapshots.

### 2.5 Teardown flow

The CLI `down` command:

1. Load cluster state from Consul KV (or file-based fallback).
2. Reconstruct the cluster graph from persisted node states.
3. Call `StopCluster()` — iterate reverse topological levels, stop each container.
4. Call `TeardownCluster()` — iterate reverse topological levels, deregister from Consul, remove each container, then remove the Docker network.

---

## 3. State ownership

### 3.1 Raft / BoltDB

| What | Details |
|---|---|
| **Storage** | Two BoltDB files per node: `logs.dat` (Raft log store) and `stable.dat` (term, vote). Plus file-based snapshots (retain 3). |
| **What is replicated** | Election metadata (term, vote, cluster config) **plus operation records and per-cluster active-operation ownership** (HELIOS-020/021/023). |
| **FSM** | `OperationFSM` (`pkg/controller/raft/fsm.go`) stores operation records and active-operation-per-cluster state. Commands: `create_operation`, `update_operation`, `update_task`, `set_active_op`, `clear_active_op`. Typed JSON command envelope. Snapshot/restore serializes all operations and active-op assignments. Create rejects invalid operation/task state and duplicate operation IDs; active-op commands reject empty cluster/operation IDs. |
| **What is NOT replicated** | Cluster infrastructure state (node IDs, container status), observed state, health data — these remain in Consul KV or in-memory. |
| **Fencing** | `set_active_op` enforces monotonically increasing fencing tokens per cluster. A stale token is rejected by the FSM. `RaftService.LastIndex()` provides a monotonic base for token generation. |
| **Per-cluster serialization** | Only one active operation per cluster can exist in the FSM. `set_active_op` replaces only with a higher fencing token. `clear_active_op` requires matching operation ID and token. |
| **Read queries** | `GetOperation`, `ListOperations`, `NonTerminalOperations`, `GetActiveOp`, `CurrentFencingToken` — served from FSM in-memory state (not through Raft log). Operation results and snapshots deep-copy tasks and pointer timestamps so callers cannot mutate FSM state. |
| **Snapshot/restore safety** | `Snapshot()` clones operations under the FSM read lock and releases it before persistence, so `Persist` writes an immutable point-in-time copy without blocking mutations. `Restore` rejects unsupported schema versions, malformed JSON, inconsistent operation/task IDs and statuses, and duplicate idempotency keys, then swaps state atomically only after full validation. |
| **Operation history retention** | **Currently unbounded.** All operations and idempotency entries are retained indefinitely in memory and included in every Raft snapshot. Monitor memory/snapshot growth; retention/compaction is not yet implemented. |

### 3.2 Consul KV

| Key pattern | Data | Writer | Reader |
|---|---|---|---|
| `helios/clusters/<cluster>/state` | `ClusterMeta` JSON: cluster name, network, manifest path | Bootstrap leader (state migration), CLI | CLI `down`, `ConsulStateStore.Load()` |
| `helios/clusters/<cluster>/nodes/<name>` | `NodeState` JSON: name, container ID, status, depends_on | Bootstrap leader (state migration), HealthMonitor (on restart) | CLI `down`, `ConsulStateStore.Load()` |
| `helios/bootstrap/<cluster>/lock` | Owner ID with Consul session; `LockFlagValue` flags | Bootstrap leader (Phase 2) | Normal leaders polling `InspectBootstrapLock()` |
| `helios/bootstrap/<cluster>/raft-bootstrapped` | NodeID of CAS winner | First leader to win the CAS race | Same CAS call (read-modify-write) |

**Consistency mode:** State reads use Consul's default consistency (leader-forwarded) with `nil` query options. Bootstrap lock inspection is the exception: it uses `RequireConsistent: true` so lock decisions are not based on stale follower state.

**CAS usage:** `CASKey()` uses `ModifyIndex: 0` (create-if-not-exists) for the Raft bootstrap race. The session-backed bootstrap lock uses Consul's atomic lock acquire/release operations rather than an unconditional `Put`.

**Sessions/locks:** The bootstrap lock uses a Consul session with a 15-second TTL, automatic renewal, `release` behavior, and a 1-second lock-delay. The KV value records the owner for diagnostics, while only the owning session may release the lock. Renewal termination closes the lease's `Lost` channel and cancels the bootstrap context before the next mutation; explicit local release does not count as lease loss. Bootstrap state writes are also fenced by that exact session: each Consul transaction checks the lock key's session before mutating one state key, so a stale owner cannot write after a new owner acquires the lock. Cancellation and session checks stop subsequent key writes but do not roll back already-written keys.

### 3.3 In-memory state (Leader process)

| Component | State held | Persistence |
|---|---|---|
| `CoreService.graph` | `ClusterGraph` — node IDs, statuses, topology | Written to Consul KV only during bootstrap migration and HealthMonitor restarts. Not written during normal apply operations. |
| `CoreService.conf` | The `HCluster` config (parsed HCL) | Never persisted. Re-read from filesystem on each request. |
| `LeaderService.mtx` | `sync.RWMutex` guarding graph | Process-local only. |
| `HealthMonitor.restartRecord` | Restart counts and backoff per node | Lost on restart. |
| Proto.Actor grain state | Grain placement, cluster membership | Rediscovered through Consul on restart. |

### 3.4 Worker state (unchanged)

Workers are stateless. They receive a `BuildImageRequest`, build a Docker image, and respond. No persistent state. No concept of coordinator identity or fencing.

### 3.5 Cluster identity and configuration revision (HELIOS-002)

Every managed cluster has a deterministic `ClusterID` — a UUID v5 derived from the cluster name using a fixed Helios namespace (`pkg/model/revision.go:ClusterID`). Same name always produces the same ID.

Every evaluated `HCluster` configuration has a `ConfigRevision` — a `sha256:` content hash computed from a canonical normalization of the full cluster config. The normalization sorts services by name, sorts all maps by key, and sorts all string slices, so that declaration order and map iteration order do not affect the hash. All deployment-relevant fields are included (image, build, environment, ports, volumes, healthchecks, resources, etc.).

`ClusterState` carries optional `ClusterID` and `Revision` fields (JSON `omitempty` for backwards compatibility with existing persisted state).

### 3.6 Docker (ground truth)

Docker is the actual source of truth for what containers exist and their current status. Helios queries Docker via `ContainerInspect` (single container) and `ContainerList` (enumeration).

**Docker state → Helios status mapping** (`docker.go:nodeStatus`):
- `running` → `Up` (unless health is `unhealthy` → `Error`)
- `created` → `Created`
- `exited` / `dead` → `Down`
- anything else → `Error`

---

## 4. Health checks and recovery

### 4.1 HealthMonitor

Runs every 30 seconds on the Raft leader only (`health_monitor.go`).

**Check cycle:**
1. Skip if not Raft leader (`IsLeader()` check).
2. For each node in the graph with `Status == Up` and a restartable restart policy:
   - If Consul `healthQuerier` is available: query `ServiceHealth(node.Name)`, find the entry matching the container ID, check if healthy.
   - Fallback: call `compCtrl.NodeStatus()` (Docker inspect).
   - **If the Consul health query fails, the node is assumed healthy** (`health_monitor.go:125`).
3. If unhealthy → `restartNode()`.

**Restart behavior:**
1. Record restart in exponential backoff tracker (starts at 30s, doubles, caps at 5 min).
2. Acquire graph mutex.
3. Deregister from Consul → stop container → remove container.
4. Create new container from service config (up to 3 creation attempts).
5. Start new container → register with Consul.
6. Update node ID and status in graph.
7. If Consul persister is available, write updated node state to KV.

**Circuit breaker:** After 5 restarts for a node, the monitor stops retrying and logs the breach.

### 4.2 What recovery does not cover

- **Interrupted operations.** If the leader crashes mid-apply, there is no mechanism to detect or resume partial state. Some containers may be created/started but the graph and Consul KV are not updated.
- **Leader recovery.** A new leader does not load state from Consul KV on startup. The `ConsulStateStore.Load()` path exists but is only used by the CLI `down` command.
- **Worker orphaning.** Workers execute builds independently. If the leader crashes after dispatching a build but before receiving the response, the build completes with no consumer for the result.

---

## 5. Proto.Actor cluster architecture

### 5.1 Setup

- Uses `disthash` identity lookup (consistent hashing for grain placement).
- Consul is the cluster provider for Proto.Actor member discovery.
- `NewActorSysController()` creates a full member (hosts grains). Used by leaders and workers.
- `NewActorClientController()` creates a client-only connection (sends messages, hosts no grains). Used by the CLI.

### 5.2 Registered grains

| Kind | Implementor | Messages handled |
|---|---|---|
| `"Leader"` | `LeaderService` | `ClusterStatusRequest`, `StartClusterRequest`, `StopClusterRequest`, `TeardownClusterRequest`, `PlanUpdateRequest`, `ApplyPlanRequest`, `HealthCheckRequest` |
| `"Worker"` | `WorkerService` | `BuildImageRequest`, `HealthCheckRequest` |

All interactions are synchronous request-response via `cluster.Request()`. No fire-and-forget, no streaming.

### 5.3 Proto.Actor ↔ Consul relationship

Proto.Actor uses Consul **only for member discovery** (which nodes host which grain kinds). Helios separately uses Consul KV for state persistence and Consul Agent API for service registration and health checks. These are independent uses of the same Consul cluster.

---

## 6. Node status state machine

```
NewNode() → Ready
                │
          CreateNode()
                │
                ▼
            Created
                │
           StartNode()
                │
                ▼
               Up
                │
           StopNode()
                │
                ▼
              Down
                │
          RemoveNode()
                │
                ▼
           Destroyed ──── CreateNode() ───→ Created (re-creation)
                
           (any error) → Error
```

**Status guardrails** (`compute.go:isValidStatus`):
- Create: requires `Ready` or `Destroyed`
- Start: requires `Created` or `Down`
- Stop: requires `Up`
- Remove: requires `Created` or `Down`

---

## 7. Known race conditions, failure windows, and assumptions

### 7.1 Operation serialization via Raft FSM (partially mitigated)

Per-cluster operation serialization and fencing tokens are now enforced in the Raft FSM (`pkg/controller/raft/fsm.go`). The `set_active_op` command rejects stale fencing tokens; `clear_active_op` requires matching operation ID and token. This prevents concurrent operations on the same cluster at the Raft consensus level.

**Remaining gaps:**
- The `requireLeader()` check is still a point-in-time poll, not a lease. There is a window between Raft leadership change and the old leader discovering it lost leadership. During this window, the old leader could attempt to dispatch tasks — though the FSM will reject stale fencing tokens on the next Raft write.
- Fencing tokens are not yet propagated to workers. Workers execute any request from any cluster member without validating the coordinator's fencing token.
- Operation records exist in the FSM but are not yet submitted/persisted through Raft from the apply/teardown paths — CoreService currently creates only in-memory operations.

### 7.2 Idempotency (partially mitigated)

Operation submission idempotency is now enforced in the Raft FSM (HELIOS-022):
- `NewOperation` derives a deterministic `IdempotencyKey` from (clusterName, opType, revision).
- The FSM maintains an in-memory idempotency index rebuilt from operations on snapshot restore.
- Duplicate submissions (same key, same payload) return the existing operation. Same key with different payload returns a conflict error.
- Duplicate terminal status updates on operations and tasks are no-ops.

**Remaining gaps:**
- CoreService does not yet submit operations through the FSM, so idempotency is not wired into actual apply/teardown paths.
- Worker builds are not deduplicated. `delegateBuild()` sends a build request with no dedup key.

### 7.3 Bootstrap lock ownership and recovery

The bootstrap lock is an atomic Consul session lock. `AcquireBootstrapLock` uses a 15-second TTL, session renewal, `release` behavior, and a 1-second lock-delay. Session creation and lock acquisition are retried up to 3 attempts with bounded backoff for transient Consul errors; permanent errors and cancellation fail immediately. A crashed leader stops renewing its session; Consul then invalidates it and releases the lock automatically. Renewal termination also closes `BootstrapLockLease.Lost()`, so the owning process stops mutating; explicit local release does not report lease loss. `InspectBootstrapLock` distinguishes held, expired/released, malformed legacy ownership, and Consul query failures. Only the owning lease can release the lock, and repeated releases are safe. If the session is lost after real leaders exist, cancellation stops subsequent work and each fenced state write atomically verifies the lease session before mutating a key; already-written keys are not rolled back. Tracked by HELIOS-262.

### 7.4 State divergence between memory and Consul KV

The in-memory graph is authoritative during operation, but Consul KV is what survives restarts. These diverge because:
- Normal apply operations update the graph but do not write to Consul KV.
- Only the HealthMonitor writes individual node updates to Consul KV (and only on restart events).
- A leader crash after apply but before the next health monitor tick loses all apply state from KV.

### 7.5 Manifest snapshot binding

`handleApplyPlan()` still supports a filesystem path for legacy callers, but the production CLI path sends a serialized `DesiredState` snapshot in both plan and apply requests. The desired revision and a SHA-256 digest of the exact snapshot bytes bind the two requests together, so a file changing between plan and apply cannot alter the applied config and CLI variable overrides are not lost. The leader validates the snapshot before planning/persisting, but this is not yet a server-side plan cache: apply recomputes the plan against current resource state using the bound snapshot. `PlanUpdateResponse.snapshot_sha256` is empty for legacy manifest-only requests (no snapshot bytes were supplied); it is populated only when the caller sent a snapshot. Successful `OperationResponse` values echo the applied `desired_revision` and `snapshot_sha256`, and the CLI requires both to match. Snapshot-bound requests omit `manifest_path`, so an older leader cannot fall back to its local manifest and return an unconfirmed legacy success; responses without the binding fields fail closed.

### 7.6 Health monitor assumes healthy on query failure

If the Consul health query fails (network error, Consul down), `isNodeHealthy` returns `true` (`health_monitor.go:125`). This prevents spurious restarts during Consul outages but means genuine failures are invisible during Consul unavailability. Tracked by HELIOS-263.

### 7.7 Workers cannot detect leader loss

Workers respond to any request from any cluster member. They have no concept of coordinator identity, fencing tokens, or authorization. A stale leader can dispatch work to a worker after a new leader has taken over, and the worker will execute it.

---

## 8. Implemented vs. planned behavior

### Implemented and functional

- Bootstrap lifecycle (ephemeral leader → infra → Raft bootstrap → permanent leaders)
- Raft leader election with `requireLeader()` gate
- Raft FSM for operation records, task progress, per-cluster active-op serialization, and fencing token enforcement (HELIOS-020/021/023)
- CoreService: CreateCluster, StartCluster, StopCluster, TeardownCluster, PlanUpdate, ApplyPlan
- Topological ordering for create (forward) and destroy (reverse)
- Plan/diff engine (`graph.Diff`)
- HealthMonitor with restart loop, exponential backoff, circuit breaker
- Consul KV state store (cluster metadata + node state)
- Consul service registration and health checking
- Proto.Actor clustering with Consul discovery
- Build delegation to workers via Proto.Actor
- Vault integration (read/write secrets, consul token management)
- CLI commands: validate, plan, graph, up, down, apply, status
- HCL evaluation with variables, locals, functions, dynamic blocks
- Docker provider: pull, build, create, start, stop, remove, inspect, list, wait

### Dead code

- `CoreService.stateMgrRef *actor.PID` — declared, never assigned (`core.go:87`)
- `pkg/controller/storage/` — entire package is commented out
- `BaseService.ctx actor.Context` — declared, never used (`model.go:14`)

### Skeleton / stub implementations

- AWS compute controller (`compute/aws.go`) — ECR image pulling only, no lifecycle operations
- GCP compute controller (`compute/gcp.go`) — empty

### Not implemented

- Wiring idempotency into the apply/teardown paths (FSM dedup exists but CoreService doesn't submit operations through it yet)
- Observed state persistence (model exists per HELIOS-011; not yet stored in Consul or wired into reconciliation)
- Desired state versioning or content hashing (DesiredState model, identity, and revision exist per HELIOS-002/010; not yet wired into operations or persistence)
- Reconciliation loop (beyond the health monitor)
- Leader recovery of interrupted operations
- Wiring operation records into apply/teardown paths (FSM exists but CoreService only creates in-memory operations today)
- Fencing token propagation to workers
- Operation timeout, retry, or manual-intervention policies

---

## 9. Current-state architecture diagram

```
                    ┌─────────────┐
                    │  Operator    │
                    │  (CLI)       │
                    └──────┬──────┘
                           │
              ┌────────────┼────────────┐
              │ local      │            │ remote
              │ (up/down)  │            │ (apply/status)
              ▼            │            ▼
   ┌──────────────┐        │   ┌────────────────┐
   │ CoreService   │        │   │ Proto.Actor     │
   │ (in-process)  │        │   │ Client          │
   └──────┬───────┘        │   └───────┬────────┘
          │                │           │ cluster.Request
          │                │           ▼
          │                │   ┌────────────────────────────────────┐
          │                │   │ Leader Node                        │
          │                │   │ ┌──────────────────┐               │
          │                │   │ │ LeaderService     │◄── Raft ────┐│
          │                │   │ │  (Proto.Actor     │   election  ││
          │                │   │ │   "Leader" grain) │             ││
          │                │   │ └────────┬─────────┘             ││
          │                │   │          │                        ││
          │                │   │ ┌────────▼─────────┐             ││
          │                │   │ │ CoreService       │             ││
          │                │   │ │  graph, conf      │             ││
          │                │   │ │  compCtrl         │             ││
          │                │   │ └────────┬─────────┘             ││
          │                │   │          │                        ││
          │                │   │ ┌────────▼─────────┐             ││
          │                │   │ │ HealthMonitor     │             ││
          │                │   │ │  30s interval     │             ││
          │                │   │ │  restart + backoff│             ││
          │                │   │ └──────────────────┘             ││
          │                │   └───────────────────────────────────┘│
          │                │                                        │
          │                │   ┌────────────────────────────────────┘
          │                │   │ Raft peers (followers)
          │                │   │ ┌──────────────┐ ┌──────────────┐
          │                │   │ │ Leader Node 2 │ │ Leader Node 3 │
          │                │   │ │  (standby)    │ │  (standby)    │
          │                │   │ └──────────────┘ └──────────────┘
          │                │   │
          ▼                │   ▼
   ┌──────────────────────────────────────────┐
   │              Docker Engine                │
   │  containers, images, networks             │
   │  (ground truth for infrastructure state)  │
   └──────────────────────────────────────────┘
          ▲                     ▲
          │                     │
   ┌──────┴───────┐    ┌───────┴──────────┐
   │ Worker Node   │    │ Consul            │
   │ Proto.Actor   │    │  KV: cluster +    │
   │ "Worker" grain│    │    node state     │
   │ Builds images │    │  Agent: service   │
   │ only          │    │    registration   │
   └──────────────┘    │  Health: checks   │
                        │  Catalog: actor   │
                        │    discovery      │
                        └──────────────────┘
                               ▲
                               │
                        ┌──────┴──────┐
                        │ Vault        │
                        │  Consul token│
                        │  Certs       │
                        └─────────────┘
```

---

## 10. Consul KV schema reference

```
helios/
├── clusters/
│   └── <cluster-name>/
│       ├── state                    # ClusterMeta JSON
│       │                            #   { cluster, network, manifest }
│       │                            #   Written: bootstrap migration, CLI
│       │                            #   Read: CLI down, state reload
│       └── nodes/
│           └── <node-name>          # NodeState JSON
│                                    #   { name, id, status, depends_on }
│                                    #   Written: bootstrap migration,
│                                    #            HealthMonitor restart
│                                    #   Read: CLI down, state reload
└── bootstrap/
    └── <cluster-name>/
        ├── lock                     # Literal "locked"
        │                            #   Written: bootstrap Phase 2
        │                            #   Deleted: bootstrap Phase 7
        │                            #   Read: leaders polling
        └── raft-bootstrapped        # NodeID of CAS winner
                                     #   CAS-written: leader self-org
                                     #   ModifyIndex: 0 (create-if-not-exists)
```
