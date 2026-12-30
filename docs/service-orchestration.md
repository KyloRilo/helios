# Service Orchestration

High-level orchestration services that compose controllers into cluster lifecycle management.

**Source:** `pkg/service/core/`, `pkg/service/leader/`, `pkg/service/worker/`

---

**Current API transition:** `CoreService` now composes the `pkg/infra` registry, planner, executor, and reconciler. The removed legacy `CoreArgs.Stub`, `CoreArgs.ScalerArgs`, `SetGraph`, `GenGraph`, and `CompCtrl` APIs must not be used. Compatibility helpers `GetNodes()`, `SetResourceState()`, `StartCluster()`, `CreateNetwork()`, and `ConnectNetwork()` cover CLI/bootstrap call sites while the provider layer is migrated. `LeaderService.PlanUpdate` and `ApplyPlan` use `*infra.InfraPlan`; `handlePlanUpdate` maps `InfraPlan.ExecutionLevels()` through `planPreviewLevels` into `PlanUpdateResponse` actions for both `helios plan` and the planning phase of `helios apply`, preserving the executor's effective level ordering.

---

## CoreService

`pkg/service/core/core.go`

The main orchestrator. Holds the provider registry, planner, executor, observer, reconciler, and expander registry. It expands service-level desired state into provider resources for runtime planning/execution while preserving the caller's original `HCluster` service configuration for subsequent lifecycle operations. The reconciler is configured with the same expander registry, and already-expanded state is not expanded again.

**Lifecycle phases** — each operates on the cluster graph level-by-level, collecting all failures rather than short-circuiting:

| Phase | Direction | What it does |
|-------|-----------|-------------|
| `CreateCluster` | Forward (topological) | Creates `helios-<name>` network, generates graph, creates all nodes on that network |
| `StartCluster` | Forward | Starts nodes in dependency order |
| `StopCluster` | Reverse | Stops nodes in reverse dependency order |
| `TeardownCluster` | Reverse | Stops startable nodes, then removes nodes in reverse dependency order, then removes the network |

**Durable state:** Core accepts optional `model.DesiredStateStore` and `model.ResourceStateStore` (or a combined `StateStore`) through `CoreArgs`. CLI and leader composition roots wire the production `ConsulStateStore` whenever Consul is available. Apply persists the desired snapshot before provider mutation; create and apply persist the resulting desired state. Create, apply, start, stop, wait-for-exit, health recovery, and teardown persist resource state before returning. Failed lifecycle operations still save the state captured before returning the error. Teardown persists final resource state, attempts network removal even when resource destruction or persistence fails, and removes durable resource/desired state only after resource and network cleanup succeed. Durable destroy tasks stop startable resources before removing them so Docker does not reject removal of running containers; stop failures remain failed task results rather than being hidden or force-removed. Successful cleanup also covers the no-op/retry path. Each create-from-scratch assigns a new `ClusterResourceState.Incarnation`; operation idempotency keys are incarnation-scoped so recreating and tearing down the same config cannot replay the prior lifetime's succeeded apply/destroy operation or skip provider removals. Legacy state without an incarnation receives one before its first teardown and persists it with normal resource-state writes. Key layout, transaction boundaries, and retention behavior are documented once in [Consul KV State Store](clustering.md#consul-kv-state-store).

**Graph generation:** `GenGraph` converts `[]HService` into `[]*compute.Node` via the `NodeFromService` helper (exported, which uses functional options), builds a DAG topology from `depends_on`, and wraps it in a `ClusterGraph`.

**Partial failure:** `CreateCluster` always sets the graph even when some nodes fail, so callers can inspect node statuses and persist state. All lifecycle methods collect failures rather than short-circuiting.

**Plan/update:** `PlanUpdate` and `ApplyPlan` accept `*model.DesiredState` (not raw `HCluster`). Both the CLI `plan` preview and the planning phase of `apply` send the same snapshot-bound `PlanUpdateRequest`; the leader treats a supplied snapshot as authoritative and never re-reads the manifest on that path. Snapshot shape, revision, SHA-256 digest, and cluster identity are validated before planning: `ClusterName` must equal the leader's configured cluster name and `ClusterID` must equal the deterministic ID for that name. Cross-cluster snapshots are rejected before planning or persistence. Revision self-validation rebuilds the service-level `HCluster` with `DesiredState.ToHCluster()`, which restores non-secret declaration metadata and structured references from the snapshot so named-secret revisions recompute identically; sensitive values are never part of that reconstruction. The CLI/request binding semantics are canonical in [CLI & TUI](cli-tui.md#protoactor-client-commands).

