# CLI & TUI

Command-line interfaces to Helios.

---

## CLI (`cmd/cli/main.go`)

Build: `make cli` → `bin/helios/helios`.

### Variable Flags

All commands that read manifests accept these optional flags:

| Flag | Description |
|------|-------------|
| `-var 'key=value'` | Set a variable value (repeatable) |
| `-var-file <path>` | Load variables from an `.hevars` file (repeatable) |

Variables are also auto-loaded from `*.auto.hevars` files in the manifest directory and `HE_VAR_*` environment variables. See [HCL Configuration — Variables](hcl-config.md#variables) for full precedence rules.

| Command | Args | What it does |
|---------|------|--------------|
| `validate` | `<manifest>` | Parse and validate a manifest, print service table |
| `plan` | `<current> <desired>` | Diff two manifests, show execution plan with levels and ops |
| `graph` | `<manifest>` | Show dependency graph with topological levels. `--infra` shows expanded infrastructure graph. `--dot` outputs Graphviz DOT format. Invalid expanded graphs return an error without rendering output; diagnostics are available from the graph renderer for direct callers. |
| `up` | `<bootstrap-manifest>` | Bootstrap the helios cluster infrastructure via CoreService |
| `down` | `<manifest>` | Stop and teardown a cluster using persisted state |
| `apply` | `<manifest>` | Submit a workload manifest to a running cluster (requires running cluster) |
| `ops` | `<manifest> [op-id]` | List operations or show operation detail via Proto.Actor (requires running cluster) |
| `status` | `<manifest>` | Query a running cluster's status via Proto.Actor (requires running cluster) |
| `convergence` | `<manifest>` | Show desired vs observed state convergence: missing, changed, unhealthy, orphaned, unknown resources (requires running cluster) |
| `help` | — | Print usage |

### Two Command Paths

Commands fall into two categories based on whether they require a running helios cluster:

**Infrastructure commands** (`up`, `down`) manage the helios cluster itself. `up` bootstraps cluster infrastructure from a dedicated bootstrap manifest. `down` tears it down using persisted state from Consul KV.

**Cluster commands** (`apply`, `status`, `ops`, `convergence`) communicate with a running cluster via Proto.Actor. They require Consul to be reachable and the cluster to be running — if the cluster isn't found, they fail with an error (like `docker` or `kubectl` when their daemon/API server is unreachable). There is no direct-mode fallback.

Internally, infrastructure commands share a pipeline: `loadManifest` → `clusterFromManifest` → `CoreService` orchestration. Cluster commands use `requireConsul` → `initClusterClient` → `leaderRequest` to talk to the leader grain.

### Proto.Actor Client Commands

`status` and `apply` communicate with the leader via Proto.Actor. The CLI joins the cluster as a read-only client using `ActorSysController.StartClient()` and sends protobuf messages via `cluster.Request()`.

**`status`**: Connects to the cluster, sends `ClusterStatusRequest` to the `"Leader"` grain, prints the response table (node name, container ID, status), and, when the leader provides it, reports desired revision retention: live retained count, configured retention, prune runs/total deleted, and any last prune or status error. Older leaders that omit the nested retention status remain compatible and show no retention lines.

**`convergence`**: Sends `ConvergenceRequest` to the leader grain. The leader reads desired state and resource state from Consul KV, runs `model.ComputeConvergence`, and returns the report. The CLI renders cluster-level status (converged/drifted/incomplete/unknown), resource summary counts, and a per-resource table with status, provider, health, provider ID, and flags (stale). Observations older than 5 minutes are flagged as stale. Gracefully handles missing desired state, missing resource state, and partial provider failures (unknown observations).

**`apply`**: Evaluates the manifest once, sends `PlanUpdateRequest` with the serialized desired-state snapshot plus revision/SHA-256 binding, prints the plan, then sends the same snapshot in `ApplyPlanRequest`. Requires a running cluster — fails if Consul is unreachable or the leader grain is not responding. A non-empty `PlanUpdateResponse.error`, revision mismatch, or digest mismatch returns non-zero and does not send apply. “No changes detected” is printed only when the plan succeeded and contains no mutating actions. After apply, the CLI requires `OperationResponse.desired_revision` / `snapshot_sha256` to match the reviewed snapshot, so success is reported only if the leader confirms the binding. Older leaders that omit these fields fail closed: `manifest_path` is omitted from snapshot-bound plan/apply requests, so a mixed-version leader cannot silently apply its own manifest and report legacy success.

Helper functions:
- `requireConsul()` — connects to Consul and returns an error if unavailable (used by `apply` and `status`)
- `initClusterClient(cc, clusterName)` — creates an `ActorSysController` in client mode via Consul discovery, waits 2s for cluster membership to settle
- `leaderRequest(client, clusterName, msg)` — sends a message to the leader grain with a 10s timeout
- `desiredSnapshot` / `snapshotDigest` — serialize the evaluated desired state and compute the SHA-256 binding used by both plan and apply
- `validatePlanResponse(plan, revision, digest)` — rejects explicit plan errors and revision/digest mismatches before any success or no-op output
- `validateApplyResponse(result, revision, digest)` — requires the leader's echoed applied revision/digest to match; legacy responses without binding fields are rejected
- `requireConsulForApply` / `newApplyClient` — narrow test seams for CLI failure-path and snapshot-binding tests

### `up` — Ephemeral Bootstrap Flow

`up` takes a bootstrap manifest — a helios config defining a single ephemeral bootstrap leader service. The bootstrap manifest is explicit and deterministic: it contains the build context, volumes (including the real cluster manifest mounted in), and environment. No service discovery or heuristics.

The reference bootstrap manifest is `bin/helios/bootstrap.cluster.hcl`. It requires two variables:

```sh
helios up \
  -var "host_dir=$(pwd)" \
  -var "cluster_manifest=$(pwd)/bin/helios/local-dev.cluster.hcl" \
  bin/helios/bootstrap.cluster.hcl
```

1. Loads and validates the bootstrap manifest
2. Creates a `CoreService` with the bootstrap cluster config
3. `CreateCluster` — creates the network and bootstrap container
4. `StartCluster` — starts the bootstrap container
5. `WaitForNodeExit` — blocks until the bootstrap leader finishes creating the real cluster
6. Checks exit code: 0 = success, non-zero = error with log hint
7. `TeardownCluster` — removes the ephemeral bootstrap container and its network

The ephemeral bootstrap leader handles all real infrastructure creation internally (see `LeaderService.Bootstrap()` in service-orchestration.md). It holds the Consul bootstrap lock through an owned, session-backed lease (15-second TTL, 1-second lock-delay) and releases it before exit; a crash expires the session automatically. Once the lock is released, the real leaders self-organize via Raft. State is persisted to Consul KV by the bootstrap leader.

### State Persistence

The CLI's `initStateStore()` selects the backend: **Consul KV** when reachable, otherwise the file-based fallback at `.helios/{cluster}.state.json` (gitignored). See [Consul KV State Store](clustering.md#consul-kv-state-store) for the persistence schema.

`down` loads persisted state, reconstructs a `ClusterResourceState` with exact container IDs, and injects it via `CoreService.SetResourceState()` so teardown targets only orchestrated resources. If teardown fails, the CLI saves the reconstructed node state and returns both teardown and save failures together. Successful teardown does not recreate legacy node state; Core removes durable resource/desired state through its configured stores. File-based state files are gitignored via `.helios` in `.gitignore`.

---

## TUI (`cmd/ui/`)

Build: `make ui`. Built with Bubble Tea + Lip Gloss.

Currently **mock-driven only** — no integration with `pkg/` types. Mock data in `mock.go` provides sample clusters and randomized metrics.

**Screens:** Splash → Init (animated) → Main Menu → Cluster List → Cluster Detail → Dashboard → Submit Config → Confirm Delete

**Files:** `ui.go` (entrypoint), `model.go` (state/update), `views.go` (rendering), `styles.go` (styles), `mock.go` (mock data)

---

## Leader Binary (`cmd/leader/leader.go`)

Built via `bin/docker/leader.Dockerfile` (Go 1.24.2 base, exposes ports 6330 for Raft and 6331 for Proto.Actor).

**Flags:** `--config` (default `/helios/config/config.hcl`)

**Flow:** Parse flags → read/validate `LeaderConfig` → branch:

- **Ephemeral bootstrap mode** (`ManifestPath` set): `NewLeader` creates a minimal leader (compute controller only, no consul/raft/actor). Calls `Bootstrap(ctx)` which creates all infrastructure, acquires a session-backed Consul bootstrap lease, and releases it before returning. The process exits immediately — no signal wait.
- **Normal mode** (`ManifestPath` empty): Derive Raft settings (bind, dir, node ID with defaults from config) → construct `LeaderService` (wires CoreService + Raft + Consul + Actor system) → `WaitAndOrganize` (polls bootstrap lock, CAS for Raft bootstrap coordination) → `SpinUp` → block on signal → `SpinDown`

---

## Worker Binary (`cmd/worker/worker.go`)

Loads worker configuration, initializes Consul and the Proto.Actor cluster, starts the build/health worker service, and waits for shutdown. Coverage is currently limited to configuration parsing.

---

## Known Issues

- TUI is entirely mock-driven, no integration with `pkg/` types
- The API image was removed because no API server exists; `pkg/api/proto` only defines message types, not an API service.
