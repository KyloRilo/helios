# Development Guide

Technical reference for building, testing, and CI workflows.

---

## Build Commands

```bash
# Verify formatting and module metadata, build, then run unit tests
make

# Verify formatting and module metadata, then build
make build

# Verify formatting only (non-mutating)
make fmt-check

# Verify go.mod/go.sum tidy state (non-mutating)
make tidy-check

# Run both hygiene checks
make check

# Build CLI binary to bin/helios/helios (rebuilds when sources change)
make cli

# Validate Makefile prerequisites without building or running tests
make test-makefile

# Run TUI (sets HELIOS_CONFIG_FILE, builds, then runs cmd/ui/)
make ui

# Regenerate gRPC protobuf code (mutates generated files)
make gen-proto
```

`fmt-check` and `tidy-check` are **verify-only**: they fail when `gofmt` or
`go mod tidy` would change files, and never rewrite the working tree. `build`
depends on both checks, so `make`, `make unit`, `make race`, and the
integration targets all inherit the same prerequisites. `test-makefile` uses
`make -n` to verify target ordering and confirms hygiene checks do not alter
`go.mod` or `go.sum`. `gen-proto` is the only Make target that intentionally
mutates generated source; keep it out of read-only CI paths.

Parallel `make -j` is safe for independent targets that do not share output
artifacts, such as `fmt-check` and `tidy-check`. Serialize targets that write
the same artifact (`cli` writes `bin/helios/helios`) or share Docker resources
(`integration`).

## Test Commands

```bash
# Unit tests (no Docker required); also runs build and hygiene checks
make unit

# Unit tests with the race detector; also runs build and hygiene checks
make race

# Compile Docker integration tests without running them
make integration-compile

# Run a single test
go test -v -run TestCreateNodeSuccess ./pkg/controller/compute/

# Run Docker integration tests (requires Docker, 10min timeout)
make integration

# Run real-Consul fault tests and Docker-only helper lifecycle tests
make consul-integration

# Run the production-default leader metrics smoke test (requires Docker)
make metrics-smoke

# Equivalent to `make unit`, bypassing Make prerequisites
go test ./pkg/... ./cmd/...
```

Ordinary tests must not open host TCP listeners. They exercise telemetry through
`TelemetryConfig.Listen`, including injected bind failures and the production
`:2222` default, without calling `net.Listen`, `http.ListenAndServe`, or
`httptest.NewServer`/`httptest.NewTLSServer`/`httptest.NewUnstartedServer`. The
repo-scoped audit in `pkg/service/leader/ordinary_test_listener_audit_test.go`
rejects those listener calls outside `test/integration`, with narrow allowlist
entries for the production telemetry listener and the integration-only Consul
fault proxy. HTTP-backed tests route clients through the in-memory
`internal/testutil/httpfake` transport instead of `httptest.Server`. Container-scoped
tests that need real networking stay under `test/integration` and run through
the Docker-enabled targets.

## Composition-root failure tests

CLI and leader startup depend on `provider.RegistryFactory` rather than calling `NewDefaultRegistry` directly. Tests replace the factory to prove that provider initialization failure is wrapped with the `provider registry initialization` phase and prevents `CoreService`/`LeaderService` construction in both leader modes. A subprocess test also verifies that `helios up` exits non-zero on registry failure. Provider initialization errors preserve `Unwrap` for `errors.Is`/`errors.As`. Before text reaches the CLI or logs, the display string replaces values for common secret keys (including `secret`, `token`, `password`, `passwd`, `api_key`, `apikey`, `access_key`, `access_key_id`, `session_token`, `secret_access_key`, `client_secret`, and provider-prefixed variants such as `aws_secret_access_key`/`gcp_api_key`) in `key=value`, `key: value`, and quoted JSON key/value forms with `[REDACTED]` (quoted values are supported), and replaces AWS `AKIA...`/`ASIA...` access-key IDs with `[REDACTED]`. This is a best-effort filter, not a guarantee against arbitrary secret formats.

## Testing Patterns

Tests use Go's standard `testing` package — no testify or assertion libraries.

### Compute Controller Tests

Stub implementations use an embedding chain pattern:

1. `TestCompCtrl` — base stub implementing all `CtrlShim` methods as no-ops
2. Test-specific stubs embed `TestCompCtrl` and override individual methods
3. `CreatePasses` → `StartPasses` → `StopPasses` chain builds up passing lifecycle
4. `*Failed` variants return errors for the target method
5. `newTestCtrl()` helper calls `NewComputeController` with the stub arg