`LeaderService.PlanUpdate` delegates to `CoreService.PlanUpdate`, which expands service-level desired state, provider-validates resources, and calls `infra.InfraPlanner.Plan` against the current `ClusterResourceState`. This is the production plan path; it does **not** use `DesiredState.DiffTargets()` or `graph.Diff`, which remain legacy model/graph compatibility APIs. `handlePlanUpdate` is read-only: `planPreviewLevels` uses `InfraPlan.ExecutionLevels()` to group create/update/replace in forward dependency order and deletes in reverse dependency order, matching `PlanExecutor`; non-executing `noop`/`unknown` actions do not create mutating levels. It does not persist desired/resource state or perform provider mutations. `handleApplyPlan` uses the same planning computation before persisting the desired snapshot; Core persists desired intent again before provider mutation and flushes resource state after execution. A no-change apply saves desired state and runs retention from the leader; a changed apply is saved and pruned exactly once through Core after provider execution. `ApplyPlan` applies configured retention after the successful desired write; provider mutation is never rolled back because pruning fails. The CLI sends no `manifest_path` on snapshot-bound requests, so a mixed-version leader cannot fall back to its local manifest. Legacy path-only callers remain supported, but are still subject to revision and cluster identity checks.

Leader plan actions use the `pkg/infra` vocabulary (`create`, `update`, `replace`, `delete`, `noop`, `unknown`); `ApplyPlan` executes the mutating actions through `infra.OperationExecutor`/`PlanExecutor`:

| Op | What ApplyPlan does |
|---|---|
| `create` | Creates the provider resource and starts it when the resource type requires a start |
| `update` | Removes the old provider resource, then creates and starts a replacement (recreate strategy) |
| `replace` | Removes any provider resource left by a failed attempt, then creates and starts a replacement |
| `delete` | Removes the provider resource and marks resource state destroyed |
| `noop` | Skipped |
| `unknown` | Not executed; surfaced in the plan because provider observation was inconclusive |

After applying, Core persists resource state, prunes old desired revisions after the successful desired write, and re-registers active nodes. The service-level `HCluster` view is derived from `DesiredState.ToHServices()` for `findService` and service registration, while runtime planning/execution uses the expanded desired state. Paths that must reproduce revision identity (leader snapshot self-validation) use `DesiredState.ToHCluster()` instead so declaration metadata and structured references are included.

**CLI integration:** `helios apply <manifest>` loads the desired manifest, sends the evaluated snapshot for plan, prints the plan, then sends the same snapshot to apply. Planning errors (`PlanUpdateResponse.error`), revision mismatches, and snapshot digest mismatches return non-zero before any apply request; “No changes” is printed only for a successful plan with no mutating actions. The leader persists the desired snapshot after plan validation and before provider mutation, and Core flushes resource state after execution. Desired-state writes automatically apply the configured retention policy, including create (before provider mutation), changed apply (after provider execution), no-change apply, and bootstrap. Pruning failures are surfaced after the desired write and do not trigger provider rollback. State-store failures are returned to the caller instead of being logged and ignored. Partial-teardown saves in `down` also return errors so operators know when retry state could not be updated.

**Service registration:** CoreService defines a `ServiceRegistrar` interface with `RegisterService(ServiceRegistration)` and `DeregisterService(serviceID)` methods using its own domain types (`ServiceRegistration`, `ServiceHealthcheck`). When a registrar is set via `SetRegistrar`, lifecycle operations automatically register/deregister nodes with the service discovery layer:

| Lifecycle event | Registration action |
|---|---|
| `StartCluster` (after start) | Register each node |
| `TeardownCluster` (before remove) | Deregister each node |
| `ApplyPlan` (after execution) | Re-register all active nodes; provider action execution itself does not call the registrar |

`NodeFromService` preserves every HCL healthcheck on the node (not just the Docker `test` check), so provider translation, expansion, execution, revisioning, and runtime selection all see the same collection. The exported `RegistrationFromService(svc, node, clusterName)` function is the canonical way to build a `ServiceRegistration` from an `HService` and a `*compute.Node`. It populates: container ID from the node, service name and address (hostname) from the HService config, cluster name as metadata, and all healthchecks from the HCL config. `registerNode` uses it internally. For `test`-type checks (Docker CMD-SHELL), the registration includes the container ID so Consul executes the script inside the container. If no registrar is set or the service is not found in the cluster config, registration is silently skipped.

