# Architecture Baseline

> **HELIOS-001** — Document current orchestration and state ownership.
> This document establishes an accurate baseline of implemented behavior as of its writing date. It distinguishes what exists from what is planned. Do not refactor the architecture as part of this story.

---

## 1. System overview

Helios is a Go-based container orchestrator built on Proto.Actor (clustering), HashiCorp Raft (leader election), Consul (service discovery and state persistence), Vault (secrets), and Docker (compute). It reads HCL manifests and manages container lifecycle through a leader-coordinated, dependency-aware deployment model.

```
┌─────────────────────────────────────────────────────────────────────┐
│  CLI (cmd/cli)                                                      │
│    validate / graph         → local HCL eval + graph operations     │
│    up / down                → local CoreService + Docker directly    │
│    plan / apply / status    → Proto.Actor request → Leader grain    │
│    ops / convergence        → Proto.Actor request → Leader grain    │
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

**Remote path (plan/apply/status/ops/convergence):** The CLI creates a Proto.Actor cluster client, discovers the Leader grain through Consul, and sends protobuf messages. The leader processes the request, coordinating Docker operations and optionally delegating builds to workers. `plan` uses the same snapshot-bound `PlanUpdateRequest` as the planning phase of `apply`; it renders leader actions and performs no mutation.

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

### 2.4 Plan preview and apply/deploy flow

`helios plan` and `helios apply` share the leader's planning path. The CLI evaluates the desired manifest once (including `-var`, var-file, auto-var, and environment overrides), serializes the normalized `DesiredState`, and binds it to the desired revision plus SHA-256 snapshot digest. `PlanUpdateRequest` carries that binding; `ApplyPlanRequest` reuses the exact same snapshot bytes, revision, and digest. Snapshot-bound requests omit `manifest_path`. Legacy path-only callers remain supported and still undergo revision and cluster identity checks.

**Preview path (`helios plan`):**

1. **Validate local inputs** — `runPlan` loads both manifests, requires matching cluster names, and builds the desired snapshot binding. The current manifest is a local consistency check; only the desired snapshot is sent.
2. **Leader receives** `PlanUpdateRequest` via `Receive()` → `handlePlanUpdate()`.
3. **requireLeader()** checks `raft.State() == raft.Leader`; **requireReady()** rejects an unhydrated/unavailable leader.
4. **Validate the snapshot** — decode, verify digest/revision, validate structure and provider support, and require the snapshot's cluster name and deterministic cluster ID to match the leader.
5. **Read-only plan** — `LeaderService.PlanUpdate` takes `l.mtx.RLock()` and calls `CoreService.PlanUpdate`, which expands desired state, provider-validates it, and runs `infra.InfraPlanner.Plan` against current resource state. No desired/resource state is persisted and no provider mutation occurs.
6. **Render leader actions** — `handlePlanUpdate` (`pkg/service/leader/leader.go`) calls `planPreviewLevels`, which uses `InfraPlan.ExecutionLevels()`: create/update/replace actions run in forward dependency order, then deletes in reverse dependency order, matching `PlanExecutor`. Non-executing `noop`/`unknown` actions do not create or shift mutating levels; they are appended to level 0, or form level 0 when no mutating levels exist. `renderPlan` (`cmd/cli/main.go`) renders the leader's `create`/`update`/`replace`/`delete`/`noop`/`unknown` vocabulary in `LEVEL`, `SERVICE`, `OP`, and `REASON` rows. A non-clean plan prints `Plan: <summary>` first. Only a successful plan with no reported changes and an empty or all-`noop` action list prints `No changes detected. Cluster is up to date.`; an `unknown` action is rendered, not treated as clean.

**Apply path (`helios apply`):**

1. **Plan first** — repeat the preview request and render the same plan. Any `PlanUpdateResponse.error`, revision mismatch, or digest mismatch exits non-zero without sending `ApplyPlanRequest`; a clean plan stops before apply.
2. **Leader receives** `ApplyPlanRequest` via `Receive()` → `handleApplyPlan()`. It validates the same snapshot binding and recomputes the plan against current resource state (there is no server-side plan cache).
3. **Persist intent before mutation** — `ApplyPlan` takes `l.mtx.Lock()`; Core persists the desired state and leader config snapshot before provider mutation. A no-change apply saves desired state and runs retention without provider mutation.
4. **Execute plan** via `CoreService.ApplyPlan()` / `infra.PlanExecutor` in dependency order:
   - `create` → create provider resource, start when required, register.
   - `update` → remove old resource, create/start replacement (recreate; no in-place update).
   - `replace` → remove any remnant of a failed attempt, create/start replacement.
   - `delete` → remove provider resource and mark state destroyed.
   - `noop` / `unknown` → no provider mutation.
5. **Persist outcome** — flush resource state, prune old desired revisions after the successful desired write, and re-register active nodes. Pruning failures do not roll back provider mutations.
6. **Confirm binding** — successful `OperationResponse` echoes the applied `desired_revision` and `snapshot_sha256`; the CLI requires both to match the reviewed snapshot before reporting success. Responses missing those fields fail closed, so an older leader cannot apply its own manifest and report legacy success.

Planning failures are returned in `PlanUpdateResponse.error` (not `summary`). `PlanUpdateResponse.snapshot_sha256` is empty for legacy manifest-only requests and echoes the digest only for caller-supplied snapshots.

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
| **FSM** | `OperationFSM` (`pkg/controller/raft/fsm.go`) stores operation records and active-operation-per-cluster state. Commands: `create_operation`, `submit_operation`, `acquire_operation`, `start_operation`, `update_operation`, `update_task`, `complete_operation`, `set_active_op`, `clear_active_op`. Typed JSON command envelope. Snapshot/restore serializes operations, active-op assignments, and per-cluster fencing generations. Create rejects invalid operation/task state and duplicate operation IDs; active-op commands reject empty cluster/operation IDs. |
| **What is NOT replicated** | Cluster infrastructure state (node IDs, container status), observed state, health data — these remain in Consul KV or in-memory. |
| **Fencing** | `submit_operation` / `acquire_operation` allocate a monotonically increasing per-cluster fencing generation inside the FSM apply path and return it in the command response; there is no read-then-propose allocation. `start_operation`, fenced `update_operation` / `update_task`, and `complete_operation` require the exact active operation ID and token. |
| **Per-cluster serialization** | `submit_operation` persists at most one new active operation per cluster; another active mutation returns `ErrClusterBusy` and is not persisted. `clear_active_op` requires matching operation ID and token. `complete_operation` applies the outcome and releases ownership atomically for terminal and retryable failure statuses; exact retries are idempotent, while stale/mismatched tokens are rejected. `SetActiveOp` rejects tokens equal to a previously allocated generation. |
| **Read queries** | `GetOperation`, `ListOperations`, `NonTerminalOperations`, `GetActiveOp`, `CurrentFencingToken` — served from FSM in-memory state (not through Raft log). Operation results and snapshots deep-copy tasks and pointer timestamps so callers cannot mutate FSM state. |
| **Snapshot/restore safety** | `Snapshot()` clones operations under the FSM read lock and releases it before persistence, so `Persist` writes an immutable point-in-time copy without blocking mutations. `Restore` rejects unsupported schema versions, malformed JSON, inconsistent operation/task IDs and statuses, and duplicate idempotency keys, then swaps state atomically only after full validation. Per-cluster generation counters survive restore so a completed operation's token cannot be reused. |
| **Operation history retention** | **Currently unbounded.** All operations and idempotency entries are retained indefinitely in memory and included in every Raft snapshot. Monitor memory/snapshot growth; retention/compaction is not yet implemented. |

### 3.2 Consul KV

Consul owns the durable cluster/node, desired-state, resource-state, and bootstrap-lock records. The canonical key layout, write semantics, and retention rules live in [Consul KV State Store](clustering.md#consul-kv-state-store); this baseline intentionally does not duplicate them. The `helios/bootstrap/<cluster>/raft-bootstrapped` key is the Raft election race guard and is separate from application state.

The bootstrap lock uses a Consul session with a 15-second TTL, automatic renewal, `release` behavior, and a 1-second lock-delay. The KV value records the owner for diagnostics; `AcquireBootstrapLock` uses Consul's atomic lock acquire/release operations rather than an unconditional `Put`. `CASKey()` uses `ModifyIndex: 0` for the Raft bootstrap race. State reads use Consul's default consistency; bootstrap lock inspection uses `RequireConsistent: true` so lock decisions are not based on stale follower state. Renewal termination closes the lease's `Lost` channel and cancels the bootstrap context before the next mutation; explicit local release does not count as lease loss. Bootstrap state writes are also fenced by that exact session: each Consul transaction checks the lock key's session before mutating one state key, so a stale owner cannot write after a new owner acquires the lock. Cancellation and session checks stop subsequent key writes but do not roll back already-written keys.

### 3.3 In-memory state (Leader process)

| Component | State held | Persistence |
|---|---|---|
| `CoreService.state` | `ClusterResourceState` — provider IDs, statuses, desired revisions, observation/operation metadata | Persisted through Core's production resource store; see [CoreService durable state](service-orchestration.md#coreservice). |
| `CoreService.desired` | Expanded desired state used for planning/execution | Persisted through Core's desired-state store; see [Consul KV State Store](clustering.md#consul-kv-state-store). |
| `CoreService.conf` | The `HCluster` config (parsed HCL) | Never persisted. Re-read from filesystem on each request. |
| `LeaderService.mtx` | `sync.RWMutex` guarding graph | Process-local only. |
| `HealthMonitor.restartRecord` | Restart counts and backoff per node | Lost on restart. |
| Proto.Actor grain state | Grain placement, cluster membership | Rediscovered through Consul on restart. |

### 3.4 Worker state (unchanged)

Workers are stateless. They receive a `BuildImageRequest`, build a Docker image, and respond. No persistent state. No concept of coordinator identity or fencing.

### 3.5 Cluster identity and configuration revision (HELIOS-002)

Every managed cluster has a deterministic `ClusterID` — a UUID v5 derived from the cluster name using a fixed Helios namespace (`pkg/model/revision.go:ClusterID`). Same name always produces the same ID.

Every evaluated `HCluster` configuration has a `ConfigRevision` — a `sha256:` content hash computed from a canonical normalization of the full cluster config. The normalization sorts services by name, sorts all maps by key, and sorts all string slices, so that declaration order and map iteration order do not affect the hash. All deployment-relevant fields are included (image, build, environment, ports, volumes, healthchecks, resources, etc.). Effective provider identity participates only when it adds information: `""` and `"docker"` are equivalent and retain the pre-HELIOS-301 hash representation, while non-default providers change the revision (HELIOS-301/#140). Per-resource desired revisions use the same compatibility rule: the legacy default keeps the canonical-node hash used by `ResourceRevision(compute.Node)`, and non-default providers are hashed with that node. Unchanged default-provider inputs therefore keep their persisted revision and planner noop behavior across upgrade. Since the pre-HELIOS-301 hash omitted provider for every provider, an old non-default resource also has the legacy hash; the planner uses recorded `ResourceState.Provider` as a migration discriminator so old non-default state changing to `""`/`"docker"` still produces an update, while genuinely unchanged default state remains a noop. Non-default provider state may plan one update when provider identity first changes, including toward the default. The synthetic/non-SHA revision compatibility path remains provider-independent. See [Model Layer](model.md#config-hierarchy) for the canonical revision semantics.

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
6. Update resource provider ID and status.
7. Persist the complete resource state through Core's production store and the legacy node state through the Consul persister (if configured). Persistence errors are returned from the health check.

**Circuit breaker:** After 5 restarts for a node, the monitor stops retrying and logs the breach.

### 4.2 What recovery does not cover

- **Interrupted operations.** If the leader crashes mid-apply, there is no mechanism to detect or resume partial state. Apply persists the requested desired revision before provider mutation, so convergence sees the in-flight intent and the revision survives a leader crash. Core also persists resource state when an operation returns, so completed apply/destroy results and failed-resource state survive, but a crash can still lose progress within an in-flight operation.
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

Per-cluster operation serialization and fencing tokens are enforced in the Raft FSM (`pkg/controller/raft/fsm.go`). HELIOS-210 adds atomic submit/acquire/complete commands and a consumer-side `infra.OperationCoordinator` adapter. Fencing generations are allocated inside the FSM apply path, persisted across snapshots, and required for operation/task updates and completion. `clear_active_op` requires matching operation ID and token.

**Remaining gaps:**
- The `requireLeader()` / `VerifyLeader()` checks are point-in-time, not leases. There is a window between leadership loss and an in-flight provider call returning. The executor validates the lease before each provider action and the FSM rejects stale outcome writes, but an already-dispatched provider side effect cannot be undone; worker-side fencing and recovery-time observation remain HELIOS-213/256.
- Fencing tokens are not yet propagated to workers. Workers execute any request from any cluster member without validating the coordinator's fencing token.
- CoreService apply/teardown and reconciliation still use the in-memory `ExecuteWithOperation` path. Durable execution is available through `ExecuteDurable` but is not wired into those workflows until HELIOS-255/222.

### 7.2 Idempotency (partially mitigated)

Operation submission idempotency is now enforced in the Raft FSM (HELIOS-022):
- `NewOperation` derives a deterministic `IdempotencyKey` from (clusterName, opType, revision).
- The FSM maintains an in-memory idempotency index keyed by `(cluster name, idempotency key)` and rebuilt from operations on snapshot restore, so caller-supplied keys are independent across clusters.
- Duplicate submissions (same cluster, key, and payload) return the existing operation. Same cluster/key with different payload returns a conflict error.
- Duplicate terminal status updates on operations and tasks are no-ops.

**Remaining gaps:**
- CoreService does not yet submit operations through the FSM, so idempotency is not wired into actual apply/teardown paths.
- Worker builds are not deduplicated. `delegateBuild()` sends a build request with no dedup key.

**HELIOS-210 primitive behavior:** `submit_operation` performs idempotency deduplication in the same Raft apply that persists the operation, allocates its fencing token, and records active ownership. `PayloadFingerprint` now covers the operation's cluster, type, revision, and sorted task resource/action intents, so reusing a key for a different plan with the same revision conflicts.

### 7.3 Bootstrap lock ownership and recovery

The bootstrap lock is an atomic Consul session lock. `AcquireBootstrapLock` uses a 15-second TTL, session renewal, `release` behavior, and a 1-second lock-delay. Session creation and lock acquisition are retried up to 3 attempts with bounded backoff for transient Consul errors; permanent errors and cancellation fail immediately. A crashed leader stops renewing its session; Consul then invalidates it and releases the lock automatically. Renewal termination also closes `BootstrapLockLease.Lost()`, so the owning process stops mutating; explicit local release does not report lease loss. `InspectBootstrapLock` distinguishes held, expired/released, malformed legacy ownership, and Consul query failures. Only the owning lease can release the lock, and repeated releases are safe. If the session is lost after real leaders exist, cancellation stops subsequent work and each fenced state write atomically verifies the lease session before mutating a key; already-written keys are not rolled back. Tracked by HELIOS-262.

### 7.4 State durability and remaining divergence

Create, apply, start, stop, wait-for-exit, health recovery, and teardown now persist resource state when they return; apply also persists the requested desired state before provider mutation. A leader crash no longer loses the requested apply revision or completed apply state. The remaining gaps are that normal leaders do not yet hydrate Core state before serving requests (HELIOS-221), reconcile only runs as a one-shot create pass (HELIOS-222), and in-flight operations interrupted mid-action still require recovery (HELIOS-210/212).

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
- Durable operation coordinator primitives: atomic submit/deduplicate, fencing-generation allocation, lease validation, fenced task/operation writes, and atomic terminal ownership release (HELIOS-210). `ExecuteDurable` is the available executor path; Core/reconciliation wiring is tracked by HELIOS-255/222.
- CoreService: CreateCluster, StartCluster, StopCluster, TeardownCluster, PlanUpdate, ApplyPlan
- Topological ordering for create (forward) and destroy (reverse)
- Leader-backed plan preview and apply planning through `infra.InfraPlanner`; legacy `graph.Diff` remains a compatibility API, not the CLI path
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

- Wiring durable operation submission, idempotency, and operation records into the apply/teardown paths (coordinator primitives and `ExecuteDurable` exist but CoreService only uses in-memory operations today)
- Observed state persistence as a separately queryable Consul record (observation snapshots are embedded in resource state; not yet stored as an independent observation history or wired into a reconciliation loop)
- Reconciliation loop (beyond the health monitor)
- Normal leader hydration from persisted state before serving requests (HELIOS-221)
- Leader recovery of interrupted operations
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

The canonical key layout, write semantics, and retention rules are maintained in [Consul KV State Store](clustering.md#consul-kv-state-store). This baseline intentionally does not duplicate them.