Tests drive through lifecycle stages (create → start → stop → remove) verifying node status at each step. Invalid-status tests verify rejections.

See `pkg/controller/compute/compute_test.go` for the full pattern.

### Provider Tests

`pkg/provider/docker/provider_test.go` uses a fake legacy compute controller for adapter translation and lifecycle tests. A real Docker lifecycle test is opt-in so the default unit suite does not require a daemon:

```bash
HELIOS_DOCKER_TESTS=1 go test ./pkg/provider/docker -run TestProviderDockerLifecycle -count=1
```

### Service Tests

Similar approach — define small named stub types that embed `CompStub` (which itself embeds `ComputeController` interface) and override individual methods. Tests verify lifecycle success paths and error propagation.

**Health monitor tests** use two stubs: `unhealthyStub` (extends `LifecycleStub` with a `restarted` map to track recreations) and `healthQuerierStub` (implements `HealthQuerier`, returns `"critical"` for names in its `unhealthy` map). The pattern: create a cluster, set all nodes to `Up` with `restart = "always"`, reset the `restarted` map (to ignore initial creation), wire the querier stub, then call `hm.check()` directly (not `Start`) for deterministic testing without timers. A separate test verifies the Docker-inspect fallback when no `HealthQuerier` is set.

See `pkg/service/core/core_test.go`.

### Model Tests

Standard table-driven tests for config parsing, node construction, graph operations, eval engine, and plan diffing. No stubs needed — pure domain logic.

## CI

GitHub Actions (`.github/workflows/ci.yml`):

- **Triggers:** push/PR to `master` and manual `workflow_dispatch`
- **Environment:** Go version from `go.mod` (`1.26.0`), installed through the repository-local `.github/actions/setup-go` composite action with module/build caching enabled.
- **Jobs:** `build` → `make build` (hygiene checks + `go build ./...`); `unit` → `go test ./pkg/... ./cmd/...`; `race` → `go test -race ./pkg/... ./cmd/...`; `integration-compile` → compile-only for `./test/integration/...`
- **Docker integration:** the separate `.github/workflows/docker-integration.yml` runs on a cron schedule (`0 6 * * *`, 06:00 UTC daily) against the default branch and on manual `workflow_dispatch`. Its `docker-integration` job runs `make integration`; its `consul-integration` job runs `make consul-integration` and then `make metrics-smoke`, covering real-Consul fault tests, Docker-only helper lifecycle tests, and the production-default leader metrics scrape. These jobs do not repeat the build/unit/race jobs, do not run on pull requests, and have a 15-minute timeout. To rerun a failed integration pass, open the Docker integration workflow in GitHub Actions and choose **Run workflow**, or use `gh workflow run "Docker integration" --ref master`.
- **Go toolchain updates:** change `go.mod`; the composite action uses `go-version-file`, so all CI jobs follow without editing each workflow.
- **Not in CI:** proto generation, linting

### Backlog Issue Synchronization

`.github/workflows/backlog-issues.yml` synchronizes reviewed story batches from `docs/backlog/` into GitHub issues after they merge to `master`. It runs on `docs/backlog/**` changes and supports manual `workflow_dispatch` recovery when dispatched against `master`. Each run reconciles all batches so a newer queued push cannot cause an earlier batch to be skipped.

The parser and synchronizer live in `scripts/backlog/sync_issues.py`:

```bash
# Parse and display stories without contacting GitHub
python3 scripts/backlog/sync_issues.py --list

# Preview issue creation
python3 scripts/backlog/sync_issues.py --all --dry-run

# Synchronize all batches (uses the current gh authentication)
python3 scripts/backlog/sync_issues.py --all

# Synchronize only one batch
python3 scripts/backlog/sync_issues.py docs/backlog/2026-12-13-execution-foundations.md
```

New issues are assigned to `KyloRilo` by default and receive a native issue type plus `story`, type, priority, and phase labels. Review routing is `Bug` → triage, `Feature` → architecture/feature acceptance, and `Task` → implementation. Set `BACKLOG_ASSIGNEE` to override the default owner. Existing story IDs are matched against issue titles and `helios-story-id` markers so reruns do not create duplicates. Each batch filename maps to a milestone; reruns also assign pre-existing story issues to it. GitHub Issues own completion state: issue close/reopen events are not mirrored back into the batch. Story indexes must contain exactly one row per story heading, and dependencies must be explicit comma-separated `HELIOS-###` IDs (or `—`); the parser rejects ranges, unknown IDs, and cycles.