During bootstrap, infra services (consul, vault, otel) are created before Consul is available. Once the Consul controller is initialized, the bootstrap retroactively registers all infra nodes by calling `RegistrationFromService` and passing each registration through the `consulRegistrarAdapter`. All subsequent `CreateAndStartNode` calls (workers, leaders) register automatically via the registrar set on CoreService.

**Health querying:** CoreService also defines a `HealthQuerier` interface (`ServiceHealth(name) → []ServiceHealthEntry`) and a `ServiceHealthEntry` type (ServiceID, ServiceName, Status). Set via `SetHealthQuerier`. Used by the health monitor to read Consul's aggregated health state instead of polling Docker directly.

**Construction:** `NewCoreService(ctx, CoreArgs)` accepts an `infra.Registry`. Production CLI and leader composition roots build it through the injectable `provider.RegistryFactory` seam (default `provider.NewDefaultRegistry(ctx)`), which registers the Docker `infra.Provider` adapter. Tests may inject a registry containing fakes or a failing factory. Docker initialization failures are wrapped with the `provider registry initialization` phase and returned/fatal before Core or leader construction, so no partially initialized service, goroutine, listener, or cluster registration is left behind.

**Durable operation seam (HELIOS-210):** `infra.OperationCoordinator` is the consumer-side boundary for durable mutations. Its Raft adapter lives in `pkg/controller/raft`; `infra` and Core do not import the controller package. `OperationExecutor.ExecuteDurable(ctx, coordinator, plan, state, opType)` builds the operation and task intents, submits them before provider execution, starts the operation, and executes through a fenced lease. `PlanExecutor` calls `coordinator.Validate` before each provider action. A stale or lost lease marks the action as a fencing error and prevents later levels from executing, and the executor does not commit an outcome. Task progress is persisted through `CmdUpdateTask`; the final status and ownership release go through `CmdCompleteOperation`. Failed and interrupted execution outcomes release the active lease in the same apply and return an explicit operation error from `ExecuteDurable`, allowing a later submission to acquire the cluster instead of leaving a stale owner. Cancellation remains in force for provider calls; after execution, task progress and completion use a 10-second `context.WithoutCancel` timeout so interrupted work can commit its outcome without hanging forever on a failed coordinator. The same bounded cleanup applies after submit but before start completes: caller cancellation commits `OpInterrupted` and returns `ErrOperationInterrupted`; a Start failure that cannot be represented in the FSM (for example leadership loss) clears ownership and returns the original error while leaving the accepted record for recovery. Completion retries with the identical operation, token, and status are idempotent; a newer active owner or stale/mismatched token is rejected. A duplicate idempotency key in the same cluster returns the original operation without re-execution; a same-cluster/same-key/different-payload submission returns `ErrIdempotencyConflict`, while another cluster can reuse that caller-supplied key independently. Another active mutation on the cluster returns `ErrClusterBusy` with no provider calls. If a task-progress or completion write fails, the executor makes a bounded best-effort `Clear` before returning so the failed request does not leave the cluster wedged; a clear failure is joined to the original error, and any resulting non-terminal operation remains available for recovery. Core apply/teardown and the reconciler submit through this seam whenever an operation coordinator is configured or required.

---

## HealthMonitor

`pkg/service/core/health_monitor.go`

Periodic leader-driven health checking with recovery. `NewHealthMonitor(coreService, interval, ...opts)` creates a monitor; `Start(ctx)` launches a background goroutine that ticks on the interval. `Stop()` cancels the context. Options: `WithLeaderCheck(lc)` gates checks behind Raft leadership, `WithGraphMutex(mu)` protects graph mutations, `WithStatePersister(sp)` saves state after recovery.

**Leader gating:** Each tick first checks `LeaderCheck.IsLeader()` — non-leaders skip entirely. This prevents multiple leaders from simultaneously restarting the same container.

Each tick iterates all nodes in `Up` status. For each node with a restart policy (`restart != "" && restart != "no"`) and not currently backed off, it checks health via a two-tier strategy:

