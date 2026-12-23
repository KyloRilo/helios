# HELIOS-313 Implementation-Ready TDD Plan

**Status:** Proposed for review; no implementation authorized
**Owner:** KyloRilo
**Story:** [HELIOS-313: Keep test execution listener-free and containerized](2026-12-23-test-process-isolation.md)
**Pull request:** #155 (draft)
**Branch:** `backlog/test-process-isolation`
**Base ref:** `origin/master` at `fd70143a0bf1d4cf189626fc50ab867b8581fca8`
**Implementation branch:** create a separate branch only after owner authorization; do not implement on the backlog-proposal branch.

## Done means

- Every current and future non-stub leader test construction uses a test-only no-listener/telemetry path; both current non-stub leak sites are covered, and all existing stub constructions remain inert.
- Repeated unchanged plan/apply/reconcile tests prove zero duplicate provider mutations, operation records, and process/listener starts without constructing a non-stub leader.
- The Consul crash helper is a dedicated `cmd/consul-test-helper` binary in a dedicated image, started and killed through Docker, with an in-network Consul address, bounded readiness, exact cleanup, and no test-binary helper dispatch.
- `TestMain` and `TestHelperProcessBootstrapLock` are removed from `test/integration/bootstrap_consul_fault_test.go`.
- Helper session renewal is preserved while the container is alive, the crash kill stops renewal, and session invalidation plus lock handoff are verified through the existing timing bounds.
- Production metrics remain enabled by default and a real containerized leader with defaults is scraped successfully on `:2222`. The smoke test is metrics-only, inherits the entrypoint token, and verifies exact metrics network/image cleanup or a documented labelled retention policy.
- Ordinary local unit/race tests are listener-free and require no elevation, firewall/security exception, or OS permission change on Windows, macOS, and Linux. Docker-backed integration suites are container-only; all evidence is recorded on the implementing issue.
- `make ui`, the short-lived CLI self-exec test, and the benign core `TestMain` remain explicitly allowed.

Only the backlog story and this plan are committed in the planning PR. All non-doc files listed below are future implementation files and must not be modified until the owner authorizes implementation.

## Context Brief

### Verified current state

- `pkg/service/leader/leader.go:1022-1133` defines `NewLeader`. Normal non-stub behavior is selected by `normalLeader := !args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""` at line 1042. The normal path reaches `actor.NewActorSysController` at lines 1118-1125; bootstrap production path calls it again at line 1337.
- `pkg/controller/actor/actor.go:121-145` defines `NewActorSysController`. Lines 130-133 default `MetricsPort` to 2222, and line 140 calls `initOtel`.
- `pkg/controller/actor/otel.go:34-80` defines `initOtel`. Lines 71-80 create the Prometheus handler and run `http.ListenAndServe(fmt.Sprintf(":%d", port), mux)` in a goroutine; the error is discarded.
- `pkg/service/leader/review_regression_test.go:95-107`, `TestNormalLeaderInitializesRegistryStoresAndReadiness`, is non-stub with empty `Conf.ManifestPath` and reaches the listener.
- `pkg/service/leader/operation_history_test.go:25-41`, `newDurableHistoryLeader`, is the second non-stub normal-leader leak. Supplied stores avoid real Consul state but do not return before actor construction.
- Inert stub sites are `pkg/service/leader/leader_test.go:22-27` (`stubLeader`), `leader_test.go:121-125`, `leader_test.go:135`, `leader_test.go:305-311`, `pkg/service/leader/hydration_test.go:97-106`, and `pkg/service/leader/plan_apply_test.go:77-83`. All set `Stub: true`; they must not be mislabeled as non-stub.
- Production construction paths are `pkg/service/leader/leader.go:1118` and `:1337`, `pkg/controller/actor/actor.go:140`, `cmd/leader/leader.go:124`, and `cmd/worker/worker.go:48`. The audit table covers every test-file construction under `pkg/service/leader`; it does not claim there are no production callers.
- `internal/testutil/consul/helper.go:20-24` defines the `HelperProcess{Cluster, Session, PID}` handshake; `RunHelperProcess` at lines 26-45 acquires the lock and blocks; `StartHelperProcess` at lines 47-81 returns `*exec.Cmd`, re-executes `os.Args[0]`, and exposes `cmd.Process.Kill`/`Wait` semantics.
- `test/integration/bootstrap_consul_fault_test.go:22-27` currently makes `TestMain` dispatch the helper whenever `HELIOS_CONSUL_HELPER=1`, regardless of `-run`. `TestHelperProcessBootstrapLock` is at lines 29-34. Both must be removed; no helper branch may remain.
- `TestBootstrapConsulCrashExpiryAndLockDelayRecovery` is at lines 376-419 and `TestBootstrapConsulWaiterRecoversAfterExpiry` at lines 496-520. They must keep their timing assertions: session gone within 45 seconds, lock delay with 250ms tolerance, replacement within 45 seconds, waiter recovery within 45 seconds.
- `internal/testutil/consul/docker.go:17` defines `LabelKey = "helios-consul-fault"`; `TestCluster` is at lines 42-50; `StartCluster` at lines 52-131 creates the network, attaches nodes, assigns `consul-server-N` aliases, and builds `Addrs` from host-mapped ports via `hostPort` at lines 117-144. A container helper cannot use those host-mapped `Addrs`.
- `internal/testutil/consul/docker.go:263-280` cleans run containers/network; `CleanupLabelled` at lines 315-343 removes only resources carrying the exact run label.
- `cmd/cli/main_test.go:184-220` is the allowed short-lived CLI self-exec test; line 203 uses `exec.Command(os.Args[0], ...)`, line 204 sets `HELIOS_CLI_HELPER=1`, and `CombinedOutput` waits for the bounded child. `pkg/service/core/core_test.go:142-146` is the allowed benign `TestMain` (`flag.Parse`, `m.Run`, `os.Exit`).
- `Makefile:25-29` has unit/race commands with `./pkg/... ./cmd/...`; `Makefile:31-41` has integration compile and Docker integration targets; `Makefile:65-67` has the local interactive `make ui`. `.github/workflows/docker-integration.yml` runs `make consul-integration` in the Docker-enabled Ubuntu `consul-integration` job.

### Target state