`sync_pr_milestone.py` and `.github/workflows/pr-milestones.yml` assign pull requests to the milestone of their `Closes #<issue>` story. PRs linked to issues from multiple milestones must be split or explicitly assigned. The PR workflow checks out the base branch's trusted helper script, so PR-controlled code is not executed with a write token.

Reruns reconcile generated issue titles and bodies from the reviewed batch without changing issue open/closed state. Legacy story issues are adopted when their canonical title and legacy backlog body shape match, preserving state while refreshing the marker, scope, and acceptance criteria. Other issues without the expected marker are not rewritten; manual assignees and unrelated labels are preserved, while managed priority/phase/type labels and stale `completed` labels are reconciled. Completion is tracked only through GitHub issue state; do not add a parallel status field to the backlog batch.

Before merging a backlog batch, manually cross-reference it with `docs/backlog/`, open and closed GitHub issues, existing implementation, and architecture docs. The review contract for future Helios review-app automation is documented in `docs/backlog/README.md`.

## Config Loading

- `HELIOS_CONFIG_FILE` env var overrides the default config path for the CLI and TUI
- Leader binary uses `--config` flag (default `/helios/config/config.hcl`)
- Leader HCL supports optional `desired_state_retention = N` (1–100). Omitted or explicit zero selects the default of 10; negative and over-100 values fail validation. The policy is applied after every successful desired-state write. Canonical storage/protection semantics are in [Consul KV State Store](clustering.md#consul-kv-state-store).
- Config files live in `bin/helios/` (e.g., `local.cluster.hcl`, `local-dev.cluster.hcl`, `integration.cluster.hcl`)

## Integration Testing with the CLI

The `integration.cluster.hcl` manifest defines a minimal image-only cluster (redis, consul, nginx) for testing the full compute graph lifecycle against Docker without needing local Dockerfiles:

```bash
# Full lifecycle: pull images, create containers in topological order, start them
go run ./cmd/cli/ up bin/helios/integration.cluster.hcl

# Verify containers are running
docker ps

# Teardown: stop and remove all containers
go run ./cmd/cli/ down bin/helios/integration.cluster.hcl
```

This tests that the dependency graph correctly orders operations (level 0: redis + consul, level 1: api) and that the Docker shim can pull, create, start, stop, and remove containers.

## Local-Dev Cluster Integration Test

`test/integration/local_dev_cluster_test.go` (`TestLocalDevClusterLifecycle`) performs a full end-to-end test of the local-dev cluster bootstrap:

1. Builds the CLI binary, removes stale local-dev containers (including the short-lived `helios-bootstrap` container), and removes local `.helios` state from the project root, manifest, and integration-test working directories so repeated runs cannot reuse durable operations
2. Runs the bootstrap manifest with `host_dir` and `cluster_manifest` pointing at the local-dev fixture. Synthetic test-only Vault/Consul tokens live in `test/integration/testdata/*.env` and are attached with `env_file`; do not replace them with real credentials or inline sensitive literals
3. Waits up to 5 minutes for all 10 containers to come up (vault, otel, 3 consul, 3 leaders, 2 workers)
4. Runs post-startup validators:
   - **AllContainersRunning** — all 10 containers in `running` state
   - **ConsulHasLeader** — consul cluster has an elected leader
   - **ConsulServicesRegistered** — the `helios` leader service is registered in the consul catalog
   - **VaultHealthy** — vault responds 200 on health endpoint
   - **BootstrapLeaderAlive** — helios-1 is running without excessive restarts
   - **StateFileExists** — cluster state exists in file or consul KV
5. Runs `helios down` and verifies all containers, including the exited bootstrap container, are removed

The `env_file` paths resolve relative to the invoking project root and must remain mounted at `/helios/project` inside the bootstrap leader; running the manifest from an unrelated working directory requires equivalent path remapping.

`TestDockerfilesBuildFromRepositoryContext` builds both `bin/docker/leader.Dockerfile` and `bin/docker/worker.Dockerfile` from the repository root. The Dockerfiles copy `internal/` into the build context because package tests under `pkg/` import `internal/testutil/httpfake`; without it, `go mod tidy` treats the local module path as an external dependency and the image build fails. Keeping the copy in both images makes the regression surface before the longer lifecycle and metrics-smoke tests.

Skipped in `-short` mode. Requires Docker daemon access. Run via `make integration`.
