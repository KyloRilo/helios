# Clustering & Infrastructure

Distributed systems layer: Proto.Actor clustering, Consul discovery and state persistence, Raft consensus, deployment topology.

---

## Actor Controller

**`pkg/controller/actor/actor.go`**

Manages the Proto.Actor cluster. `ClusterConfig` defines the cluster name, host/port, a `*consul.ConsulController` reference, `MetricsPort int` (defaults to 2222), `OTLPEndpoint string` (optional OTLP gRPC endpoint for telemetry export), `Telemetry *TelemetryConfig`, and a `SrvcGens` factory that produces `ActorService` implementations to register as cluster Kinds. A nil/`TelemetryDefault` config preserves production behavior: a Prometheus listener on `:2222` and global OTel/Prometheus registration. `TelemetryNoop` selects an isolated registry/gatherer and never attempts a listener, so ordinary tests remain listener-free. All leaders must share the same `Name` so Consul groups them under one service for mutual discovery — `LeaderService` defaults this to `"helios"` via `LeaderConfig.ClusterName`.

`NewActorSysController` returns `(*ActorSysController, error)` — it initializes OpenTelemetry via `initOtel()` (`otel.go`), which creates a `MeterProvider` with both a Prometheus reader (serving on `MetricsPort`) and an optional OTLP metric exporter, plus a `TracerProvider` with OTLP trace export when `OTLPEndpoint` is set. The production listener bind is synchronous: a bind failure returns an error instead of being discarded, and `MetricsListenerState()` exposes whether a listener started, its address, and any serving error. The OpenTracing-to-OTel bridge (`go.opentelemetry.io/otel/bridge/opentracing`) maps Proto.Actor's native `opentracing-go` middleware to OTel spans. Actor Kinds are registered with `opentracing.TracingMiddleware()` as spawn middleware, which auto-propagates trace context through the actor hierarchy (sender injects, receiver extracts span context from message envelopes). The Consul cluster provider uses TTL-based health checks (3s TTL, 1s refresh) as the native health mechanism for the actor system. `Shutdown()` flushes and shuts down the TracerProvider before stopping the cluster. Controllers track whether they were started as a member or a client: `Start()` records member mode and keeps Proto.Actor's graceful `cluster.Shutdown(true)` behavior, while `StartClient()` records client mode. Client shutdown skips `cluster.Shutdown` because a client never starts the Gossiper (Proto.Actor's unconditional `Gossip.SetState` would panic), and instead stops the identity lookup, remote, and actor system that the client actually initialized. It deliberately leaves the Consul provider running: calling the provider's `Shutdown` races with its own member-monitor goroutine, and client callers exit immediately after controller shutdown. Methods: `Start()`, `StartClient()`, `Shutdown()`, `LogClusterEvents()`, `LogMembers()`.

## Consul Controller

**`pkg/controller/consul/consul.go`**

Single owner of the Consul API client. `NewConsulController()` reads `CONSUL_HTTP_ADDR` from the environment and returns `(*ConsulController, error)`. All Consul capabilities are accessed through the controller — no external package should import `consul/api` to build clients (see [Design Principles](design.md#architecture-principles)).

Capabilities exposed:
- `IsAvailable()` — health-checks the Consul cluster
- `StateStore()` — returns a `*ConsulStateStore` implementing `model.StateStore` backed by Consul KV
- `CatalogServices()` — queries the Consul service catalog
- `ClusterProviderConfig()` — provides config for the Proto.Actor cluster provider (used by `ActorSysController`)
- `RegisterService(ServiceRegistration)` — registers a service with Consul including optional health checks and Connect sidecar proxy with upstream declarations
- `DeregisterService(serviceID)` — removes a service from Consul's catalog
- `ServiceHealth(serviceName)` — queries health entries for a named service
- `EnsureIntention(src, dst, action)` — upserts a Connect service intention (allow/deny)
- `AcquireBootstrapLock(ctx, cluster, owner)` — atomically acquires `helios/bootstrap/{cluster}/lock` using a Consul session with a 15-second TTL, 1-second lock-delay, and renewal while the owner is alive. Transient session-create and lock-acquisition failures retry up to 3 attempts with bounded 250ms/500ms backoff; permanent failures and context cancellation fail immediately
- `InspectBootstrapLock(cluster)` — distinguishes free, held, expired/released, malformed legacy, and Consul query-failure states
- `ErrBootstrapLockLost` — cancellation cause used when the session-backed lease is lost; bootstrap persistence paths check it before writing
- `BootstrapLockLease.Lost()` — closes when the lock monitor or session renewal stops; bootstrap treats it as lease loss unless the lease was explicitly released
- `BootstrapLockLease.Release()` — releases only the caller's owned session and stops renewal; repeated releases are safe
- `SetBootstrapLock(cluster)` / `ReleaseBootstrapLock(cluster)` — compatibility wrappers retaining the lock on the controller until explicit release
- `IsBootstrapLocked(cluster)` — reports whether the lock has a live session, returning errors for malformed legacy keys
- `CASKey(key, value)` — compare-and-swap write that only succeeds if the key does not already exist (`ModifyIndex == 0`). Used for Raft bootstrap coordination among leaders.

### Consul Service Registration

**`pkg/controller/consul/service_registration.go`**

Domain types for service registration that don't leak Consul API types across package boundaries:

- `ServiceRegistration` — ID, Name, Address, Port, Tags, Meta, `Healthchecks []ServiceHealthcheck`, `Connect *ConnectConfig`
- `ConnectConfig` — optional Connect sidecar proxy config with `Upstreams []Upstream`
- `Upstream` — declares a service dependency: `DestinationName` and `LocalBindPort`
- `ServiceHealthcheck` — supports all Consul `AgentServiceCheck` types: `HTTP`, `TCP`, `UDP`, `GRPC` (with `GRPCUseTLS`), `Args` (script), `DockerContainerID`+`Shell` (Docker exec). Also includes `Method`, `TLSSkipVerify`, `SuccessBeforePassing`, `FailuresBeforeCritical`, `DeregisterAfter`.
- `ServiceHealthEntry` — read-only health status for a service instance (ServiceID, ServiceName, Address, Port, Status, Output)

`RegisterService` converts domain types to Consul `AgentServiceRegistration` via `toAgentCheck()`. For a single check it uses `svc.Check`; for multiple it uses `svc.Checks` (Consul's plural field). When `Connect` is set, it registers a sidecar proxy with upstream declarations — this enables the Consul UI topology view to render service-to-service dependency graphs. `DeregisterService` removes by service ID. `ServiceHealth` returns parsed health entries from the Consul health API.

### Consul KV State Store

**`pkg/controller/consul/state_store.go`**, **`consul_state.go`**

Implements `model.StateStore`, `model.DesiredStateStore`, and `model.ResourceStateStore` using Consul KV for durable state persistence. Key schema:

```
helios/clusters/{cluster}/state                    → ClusterMeta (cluster ID, revision, network, manifest path)
helios/clusters/{cluster}/nodes/{name}             → NodeState (name, container ID, status, dependencies)
helios/clusters/{cluster}/desired/current          → current DesiredState pointer
helios/clusters/{cluster}/desired/revisions/{rev}  → immutable DesiredState snapshots
helios/clusters/{cluster}/resources/state          → ClusterResourceState
helios/clusters/{cluster}/resources/items/{key}    → individual ResourceState entries
```

### Write and retention semantics

- **Legacy cluster/node state:** Each node is stored as a separate key to stay well under Consul's 512KB value limit and to enable per-node reads/writes. `ConsulStateStore` bridges between the KV layer types (`ClusterMeta`, `NodeState`) and the domain types (`model.ClusterState`, `model.NodeState`). New keys use create-only CAS (`ModifyIndex=0`); updates use bounded read/CAS retries. `Save` removes node keys that are absent from the supplied state and preserves cluster ID/revision metadata.
- **Desired snapshots:** `SaveDesiredState` writes the immutable revision and current pointer in one transaction. An existing revision must contain identical content; its `ModifyIndex` is checked without rewriting it. `DeleteDesiredState` removes the current pointer and revision tree together.
- **Retention:** `model.DesiredStateRetentionPolicy` bounds each cluster to the newest N revision snapshots (`DefaultDesiredStateRetention = 10`, configurable from 1 to 100 via leader HCL `desired_state_retention`; omitted/zero uses the default). Pruning orders by Consul `CreateIndex`, not lexicographic key order. It always protects the current revision and the just-written revision, plus any caller-supplied pins, so protected revisions may retain more than N snapshots. Explicit pins are the protection boundary: durable operation, recovery, and rollback pins must be connected by callers; the default protector fabricates none. The legacy `PruneDesiredStateRevisions(cluster, keep)` compatibility method retains its original contract of at most `keep` total revisions, including current.
- **Retention safety:** Each candidate delete rechecks the current revision and uses a current-index check plus revision `DeleteCAS`, so concurrent writers and pruners cannot delete a revision that became current. A lost delete CAS is treated as a skip, making repeated prunes idempotent. A best-effort leadership guard runs before pruning, but there is no durable leader/session fence; a leadership change during pruning relies on the per-key CAS protection rather than serialized retention. List/read/CAS failures are returned, and partial deletions are reflected in the caller-visible result. No retention metadata key exists; cluster deletion still removes only the current pointer and revision tree.
- **Retention visibility:** Successful and failed production write-path prunes update in-memory activity counters and nil-safe OTel instruments. Failed passes retain their partial deleted-count progress in both `PrunedRevisions` and `helios.desired_state.revisions_pruned`; retained and configured gauges are refreshed on failures too. Normal and bootstrap leader construction wire those instruments through the Proto.Actor meter provider. `helios status` exposes the live retained count, configured policy, and last prune outcome. Last-activity counters are process-local and are not reconstructed after restart; correctness comes from reapplying configured retention after the next successful desired write.
- **Resource state:** `SaveResourceState` stores the complete cluster state with create-only CAS for new keys and bounded read/CAS retries for updates. `SaveSingleResourceState` provides per-resource CAS concurrency.
- **Reads:** State reads use Consul's default consistency (leader-forwarded). Bootstrap lock inspection is the exception and requires a consistent read.
- **Retry policy:** Both `putBytes` (legacy state) and the desired-snapshot/resource-state writers use bounded read/CAS retries (`maxCASRetries = 8`) with short linear backoff capped at 10ms. Exhausting the budget returns an error; callers surface it and preserve the prior state rather than silently dropping updates. `TestStateStoreBoundedCASRetries` covers this path.

The `StateStore` (lower-level KV wrapper) is package-private — external code accesses it only through `ConsulController.StateStore()`. This section is the canonical key schema and persistence-semantics reference; other docs should link here rather than duplicate it.

## Raft Controller

**`pkg/controller/raft/raft.go`**

Handles Raft consensus for leader election and the operation FSM. `InitRaftService(RaftConfig)` returns `(*RaftService, error)` — sets up BoltDB log/stable stores, file snapshots, and TCP transport on port 6330. All errors are returned, not panicked. Key methods: `IsLeader()`, `VerifyLeader()`, `LeaderAddress()`, `AddVoter(id, address)`, `RemoveServer(id)`, `BootstrapCluster(servers)`. `ApplyCommandResult` returns the FSM response so coordinators can obtain allocated fencing tokens without a read-then-propose race. The `OperationFSM` is mutex-protected; read results and snapshots are deep copies, and command admission plus restore share validation for schema, operation/task consistency, and active-op identities before mutating or swapping state. Operation history is currently unbounded (see [Architecture Baseline](architecture-baseline.md#31-raft--boltdb)).

**Durable operation coordination (HELIOS-210):** `pkg/controller/raft/operation_coordinator.go` adapts the FSM to the `infra.OperationCoordinator` boundary. `submit_operation` atomically validates and persists an accepted operation, deduplicates its idempotency key, allocates a per-cluster fencing generation, and records ownership before a provider mutation can begin. `acquire_operation` establishes ownership for recovery/resume, `start_operation` transitions accepted work to running, `update_operation` / `update_task` require the active operation's exact operation ID and fencing token, and `complete_operation` applies the outcome and clears ownership in one FSM apply for both terminal and retryable failure statuses. Idempotency deduplication is scoped by cluster and key, so two clusters can safely reuse a caller-supplied key. Exact completion retries are idempotent after commit, while stale or mismatched operation/token pairs are still rejected. `CmdSetActiveOp` / `CmdClearActiveOp` remain exact-match primitives for recovery; `SetActiveOp` rejects any token equal to a previously allocated generation. The per-cluster generation counter is persisted in snapshots independently of the current active-op record, so clearing ownership or restoring a snapshot cannot reuse an old token, and `CurrentFencingToken` reads that durable generation. `OperationExecutor.ExecuteDurable` submits, starts, validates the lease before each provider action, records task progress, and completes through the coordinator; failed and interrupted executions return an explicit error after releasing ownership so a follow-up submission can proceed. Provider work observes the caller's context, while post-execution task updates and completion use a 10-second cancellation-detached context so an interrupted execution can still commit its terminal outcome without hanging indefinitely on a failed coordinator. The same bounded cleanup covers the interval after submit but before start completes: caller cancellation commits `OpInterrupted` and returns `ErrOperationInterrupted`; a Start failure that cannot be represented in the FSM (for example leadership loss) clears ownership and returns the original error while leaving the accepted record for recovery. Task-progress and completion persistence failures also make a bounded best-effort `Clear` before returning so the active-op lock cannot permanently wedge the cluster; the original error is preserved and a failed clear is joined to it. Core apply/teardown and reconciliation submit through this coordinator whenever one is configured or required.

**Raft bootstrap coordination:** Only one node should call `BootstrapCluster` with the full server list. With all leaders identical, they coordinate via Consul KV CAS: `LeaderService.WaitAndOrganize` attempts `CASKey("helios/bootstrap/{cluster}/raft-bootstrapped", nodeID)`. The first writer wins and calls `BootstrapCluster` with all peers. Losers skip — they are contacted by the winner via the Raft protocol and join as followers. On leader restart (key already exists), all nodes skip bootstrap since their Raft state is already established.

**Port allocation:** Raft TCP transport uses port 6330; Proto.Actor remote uses port 6331. These must not overlap — the original single-port setup caused `bind: address already in use` panics.

## State Persistence

State flows through the `model.StateStore` interface, selected at the entry point:

- **Consul KV** (primary) — used when `CONSUL_HTTP_ADDR` is set and the cluster is reachable
- **File-based** (fallback) — writes JSON to `.helios/{cluster}.state.json` for local/offline development

The CLI's `initStateStore()` probes Consul availability and falls back gracefully. See `pkg/model/state.go` for the interface definition and `FileStateStore` implementation.

## Storage Controller

**`pkg/controller/storage/`** — fully commented out. Contains a planned `StorageService` interface and AWS S3 implementation as comments only. This was designed for object/blob storage, not key-value state — Consul KV now fills the state persistence role.

## Deployment Topology

**Local-dev cluster** (`bin/helios/local-dev.cluster.hcl`) defines the local development topology: 1 Vault + 1 OTel Collector + 3 Consul servers + 3 Helios leaders + 2 Workers (10 services). All helios containers (bootstrap, leaders, workers) share a single `helios:local` Docker image built once from `bin/docker/leader.Dockerfile` — differentiation happens via entrypoints, config mounts, and environment variables.

Brought up via `helios up`, which builds the `helios:local` image and starts an ephemeral `helios-bootstrap` container (distinct name/hostname from the real leaders). The bootstrap creates all infrastructure, registers services with Consul, sets Connect intentions, then exits. The CLI cleans up the ephemeral container afterward. All 3 leaders are defined in a single `dynamic "service"` block — they are identical. Each mounts its own config generated by the `leader_cfg` object block. Consul configs are generated by the `consul_cfg` object block (datacenter `dc1`, retry-join across `consul-1`, `consul-2`, `consul-3`, telemetry with Prometheus retention enabled). Worker configs are generated by the `worker_cfg` object block. No static config files exist — all configs are generated from the manifest at deploy time via HCL object blocks. The legacy `docker-compose.yml` has been removed — all orchestration is handled by the CLI.

Each leader container runs an embedded Consul agent in client mode (via `leader-entrypoint.sh`) so it appears as its own Consul node. The entrypoint starts `consul agent` with `-node`, `-bind`, `-client`, `-grpc-port=8502`, `-retry-join`, waits for the agent to join, then execs the leader binary. Environment variables `CONSUL_RETRY_JOIN` and `CONSUL_NODE_NAME` are passed from the HCL config. This ensures Proto.Actor's TTL checks and the leader's HTTP healthcheck register under the correct node identity. Workers derive both their Docker hostname and `CONSUL_NODE_NAME` from `local.worker_names` (for example `helios-worker-1`), never from leader names, so they cannot collide with leader identities. The ephemeral bootstrap leader bypasses this entrypoint path — when `HELIOS_BOOTSTRAP=true`, the entrypoint immediately execs the leader binary without starting a Consul agent.

Leaders expose three port ranges: `633x` (Raft), `634x` (Proto.Actor remote), `222x` (Prometheus metrics). Each leader has two Consul health checks: an HTTP check on the Prometheus endpoint (`http://localhost:2222/`) and a TTL check from Proto.Actor's consul cluster provider.

The OTel Collector (`otel/opentelemetry-collector-contrib`) receives OTLP metrics and traces from leaders on `:4317` (gRPC) and `:4318` (HTTP), scrapes Consul Prometheus metrics from all 3 servers via `/v1/agent/metrics?format=prometheus` (authenticated with `consul_token`), re-exports all metrics via Prometheus on `:8889`, and logs trace data via the debug exporter. Config is generated by the `otel_cfg` object block in the manifest. Leaders depend on both the Consul servers and the collector.

### Consul Connect (Service Mesh)

Consul Connect is enabled on all servers (`"connect": {"enabled": true}` in server configs, gRPC on port 8502). With ACLs enabled (`default_policy: "deny"`), Connect intentions are enforced — service-to-service traffic is denied unless an explicit allow intention exists.

#### Intention Security Model

Intentions are configured once during bootstrap by `ensureIntentions(consulCtrl, clusterName)` — a package-level function in `leader.go` called after the Consul controller is initialized and the bootstrap lock is acquired. Individual leaders do not set intentions on startup. Three intentions are created, evaluated most-specific-first by Consul's precedence rules:

| Precedence | Source | Destination | Action | Purpose |
|---|---|---|---|---|
| 8 | `*` | `helios` | deny | No external service can reach helios — blocks customer-deployed workloads |
| 6 | `helios` | `*` | allow | Helios can observe and manage all services in the cluster |
| 5 | `*` | `*` | deny | Default deny — nothing communicates unless explicitly allowed |

This means customer services deployed later into the mesh can talk to each other only if helios creates explicit allow intentions for them, but they can never initiate connections to helios infrastructure. Helios retains full outbound access for observability and workload management.

#### Service Registration

All Consul service registrations are config-driven. When the bootstrap (or any CoreService lifecycle operation) creates and starts a node, `CoreService.registerNode` calls `RegistrationFromService(svc, node, clusterName)` to build a `ServiceRegistration` from the HService config — hostname as address, healthchecks from HCL blocks, cluster name as metadata. No hardcoded service names or magic strings. Infra services (consul, vault, otel) created before Consul is available are retroactively registered once the Consul controller is initialized. Leaders no longer self-register — `registerSelf`, `registerUpstreamServices`, and `ensureIntentions` have been removed from `LeaderService`.

The QA cluster dogfoods healthchecks: Consul servers have an HTTP check against `/v1/status/leader`, Helios leaders have an HTTP check against the Proto.Actor Prometheus endpoint (`http://localhost:2222/`), the OTel Collector has an HTTP check on its health extension (`http://localhost:13133/`), and Vault has an HTTP check on `/v1/sys/health`. All service types set `restart = "always"` for automatic recovery.

## Vault (Secrets Management)

**`pkg/controller/vault/vault.go`**

Single owner of the Vault API client. `NewVaultController(addr, token)` creates a client configured with the given address and token (falls back to `VAULT_ADDR`/`VAULT_TOKEN` env vars). Capabilities: `IsAvailable()` (health check — initialized and unsealed), `ReadSecret(path)` (reads KV v2 data, unwraps the nested `data` envelope), `WriteSecret(path, data)` (writes KV v2 with `data` wrapper).

In the QA cluster, Vault runs in dev mode (`server -dev`) with an in-memory backend — no manual unseal required. The dev root token is set via `VAULT_DEV_ROOT_TOKEN_ID=helios-root-token` for deterministic access during development. Vault listens on `:8200` (exposed to the host).

### Writing and referencing workload secrets

Helios has no secret-write CLI. Write workload secrets with the Vault CLI or UI, then reference them from sensitive environment variables or build args with `vault:<path>#<field>`; see [Secret references](hcl-config.md#secret-references) for the HCL contract.

For a KV v2 mount named `secret`, the Vault CLI and UI use the logical path `secret/db`, while the API path embedded in a Helios reference includes the `data` segment:

```sh
export VAULT_ADDR=http://127.0.0.1:8200
vault kv put secret/db password='<db-password>'
# Reference this value as: vault:secret/data/db#password
```

In the Vault UI, open **Secrets → secret → db**, add a `password` field, and save. The same value is addressed as `vault:secret/data/db#password`. The field must contain a string; lists, objects, and other non-string values are rejected at resolution time. Do not put the secret value itself in the HCL manifest.

The leader creates a Vault client from `LeaderConfig.vault_addr` and `vault_token`, falling back to `VAULT_ADDR` and `VAULT_TOKEN` when those are empty. Vault is used only when the configured address is non-empty and the controller reports initialized/unsealed. A successfully initialized leader installs the Vault-backed resolver into `CoreService`; otherwise no resolver is installed, and any workload reference fails closed rather than silently using a literal value.

Valid references are preserved in desired state, resource state, plans, operation records, and leader configuration instead of resolved values. At execution time, `ResolveNodeSecrets` clones the provider-bound node's environment/build-arg maps, resolves each reference, and supplies the values only to that provider call. The original HCL and persisted maps are not mutated. This boundary applies to plan execution, direct node creation, and health-monitor restart replacements. A missing Vault resolver, inaccessible/missing secret, missing field, non-string field, or empty resolved value fails before the provider mutation.

Literal non-empty values under sensitive-looking keys are rejected both during HCL validation and at execution, so an unredacted placeholder cannot reach a provider. The key matcher is heuristic (common secret/token/password/key/credential/auth names and aliases), not a guarantee that every sensitive key is recognized. Diagnostics use the shared redactor, and Vault error responses omit their payload so tokens and secret values are not echoed.

### Consul ACL Token Flow

Consul servers have ACLs enabled (`default_policy: "deny"`, `enable_token_persistence: true`). The `initial_management` token (`00000000-0000-0000-0000-000000000001`) is set in all server configs and used as the agent token for both servers and embedded client agents.

The token flow on startup:
1. Leader entrypoint starts the embedded consul agent with an ACL config referencing the management token
2. After consul joins, the entrypoint writes the token to Vault at `secret/data/helios/consul` (idempotent)
3. The leader Go binary connects to Vault via `VaultController`, reads the token from `secret/data/helios/consul`
4. `ConsulController.SetToken()` reconfigures the Consul API client with the retrieved token
5. All subsequent Consul operations (service registration, intentions, KV, health queries) use the authenticated client

`LeaderConfig` has `vault_addr` and `vault_token` HCL fields. The QA cluster passes `VAULT_ADDR` and `VAULT_TOKEN` as container env vars for the entrypoint, and sets the HCL fields for the leader binary.

## Dockerfiles

**`bin/docker/`** contains two Dockerfiles (Go 1.26.0 base):

- **leader.Dockerfile** — the canonical `helios:local` image. Multi-stage build copying `consul` binary from `hashicorp/consul:latest`, builds both `cmd/leader` and `cmd/worker`, copies both entrypoint scripts. Used for bootstrap, leader, and worker containers — differentiated by entrypoint and config mounts. Exposes 6330 (Raft), 6331 (Proto.Actor), 8301 (Consul Serf LAN), 8500 (Consul HTTP), 2222 (Prometheus metrics)
- **worker.Dockerfile** — standalone worker build (Go 1.26.0), used for isolated worker-only images if needed

The API image was removed because no API server exists. `bin/helios/local.cluster.hcl` no longer defines an `api` service.

## Proto Definition

**`pkg/api/proto/helios.proto`** — defines protobuf messages for cluster, plan, status, operation, and convergence RPC-shaped payloads. `pkg/api/proto/helios.pb.go` is the generated, tracked Go representation. There are currently no protobuf `service`/RPC declarations.

## Consul KV Migration (`pkg/controller/consul/migration.go`, `migration_progress.go`, `migration_backup.go`, `migration_rollback.go`)

The `Migrator` converts legacy Consul KV records (v0: `ClusterMeta` + `NodeState[]`) to the current schema (v1: `ClusterResourceState` with `ResourceState[]`). Legacy cluster/node keys are retained; migration adds the current resource records rather than replacing the legacy tree. At the implementation head these operations are Go methods on `Migrator`; no CLI command invokes them.

**Key schema evolution:**

| Legacy (v0) | Current (v1) |
|---|---|
| `helios/clusters/{name}/state` → `ClusterMeta` | Preserved; also generates `ClusterResourceState` |
| `helios/clusters/{name}/nodes/{node}` → `NodeState` | → `ResourceState` per resource |
| — | `helios/clusters/{name}/desired/current` → `DesiredState` |
| — | `helios/clusters/{name}/desired/revisions/{rev}` → immutable snapshots |
| — | `helios/clusters/{name}/resources/state` → `ClusterResourceState` |
| — | `helios/clusters/{name}/resources/items/{name}` → individual `ResourceState` |
| — | `helios/clusters/{name}/config/current` → `LeaderConfigSnapshot` (copied by backups when present) |

Migration-control and rollback keys live outside the cluster tree:

```
helios/migration/version                                  → global migration version (JSON integer)
helios/migration/progress/{cluster}                       → per-cluster MigrationProgress
helios/migration/backup/{cluster}/{backupID}/             → validated cluster-key copies
helios/migration/backup/{cluster}/{backupID}/manifest.json → backup manifest and checksums
helios/migration/staging/{cluster}/{id}/data/             → staged backup being restored
helios/migration/staging/{cluster}/{id}/before/           → pre-rollback snapshot for recovery
helios/migration/recovery/{cluster}                       → rollback recovery marker
```

Backup IDs combine a UTC nanosecond timestamp with 8 crypto-random bytes encoded as 16 hex characters, removing the previous second-resolution collision mode. Staging IDs use the same timestamp-plus-random-suffix construction. `MigrationVersion` is `1`; `MigrationVersionKey` is `helios/migration/version`.

**Migration flow:**
1. `Inventory()` lists keys under `helios/clusters/`, grouped by their first path segment; `MigrateAll` also enumerates clusters from that prefix via `ListClusters()`.
2. `NeedsMigration(cluster)` classifies legacy, current, mixed-version, and in-progress state.
3. `MigrateCluster(cluster, opts)` validates cluster metadata/nodes, claims per-cluster progress, takes a validated backup, writes `ClusterResourceState`, and marks progress complete. Re-runs are idempotent.
4. `MigrateAll(opts)` runs every cluster in sorted order and advances the global version only after all clusters are complete.
5. `Rollback(cluster, backupPrefix)` validates the entire backup, stages the restore and a pre-rollback snapshot, then swaps them into place with recovery protection.
6. `ValidateRecord(key, data)` identifies a record's type and reports incompatibilities. It is a type probe, not a cluster-identity or checksum validator.

### Per-cluster progress and resumable steps

`helios/migration/progress/{cluster}` is a `MigrationProgress` record containing cluster ID/name, `source_version` (currently `0`), `target_version` (`1`), status (`in_progress`, `completed`, `failed`), phase, backup key, owner, source revision/network/manifest, timestamps, last error, and step records. Phases are `inventory`, `validate`, `backup`, `write-resource`, `write-progress`, and `completed`; steps use `pending`, `in_progress`, `completed`, or `failed` with per-step timestamps and errors. The initial inventory and validation steps are recorded as completed before the backup step begins.

Progress creation uses create-only CAS (`ModifyIndex == 0`). Existing progress is claimed with a CAS against its current `ModifyIndex`; concurrent modification retries up to `maxCASRetries = 8`. A different owner cannot claim an `in_progress` record updated less than the 5-minute `migrationProgressLease` ago; stale or failed records can be reclaimed. Completed progress always short-circuits to the idempotent skip path. Reclamation is a handoff, not an advisory lease: every `writeProgress` call re-reads the persisted record and refuses to write if it disappeared or its owner no longer matches the caller, returning `errMigrationOwnershipLost`. The owner check is applied before the CAS and retried up to 8 times against the latest `ModifyIndex`, so the old owner cannot overwrite the new owner's progress after a lease handoff (`TestStaleMigrationOwnerCannotOverwriteReclaimedProgress`). A backup in flight under the old owner can still finish, but subsequent progress writes fail; the stale owner cannot mark the migration complete.

Each step is persisted before its work and marked complete afterward. An interrupted backup is repeated, but a completed backup step with a recorded `BackupKey` is reused so resume does not create another backup. `ensureResourceState` accepts an already-written resource state only when its cluster identity and resource set match the legacy source; a mismatched or partial pre-existing resource state is an error. The terminal `write-progress` step marks the record completed last, so an interruption before that point remains resumable and is never mistaken for completion.

### Status mapping and metadata preservation

| Legacy `NodeState.Status` | `ResourceState.Status` |
|---|---|
| `INIT` | `pending` |
| `READY` | `pending` |
| `CREATED` | `creating` |
| `UPDATING` | `updating` |
| `UP` | `active` |
| `DOWN` | `unknown` |
| `DESTROYED` | `destroyed` |
| `ERROR` | `failed` |
| empty | `unknown` |

`INIT` and `READY` intentionally collapse to `pending`; `DOWN` becomes `unknown` rather than remaining active; empty status also becomes `unknown`. Unknown non-empty statuses are rejected by validation before any migration writes. The original status is retained in `ResourceState.Outputs["legacy_status"]`, so the collapse is auditable. Dependencies and container ID are copied (`DependsOn`, `ProviderID`), resources are marked managed with provider `docker`, and a non-empty container ID gets a `LastObservation` with `found`/`unknown` health. Cluster ID comes from legacy metadata (falling back to the cluster name), while source revision, network, and manifest are copied into the progress record. Resource timestamps are set to migration time; `NodeState` has no creation timestamp to preserve.

### Mixed-version and partial-failure behavior

`NeedsMigration` distinguishes these cases:

| State | Behavior |
|---|---|
| Legacy metadata exists, no resource state, no progress | Migrate. |
| Legacy and resource state both exist without progress | Error: conflicting mixed-version state; no migration writes. |
| Current resource/desired state only, no legacy metadata | Skip with `no legacy state found`. |
| Incomplete progress exists | Resume; legacy and already-written current records may coexist. |
| Completed progress exists | Skip as `migration already completed`, even if legacy keys remain. |
| Progress exists but legacy metadata is missing | Error rather than recreating or deleting state. |
| Legacy metadata identity does not match the key's cluster | Error. |

A backup taken from a migrated cluster can legitimately contain both legacy and current-format records; each record is validated by type, so mixed versions inside a backup are not blindly accepted or rejected. A backup manifest whose `target_version` is newer than the supported `MigrationVersion` is rejected. Per-cluster migration failures are isolated in `MigrateAll`: successful clusters stay migrated, failed clusters keep non-complete progress, and the report retains per-cluster errors/skips. The global version is not advanced on any error or incomplete result. `MigrateAll` separately checks each enumerated cluster's progress record, so a skipped cluster that has no completed progress record (for example a new-format-only cluster) also prevents advancement. A failed run does not downgrade or clear a version written by an earlier successful run. Re-running resumes failed/incomplete clusters without duplicating completed work.

### Dry-run semantics

`MigrationOptions{DryRun: true}` performs the same initial cluster-name, `NeedsMigration`, metadata/node loading, and legacy validation as a real run, then stops before claiming progress or writing anything. It creates no progress, backup, resource, staging, recovery, or global-version records. The returned `MigrationResult` is distinguishable from an executed migration:

| Field | Dry-run that finds work | Executed migration |
|---|---|---|
| `DryRun` | `true` | `false` |
| `WouldMigrate` | `true` | `false` |
| `Executed` | `false` | `true` only after writes and completion succeed |
| `Migrated` | `false` | `true` after successful completion |
| `BackupKey` | empty | the reused or newly created backup prefix |

A dry-run against an already-completed cluster takes the normal skip path: `Skipped=true`, `Migrated=true`, `WouldMigrate=false`, and no writes. A failed dry-run returns errors with `Executed=false`. `MigrateAll` leaves its report `Version` at `0` for dry runs and never writes `helios/migration/version`.

### Backup format and validation

`Backup(cluster)` lists every key under `helios/clusters/{cluster}/`, requires at least one key, validates each record before writing the backup, and sorts keys for deterministic manifests. Supported records are legacy `state` and `nodes/{name}`, current `resources/state`, `resources/items/{key}`, `desired/current`, `desired/revisions/{rev}`, and `config/current`. Unknown keys, malformed records, wrong-cluster identities, duplicate resources, and invalid statuses abort the backup. Cluster names and relative key paths are validated to reject empty/traversal/backslash/absolute segments.

The `manifest.json` records `backup_id`, cluster ID/name, creation time, source/target versions, a `keys` array of `{key, type, sha256}`, and an aggregate checksum. The aggregate is a SHA-256 over records sorted by key, with key and per-key SHA-256 separated by NUL bytes; record types are not part of that checksum. Every copied key and the manifest itself are read back and SHA-256-verified after writing. Failure removes the incomplete backup tree. Each backup has a unique ID and remains until explicitly deleted; migration and rollback do not prune old backups.

Validation before rollback requires a non-empty backup and manifest, matching backup ID and cluster name, a non-empty cluster ID (and agreement with current legacy metadata when present), `target_version <= MigrationVersion`, a valid aggregate checksum, and at least one data key. Every manifest record must be complete, unique, path-safe, present, type-correct, and match its recorded SHA-256; extra keys absent from the manifest are rejected. No current cluster key is read for modification or deleted until all of these checks pass.

Manifests contain metadata, key names, record types, and hashes rather than record values. Validation errors identify keys, types, and checksum failures without embedding record payloads; `TestBackupPreservesSecretValuesOutOfManifestAndErrors` guards a sentinel secret against leakage in the manifest or rollback error. See [Consul KV Guarantees](consul-kv-guarantees.md) for the underlying CAS consistency and value-size constraints.

### Rollback validation, staging, and recovery

`Rollback(cluster, backupPrefix)` validates the cluster name, then loads any recovery marker before normal backup validation. If the marker is `recovery-required`, it restores the staged `before/` snapshot without first validating the original backup, then reports that the original was restored and requires a fresh rollback call. This ordering is necessary because the backup itself may be missing, malformed, or from another cluster after an interrupted attempt; `TestRollbackRecoveryRequiredRestoresOriginalWithoutValidBackup` proves recovery still completes. Otherwise the prefix must be exactly `helios/migration/backup/{cluster}/{backupID}/` (one non-traversal ID segment), so another cluster's or an escaping prefix is rejected before validation. The full backup checks above then run before any destructive action. Missing, empty, malformed, wrong-cluster, tampered, extra-key, and unsupported-newer-version backups therefore leave current state untouched.

After validation, rollback stages two copies under a unique `helios/migration/staging/{cluster}/{id}/` prefix:

1. Backup data keys (excluding `manifest.json`) go to `data/`, each written and read-back verified.
2. The entire current `helios/clusters/{cluster}/` tree goes to `before/`, also verified. This snapshot is what makes restoration possible.
3. Only after both copies succeed, `helios/migration/recovery/{cluster}` is written with the backup/staging prefixes and phase `applying`.
4. The current cluster tree is deleted, then `data/` is copied back and each restored key is verified. Success removes the recovery marker and staging tree. Keys present now but absent from the backup are removed by the swap.

If deletion has started and a subsequent staging/restore step fails, `restoreOriginalAfterFailedRollback` deletes the partial restore, copies `before/` back (verifying each key), removes staging and the recovery marker on success, and returns an error that says the original state was restored. If restoring the original also fails, the marker is changed to `recovery-required` with the error, and the returned error says recovery is required.

A retry with the same backup while the marker is `applying` reuses the existing staged `data/` and `before/` copies. A different backup is refused while any earlier recovery marker exists. A `recovery-required` retry first restores the original state from `before/`; on success it reports that the earlier rollback required recovery and the caller must invoke rollback again for a fresh attempt. On failure the marker remains for another safe retry. The `recovery-required` path runs before backup-prefix validation, the recovery-marker backup match check, and `validateBackup`; the staged `before/` snapshot is authoritative, so recovery does not depend on the original backup still being valid. Staging or validation failures before the recovery marker exists leave the current tree untouched; recovery records are per-cluster, so one cluster's rollback recovery does not block another cluster.

## Known Issues

- No interfaces for actor/raft controllers — prevents mocking and testing
- No test coverage for actor or raft controllers
- Storage controller fully dormant (all commented out)
