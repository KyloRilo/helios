# Compute Controller

Backend abstraction for container lifecycle management (`pkg/controller/compute/`).

---

## Architecture

The compute layer uses a two-tier interface pattern. `CtrlShim` (unexported) is the contract that backend implementations satisfy — it has eleven methods: `createNetwork`, `removeNetwork`, `connectNetwork`, `buildImage`, `createNode`, `startNode`, `listNodes`, `stopNode`, `removeNode`, `nodeStatus`, `waitForExit`. `ComputeController` (exported) is the public interface consumed by the service layer with the same operations plus `GetProvider()`, `BuildImage()`, and `WaitForExit()`.

`CompImpl` sits between them. It's the only type implementing `ComputeController`, and it wraps any `CtrlShim` to enforce node status transitions. Every mutating method follows the same flow: validate the node's current status against allowed statuses for that action → delegate to the shim → on success, transition the node to the next status; on failure, set `compute.Error`. See `compute.go` for the full interface definitions and `isValidStatus()` logic.

```
Service Layer → ComputeController → CompImpl (status guard) → CtrlShim → Docker/AWS/GCP
```

## Status Enforcement

Each action (Create, Start, Stop, Remove) defines which node statuses are valid entry points. For example, `Create` requires `Ready` or `Destroyed`; `Start` requires `Created` or `Down`. Invalid transitions return `errors.InvalidNodeStatus`. Any shim error sets the node to `Error`, which is currently a terminal state with no recovery path. See `getExpectedStatuses()` in `compute.go` for the full mapping.

## Factory

`NewComputeController(ctx, ControllerArgs)` selects a backend: test stub → AWS (if creds provided) → Docker (default). Returns `CompImpl{CtrlShim: ctrl}`.

## Backends

**Docker** (`docker.go`) — the only complete implementation. Handles image pull (with local-first fallback — checks if the image exists locally via `ImageInspect` before attempting a remote pull), build-from-context (tar archive), and container lifecycle via the Docker SDK (`github.com/docker/go-sdk`). Empty commands default to `sleep infinity`. Network management: `createNetwork` creates a user-defined bridge network via the SDK's `network.New()` (idempotent — returns nil on "already exists"); `removeNetwork` removes it; `connectNetwork` attaches an existing container to a network (used by the bootstrap leader to join the network it creates). `buildImage` builds a Docker image from a node's build context — if no image name is set on the node, it defaults to `helios:local` (a single shared image for all helios containers). Used by the worker for delegated builds. When a node has entries in `Networks`, `createNode` uses `container.WithNetworkName` (enabling DNS resolution between containers); otherwise falls back to the default bridge. Volume mounts use `container.WithHostConfigModifier` with absolute paths.

**Docker healthchecks:** When a node has a `Healthcheck` config, `createNode` calls `buildHealthConfig` to convert domain types into Docker's `HealthConfig` (using `CMD-SHELL` format). Fields: `Test` (shell command), `Interval`, `Timeout`, `StartPeriod` (parsed from Go duration strings), `Retries` (int). This is the Docker-container-level probe only — it covers the `test` check type from the HCL config. Other check types (HTTP, TCP, gRPC, UDP) are handled by Consul's agent at the service registration layer, not embedded in the container.

**Container config passthrough:** `createNode` wires the following Node fields directly into the Docker container configuration:
- `WorkingDir` → `Config.WorkingDir`
- `User` → `Config.User`
- `Labels` → `Config.Labels`
- `Expose` → merged into `Config.ExposedPorts` (alongside ports from `WithExposedPorts`)
- `Restart` → `HostConfig.RestartPolicy` (supports `always`, `unless-stopped`, `on-failure`, `no`; parsed by `parseRestartPolicy`)
- `Resources` → `HostConfig.Resources` — `CPULimit` maps to `NanoCPUs` (float parsed, multiplied by 1e9), `MemoryLimit`/`MemoryReservation` use `docker/go-units.RAMInBytes` (supports suffixes like `512m`, `1g`), `CPUReservation` maps to `CPUShares` (float multiplied by 1024)
- `EnvFile` → loaded by `loadEnvFile` (reads `KEY=VALUE` lines, skips comments and blanks), merged into container env via `WithEnv`

**Node status:** `nodeStatus` calls `ContainerInspect` and maps Docker container state to compute statuses: `running` → `Up` (but `unhealthy` → `Error`), `created` → `Created`, `exited`/`dead` → `Down`. Used as a fallback by the health monitor when no Consul `HealthQuerier` is available (e.g., local dev without Consul).

**Wait for exit:** `waitForExit` uses Docker's `ContainerWait` API with `WaitConditionNotRunning` to block until a container exits, returning the exit status code. Used by the CLI's `helios up` to wait for the ephemeral bootstrap leader to finish creating infrastructure.

**AWS** (`aws.go`) — stub only. `AwsCtrl` exists with an `AwsCreds` struct. Network methods are no-op stubs. Other shim methods are unimplemented — will panic at runtime if selected.

**GCP** (`gcp.go`) — empty file, package declaration only.

## Test Patterns

Tests use an embedding chain of stub types rooted in `TestCompCtrl` (all no-ops). Specific stubs like `CreatePasses`, `StartPasses`, `StopFailed` override individual methods to return success or error. This lets tests drive nodes through lifecycle stages and verify status transitions at each step. See `compute_test.go`.

## Known Issues

- `provider` field never set in factory — `GetProvider()` always returns `""`
- `AwsCtrl` embeds `CompImpl` instead of implementing `CtrlShim` — runtime panic
- GCP implementation empty
- Unreachable switch case in Docker `createNode` (`docker.go:159`)
- `isECR`/`isDockerHub` helpers unused in production code
- `platform`/`authToken` fields on `DockerCtrl` never populated
- No recovery path from `Error` status at the `CompImpl` level (health monitor handles recovery externally by recreating nodes)