- Test telemetry is an explicit seam: non-stub unit tests select a no-op listener/metrics implementation and can assert that no listener starts. Production defaults are unchanged.
- The construction audit is enforceable by a package-local AST/static test or equivalent inventory that fails future non-stub additions without the seam, while separately documenting production callers.
- The no-duplicate regression uses inert stub/controller/fakes and records counts across three or more unchanged passes.
- The helper is `cmd/consul-test-helper`, built into `helios-consul-crash-helper:<runID>`, started on `TestCluster.Network`, reading an in-network Consul address, and exposing a Docker container handle/API. The integration test binary has no helper mode.
- Production metrics are proven by a containerized leader scrape on `:2222`, not by host unit tests.

### Non-negotiables

- No host listener, elevation, firewall/security exception, or OS permission change in ordinary local unit/race tests on Windows, macOS, or Linux. No host fallback for Docker-dependent helpers.
- No test may receive `*exec.Cmd` or `*os.Process` for the Consul helper, and no helper container may use host-mapped `TestCluster.Addrs`.
- Pre-fix reproductions run only in disposable CI/container jobs; local unit/race commands are post-fix only and require no OS permission changes on Windows, macOS, or Linux.
- Do not remove or reclassify the allowed short-lived CLI self-exec or benign core `TestMain`.
- Preserve HELIOS-222/HELIOS-231 ownership of reconciliation and Docker lifecycle product behavior.
- Preserve the `make ui` host-side interactive TUI exception.

### Do Not Touch during the planning PR

All non-doc files are out of bounds for this PR. In particular, do not modify Go source, Go tests, Dockerfiles, Makefile, workflows, `cmd/`, `internal/`, `pkg/`, or `test/` until implementation is separately authorized. The only files in this planning PR are this plan and `docs/backlog/2026-12-23-test-process-isolation.md`.

## Concrete seams and Go-shaped design

The shapes below are illustrative, not mandatory public API. Names may change during implementation if the behavior and test evidence remain equivalent.

### Telemetry/listener seam

```go
type MetricsMode string

const (
    MetricsDefault MetricsMode = ""
    MetricsNoop    MetricsMode = "noop"
)

type ListenerState struct {
    Started bool
    Addr    string
    Err     error
}

type TelemetryFactory interface {
    NewMeterProvider(ctx context.Context, cfg TelemetryConfig) (metric.MeterProvider, error)
    StartMetricsListener(ctx context.Context, cfg ListenerConfig) (ListenerState, error)
    Registry() prometheus.Gatherer // isolated per test when needed
}

type LeaderArgs struct {
    // existing fields...
    TelemetryFactory TelemetryFactory // nil means production defaults
    DisableMetricsListener bool       // explicit alternative if a flag is chosen
}

type actor.ClusterConfig struct {
    // existing fields...
    TelemetryFactory TelemetryFactory
    DisableMetricsListener bool
}
```

Required behavior:

- `nil`/zero test overrides retain production behavior: metrics enabled on `:2222`.
- A non-stub test supplies `MetricsNoop` or `DisableMetricsListener` and asserts `ListenerState.Started == false`.
- Unexpected listener start is an error/failure, and `ListenerState.Err` is surfaced instead of discarded.
- A pre-existing `:2222` bind is detected explicitly. Tests do not interpret `ListenAndServe` failure as proof of no listener.
- Prometheus registration uses an injected registry/gatherer or avoids global registration. No `t.Parallel()` is used around shared port/telemetry state.

### Construction audit guard

```go
func TestNonStubLeaderConstructionUsesListenerFreeTelemetry(t *testing.T) {
    // Package-local AST scan of pkg/service/leader test files.
    // For every NewLeader call without Stub:true, require either:
    // - telemetry/noop/disable-listener argument, or
    // - an explicitly registered exempt construction with an equivalent guard.
}
```

The audit reports test-file call sites separately from production callers and is updated only when the production/construction inventory changes. It must fail on a newly added non-stub call without the seam.

### No-duplicate harness

```go
type sideEffectCounts struct {
    ProviderCreates int
    ProviderUpdates int
    ProviderRemoves int
    OperationRecords int
    OperationSubmissions int
    ProcessStarts int
    ListenerStarts int
}

func TestUnchangedPlanApplyReconcileHasNoDuplicateSideEffects(t *testing.T) {
    // Build with newPlanTestLeader/newHydrationTestLeader Stub:true paths,
    // a recording infra.Provider, recording operation coordinator/store fakes,
    // and an inert/fake actor or direct CoreService/Reconciler harness.
    // Converge once, snapshot counts, run >=3 unchanged passes, compare.
}
```

Plan/apply/reconcile calls use the existing production logic via `LeaderService.PlanUpdate`, `LeaderService.ApplyPlan`, `CoreService.PlanUpdate`, `CoreService.ApplyPlan`, and `CoreService.Reconciler().Reconcile`, or a narrower inert controller that reaches the same code. The test does not call non-stub `NewLeader`.

### Container helper API

```go
type HelperConfig struct {
    RunID       string
    Cluster     string
    Network     string
    ConsulAddr  string // e.g. http://consul-server-1:8500
    Image       string // helios-consul-crash-helper:<RunID>
    ImageID     string
    Container   string // exact name
    Labels      map[string]string
    Timeout     time.Duration
}

type Helper struct {
    ID         string
    Name       string
    RunID      string
    ImageID    string
    Network    string
    ConsulAddr string
    Session    string
    PID        int
}

type HelperAPI interface {
    Build(ctx context.Context, cfg HelperBuildConfig) (HelperImage, error)
    Start(ctx context.Context, cfg HelperConfig) (*Helper, error)
    Ready(ctx context.Context, h *Helper, timeout time.Duration) (HelperProcess, error)
    Logs(ctx context.Context, h *Helper) ([]byte, error)
    Kill(ctx context.Context, h *Helper) error
    Wait(ctx context.Context, h *Helper) (int, error)
    Remove(ctx context.Context, h *Helper) error
}
```

No helper API returns `*exec.Cmd` or `*os.Process`. Tests use only the helper identity and the Docker-backed methods.

### Helper build config

```go
type HelperBuildConfig struct {
    ContextDir string // repository root
    Dockerfile string // dedicated Dockerfile or target
    Target     string // multi-stage helper target
    Command    string // ./cmd/consul-test-helper
    Tag        string // helios-consul-crash-helper:<RunID>
}
```

The helper command validates `HelperAddrEnv` and `HelperClusterEnv`; `HelperGate` is required only if the dedicated command still uses it. It calls the existing `RunHelperProcess` semantics, emits exactly one JSON handshake line, and blocks. The integration test binary has no TestMain/helper branch.