1. **Consul (preferred):** If a `HealthQuerier` is set, queries `ServiceHealth(node.Name)` and checks if any entry matching the node's container ID has `"critical"` or `"warning"` status. Consul is the source of truth — it natively performs HTTP, TCP, gRPC, UDP, and script checks on the configured intervals.
2. **Compute controller (fallback):** If no `HealthQuerier` is available (e.g., local dev without Consul), falls back to `compCtrl.NodeStatus()` which inspects Docker container state directly.

If unhealthy:

1. Record the restart attempt and check the circuit breaker (max 5 restarts per node; exponential backoff starting at the monitor interval, capped at 5 minutes). If the limit is hit, log and skip.
2. Acquire the graph mutex (if configured) to prevent concurrent mutations with LeaderService operations.
3. Deregister from service discovery, stop and remove the old container.
4. Retry loop (up to 3 attempts): rebuild a replacement from the service config (`NodeFromService`), create, start, and register. On partial failure (e.g. create succeeds but start fails), clean up the partial container before retrying.
5. Update the original resource's provider ID and status.
6. Persist the complete resource state through Core's production resource store and the new node state via `StatePersister` (if configured), so a leader restart loads correct provider IDs. Persistence failures are returned from the check/restart path.
7. On total failure (all retries exhausted), move the resource through valid lifecycle states to `Failed` and persist it. Clear the old provider ID only if the old container was removed successfully; otherwise preserve it so the failed resource still identifies the potentially orphaned container for later cleanup.

**Circuit breaker:** `ResetRestarts(name)` clears the restart record for a node after manual intervention.

The monitor only runs on the elected leader (started in `LeaderService.SpinUp`, stopped in `SpinDown`). `SpinUp` wires `WithLeaderCheck(leaderService)`, `WithGraphMutex(leaderService.mtx)`, Core's `ConsulStateStore`, and `WithStatePersister(consulNodePersister)`. Default interval is 30 seconds.

---

## LeaderService

`pkg/service/leader/leader.go`

The composition point for a leader node. Embeds `CoreService` and gates all cluster operations behind Raft leadership — only the elected leader can mutate cluster state.

**Key behaviors:**
- `requireLeader()` checks `raft.IsLeader()` before any operation; returns `ErrNotLeader` if not the active leader
- Mutation operations (create/start/stop/teardown/apply) hold a write lock; read operations (plan) hold a read lock
- Registers itself as a Proto.Actor actor kind via `GenServiceMap`, handling `Started`/`Stopping`/`Stopped` messages
- `BootstrapRaft(peers)` bootstraps a new Raft cluster (first node only)

**Health monitor integration:** `SpinUp` creates a `HealthMonitor` (30s interval) and starts it. `SpinDown` stops it before shutting down the actor cluster.

**Service registration bridge:** A `consulRegistrarAdapter` in `leader.go` bridges CoreService's `ServiceRegistrar` interface to `ConsulController`'s registration methods, converting between their respective domain types (including plural healthchecks). This keeps Consul API types out of the core package. Wired in `NewLeader` via `core.SetRegistrar(...)`. Leaders do not self-register — all service registrations are performed by the creating entity (the bootstrap leader or CoreService lifecycle operations) using config-driven `RegistrationFromService`. The former `registerSelf`, `registerUpstreamServices`, and `ensureIntentions` methods have been removed.

**Health querier bridge:** A `consulHealthAdapter` in `leader.go` bridges CoreService's `HealthQuerier` interface to `ConsulController.ServiceHealth()`, converting `consul.ServiceHealthEntry` to `core.ServiceHealthEntry`. Wired in `NewLeader` via `core.SetHealthQuerier(...)`.

**Construction:** `NewLeader(ctx, LeaderArgs)` wires up Consul, Raft, the actor cluster, the service registrar adapter, and the health querier adapter. The Proto.Actor cluster uses `LeaderConfig.ClusterName` (defaults to `"helios"`) so all leaders share a single Consul service name for discovery. Set `Stub: true` to skip external dependencies for testing. `LeaderArgs.Telemetry` is forwarded to both normal-leader and ephemeral-bootstrap actor construction: nil keeps production metrics on `:2222`, while `TelemetryNoop` gives non-stub tests an isolated, listener-free path. A package-local construction audit fails any new non-stub test construction that omits the telemetry seam, and a repo-scoped ordinary-test listener audit rejects direct `net.Listen`/`http.ListenAndServe` and `httptest.NewServer`/`httptest.NewTLSServer`/`httptest.NewUnstartedServer` calls outside approved listener files and `test/integration`. When `LeaderConfig.ManifestPath` is set (ephemeral bootstrap mode), `NewLeader` skips all external infrastructure init and returns a minimal leader ready for `Bootstrap()`.

