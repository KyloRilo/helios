# Helios Test Process Isolation Backlog

**Status:** Proposed for review
**Last reviewed:** 2026-12-23
**Scope:** One P1 tech-debt task that keeps ordinary test execution listener-free and containerizes integration-test helper processes, preserving existing no-op, reconciliation, and crash-recovery guarantees.

## Review baseline

Checked against `origin/master` at `0be62c671b2d35b37edd1a152e996f5426a2e9bf`, existing backlog batches, open and closed GitHub issues, all pull requests, and local/remote branches on 2026-12-23:

- HELIOS-313 is unallocated in `docs/backlog/`, issue titles/bodies, PR titles, and local/remote branches. HELIOS-301 and HELIOS-302 are allocated in merged PR #128; HELIOS-303 through HELIOS-312 are allocated in `2026-12-23-first-class-secret-resources.md`. This batch therefore uses HELIOS-313 and must be renumbered before merge if another branch claims it first.
- HELIOS-222 (#35, phase 12, open) owns leader-gated reconciliation and the existing requirement that repeated reconciliation of unchanged state creates no duplicate operations or resources.
- HELIOS-231 (#39, phase 13, open) owns the real Docker lifecycle release gate, including no-op reapply after a successful deployment and no provider mutations from that reapply.
- This story is additive to #35/#39: it supplies process-isolated regression evidence and removes host test side effects. It does not redefine reconciliation, plan/apply, or Docker lifecycle product behavior.
- CI currently runs `go test ./pkg/... ./cmd/...`, `go test -race ./pkg/... ./cmd/...`, and integration compilation in `.github/workflows/ci.yml`. Docker integration and real-Consul fault suites run in scheduled/manual jobs in `.github/workflows/docker-integration.yml`, with the `consul-integration` job executing `make consul-integration` on Docker-enabled Ubuntu.
- The Makefile's `make ui` target remains `go run ./cmd/ui/`, a local interactive TUI. It is explicitly exempt from containerization.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, developer safety, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this batch

A story is complete only when:

1. The regressions are reproduced before the fix and the implementation stays minimal.
2. Ordinary unit and race tests are listener-free and do not create host firewall rules.
3. Repeated unchanged plan/apply/reconcile passes are proven not to duplicate provider mutations, operation records, or process starts without requiring a non-stub leader.
4. The Consul crash helper runs only in Docker while preserving session expiry, lock-delay, recovery, and cleanup semantics.
5. Windows listener/firewall evidence, normal unit/race results, and Docker-backed integration results are recorded separately and accurately; host-direct helper execution is never an accepted Windows verification path.
6. Existing issue ownership is linked without duplicating HELIOS-222 or HELIOS-231 scope.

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

- `pkg/service/leader/review_regression_test.go:89-131`, `TestNormalLeaderInitializesRegistryStoresAndReadiness`, constructs a non-stub leader through `leader.NewLeader(t.Context(), LeaderArgs{Conf: &model.LeaderConfig{Name: "leader-1", ClusterName: "prod", Host: "127.0.0.1", Port: 16330}, CoreArgs: ...})` with `Conf.ManifestPath` empty.
- `pkg/service/leader/leader.go:996-1107`, `NewLeader`, computes `normalLeader := !args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""` at line 1016, skips the manifest/bootstrap early return, and calls `actor.NewActorSysController` at lines 1092-1099.
- `pkg/controller/actor/actor.go:121-145`, `NewActorSysController`, defaults zero `MetricsPort` to `2222` at lines 130-133, builds `OtelConfig`, and calls `initOtel` at line 140.
- `pkg/controller/actor/otel.go:34-80`, `initOtel`, creates a Prometheus handler and starts `http.ListenAndServe(fmt.Sprintf(":%d", port), mux)` in a goroutine at lines 71-80. Listener startup errors are discarded, so a failed bind is silent.
- Because that listener starts unconditionally during ordinary leader test construction, repeated `go test` runs invoke `leader.test.exe` repeatedly. On Windows this produces Windows firewall rules for `leader.test.exe` and leaves tests dependent on host network policy.
- `internal/testutil/consul/helper.go:20-24`, `HelperProcess`, is the session/PID handshake shape. `helper.go:26-45`, `RunHelperProcess`, acquires the bootstrap lock and blocks. `helper.go:47-81`, `StartHelperProcess`, uses `exec.Command(os.Args[0])` to re-exec the test binary as a long-lived host helper.
- `test/integration/bootstrap_consul_fault_test.go:22-27`, `TestMain`, dispatches that re-exec via `consul.RunHelperProcess`.
- `test/integration/bootstrap_consul_fault_test.go:376-419`, `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`, and `test/integration/bootstrap_consul_fault_test.go:496-520`, `TestBootstrapConsulWaiterRecoversAfterExpiry`, call that helper and kill the host process to simulate a crash.
- `internal/testutil/consul/docker.go:17`, `LabelKey = "helios-consul-fault"`, marks containers and networks owned by this suite. `docker.go:42-50`, `TestCluster`, exposes run-scoped `RunID`, `Image`, `Network`, and `Nodes`. `docker.go:52-106`, `StartCluster`, creates the network at lines 75-81 and labels nodes at lines 92-99. `docker.go:263-280`, `TestCluster.Cleanup`, removes run containers and the network. `docker.go:315-343`, `CleanupLabelled`, removes only resources carrying the exact run ID label.
- `Makefile:25-29` defines `unit` and `race`; `Makefile:31-41` defines integration compile and the Docker-backed `integration`/`consul-integration` targets. `Makefile:65-67` defines `make ui` as `go run ./cmd/ui/` after unit tests.
- `.github/workflows/docker-integration.yml` has a scheduled/manual `consul-integration` job on `ubuntu-latest` running `make consul-integration`; it is the accepted Docker-enabled path for the real-Consul helper tests. There is no `.github/workflows/consul-integration.yml` on this baseline; the job of that name lives in `docker-integration.yml`.

### Owner rule

Only the CLI and interactive TUI may run directly on the host. Leader, worker, daemon, and integration-test helper processes must run as containerized workloads. Tests must not bypass this boundary by re-executing the test binary as a host helper daemon or by binding host listeners as a side effect of production component construction.

Ordinary in-process unit tests remain valid when they do not open listeners, spawn host helper daemons, or require firewall access. A test that needs the real Consul network must run its helper as a Docker container attached to that test network, never as `os.Args[0]`.

### Current gap

There are two host-process leaks in the test suite:

1. Normal leader test construction reaches `initOtel`, which starts a Prometheus `http.ListenAndServe` on `:2222`; repeated Windows runs created Windows firewall rules for `leader.test.exe`.
2. `StartHelperProcess` starts the test binary itself and leaves it running until the test kills it. The two Consul crash/waiter tests therefore run a long-lived helper process directly on the host.

Separately, repeated unchanged plan/apply/reconcile paths must not create duplicate provider mutations, operations, or process starts. HELIOS-222 (#35) owns stable reconciliation behavior and HELIOS-231 (#39) owns the Docker lifecycle no-op gate. This story owns the listener/process isolation and regression evidence that ties those invariants to host-side effects.

### Scope

Use a test-first red/green/refactor approach. First add regressions that fail against the current listener/process leaks and capture the expected zero-side-effect behavior. Then make test construction listener-free and move the Consul crash helper into Docker while preserving the exact kill, session-expiry, lock-delay, and recovery semantics. Refactor only enough to keep the tests readable and the production path intact.

For the leader path, add a concrete but minimally prescriptive telemetry seam. One acceptable design is to inject a metrics/telemetry factory or listener factory through `LeaderArgs`/actor construction so normal leader setup can run with metrics disabled or backed by a no-op listener. Another is an explicit no-listener/metrics flag. The design choice remains open, but the seam must let a test construct the non-stub normal-leader path while asserting that no listener starts. Production behavior must retain the default `:2222` metrics listener when no test override is supplied.

The seam must also address test isolation: a test must detect pre-existing `:2222` bind conflicts rather than treating a silent bind failure as success, must not use `t.Parallel()` for tests that touch process-wide telemetry or port state, must avoid global Prometheus registry collisions (for example with an injected/isolated registry or gatherer), and must serialize any remaining process-wide state.

For the helper path, replace host re-execution of `os.Args[0]` with a Docker container built or selected by the test utility and attached to the same run-scoped Consul test network. Preserve the helper's JSON session/PID handshake, the ability to kill it at the exact logical point used to simulate a crash, and the existing timing assertions.

### Acceptance criteria

The story has two explicit acceptance parts. Both are required.

#### Part 1 — Listener-free leader tests and no duplicate side effects

- [ ] Red test: a regression fails on the current tree by detecting a metrics listener or process/listener side effect from `TestNormalLeaderInitializesRegistryStoresAndReadiness`, then passes after the fix. Acceptable detection includes an injected listener/telemetry factory that fails on use, a port/listener assertion, or Windows firewall-rule comparison. The test must distinguish a real listener from an already-in-use port.
- [ ] A concrete injectable metrics/telemetry seam exists. One acceptable implementation is a factory passed through leader/actor construction that can create disabled/no-op metrics and listeners for tests while production defaults to the existing `MetricsPort`/`2222` listener. Another is an explicit listener enable flag. The seam must expose whether a listener was started, not merely suppress its error.
- [ ] `TestNormalLeaderInitializesRegistryStoresAndReadiness` constructs a non-stub leader with empty `Conf.ManifestPath` through the normal-leader path without causing `http.ListenAndServe` on `:2222` or any other host listener. The test supplies the no-listener/telemetry override; production leader metrics serving remains available when the real containerized leader uses defaults.
- [ ] Ordinary unit tests fail if a listener/metrics factory is invoked unexpectedly. Metrics can be exercised through an in-memory/test handler, and the test path must avoid global Prometheus registry collisions (for example by injecting a fresh registry/gatherer or avoiding registration).
- [ ] Tests that touch port or process-wide telemetry state do not use `t.Parallel()` and are serialized where needed. Verification explicitly checks for pre-existing `:2222` binds, fails on unexpected bind attempts, and does not rely on `ListenAndServe`'s discarded error.
- [ ] Repeated unchanged `PlanUpdate` calls are no-ops and do not mutate provider state, operation state, or process/listener counts.
- [ ] Repeated unchanged `ApplyPlan` and reconciliation passes produce zero provider create/start/stop/remove mutations, zero duplicate operation records/submissions, and zero additional process or listener starts after the initial convergence. The test must count these side effects across at least three consecutive unchanged passes, not merely assert one no-op plan.
- [ ] The unchanged plan/apply/reconcile regression does not require constructing a non-stub leader. It uses an inert controller or stub/fake actor/provider/leader seams, for example the existing `newPlanTestLeader`/`newHydrationTestLeader` stub pattern, a fake `infra.Provider`, and recording operation coordinator/store fakes. The only test that may construct a normal non-stub leader is the targeted listener-free construction regression, and it must do so with the telemetry seam.
- [ ] Ordinary unit and race CI are verified listener-free for the same package set as CI. On Windows, repeated runs must leave no new `leader.test.exe` firewall rules; on Linux CI, no listener may be bound on the metrics port. Host-direct Consul helper tests are not an acceptable Windows verification path.
- [ ] The regression coverage names and cross-links HELIOS-222 (#35) for reconciliation and HELIOS-231 (#39) for no-op reapply/Docker lifecycle behavior rather than duplicating those stories.

#### Part 2 — Containerized Consul crash helper

- [ ] `internal/testutil/consul/helper.go` no longer uses `exec.Command(os.Args[0])` or `RunHelperProcess` as a host test-binary entrypoint for the crash/waiter tests. The helper runs only as a Docker container attached to the run-scoped Consul test network.
- [ ] The helper contract is testable and explicit: the story/implementation records its image tag or build context and Dockerfile/target, the container command/args, environment variables (Consul address, cluster, helper gate/role), network attachment to `TestCluster.Network`, container name/labels using `consul.LabelKey` plus `RunID`, and any mounted files or build artifacts. The chosen approach is open, but "use some Docker image" is not sufficient evidence.
- [ ] Startup is bounded and deterministic: the test waits for the container to acquire the bootstrap lock and emit the existing JSON `HelperProcess{Cluster, Session, PID}` handshake on stdout, with an explicit timeout no longer than the existing 15-second helper startup bound. Missing/malformed handshake, early container exit, or timeout fails with container logs attached.
- [ ] The kill mechanism is explicit and container-only (`docker kill`, `docker rm -f`, or an equivalent Docker API call), and occurs at the same logical point currently implemented by `cmd.Process.Kill()` in `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`. The test captures helper logs before/after the kill when diagnosis is needed. There is no `exec.Cmd` host-process handle.
- [ ] `TestBootstrapConsulCrashExpiryAndLockDelayRecovery` invokes the helper only via Docker and preserves its existing assertions: session disappears within 45 seconds, replacement waits at least `BootstrapLockSessionLockDelay` with the existing 250ms tolerance, and replacement acquires within 45 seconds.
- [ ] `TestBootstrapConsulWaiterRecoversAfterExpiry` invokes the helper only via Docker and preserves its `leader.WaitForBootstrapRelease` assertion and the existing 45-second elapsed-time bound.
- [ ] Both named tests fail closed with no host fallback when Docker is unavailable. Existing `ENV_SETUP_FAILURE` behavior is preserved and Docker/environment failures are distinguished from product failures.
- [ ] Cleanup is run-labelled and deterministic on success, failure, startup timeout, and kill: helper containers are removed before or alongside the run's Consul resources, the run network is removed, no host helper process remains, and no ambient containers/networks are touched. Tests fail on cleanup failure and verify no resources remain for the current `consul.LabelKey` + `RunID`.
- [ ] `make ui`/`cmd/ui` remains a local interactive TUI exception. Only the CLI and interactive TUI may run on the host.

### TDD plan

1. **Red — part 1 listener regression.** Add the injectable listener/telemetry seam only as far as needed to observe the current defect, then write/execute tests that prove normal non-stub leader construction currently starts a listener and that the test environment reports any pre-existing `:2222` bind. Run the targeted test on the current tree and record the failure, including Windows firewall evidence for `leader.test.exe`. Do not run Consul fault/helper tests on the owner Windows host.
2. **Red — part 1 no-duplicate regression.** Using a stub/inert leader/controller and recording fakes, write repeated unchanged plan/apply/reconcile tests that count provider mutations, durable operation records/submissions, and process/listener starts across at least three consecutive unchanged passes. Demonstrate the current failure or capture the missing counter coverage; do not construct a non-stub leader for this test.
3. **Red — part 2 Docker-helper contract.** Add contract tests/assertions that the helper is a labelled Docker container attached to `TestCluster.Network` with bounded readiness, kill, logs, and cleanup. Demonstrate that the current `exec.Command(os.Args[0])` path fails the Docker-only assertion. Run any red host-re-exec evidence only in a disposable CI/container environment, never as an accepted Windows verification path.
4. **Green — minimal implementation.** Implement the no-listener/telemetry seam, the counting/fakes harness, and the Docker-only helper launch/cleanup required by the tests. Keep production defaults (`:2222` when metrics are enabled), reconciliation semantics, and lock timing behavior unchanged.
5. **Refactor — isolate and document.** Remove host-fallback hooks, make readiness/kill/log/cleanup helpers reusable, document the helper contract, and ensure test isolation for parallel tests, global registries, and port conflicts. Re-run the focused tests repeatedly before the full suites below.
6. **Evidence.** Attach red/green output, repeated-run output, Windows firewall before/after evidence, Docker-enabled CI job evidence, and final labelled-resource cleanup checks to the implementing issue.

### Verification

Run the exact commands from a clean checkout. The host/Windows commands below are limited to ordinary listener-free unit tests and static/CI checks; they do not run real-Consul helper tests. Real-Consul helper verification is accepted only through the existing scheduled/manual Docker-enabled Ubuntu workflow (`.github/workflows/docker-integration.yml`, job `consul-integration`) or an explicitly container-only harness.

```bash
# Test-first proof: add the regressions and confirm red before implementation.

# Ordinary unit and race suites must be listener-free. These are the same
# package sets used by .github/workflows/ci.yml.
go test ./pkg/...
go test -race ./pkg/... ./cmd/...

# Focused leader regressions, repeated to expose listener leaks and duplicate
# side effects. The no-duplicate plan/apply/reconcile test uses inert/stub seams.
go test -count=1 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness|TestNoChangeApplyPersistsConfigSnapshotForRestart' -v
go test -count=10 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness' -v

# Compile-only integration check in ordinary CI.
go test -run '^$' ./test/integration/...

# Accepted real-Consul helper verification: run in the Docker-enabled Ubuntu
# workflow, not as a host-direct helper on Windows. Trigger via the
# docker-integration.yml workflow_dispatch/schedule, or run the equivalent
# command inside a disposable Docker-enabled CI/container job:
make integration
make consul-integration

# Equivalent focused invocation for a container-only CI job, selecting the two
# Docker-backed helper tests without running them on the owner Windows host.
HELIOS_CONSUL_FAULT_TESTS=1 go test -v -count=1 -timeout 900s ./test/integration/... -run 'TestBootstrapConsul(CrashExpiryAndLockDelayRecovery|WaiterRecoversAfterExpiry)$'
```

On Windows, run only the targeted ordinary leader test repeatedly and compare `Get-NetFirewallRule`/`Get-NetFirewallApplicationFilter` output for `leader.test.exe` before and after the fix. The post-fix result must contain no new rules, and the test process must not bind `:2222`; detect a pre-existing bind explicitly rather than treating a failed bind as success. Do not set `HELIOS_CONSUL_FAULT_TESTS=1` or run the helper-using Consul tests as a host-direct Windows verification path. On Linux, verify that unit/race jobs expose no metrics-port listener and that Docker integration runs leave no helper containers or networks with the current run label.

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
- Running real-Consul helper tests directly on the owner Windows host or making host-direct helper execution an accepted verification path.
- Rewriting unrelated tests or adding new long-lived host daemons.
- Duplicating HELIOS-222/231 acceptance criteria instead of adding process/listener isolation evidence.
- Broad Windows CI enablement beyond the listener/firewall verification required here; a new Windows CI lane would need separate runner/image ownership.

### Verification evidence

Record on the implementing issue: red pre-fix regression output, green post-fix `go test ./pkg/...`, `go test -race ./pkg/... ./cmd/...`, focused repeated leader-test output, `make integration`/`make consul-integration` results from the Docker-enabled Ubuntu workflow, the focused two-test output from a container-only job, Windows firewall/listener evidence, and a final `docker ps -a --filter label=helios-consul-fault` / `docker network ls --filter label=helios-consul-fault` check showing no residual helper resources. Include the helper image/build identity, network name, labels, readiness timing, kill mechanism, captured logs, and cleanup result.