## File-level change map (future implementation only)

| Action | Path | Reason |
|---|---|---|
| Modify | `pkg/service/leader/leader.go` | Add/forward telemetry/listener factory or explicit no-listener option without changing production defaults. |
| Modify | `pkg/controller/actor/actor.go`, `pkg/controller/actor/otel.go` | Inject telemetry/listener factory, return listener start state/errors, support isolated registry/gatherer. |
| Modify | `pkg/service/leader/review_regression_test.go`, `pkg/service/leader/operation_history_test.go` | Cover both non-stub leak sites with listener-free construction. |
| Modify | `pkg/service/leader/leader_test.go`, `pkg/service/leader/hydration_test.go`, `pkg/service/leader/plan_apply_test.go` | Preserve inert stubs and add/extend no-duplicate harness using existing helpers. |
| Create | `pkg/service/leader/telemetry_isolation_test.go`, `pkg/service/leader/construction_audit_test.go`, `pkg/service/leader/no_duplicate_side_effects_test.go` (names may be adjusted) | Listener seam assertions, future-construction audit, repeated-pass side-effect regression. |
| Create | `cmd/consul-test-helper/main.go` | Dedicated helper binary validating env, invoking `RunHelperProcess` semantics, emitting handshake, blocking. |
| Modify | `internal/testutil/consul/helper.go` | Remove host `StartHelperProcess`; add Docker-backed helper build/start/ready/kill/wait/logs/remove API and env validation. |
| Modify | `internal/testutil/consul/docker.go` | Expose/record in-network Consul address, network membership helpers, exact label/ID cleanup support. |
| Modify | `test/integration/bootstrap_consul_fault_test.go` | Delete `TestMain` and `TestHelperProcessBootstrapLock`; migrate both named tests to container helper API; add helper contract tests. |
| Create | `internal/testutil/consul/helper_test.go` | Env validation, readiness parsing, cleanup, no-host-fallback contract tests. |
| Create | `cmd/consul-test-helper/main_test.go` | Missing/invalid env failure tests, no test-binary self-exec. |
| Create | `test/integration/Dockerfile.consul-test-helper` or a dedicated target in an existing Dockerfile | Multi-stage build of `cmd/consul-test-helper` from current source. |
| Modify | `.github/workflows/docker-integration.yml`, `Makefile` | Ensure helper image build/run and production metrics scrape run in Docker-enabled Ubuntu jobs; retain unit/race package parity. |
| Modify/Create | containerized leader metrics smoke test under `test/integration/...` | Start leader container with production defaults and scrape `:2222`; no host leader daemon. |
| Modify | `cmd/cli/main_test.go`, `pkg/service/core/core_test.go` | No functional change expected; document/allow existing short-lived self-exec and benign TestMain, adjust only if references need clarity. |
| Modify | docs/backlog and issue evidence | Record red/green output, audit, commands, CI/artifacts, listener/permission observations, cleanup results. |

## Container helper design details

### Build and image identity

- Build context: repository root so the helper command and internal package resolve from the exact source under test.
- Dockerfile/target: dedicated multi-stage target, e.g. `test/integration/Dockerfile.consul-test-helper` target `consul-test-helper`; builder compiles `./cmd/consul-test-helper`, runtime contains only that binary and required CA/timezone data.
- Image tag: `helios-consul-crash-helper:<runID>` (or equivalent documented tag). Record image ID/digest from `docker build`/`image inspect` in logs and issue evidence.
- Entrypoint: `/usr/local/bin/consul-test-helper` (or documented path), no test binary and no shell re-exec requirement.
- Build inputs/mounts: source copied at build time; no host test binary bind mount by default. Any future mount requires explicit justification and remains container-only.
- Retention: default remove per-run image during test cleanup after exact container removal, or document a labelled cache policy with pruning. Record which policy is used and assert it.

### Runtime contract

```bash
docker run -d \
  --name "helios-consul-helper-<runID>" \
  --network "<TestCluster.Network>" \
  --label "helios-consul-fault=<RunID>" \
  -e HELIOS_CONSUL_HELPER_ADDR="http://consul-server-1:8500" \
  -e HELIOS_CONSUL_HELPER_CLUSTER="<lockCluster>" \
  "helios-consul-crash-helper:<runID>"
```

`HelperGate=1` is added only if the dedicated command still reads it. Missing/invalid required env exits non-zero before work. The parent test never sets `HelperGate` and never starts a host helper.

### Readiness and kill ordering

1. Build or select image; record tag/ID/digest.
2. Create/start container with exact name/labels/network/env; record exact container ID from create/run.
3. Inspect container: label `consul.LabelKey=RunID`, network membership exactly `TestCluster.Network`.
4. Poll `docker logs <id>` until one valid JSON `HelperProcess{Cluster,Session,PID}` line appears, with the existing 15-second bound. Require non-empty Session. Early exit, malformed output, or timeout => attach full logs and `ENV_SETUP_FAILURE`.
5. Preserve the logical kill point in each test: after handshake for crash recovery, before waiting for release in waiter recovery. Use `docker kill`/`stop`/`rm -f` or Docker API, then `docker wait` and optionally `inspect` exit code; capture logs before and after.
6. Cleanup order: capture logs; kill/wait/remove exact helper ID on success/failure/timeout; verify exact ID is absent with inspect; verify no run-labelled helper containers remain; then existing cluster cleanup removes the run network and Consul nodes. Any failure is `ENV_SETUP_FAILURE` with logs.

### Session renewal and crash lifecycle

`pkg/controller/consul/bootstrap_lock.go:136-143` creates the session with `BootstrapLockSessionTTL = 15s`, `SessionBehaviorRelease`, and `BootstrapLockSessionLockDelay = 1s`. `bootstrap_lock.go:151-185` starts `maintainSession`; `maintainSession` at lines 210-243 renews every TTL/2 (7.5s) until the process/lease stops, then the goroutine destroys the session. `AcquireBootstrapLock` returns a lease whose `Lost()` combines lock loss and session loss at lines 432-437; `Release` at lines 495-506 unlocks and stops renewal. Therefore `RunHelperProcess` keeps the session alive only while its process is alive. The helper container is intentionally long-lived until the test kills it; it must not exit after the handshake and must not call graceful `Release` on the crash path.

Required lifecycle contract tests:

- `TestConsulTestHelperRequiresConfig`: missing/invalid `HelperAddrEnv`, `HelperClusterEnv`, and any retained gate fail before acquiring a lock. Assert no lock/session is created.
- `TestConsulTestHelperRenewsSessionBeforeKill`: start the dedicated helper container, record the session from the JSON handshake, and prove that same session remains alive beyond at least one renewal interval (or the full 15-second TTL) before the kill. A stale/terminated session before the kill is `ENV_SETUP_FAILURE` unless the test deliberately injected renewal failure.
- `TestConsulTestHelperKillInvalidatesSession`: hard-kill the exact helper container, observe exit with `docker wait`/`inspect`, then assert the session recorded from the handshake becomes nil/invalidated within 45s. This must be a hard kill, not a graceful release, so session TTL and lock-delay behavior matches the old host process kill.
- `TestBootstrapConsulCrashExpiryAndLockDelayRecovery` and `TestBootstrapConsulWaiterRecoversAfterExpiry`: migrate to the Docker helper and preserve their existing assertions: session gone within 45s, lock-delay with 250ms tolerance, replacement acquisition within 45s, waiter recovery within 45s. Record the handshake session ID for session checks.
- `TestHelperContainerIdentityAndCleanup`: assert exact container ID/name, `consul.LabelKey=RunID`, and exactly `TestCluster.Network` membership; verify exact-ID removal and run-labelled resource emptiness on success, failure, startup timeout, and kill.
- `TestIntegrationPackageHasNoHelperTestMain`: source or compile-level assertion that `TestMain` and `TestHelperProcessBootstrapLock` are absent from the integration package and no test-binary helper dispatch remains.

### Failure classification

- `ENV_SETUP_FAILURE`: Docker unavailable, image build/pull failure, network/address setup, helper start, readiness, early exit, logs, kill/wait, cleanup, or residual-resource verification. Attach helper/container logs and image/network identity.
- `PRODUCT_FAILURE`: session disappearance before the intended kill, renewal failure, lock-delay boundary, replacement acquisition, stale-owner fencing, waiter recovery, or other production lock/session assertion failures. Keep the existing timing windows and diagnostics.

## Inert no-duplicate TDD design

Use `newPlanTestLeader` (`plan_apply_test.go:77`, `Stub:true`) and `newHydrationTestLeader` (`hydration_test.go:97`, `Stub:true`) or a direct `NewCoreService` harness. Register a recording `infra.Provider`, an operation coordinator/store fake, and a process/listener start observer. Converge once, record baseline counts, then run at least three unchanged passes:

```text
for pass := 1; pass <= 3; pass++ {
    plan := leader.PlanUpdate(desired)
    require plan.HasChanges() == false
    leader.ApplyPlan(ctx, plan, desired)
    result := leader.core.Reconciler().Reconcile(ctx, desired, leader.core.ResourceState())
    require result has no mutating actions
}
require provider create/update/remove deltas == 0
require operation record/submission deltas == 0
require process/listener start deltas == 0
```

The red step may first introduce missing counter hooks or demonstrate duplicate behavior in disposable CI/container. If a real product defect is found, record it against HELIOS-222/231 as appropriate rather than broadening the implementation story.

## Ordered TDD steps

Each step is intended to be one reviewable PR-sized increment within the single authorized implementation story. A later step must not begin until its dependencies are green.

### Step 1 — Red characterization and construction audit

- **Owner:** implementing worker
- **Done means:** disposable CI/container evidence shows both non-stub sites start a listener; audit classifies all test/production call sites and fails future non-stub additions without the seam.
- **Depends on:** none
- **Branch/base:** implementation branch from `origin/master` `fd70143a0bf1d4cf189626fc50ab867b8581fca8`
- **Default model / strongest model:** current model / strongest available reasoning model for concurrency and test-isolation edge cases
- **Context brief:** `NewLeader` normal path, `newDurableHistoryLeader`, all stub sites, `initOtel`; pre-fix host runs are prohibited.
- **Tasks:** add package-local construction audit test; add listener observer harness; capture red output for both non-stub sites; classify stubs as inert; include production caller inventory.
- **Commands/environment:** focused `go test ./pkg/service/leader` only inside a disposable Docker/CI job for red evidence; post-fix command may run in ordinary CI.
- **Exit criteria:** red evidence identifies both leaks; audit passes only after both are given the seam; no non-stub site is incorrectly labeled.

### Step 2 — Green telemetry/listener seam

- **Owner:** implementing worker
- **Done means:** all non-stub test constructions are listener-free and production defaults remain unchanged.
- **Depends on:** Step 1
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for OTel/Prometheus lifecycle
- **Context brief:** `LeaderArgs`, `CoreArgs`, actor `ClusterConfig`, `NewActorSysController`, `initOtel`, `LeaderService` construction; registry isolation and bind error handling.
- **Tasks:** add factory/flag and listener state; wire through leader and actor; update both non-stub tests; add isolated registry tests; test pre-existing bind; remove/avoid `t.Parallel` for shared state.
- **Commands/environment:** `go test ./pkg/service/leader ./pkg/controller/actor` post-fix; `go test -race ./pkg/service/leader ./pkg/controller/actor`; ordinary CI only after no host listener is possible.
- **Exit criteria:** both non-stub tests prove no listener starts; no unexpected bind; production config still defaults to `:2222`.

### Step 3 — Inert no-duplicate regression

- **Owner:** implementing worker
- **Done means:** repeated unchanged plan/apply/reconcile has zero side-effect deltas across at least three passes.
- **Depends on:** Step 2 for listener observer; otherwise independent
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for operation-state semantics
- **Context brief:** `newPlanTestLeader`, `newHydrationTestLeader`, recording provider, operation coordinator/store fakes, `CoreService.PlanUpdate`, `ApplyPlan`, `Reconciler().Reconcile`.
- **Tasks:** build counter harness; converge once; snapshot counts; run >=3 unchanged passes; assert provider/operation/process/listener deltas zero; keep non-stub leader out of this test.
- **Commands/environment:** focused `go test ./pkg/service/leader -run TestUnchangedPlanApplyReconcileHasNoDuplicateSideEffects -count=10` post-fix.
- **Exit criteria:** test fails if any duplicate mutation/operation/process/listener start occurs; no non-stub leader constructor is used.

### Step 4 — Dedicated helper command and image

