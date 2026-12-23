# Helios Test Process Isolation Backlog

**Status:** Proposed for review
**Last reviewed:** 2026-12-23
**Scope:** One P1 tech-debt task that keeps ordinary test execution listener-free and containerizes integration-test helper processes, preserving existing no-op, reconciliation, crash-recovery, and explicitly allowed short-lived CLI test behavior.

## Review baseline

Checked against `origin/master` at `0be62c671b2d35b37edd1a152e996f5426a2e9bf`, existing backlog batches, open and closed GitHub issues, all pull requests, and local/remote branches on 2026-12-23:

- HELIOS-313 is unallocated in `docs/backlog/`, issue titles/bodies, PR titles, and local/remote branches. HELIOS-301 and HELIOS-302 are allocated in merged PR #128; HELIOS-303 through HELIOS-312 are allocated in `2026-12-23-first-class-secret-resources.md`. This batch therefore uses HELIOS-313 and must be renumbered before merge if another branch claims it first.
- HELIOS-222 (#35, phase 12, open) owns leader-gated reconciliation and the existing requirement that repeated reconciliation of unchanged state creates no duplicate operations or resources.
- HELIOS-231 (#39, phase 13, open) owns the real Docker lifecycle release gate, including no-op reapply after a successful deployment and no provider mutations from that reapply.
- This story is additive to #35/#39: it supplies process-isolated regression evidence and removes host test side effects. It does not redefine reconciliation, plan/apply, or Docker lifecycle product behavior.
- CI currently runs `go test ./pkg/... ./cmd/...`, `go test -race ./pkg/... ./cmd/...`, and integration compilation in `.github/workflows/ci.yml`. Docker integration and real-Consul fault suites run in scheduled/manual jobs in `.github/workflows/docker-integration.yml`, with the `consul-integration` job executing `make consul-integration` on Docker-enabled Ubuntu. Until the leader test fix lands, local `go test ./pkg/... ./cmd/...` is not a safe pre-fix reproduction path because normal leader tests can start a host listener.
- The Makefile's `make ui` target remains `go run ./cmd/ui/`, a local interactive TUI. It is explicitly exempt from containerization.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, developer safety, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this batch

A story is complete only when:

1. Pre-fix regressions run only in a disposable CI/container job; ordinary unit and race commands are used only after the suite is listener-free.
2. Every non-stub leader/actor construction path is audited and listener-free in tests; inert stubs remain inert.
3. Repeated unchanged plan/apply/reconcile passes are proven not to duplicate provider mutations, operation records, or process starts without requiring a non-stub leader.
4. The Consul crash helper runs only in Docker, uses a container-reachable Consul address, preserves session/lock timing semantics, and cleans up exactly the resources it created.
5. Production metrics serving remains covered by a real containerized leader smoke test while unit tests remain listener-free.
6. Windows listener/firewall evidence, ordinary unit/race results, and Docker-backed integration results are recorded separately and accurately; host-direct long-lived helper execution is never an accepted path.
7. Existing issue ownership is linked without duplicating HELIOS-222 or HELIOS-231 scope.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-313 | Keep test execution listener-free and containerized | P1 | HELIOS-222, HELIOS-231 |

---

# Phase 13 — Harden and verify the platform

## HELIOS-313: Keep test execution listener-free and containerized

**Priority:** P1
**Issue type:** Task
**Type:** Tech debt / Testing / Process isolation

### Source evidence

All references below were re-checked against `origin/master` at `0be62c671b2d35b37edd1a152e996f5426a2e9bf`:

- `pkg/service/leader/leader.go:996-1107`, `NewLeader`, computes `normalLeader := !args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""` at line 1016, skips the manifest/bootstrap early return, and calls `actor.NewActorSysController` at lines 1092-1099. `leader.go:1304` contains a second production `NewActorSysController` call in the bootstrap path.
- `pkg/controller/actor/actor.go:121-145`, `NewActorSysController`, defaults zero `MetricsPort` to `2222` at lines 130-133, builds `OtelConfig`, and calls `initOtel` at line 140.
- `pkg/controller/actor/otel.go:34-80`, `initOtel`, creates a Prometheus handler and starts `http.ListenAndServe(fmt.Sprintf(":%d", port), mux)` in a goroutine at lines 71-80. Listener startup errors are discarded, so a failed bind is silent.
- Production callers are `cmd/leader/leader.go:115-134` (`newLeaderService` calls `leader.NewLeader` at line 124) and `cmd/worker/worker.go:48-54` (`actor.NewActorSysController`). Production code must not inherit test disabling unless it explicitly selects it.
- `internal/testutil/consul/helper.go:20-24` defines the `HelperProcess{Cluster, Session, PID}` handshake. `helper.go:26-45`, `RunHelperProcess`, acquires the bootstrap lock and blocks. `helper.go:47-81`, `StartHelperProcess`, currently returns `*exec.Cmd` and re-executes `os.Args[0]` as a host helper.
- `test/integration/bootstrap_consul_fault_test.go:22-27`, `TestMain`, dispatches `consul.RunHelperProcess` whenever `HELIOS_CONSUL_HELPER=1`, before and independently of `-run` filtering. `bootstrap_consul_fault_test.go:29-34` contains `TestHelperProcessBootstrapLock`.
- `test/integration/bootstrap_consul_fault_test.go:376-419`, `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`, and `bootstrap_consul_fault_test.go:496-520`, `TestBootstrapConsulWaiterRecoversAfterExpiry`, call `StartHelperProcess` and use `cmd.Process.Kill`/`Wait` against a host process.
- `internal/testutil/consul/docker.go:17` defines `LabelKey = "helios-consul-fault"`; `docker.go:42-50` exposes `TestCluster{RunID, Image, Network, Nodes, Addrs}`. `docker.go:52-106`, `StartCluster`, creates the run-labelled network at lines 75-81, attaches Consul nodes at lines 92-99, and gives them `consul-server-N` aliases at lines 95-96 and 109-111. `docker.go:117-122` uses `docker port` to build `TestCluster.Addrs` as host-mapped `http://127.0.0.1:<random>` addresses; `docker.go:134-144` is `hostPort`. Those host addresses are not reachable from a helper container on `TestCluster.Network`.
- `internal/testutil/consul/docker.go:263-280`, `TestCluster.Cleanup`, removes run containers and the network. `docker.go:315-343`, `CleanupLabelled`, removes only resources carrying the exact run ID label.
- `cmd/cli/main_test.go:184-220`, `TestCLIExitsNonZeroOnProviderInitializationFailure`, is a short-lived bounded CLI self-exec (`exec.Command(os.Args[0], ...)` with `HELIOS_CLI_HELPER=1` at lines 203-204), waited on with `CombinedOutput` and expected to exit non-zero. `pkg/service/core/core_test.go:142-146` is a benign `TestMain` that only parses flags, runs tests, and exits. Neither is a long-lived helper/daemon and neither is prohibited by this story.
- `Makefile:25-29` defines `unit` and `race` with `./pkg/... ./cmd/...`; `Makefile:31-41` defines integration compile and Docker-backed `integration`/`consul-integration`; `Makefile:65-67` defines `make ui`.
- `.github/workflows/docker-integration.yml` has a scheduled/manual `consul-integration` job on `ubuntu-latest` running `make consul-integration`; it is the accepted Docker-enabled path for real-Consul helper tests. There is no `.github/workflows/consul-integration.yml` on this baseline; the job of that name lives in `docker-integration.yml`.

#### Package-wide leader/actor construction audit

The issue must include and maintain an audit of every `NewLeader`, `NewActorSysController`, and `initOtel` call site. The current baseline is:

| Call site | Classification | Required treatment |
|---|---|---|
| `pkg/service/leader/review_regression_test.go:95-107` in `TestNormalLeaderInitializesRegistryStoresAndReadiness` | Non-stub, `Conf.ManifestPath` empty, reaches normal-leader actor construction | Must use the telemetry/no-listener seam and assert no listener starts. |
| `pkg/service/leader/operation_history_test.go:25-41` in `newDurableHistoryLeader` | Non-stub normal-leader path with empty `ManifestPath`; supplied stores avoid the real Consul state store but do not return before actor construction at `leader.go:1092` | **Also an active listener leak.** Must use the same seam or be isolated/converted. Do not describe this as only hypothetical. |
| `pkg/service/leader/leader_test.go:22-27` in `stubLeader` | `Stub: true`, inert | Keep inert; no production actor/telemetry construction. |
| `pkg/service/leader/leader_test.go:121-125` in `TestLeaderArgsCarriesRetentionPolicy` | `Stub: true`, inert | Keep inert; do not falsely classify as non-stub. |
| `pkg/service/leader/leader_test.go:135` in `TestLeaderArgsDefaultsToSafeRetention` | `Stub: true`, inert one-line construction | Keep inert. |
| `pkg/service/leader/leader_test.go:305-311` in `TestCreateBootstrapWorkerPreservesDependencies` | `Stub: true`, inert | Keep inert. |
| `pkg/service/leader/hydration_test.go:97-106` in `newHydrationTestLeader` | `Stub: true`, inert | Keep inert; useful for no-duplicate tests. |
| `pkg/service/leader/plan_apply_test.go:77-83` in `newPlanTestLeader` | `Stub: true`, inert | Keep inert; useful for no-duplicate tests. |
| `pkg/service/leader/leader.go:1092`, `leader.go:1304`, `pkg/controller/actor/actor.go:140`, `cmd/leader/leader.go:124`, `cmd/worker/worker.go:48` | Production construction paths | Preserve production defaults; cover with a containerized production metrics smoke test. |

There are no other `NewLeader`, `NewActorSysController`, or `initOtel` call sites in the baseline Go tree. The acceptance must cover future additions too: a package-local audit test, static guard, or equivalently reviewable inventory must fail when a new non-stub construction lacks the telemetry/no-listener seam.

### Owner rule

Only the CLI and interactive TUI may run directly on the host as long-lived products. Leader, worker, daemon, and integration-test helper processes must run as containerized workloads. Tests must not bypass this boundary by re-executing the test binary as a long-lived host helper daemon, by binding host listeners as a side effect of production component construction, or by falling back to a host helper when Docker is unavailable.

This rule does not ban every `os.Args[0]` use. `TestCLIExitsNonZeroOnProviderInitializationFailure` is an explicitly allowed short-lived, bounded CLI exit-path test with `CombinedOutput` and a required non-zero exit; `pkg/service/core/core_test.go:142-146` is an explicitly allowed benign `TestMain`. Ordinary in-process unit tests remain valid when they do not open listeners, spawn long-lived host daemons, or require firewall access.

### Current gap

There are two host-process leaks in the test suite:

1. Non-stub normal leader test construction reaches `initOtel`, which starts a Prometheus `http.ListenAndServe` on `:2222`. This is present in both `TestNormalLeaderInitializesRegistryStoresAndReadiness` and `newDurableHistoryLeader`; repeated Windows runs created Windows firewall rules for `leader.test.exe`.
2. `StartHelperProcess` starts the test binary itself and leaves it running until the test kills it. The two Consul crash/waiter tests therefore run a long-lived helper process directly on the host, and the helper currently receives a host-mapped Consul address.

Separately, repeated unchanged plan/apply/reconcile paths must not create duplicate provider mutations, operations, or process starts. HELIOS-222 (#35) owns stable reconciliation behavior and HELIOS-231 (#39) owns the Docker lifecycle no-op gate. This story owns the listener/process isolation and regression evidence that ties those invariants to host-side effects.

### Scope

Use a test-first red/green/refactor approach. First add regressions in a disposable CI/container job that fail against the current listener/process leaks and capture the expected zero-side-effect behavior. Then make test construction listener-free and move the Consul crash helper into Docker while preserving the exact kill, session-expiry, lock-delay, and recovery semantics. Refactor only enough to keep the tests readable and the production path intact.

For the leader path, add a concrete but minimally prescriptive telemetry seam. One acceptable design is to inject a metrics/telemetry factory or listener factory through `LeaderArgs`/actor construction so normal leader setup can run with metrics disabled or backed by a no-op listener. Another is an explicit no-listener/metrics flag. The design choice remains open, but the seam must let any non-stub test construct the normal-leader path while asserting that no listener starts. Production behavior must retain the default `:2222` metrics listener when no test override is supplied, and a real containerized leader smoke test must prove that default remains functional.

The seam must also address test isolation: a test must detect pre-existing `:2222` bind conflicts rather than treating a silent bind failure as success, must not use `t.Parallel()` for tests that touch process-wide telemetry or port state, must avoid global Prometheus registry collisions (for example with an injected/isolated registry or gatherer), and must serialize any remaining process-wide state.

For the helper path, replace host re-execution of `os.Args[0]` with a container-oriented API and a Docker image built from current repository source. Keep the helper's lock/session semantics and JSON handshake, but communicate with it through Docker container identity, logs, kill/wait, and cleanup operations, not `*exec.Cmd` or `*os.Process`.

### Acceptance criteria

The story has two explicit acceptance parts. Both are required.

#### Part 1 — Listener-free leader tests and no duplicate side effects

- [ ] Red tests run only in a disposable CI/container job and fail on the current tree by detecting listener/process side effects from **both** `TestNormalLeaderInitializesRegistryStoresAndReadiness` and `newDurableHistoryLeader`. Detection may use an injected listener/telemetry factory that fails on use, a port/listener assertion, or firewall-rule comparison. The test must distinguish a real listener from an already-in-use port.
- [ ] A concrete injectable metrics/telemetry seam exists. One acceptable implementation is a factory passed through leader/actor construction that can create disabled/no-op metrics and listeners for tests while production defaults to the existing `MetricsPort`/`2222` listener. Another is an explicit listener enable flag. The seam must expose whether a listener was started, not merely suppress its error.
- [ ] Every non-stub test construction, including both active leak sites in the audit table, supplies the no-listener/telemetry override. The targeted normal-leader construction regression still exercises normal-leader setup with empty `Conf.ManifestPath`, but causes no `http.ListenAndServe` on `:2222` or any other host listener.
- [ ] All currently stubbed call sites remain inert (`leader_test.go:22`, `:121`, `:135`, `:305`; `hydration_test.go:97`; `plan_apply_test.go:77`). A current/future construction audit covers every `NewLeader`/`NewActorSysController`/`initOtel` call site under `pkg/...`, with all non-stub paths using the seam. Future non-stub additions without the seam must fail the audit.
- [ ] Ordinary unit tests fail if a listener/metrics factory is invoked unexpectedly. Metrics can be exercised through an in-memory/test handler, and the test path must avoid global Prometheus registry collisions (for example by injecting a fresh registry/gatherer or avoiding registration).
- [ ] Tests that touch port or process-wide telemetry state do not use `t.Parallel()` and are serialized where needed. Verification explicitly checks for pre-existing `:2222` binds, fails on unexpected bind attempts, and does not rely on `ListenAndServe`'s discarded error.
- [ ] Repeated unchanged `PlanUpdate` calls are no-ops and do not mutate provider state, operation state, or process/listener counts.
- [ ] Repeated unchanged `ApplyPlan` and reconciliation passes produce zero provider create/start/stop/remove mutations, zero duplicate operation records/submissions, and zero additional process or listener starts after the initial convergence. The test must count these side effects across at least three consecutive unchanged passes, not merely assert one no-op plan.
- [ ] The unchanged plan/apply/reconcile regression does not require constructing a non-stub leader. It uses an inert controller or stub/fake actor/provider/leader seams, for example the existing `newPlanTestLeader`/`newHydrationTestLeader` stub pattern, a fake `infra.Provider`, and recording operation coordinator/store fakes. The only tests that may construct a normal non-stub leader are targeted listener-free construction regressions, and they must do so with the telemetry seam.
- [ ] A real containerized leader smoke test starts with production defaults (no test disable override), listens on `0.0.0.0:2222` inside the container, and is successfully scraped through the container network or a Docker-published test endpoint. This proves the test seam does not disable or break production metrics/registration while unit tests remain listener-free. No host leader daemon is started.
- [ ] Ordinary unit and race CI are verified listener-free using the full CI package sets `./pkg/... ./cmd/...`. On Windows, post-fix repeated ordinary test runs must leave no new `leader.test.exe` firewall rules; on Linux CI, no listener may be bound on the metrics port. Host-direct Consul helper tests are not an acceptable Windows verification path.
- [ ] The regression coverage names and cross-links HELIOS-222 (#35) for reconciliation and HELIOS-231 (#39) for no-op reapply/Docker lifecycle behavior rather than duplicating those stories.

#### Part 2 — Containerized Consul crash helper

- [ ] `internal/testutil/consul/helper.go` no longer exposes the current host `StartHelperProcess(...) (*exec.Cmd, HelperProcess, error)` contract. The replacement is container-oriented: a helper handle/config records container ID/name, run ID, image identity, network, and in-network Consul address, with `Wait`, `Kill`, `Logs`, and `Remove` semantics backed by `docker kill`/`wait`/`logs`/`rm` or the Docker API. Tests must not receive `*exec.Cmd` or `*os.Process` and must not call `cmd.Process.Kill`/`Wait`.
- [ ] The helper's `RunHelperProcess` lock/session semantics move into a container entrypoint. The function may remain as container-main code, but it must not be reachable as a host test-binary helper entrypoint. The host-oriented `TestMain` dispatch and `TestHelperProcessBootstrapLock` helper branch are removed or gated by the same explicit container-only environment contract. No host fallback is permitted when Docker is unavailable.
- [ ] The image/build strategy is concrete and testable. Recommended baseline: a dedicated test-helper image built from current repository source via a Dockerfile/target or multi-stage target that compiles a small helper binary implementing the existing `RunHelperProcess` semantics, tagged per run as `helios-consul-crash-helper:<runID>` (or an equivalent documented name), with the image ID/digest recorded in test logs. The implementation may choose an existing repository command instead if it supplies the same contract, but must name the entrypoint/path and must not re-exec the host test binary.
- [ ] The image/build acceptance records PATH/entrypoint, command/args, environment variables, and whether any files are copied at build time or mounted. The default must not bind-mount a host-built test binary unless the choice is explicitly justified and still container-only. A per-run image is either removed during cleanup or covered by an explicit labelled cache/retention policy; the test records which policy is used.
- [ ] The container environment contract is explicit: helper mode requires `HelperGate=1`, `HelperAddrEnv`, `HelperClusterEnv`, and an explicit container-only marker/image-entrypoint indicator (a new gate/marker variable may be added if needed). `TestMain` dispatches the helper only when the full container contract is present. Ordinary invocation with `HelperGate` unset always runs normal `m.Run`, including under `-run '^$'`; incomplete helper environment fails closed rather than running host tests or a host helper. `-run` filtering is not a helper guard.
- [ ] Parent test processes never set `HelperGate=1` to launch a host helper. Only the helper container receives helper mode. An acceptance test proves that the test binary with no helper environment does not enter the helper branch, and that helper environment cannot cause host re-exec.
- [ ] The helper dials an in-network Consul address, not `TestCluster.Addrs`. The expected default is `http://consul-server-1:8500` (or another explicit address on `TestCluster.Network` discovered and recorded by the cluster). Acceptance asserts `HelperAddrEnv` is the in-network address and verifies lock acquisition over `TestCluster.Network`; host API clients continue using the host-mapped `Addrs`.
- [ ] Startup is bounded and deterministic: the test waits for the container to acquire the bootstrap lock and emit the existing JSON `HelperProcess{Cluster, Session, PID}` handshake on stdout, with an explicit timeout no longer than the existing 15-second helper startup bound. Missing/malformed handshake, early container exit, or timeout fails with container logs attached.
- [ ] The kill mechanism is explicit and container-only (`docker kill`, `docker stop`, `docker rm -f`, or equivalent Docker API), and occurs at the same logical point currently implemented by `cmd.Process.Kill()` in `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`. The test captures helper logs before/after the kill when diagnosis is needed.
- [ ] `TestBootstrapConsulCrashExpiryAndLockDelayRecovery` invokes the helper only via Docker and preserves its existing assertions: session disappears within 45 seconds, replacement waits at least `BootstrapLockSessionLockDelay` with the existing 250ms tolerance, and replacement acquires within 45 seconds.
- [ ] `TestBootstrapConsulWaiterRecoversAfterExpiry` invokes the helper only via Docker and preserves its `leader.WaitForBootstrapRelease` assertion and the existing 45-second elapsed-time bound.
- [ ] Both named tests fail closed with no host fallback when Docker is unavailable. Existing `ENV_SETUP_FAILURE` behavior is preserved and Docker/environment failures are distinguished from product failures.
- [ ] Cleanup is exact and membership-based: capture the helper container ID/name at start; assert via Docker inspect that it carries `consul.LabelKey=RunID` and is attached to exactly `TestCluster.Network`; after success, failure, kill, or timeout, assert that exact helper ID is gone and that containers/networks labelled for the current run are empty; then let cluster cleanup remove the network. Do not remove by broad name patterns or ambient labels. Startup, wait, kill, logs, and cleanup failures fail closed with logs attached, and no host helper process/fallback may exist.
- [ ] `make ui`/`cmd/ui` remains a local interactive TUI exception. Only the CLI and interactive TUI may run on the host as long-lived products.

### TDD plan

1. **Red — isolated listener reproduction.** In a disposable CI/container job, add the injectable listener/telemetry seam only as far as needed to observe the current defect, then write/execute tests that prove both non-stub normal-leader construction sites currently start a listener and that the test environment reports any pre-existing `:2222` bind. Record failure evidence there. Do not run the leaky test on the owner Windows host; use disposable CI/container evidence or existing captured evidence. Windows firewall evidence is collected only for post-fix ordinary tests or a separately owner-approved isolated reproduction.
2. **Red — package-wide construction audit.** Add the audit that enumerates all current `NewLeader`/`NewActorSysController`/`initOtel` call sites and classifies stub versus non-stub. Confirm both non-stub leader test paths fail the no-listener assertion and that the existing stub paths remain inert. Include a future-addition guard so a new non-stub construction cannot silently bypass the seam.
3. **Red — no-duplicate regression.** Using a stub/inert leader/controller and recording fakes, write repeated unchanged plan/apply/reconcile tests that count provider mutations, durable operation records/submissions, and process/listener starts across at least three consecutive unchanged passes. Demonstrate the current failure or capture missing counter coverage; do not construct a non-stub leader for this test.
4. **Red — Docker-helper contract.** Add contract tests/assertions that the helper is a labelled Docker container attached to `TestCluster.Network` with bounded readiness, kill, logs, and cleanup, and that it uses an in-network Consul address. Demonstrate that the current `exec.Command(os.Args[0])` path fails the Docker-only/API assertions. Run any red host-re-exec evidence only in a disposable CI/container environment, never on the owner Windows host.
5. **Green — minimal implementation.** Implement the no-listener/telemetry seam, the construction audit and counting/fakes harness, the container-oriented helper API/image, and exact cleanup required by the tests. Keep production defaults (`:2222` when metrics are enabled), reconciliation semantics, and lock timing behavior unchanged.
6. **Refactor — isolate and document.** Remove host-fallback hooks, make readiness/kill/log/cleanup helpers reusable, document the helper image/entrypoint/env/readiness contract, and ensure test isolation for parallel tests, global registries, and port conflicts. Re-run focused tests repeatedly before the full suites below.
7. **Evidence.** Attach red/green output from disposable CI/container jobs, repeated-run output, post-fix Windows firewall before/after evidence, Docker-enabled CI job evidence, production metrics smoke-test scrape output, helper image/build identity, and final labelled-resource cleanup checks to the implementing issue.

### Verification

Run the exact commands from a clean checkout and only in the environment named for each block. **All pre-fix reproductions must be in a disposable CI/container job. Local unit/race commands below are post-fix verification only and are not safe on the current leaky tree.**

#### Block A — post-fix ordinary unit/race verification (not a pre-fix reproduction)

```bash
# Run only after listener-free construction and the package-wide audit land.
# Same package sets as Makefile and .github/workflows/ci.yml.
go test ./pkg/... ./cmd/...
go test -race ./pkg/... ./cmd/...

# Focused leader regressions, repeated to expose listener leaks and duplicate
# side effects. The no-duplicate plan/apply/reconcile test uses inert/stub seams.
go test -count=1 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness|TestNoChangeApplyPersistsConfigSnapshotForRestart' -v
go test -count=10 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness' -v

# Compile-only integration check; this does not launch the helper.
go test -run '^$' ./test/integration/...
```

#### Block B — Docker-enabled Ubuntu workflow only (never owner Windows host)

```bash
# Accepted real-Consul helper verification, via the scheduled/manual
# consul-integration job in .github/workflows/docker-integration.yml or an
# equivalent explicitly Docker-enabled disposable CI/container job.
make integration
make consul-integration

# Focused helper tests, only inside that Docker-enabled CI/container job. The
# helper itself must be a container; never set this env for host-direct Windows.
HELIOS_CONSUL_FAULT_TESTS=1 go test -v -count=1 -timeout 900s ./test/integration/... -run 'TestBootstrapConsul(CrashExpiryAndLockDelayRecovery|WaiterRecoversAfterExpiry)$'

# Production-default metrics smoke test (name may be finalized during
# implementation and recorded on the issue), run only in the same container CI.
go test -v -count=1 -timeout 300s ./test/integration/... -run '^TestContainerizedLeaderServesMetricsWithProductionDefaults$'
```

#### Block C — Windows firewall evidence (post-fix ordinary tests only)

On Windows, run only the post-fix targeted ordinary leader test repeatedly and compare `Get-NetFirewallRule`/`Get-NetFirewallApplicationFilter` output for `leader.test.exe` before and after the fix. The post-fix result must contain no new rules, and the test process must not bind `:2222`; detect a pre-existing bind explicitly rather than treating a failed bind as success. Do not set `HELIOS_CONSUL_FAULT_TESTS=1`, do not run helper-using Consul tests, and do not run the leaky pre-fix test on the owner Windows host. If Windows red-evidence is required, use a disposable Windows CI/container environment with explicit owner approval and preserve the firewall evidence separately from the post-fix check.

Environment note: Docker-dependent verification must be run in the Docker-enabled workflow or an explicitly container-only environment. Unit/race tests must not require Docker. Record Windows listener/firewall evidence separately from Docker integration evidence; do not treat an unrun Windows or Docker check as passing.

### Relationship to existing work

| Existing story or issue | Relationship |
|---|---|
| HELIOS-222 (#35) | Owns leader-gated reconciliation and no duplicate operations/resources on unchanged state. This story supplies process/listener isolation and regression evidence for repeated plan/apply/reconcile using inert/stub seams. If the regression proves a reconciliation product defect, fix it under #35 rather than broadening this story. |
| HELIOS-231 (#39) | Owns Docker lifecycle no-op reapply and end-to-end verification. This story supplies the listener-free and Docker-only helper harness so #39's evidence is not polluted by host re-exec helpers or firewall prompts. If the Docker lifecycle suite proves a product defect, fix it under #39. |
| HELIOS-257 (#70) | Owns coordination failure injection; this story does not replace those scenarios. |
| HELIOS-298 (#118) | Exercises real Consul fault behavior; helper containerization must preserve those test semantics. |
| `make ui` | Interactive local TUI exception; remains unchanged. |

### Out of scope

- Starting implementation before the owner authorizes it, including in this backlog-proposal branch.
- Changing production reconciliation, default leader metrics serving, or Docker lifecycle behavior except for a proven testability seam. Production metrics must still default to `:2222` when enabled.
- Containerizing the CLI or interactive TUI. `make ui` remains a local interactive exception.
- Running real-Consul helper tests or any leaky pre-fix listener reproduction directly on the owner Windows host, or making host-direct helper execution an accepted verification path.
- Prohibiting the explicitly allowed short-lived `TestCLIExitsNonZeroOnProviderInitializationFailure` self-exec at `cmd/cli/main_test.go:203-204`, or the benign `pkg/service/core/core_test.go:142-146` `TestMain`. Only long-lived host helper/daemon behavior is prohibited.
- Rewriting unrelated tests or adding new long-lived host daemons.
- Duplicating HELIOS-222/231 acceptance criteria instead of adding process/listener isolation evidence.
- Broad Windows CI enablement beyond the listener/firewall verification required here; a new Windows CI lane would need separate runner/image ownership.

### Verification evidence

Record on the implementing issue: red pre-fix regression output from a disposable CI/container job, the package-wide construction audit, green post-fix `go test ./pkg/... ./cmd/...`, `go test -race ./pkg/... ./cmd/...`, focused repeated leader-test output, `make integration`/`make consul-integration` results from the Docker-enabled Ubuntu workflow, focused two-test output from a container-only job, production-default metrics scrape evidence, Windows firewall/listener evidence, and a final exact-ID/label cleanup check. Include the helper image/build identity and retention policy, network name, in-network Consul address, labels, readiness timing, kill mechanism, captured logs, and cleanup result.