**Ephemeral bootstrap mode:** When `ManifestPath` is set, the leader is an ephemeral process that creates all infrastructure and real leaders, then exits. It is not a cluster member — it does not participate in Raft, register itself with Consul, or start a health monitor. `Bootstrap(ctx)` performs phased orchestration:

1. **Read manifest** from `ManifestPath`, validate, set cluster config on CoreService
2. **Classify services** via `classifyServices()` (package-level function) — identifies infra (image-based services), workers (same Dockerfile as leaders + "worker" in name), and leaders (same Dockerfile as the first leader-named service with a build block). The ephemeral leader is not in the manifest — there is no "self" to find.
3. **Create Docker network** (`helios-<cluster>`), attach ephemeral leader via `ConnectNetwork`
4. **Create infra services** in topological order (consul, vault, otel, etc.), resolving volume paths via `HELIOS_HOST_DIR` env and build contexts via `resolveBuildContext` for Docker-in-Docker bind mounts. State saved to local `FileStateStore` after each level.
5. **Wait for Consul** health (polls `/v1/status/leader` with 2s interval, 120s timeout)
6. **Init Consul** via `NewConsulControllerWithAddr`, set token from env or Vault. **Set registrar** on CoreService so subsequent `CreateAndStartNode` calls register with Consul. **Retroactively register infra nodes** created before Consul was available. **Acquire bootstrap lock** via `AcquireBootstrapLock` — an atomic Consul session lock with a 15-second TTL and 1-second lock-delay. Session creation and lock acquisition retry up to 3 attempts with bounded 250ms/500ms backoff for transient Consul errors; permanent failures and cancellation fail immediately. The owner is recorded in the KV value; if the process crashes, Consul expires the session and releases the lock automatically. Renewal termination also closes `BootstrapLockLease.Lost()`, and the lost-lease watcher cancels in-progress bootstrap work; explicit local release does not count as loss. **Set Connect intentions** via `ensureIntentions(consulCtrl, clusterName)` — helios can reach out, external services cannot reach helios.
7. **Init Proto.Actor** cluster so the ephemeral leader can coordinate with the worker
8. **Create worker** from the shared `helios:local` image (no build needed), mount project directory, wait for it to join the actor cluster. Startup clears dependency edges only on the launched worker; persisted worker nodes retain their original `depends_on` metadata for teardown ordering.
9. **Create all leaders** from the shared `helios:local` image (build blocks cleared, image set directly). Persisted leader nodes likewise retain their original dependency metadata.
10. **Migrate state** from `FileStateStore` → `ConsulStateStore` via `MigrateStateContext`, saving the final legacy cluster/node metadata, desired snapshot, and complete resource state before releasing the lock. The final local state is saved first; migration and persistence errors abort bootstrap. Source cleanup is best-effort so a local removal failure cannot strand the lock. Each bootstrap state-key mutation runs in a Consul transaction that checks the lock still belongs to the acquired session; cancellation and session fencing stop stale owners from writing further keys. The final cluster/node state spans multiple keys and is not one atomic transaction, and already-written keys are not rolled back.
11. **Release the owned bootstrap lock lease** via `BootstrapLockLease.Release`, shutdown actor cluster, return. A deferred release covers failure exits. A lost lease cancels in-progress work, and fenced Consul writes reject a stale session.

After `Bootstrap()` returns, the ephemeral leader process exits. The real leaders, which have been polling the bootstrap lock via `WaitAndOrganize`, detect the release and proceed to Raft self-organization (see below).

**Raft self-organization:** `WaitAndOrganize(ctx)` is called by real leaders during normal startup:

1. Poll `InspectBootstrapLock` (3s interval, 300s timeout). Free or expired/released locks proceed; malformed legacy ownership errors immediately; transient Consul query errors are retried with the last error surfaced on timeout.
2. Build server list from `conf.RaftPeers` + self
3. Attempt `CASKey("helios/bootstrap/{cluster}/raft-bootstrapped", nodeID)` — first writer wins
4. Winner calls `BootstrapRaft(servers)` — becomes candidate, wins election, contacts other nodes
5. Losers skip — their Raft transport is already listening and accepts the join from the winner