- **Owner:** implementing worker
- **Done means:** dedicated helper image builds from current source and helper main validates env/emits handshake without test-binary re-exec.
- **Depends on:** none for build scaffolding; integrated with Step 5
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for Docker build and process lifecycle
- **Context brief:** `RunHelperProcess`, helper env constants, `HelperProcess` JSON, repository module/build layout, multi-stage Dockerfile conventions.
- **Tasks:** create `cmd/consul-test-helper/main.go`; extract/reuse lock semantics; add env validation tests; add dedicated Dockerfile/target; tag/log image identity; document retention.
- **Commands/environment:** `go test ./cmd/consul-test-helper ./internal/testutil/consul` for unit-level validation post-fix; `docker build --target ... .` only in Docker-enabled CI/container.
- **Exit criteria:** missing env exits non-zero; helper image builds; no test binary or TestMain helper exists in image contract.

### Step 5 — Container helper API and caller migration

- **Owner:** implementing worker
- **Done means:** both named integration tests use Docker-only helper lifecycle with exact cleanup and preserved timing; TestMain and helper test are removed.
- **Depends on:** Steps 4, 2
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for failure-path cleanup
- **Context brief:** `TestCluster`, network aliases, host-mapped `Addrs`, `LabelKey`, existing cleanup, both named tests, `leader.WaitForBootstrapRelease`.
- **Tasks:** replace host `StartHelperProcess` with container API; implement start/ready/logs/kill/wait/remove; use `http://consul-server-1:8500`; remove TestMain/TestHelperProcessBootstrapLock; add helper contract tests; update both named tests.
- **Commands/environment:** focused `HELIOS_CONSUL_FAULT_TESTS=1 go test ... -run ...` only in Docker-enabled Ubuntu workflow or disposable container CI.
- **Exit criteria:** no `*exec.Cmd`/`*os.Process`; readiness/logs/cleanup failures attach logs and fail closed; exact helper ID gone and no run-labelled resources remain; timing assertions unchanged.

### Step 6 — Production metrics smoke coverage

- **Owner:** implementing worker
- **Done means:** a real leader built through the production image path starts with production defaults and serves a successful scrape on `:2222`.
- **Depends on:** Step 2
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for Docker networking and minimal leader boot dependencies
- **Context brief:** `bin/docker/leader.Dockerfile` builds `cmd/leader/leader.go` with `cmd/leader`; `cmd/leader/leader.go:115-134` (`newLeaderService`) calls `leader.NewLeader`; `cmd/leader/leader.go:54-103` runs normal mode, `WaitAndOrganize`, `Hydrate`, `SpinUp`, and blocks, while `NewLeader` starts metrics before those calls. `pkg/controller/actor/actor.go:130-140` sets the default metrics port. `bin/docker/leader-entrypoint.sh` starts a local Consul client agent only when `CONSUL_RETRY_JOIN` is non-empty, writes the ACL config, then exports `CONSUL_HTTP_ADDR=127.0.0.1:8500` at line 43 and `CONSUL_HTTP_TOKEN="$CONSUL_MGMT_TOKEN"` at line 44 immediately before `exec ./leader`; the leader inherits that management token. The smoke test must use the unmodified production entrypoint with a non-empty retry-join and unset `VAULT_ADDR`, must not set/override `CONSUL_HTTP_TOKEN`, and must not require a separate leader token env.
- **Tasks:** add `TestContainerizedLeaderServesMetricsWithProductionDefaults` using the concrete topology below; start the unmodified production entrypoint with non-empty `CONSUL_RETRY_JOIN` and unset `VAULT_ADDR`, with no test no-listener override and no `CONSUL_HTTP_TOKEN` override; assert metrics enabled on `:2222`; scrape through the temporary curl container; assert HTTP 200 and non-empty Prometheus content including the OTel `target_info` resource identifying the leader service; capture leader, local-agent, Consul, and curl logs with token values redacted; clean exact test containers/network/images.
- **Commands/environment:** `go test -v -count=1 -timeout 300s ./test/integration/... -run '^TestContainerizedLeaderServesMetricsWithProductionDefaults$'` only in Docker-enabled CI.
- **Exit criteria:** the production image, not a test fake, starts leader metrics on container `:2222`; the scrape succeeds through the documented network/endpoint and contains the expected service metric identity; the test would fail if the seam globally suppressed production metrics; no host leader/daemon starts. This is a metrics-only test: it must not require `leader.Ready()`, successful `Hydrate`, complete Raft leadership, or seeded state, and a live but unhydrated leader is acceptable. Exact metrics network/image cleanup or an explicit labelled retention policy must be verified.

#### Production metrics smoke topology

Do not reuse the local-dev fixture implicitly, and do not bypass the production entrypoint by injecting an external `CONSUL_HTTP_ADDR` or overriding `CONSUL_HTTP_TOKEN`: `bin/docker/leader-entrypoint.sh:43-44` exports `CONSUL_HTTP_ADDR=127.0.0.1:8500` and `CONSUL_HTTP_TOKEN="$CONSUL_MGMT_TOKEN"` immediately before `exec ./leader` at line 57. The leader inherits the management token from the entrypoint; no separate leader token env is needed. With `CONSUL_RETRY_JOIN` empty it starts no local agent, so a bare dev-Consul sidecar would leave the leader talking to localhost and failing. Use the production-like entrypoint topology below, or document an equivalent topology with the same production image, entrypoint, and default metrics path. Retained logs/artifacts must omit token values.

- **Image/build:** build with `docker build -f bin/docker/leader.Dockerfile --label "helios-consul-fault=<RunID>" -t helios-leader-metrics:<runID> .` (or the equivalent existing build path). Record the exact image ID from build/inspect output for later cleanup verification. This is the same production image used by local-dev and builds `cmd/leader/leader.go`; do not use a test-specific leader binary. Exact removal of this image ID is required unless the documented labelled retention/cache policy explicitly retains it with a prune rule.
- **Network:** create a dedicated bridge network `helios-metrics-<runID>` with an explicit run label (for example `consul.LabelKey=RunID` using the same run ID). Record both the exact network ID and name. Verify exact removal of that network ID/name at cleanup; do not rely only on name matching or a broad label sweep. Do not reuse `helios-consul-<runID>` or local-dev networks, and do not start a host leader.
- **Consul dependency:** start one `hashicorp/consul:1.20` (the existing `consul.DefaultConsulImage`) container named `metrics-consul-<runID>` on that network with alias `consul-server-1`, command `agent -server -bootstrap-expect=1 -node=consul-server-1 -client=0.0.0.0 -bind=0.0.0.0 -config-file=/consul/config/config.json`, and no host-published port. Mount a test-specific server config equivalent to the local-dev Consul config with `datacenter=dc1`, `server=true`, client/bind addresses, ACL enabled, default policy `deny`, and `tokens.initial_management` set to the same management token value defined by `CONSUL_MGMT_TOKEN` in the entrypoint; this is required because the leader entrypoint writes that token and starts its local agent with ACL enabled. Omit ACL token values from logs/artifacts. The production leader entrypoint starts its own local Consul client agent and joins this server via `CONSUL_RETRY_JOIN=consul-server-1`; this mirrors the local-dev entrypoint topology with one server instead of three.
- **Leader config:** write a test-specific minimal HCL file and mount it read-only at `/helios/config/metrics.hcl`. Required values are `name = "metrics-leader"`, `cluster_name = "metrics-smoke"`, `host = "metrics-leader"`, `port = 6331`, `node_id = "1"`, `raft_dir = "/tmp/helios-raft/1"`, `raft_bind = "metrics-leader:6330"`, and `raft_peers = {}`; leave `manifest_path`, `vault_addr`, and `otlp_endpoint` empty so normal mode does not invoke the bootstrap manifest or external Vault/OTLP.
- **Leader environment/entrypoint:** run the unmodified production entrypoint/image with `CONSUL_RETRY_JOIN=consul-server-1` (non-empty so the entrypoint starts the local agent and waits for `consul members`), `CONSUL_NODE_NAME=metrics-leader`, and `VAULT_ADDR` unset/empty so the entrypoint's Vault wait/curl block is skipped. The entrypoint writes the ACL config with the management token and at `bin/docker/leader-entrypoint.sh:44` exports `CONSUL_HTTP_TOKEN="$CONSUL_MGMT_TOKEN"` (with `CONSUL_HTTP_ADDR=127.0.0.1:8500` at line 43) immediately before `exec ./leader`. The leader inherits that token; the test must not set or override `CONSUL_HTTP_TOKEN` and must not require a separate leader token env, and token values must be redacted from logs/artifacts. Leave `HELIOS_BOOTSTRAP` unset and pass `--config /helios/config/metrics.hcl`. Start the leader on the network with hostname/alias `metrics-leader`, no host-published ports, and no test telemetry override. The container is long-lived because `cmd/leader` blocks after `SpinUp`; the test does not start or stop a host leader.
- **Bootstrap/Raft dependency (not a readiness gate):** the single Consul server plus the leader's local agent is the minimal dependency, but the smoke test does not require full bootstrap/hydration success. Normal leader startup calls `WaitAndOrganize`, which inspects the `metrics-smoke` bootstrap lock, treats a missing lock as free, and may bootstrap a singleton Raft from `raft_peers = {}`; metrics may serve while that work is still progressing or degraded. Do not claim singleton Raft bootstraps successfully as a gate, do not require `leader.Ready()`, successful `Hydrate`, complete Raft leadership, or seeded desired/resource/leader-config state. If implementation discovers another dependency, document the exact extra container/config/readiness gate instead of assuming local-dev; setup failures are `ENV_SETUP_FAILURE`.
- **Scraping:** run a temporary `curlimages/curl` (or equivalent) container on `helios-metrics-<runID>` and poll `http://metrics-leader:2222/` with a bounded timeout after the Consul/local-agent/leader containers are up. Do not gate on `leader.Ready()`, `Hydrate`, or Raft leadership. Do not publish the leader metrics port to the host; all scrape traffic stays on the container network. Assert HTTP 200 and a non-empty Prometheus body containing `target_info` with the production OTel service identity for `metrics-leader` (or the equivalent production resource label); record the exact matched family/label in evidence. If a Helios operation/reconcile/retention metric is emitted during startup, assert at least one such family as an additional check without requiring a specific counter value. Metrics may serve while hydration/Raft progress is occurring or remains degraded.
- **Readiness/failure:** readiness for this metrics-only test means containers/processes up plus successful scrape. Distinguish dependency setup (image build/pull, network, Consul server/local-agent startup, leader container start, scrape connection) from product failure (missing listener, empty metrics, wrong/missing metric identity). Setup failures are `ENV_SETUP_FAILURE` with leader/Consul/curl logs; a connected HTTP response missing expected metrics is `PRODUCT_FAILURE`. A live leader that remains unhydrated/not ready is not itself a product failure for this test.
- **Cleanup:** capture logs, remove the exact curl, leader, and Consul container IDs, remove the exact `helios-metrics-<runID>` network ID/name, and verify it is gone. Record the exact `helios-leader-metrics:<runID>` image ID and either remove it exactly or verify the documented labelled retention/cache policy (label, prune timing). Record and verify retention/removal for the base Consul image and curl image as well. Verify no run-labelled containers, networks, or images remain for the run; do not rely on broad name sweeps or ambient removal. No host leader, helper, or long-lived daemon is used.

### Step 7 — CI, docs, evidence, and cleanup

- **Owner:** implementing worker
- **Done means:** CI parity and evidence are complete; no implementation task is left unrun.
- **Depends on:** Steps 1-6
- **Branch/base:** same implementation branch
- **Default model / strongest model:** current / strongest for CI diagnostics
- **Context brief:** `Makefile`, `.github/workflows/ci.yml`, `.github/workflows/docker-integration.yml`, issue evidence requirements.
- **Tasks:** wire helper build/run and metrics smoke into Docker-enabled jobs; keep unit/race package set `./pkg/... ./cmd/...`; retain logs/artifacts; document commands and environment; record cross-platform listener/permission evidence.
- **Commands/environment:** parser commands in WSL for docs; ordinary tests post-fix in CI and on Windows, macOS, and Linux without permission changes; Docker integration in a Docker-enabled CI/container-only job; no leaky pre-fix reproduction on a local development host of any OS.
- **Exit criteria:** all matrix rows pass or have an explicit owner-approved deferral; implementation issue has red/green/cleanup evidence; exact-head independent code review requested for the implementation PR, not the backlog PR.

## CI/CD plan