**Proto.Actor message handlers:** The leader's `Receive` method dispatches:
- `ClusterStatusRequest` → node list from in-memory graph
- `PlanUpdateRequest`/`ApplyPlanRequest` → explicit error/revision/digest/cluster-identity-bound plan computation and apply via CoreService; `OperationResponse` echoes the applied revision and digest
- `ListOperationsRequest`/`GetOperationRequest` → operation inspection from Raft FSM
- `ConvergenceRequest` → reads desired state and resource state from Consul KV, runs `model.ComputeConvergence()`, returns `ConvergenceResponse` with cluster-level status (converged/drifted/incomplete/unknown), per-resource details (status, provider, health, stale flag, error), and summary counts. Handles nil Consul gracefully (returns error), and missing state keys gracefully (empty desired or resource state).

Helper functions: `filterDeps` strips depends_on references to services outside a subset (for partial graph building). `resolveVolumePaths` prepends `HELIOS_HOST_DIR` to relative volume source paths. `resolveBuildContext` maps relative build context paths to `/helios/project` inside the container. `waitForConsul` polls the health endpoint with backoff. `waitForBootstrapRelease` polls session-backed lock state and distinguishes expiry, malformed ownership, and query failures.

---

## WorkerService

`pkg/service/worker/worker.go`

Build agent for the helios cluster. The worker is defined as a service in the internal helios manifest (e.g., `local-dev.cluster.hcl`) — it uses the shared `helios:local` image with a different entrypoint (`./worker-entrypoint.sh`). It receives the Docker socket and, during bootstrap, the host project directory as volume mounts.

**Role:** The worker handles image builds and other delegated compute tasks via Proto.Actor messages. This separates orchestration concerns (leader) from build concerns (worker).

**Actor messages:**
- `BuildImageRequest` — contains service name, dockerfile path, context path, build args, target
- `BuildImageResponse` — returns success/failure, built image tag, error
- `HealthCheckRequest`/`HealthCheckResponse` — used by the bootstrap to confirm the worker has joined the actor cluster

**Construction:** The worker uses the same `helios:local` Docker image as the leader (same Dockerfile, both binaries built). It runs with a different entrypoint (`./worker-entrypoint.sh`). During bootstrap, the leader mounts the host project directory at `/helios/project` so the worker can build images from the source tree.

---

## Testing

Tests use stub `ComputeController` implementations that override individual methods. `CoreArgs.Stub` injects the stub directly. `LifecycleStub` simulates full node status transitions (create→start→stop→remove) and implements `NodeStatus` for `ApplyPlan` tests. `unhealthyStub` extends `LifecycleStub` with a `restarted` map to track which nodes were recreated.

Health monitor tests cover 9 scenarios in `core/core_test.go`: basic unhealthy restart, Docker-inspect fallback (`TestHealthMonitorFallsBackToNodeStatus`), leader gating (skips when not leader, restarts when leader), circuit breaker (stops after 5 restarts), `ResetRestarts` (clears circuit breaker), state persistence after recovery (`persisterStub`), warning status triggers restart, and retry on partial failure (`createFailsOnceStub`). Stubs: `healthQuerierStub` (critical/passing by name), `idMatchingQuerierStub` (matches by node ID), `warningQuerierStub` (warning status), `leaderCheckStub`, `persisterStub`. Leader tests use `LeaderArgs{Stub: true}` to bypass Consul/Raft/Actor setup. See `core/core_test.go` and `leader/leader_test.go`.

---

## Known Issues

- `stateMgrRef *actor.PID` in CoreService is declared but never used (`core.go:18`)
- `Receive` on CoreService uses a value receiver, but its current body only logs actor startup; Core is not registered as an actor kind, so no state mutation is currently lost. Revisit only if Core becomes actor-managed.
- No shared cluster lifecycle interface between CoreService and LeaderService (the common actor surface is only `ActorService`).
- `ApplyPlan` uses recreate strategy only — rolling updates tracked as an explicit deferral.
- If the ephemeral bootstrap leader crashes mid-bootstrap, its Consul session expires and the bootstrap lock is released automatically after the 15-second TTL plus lock-delay. If the session is lost after real leaders have started, the bootstrap context cancels further work and session-fenced Consul transactions reject writes from the stale owner; the cluster state writes are not atomic across all keys.