- Ordinary local unit/race: post-fix only, with `go test ./pkg/... ./cmd/...` and `go test -race ./pkg/... ./cmd/...`, preserving Makefile/ci.yml package parity. Integration compile remains `go test -run '^$' ./test/integration/...`. Required evidence is no host listener, elevation, firewall/security exception, or OS permission change on Windows, macOS, and Linux.
- Docker-enabled CI: scheduled/manual `consul-integration` job in `.github/workflows/docker-integration.yml` (currently Ubuntu) builds the helper image from current source, runs both named helper tests, and runs the containerized leader metrics smoke test. The same Docker-enabled verification must be runnable from a container-only harness on any supported host OS. Artifacts include image ID/digest, helper container ID/logs, network/labels, cleanup checks, and scrape output.
- Red/pre-fix evidence: disposable CI/container job only on any host OS. Do not run the current leaky leader tests or helper re-exec on a local development host.
- Optional OS-specific observations: post-fix only, non-gating, and supplementary to the cross-platform listener/permission gate. They may use host firewall/security-control inspection on Windows, macOS, or Linux, but never replace required listener/permission evidence and never run the leaky pre-fix tests locally.
- Artifacts: retain command output, image/build identity, helper identity, readiness/kill timing, logs, production scrape, and exact cleanup evidence on the implementing issue. Distinguish checks actually run from checks deferred.
- PR review: the implementation code PR requires independent `helios-review` at the exact final head after coordinator validation. This backlog/planning PR is not routed to the reviewer; planner validation covers these artifacts.

## Verification Matrix

| Acceptance / requirement | Command or check | Environment | Evidence / expected result |
|---|---|---|---|
| Both non-stub leak sites listener-free | Focused leader tests and construction audit | Disposable red; post-fix ordinary CI | Red shows listener; green shows `ListenerStarted=false`; both `review_regression_test.go:95` and `operation_history_test.go:25` covered. |
| Stub sites remain inert | Audit classification plus focused tests | Ordinary post-fix CI | `leader_test.go:22/121/135/305`, `hydration_test.go:97`, `plan_apply_test.go:77` remain `Stub:true`. |
| Future non-stub construction guarded | Package-local AST/static audit | Ordinary CI | Fails when new non-stub construction lacks seam; production callers remain separately listed. |
| No listener starts or hides bind errors | Injected factory/listener observer; pre-existing port check | Ordinary CI and targeted red/green | Unexpected start fails; `ListenerState.Err` surfaced; pre-existing `:2222` bind detected. |
| No registry collision/parallel leak | Isolated registry/gatherer; no `t.Parallel` | Ordinary and race CI | Repeated `-count=10` and race pass without registry or port races. |
| Repeated unchanged plan/apply/reconcile | Counter harness for >=3 passes | Ordinary CI | Zero provider mutations, operation records/submissions, process starts, listener starts; no non-stub leader. |
| Dedicated helper command/image | `go test ./cmd/consul-test-helper`; `docker build` | Unit env plus Docker-enabled CI | Env validation fails non-zero; image builds; tag/ID/digest recorded; no test binary re-exec. |
| No test-binary helper path | Inspect integration test package for removed TestMain/helper test; ordinary env test | Ordinary and Docker CI | `TestMain`/`TestHelperProcessBootstrapLock` absent; no helper branch; ordinary `go test ./pkg/... ./cmd/...` needs no helper env. |
| In-network address | Inspect helper env/network; lock acquisition | Docker-enabled CI | `HelperAddrEnv=http://consul-server-1:8500` or equivalent; never host-mapped `Addrs`; helper acquires lock over `TestCluster.Network`. |
| Readiness bounded | Docker logs handshake polling | Docker-enabled CI | Valid session JSON within 15s; malformed/early/timeout attaches logs and fails `ENV_SETUP_FAILURE`. |
| Kill/wait semantics | `docker kill`/`stop`/`rm`, `docker wait`/`inspect`, logs | Docker-enabled CI | Same logical crash point as old `cmd.Process.Kill`; exit observed; logs captured. |
| Crash/lock timing preserved | Focused two tests | Docker-enabled CI | Session gone <=45s; lock-delay 250ms tolerance; replacement <=45s; waiter recovery <45s. |
| No host fallback | Docker unavailable test or guarded path | Docker-enabled CI with negative path | `ENV_SETUP_FAILURE`; no host helper process; no `os.Args[0]` helper invocation. |
| Exact cleanup | Inspect exact helper ID, labels, network; run-label empty check | Docker-enabled CI | Exact ID gone, no run-labelled helper/network resources, no broad/ambient removal; cleanup failures fail with logs. |
| Production metrics preserved | `TestContainerizedLeaderServesMetricsWithProductionDefaults` scrape | Docker-enabled CI only | Real leader starts with defaults, listens on container `:2222`, scrape succeeds; no host leader daemon. |
| Unit/race CI parity | `go test ./pkg/... ./cmd/...`; `go test -race ./pkg/... ./cmd/...` | Post-fix ordinary local hosts and CI | Both pass listener-free on every supported OS with no elevation, firewall/security exception, or permission change; not used as pre-fix reproduction. |
| Docker integration CI | `make integration`; `make consul-integration` | Docker-enabled CI or container-only harness | Both suites pass; helper cleanup evidence retained; real networking never uses a host leader/helper. |
| Optional OS security observations | Host firewall/security-control inspection, post-fix only | Windows, macOS, or Linux; non-gating | Supplementary only; no new rules/exceptions/prompts/elevation/permission changes and no `:2222` bind; cannot replace the cross-platform listener/permission gate. |
| Allowed self-exec/TestMain preserved | Review/diff check and existing tests | Ordinary CI | `TestCLIExitsNonZeroOnProviderInitializationFailure` and benign core TestMain unchanged/allowed. |

## Final Artifact Validation

- WSL: `python3 scripts/backlog/sync_issues.py --all --dry-run` must resolve `HELIOS-313` only, with `P1`, `Task`, `phase-13`, dependencies `HELIOS-222` and `HELIOS-231`, and assignee `KyloRilo`.
- WSL: `python3 scripts/backlog/sync_issues.py --list` must emit the same story metadata and must not parse this plan's headings as story headings.
- `git diff --check` must pass and both docs must end with a newline.
- PR checks must pass: build, integration-compile, unit, race, and PR milestone sync.
- Planner validates both artifacts at the exact head with parser/list, source, and CI checks. This backlog PR is not routed to `helios-review`; independent reviewer time is reserved for implementation code PRs.
- No implementation is started until the owner separately authorizes it.

## Risk Register

| Risk | Mitigation |
|---|---|
| Docker unavailable or flaky in CI | Detect environment failure distinctly, retry only infrastructure setup where safe, attach logs, keep unit/race Docker-free. |
| Helper dials unreachable host-mapped Consul address | Use explicit in-network address/network alias, assert env and network membership, verify acquisition over `TestCluster.Network`. |
| Telemetry seam accidentally disables production metrics | Production-default container smoke test scrapes `:2222` with no test override and fails on missing metrics. |
| Global Prometheus registry collision across tests | Inject isolated registry/gatherer or avoid global registration; no `t.Parallel` around shared telemetry state. |
| Lock-delay/timing flakes | Preserve existing bounded timing windows; use container/API polling with explicit deadlines; classify environment vs product failures. |
| Cleanup leaks or broad removal of ambient resources | Capture exact helper ID, verify labels/network membership, remove only exact ID and current run label, assert emptiness, fail on cleanup errors. |
| CI runtime increases | Build helper once per job where possible with documented cache policy, run focused helper tests in the existing Docker job, avoid host fallback. |
| Image build reliability/drift | Pin/build from current source, record target/context/image ID/digest, cache by source hash if needed, fail with build logs. |
| New non-stub test reintroduces listener | Enforce package-local AST/static audit and require telemetry/no-op override for every non-stub construction. |
| Plan scope expands into HELIOS-222/231 product fixes | Keep only isolation harness/seam; route demonstrated product defects to the owning issue. |
| OS-specific security controls are mistaken for the root cause | Treat host listener/process execution as the defect; require cross-platform listener/permission checks, keep OS-specific observations optional/non-gating, and require containerized real networking. |

## Rollout / Rollback

- Land each TDD step only after its focused checks pass and its evidence is attached. Keep production defaults unchanged throughout.
- If the telemetry seam causes a production metrics regression, revert the seam wiring and keep only test-level no-op tests that do not alter production behavior; the production smoke test is the gate.
- If the Docker helper is flaky, stop rollout after the helper contract step, preserve the host test binary without helper dispatch, and do not restore the removed host fallback. Use the last known-good docs/tests while fixing container lifecycle.
- If image build/cleanup proves too costly, adjust only the implementation-time image/tag/retention choice within the documented contract; do not revert to `os.Args[0]` re-exec.

## Abort Plan

Abort the implementation branch and return to backlog review if any of these occur: owner revokes authorization; production metrics cannot be preserved; a secure container-only helper cannot be built without host fallback; exact cleanup cannot be made deterministic; CI cannot provide a Docker-enabled job; or the design requires changing HELIOS-222/231 product behavior. Preserve red evidence and decision notes on the story; do not merge partial implementation code.

## Remaining Decisions

Only implementation-time details remain open:

- Factory/interface names and whether the chosen seam is a telemetry factory, listener factory, or explicit no-listener flag.
- Exact helper command filename if `cmd/consul-test-helper` is adjusted consistently, and exact Dockerfile/target path.
- Whether helper image cleanup removes each per-run image or uses an explicitly labelled cache/retention policy.
- The exact in-network Consul address if another alias/address is preferred over `http://consul-server-1:8500`.
- Final names of new tests. The production smoke test always scrapes over an isolated container network with no host-published ports, host leader, or host helper.

No owner-blocking scope decision is assumed.

## Plan Mutation Protocol

- **Split:** If a step exceeds a reviewable PR or mixes independent failure modes, split it into sub-steps with the same red/green/refactor contract and update dependencies before implementation.
- **Insert:** Add a missing prerequisite as a new numbered step with explicit done means, tests, and evidence; do not silently expand the current step.
- **Skip:** A step may be skipped only when equivalent evidence already exists and is linked; record why and who approved the skip.
- **Reorder:** Reorder only when dependencies remain valid; Docker-dependent helper work must not move ahead of the no-listener seam that keeps ordinary CI safe.
- **Abandon:** Stop and return to backlog review when an Abort Plan condition is met, or when repeated red/green cycles show the design cannot satisfy the owner rule without host fallback.

Any mutation must update this plan and the story if scope or verification changes, then rerun parser and planner validation.

## Review Gate

Planner/sol validate the story and this plan at the exact pushed head with parser/list, source checks, and CI. This backlog/planning PR is not routed to `helios-review`; its artifacts are validated by the planner workflow. The implementation code PR alone requires exact-head independent review and all CI/parser gates before merge consideration. This planning PR remains draft and does not implement code.

## Self-Review

Assumptions and evidence that would change the plan:

- The two non-stub test sites are the complete current set under `pkg/service/leader`; a newly discovered non-stub site must be added to the audit and may require an additional step. Verify with the package-local AST/static audit.
- A containerized helper can reach `http://consul-server-1:8500` through the existing network alias. If Docker networking or Consul binding proves otherwise, change the in-network resolver detail, not the no-host-fallback rule; prove acquisition from the helper container.
- Production metrics remain on `:2222` by default. If production configuration has moved to a different port/address, update the smoke test and story source evidence while preserving production-default coverage.
- Existing 45-second/250ms lock timing assertions are valid. If real-Consul evidence shows a product defect, route it to HELIOS-222/231/298 instead of weakening the assertion.
- A dedicated helper command can share `RunHelperProcess` semantics without importing test-only packages into production binaries. If package boundaries prevent reuse, extract the lock/session logic into an internal package while keeping the same behavior and documenting the new path.

Self-check: the plan covers both acceptance parts, preserves allowed self-exec and `make ui`, avoids leaky pre-fix commands on a local development host of any OS, names future files without editing them, and leaves only implementation-time choices open. Cross-platform listener/permission evidence on Windows, macOS, and Linux is the required local gate; OS-specific observations are optional and non-gating.

## Agent Handoff Contract

The implementing agent receives this plan and the story at an authorized base commit, then:

1. Re-reads the story and this plan, checks that `origin/master` has not invalidated referenced symbols, and updates the plan through the Plan Mutation Protocol if needed.
2. Starts with Step 1 red evidence in a disposable CI/container job; never runs leaky pre-fix code on a local development host of any OS.
3. Implements one step at a time, records exact commands/environments/results, and keeps production defaults and allowed self-exec/TestMain behavior intact.
4. Stops immediately on any Abort Plan condition or owner-blocking scope decision, reports the blocker through Orca, and does not substitute host fallback.
5. Requests independent `helios-review` only after coordinator validation of the exact implementation head, addresses GitHub review comments, and leaves merge/approval to the owner.
