# Helios Test Process Isolation Backlog

**Status:** Proposed for review
**Last reviewed:** 2026-12-23
**Scope:** One P1 tech-debt task that keeps ordinary test execution listener-free and containerizes integration-test helper processes, preserving existing no-op, reconciliation, and crash-recovery guarantees.

## Review baseline

Checked against `origin/master` at `0be62c6`, existing backlog batches, open and closed GitHub issues, all pull requests, and local/remote branches on 2026-12-23:

- HELIOS-313 is unallocated in `docs/backlog/`, issue titles/bodies, PR titles, and local/remote branches. HELIOS-301 and HELIOS-302 are allocated in merged PR #128; HELIOS-303 through HELIOS-312 are allocated in `2026-12-23-first-class-secret-resources.md`. This batch therefore uses HELIOS-313 and must be renumbered before merge if another branch claims it first.
- HELIOS-222 (#35, phase 12, open) owns leader-gated reconciliation and the existing requirement that repeated reconciliation of unchanged state creates no duplicate operations or resources.
- HELIOS-231 (#39, phase 13, open) owns the real Docker lifecycle release gate, including no-op reapply after a successful deployment and no provider mutations from that reapply.
- This story is additive to #35/#39: it supplies process-isolated regression evidence and removes host test side effects. It does not redefine reconciliation, plan/apply, or Docker lifecycle product behavior.
- Current CI runs `go test ./pkg/... ./cmd/...`, `go test -race ./pkg/... ./cmd/...`, integration compilation, and scheduled/manual Docker integration workflows. This story requires listener/container isolation in those paths, not a replacement test suite.
- The Makefile's `make ui` target remains `go run ./cmd/ui/`, a local interactive TUI. It is explicitly exempt from containerization.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, developer safety, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this batch

A story is complete only when:

1. The regression is reproduced by a test before the fix.
2. Ordinary unit and race tests are listener-free and do not create host firewall rules.
3. Repeated unchanged plan/apply/reconcile passes are proven not to duplicate provider mutations, operation records, or process starts.
4. The Consul crash helper runs only in Docker while preserving session expiry, lock-delay, recovery, and cleanup semantics.
5. Windows listener/firewall evidence, normal unit/race results, and Docker-backed integration results are recorded separately and accurately.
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

- `pkg/service/leader/review_regression_test.go:89-131`, `TestNormalLeaderInitializesRegistryStoresAndReadiness`, constructs a non-stub leader through `leader.NewLeader(t.Context(), LeaderArgs{Conf: &model.LeaderConfig{Name: "leader-1", ClusterName: "prod", Host: "127.0.0.1", Port: 16330}, CoreArgs: ...})` with `Conf.ManifestPath` empty.
- `pkg/service/leader/leader.go:996-1108`, `NewLeader`, treats `!args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""` as a normal leader, skips the manifest/bootstrap early return, and calls `actor.NewActorSysController` at `pkg/service/leader/leader.go:1092-1098`.
- `pkg/controller/actor/actor.go:121-145`, `NewActorSysController`, defaults zero `MetricsPort` to `2222`, builds `OtelConfig`, and calls `initOtel`.
- `pkg/controller/actor/otel.go:34-80`, `initOtel`, creates a Prometheus handler and starts `http.ListenAndServe(fmt.Sprintf(":%d", port), mux)` in a goroutine. Listener startup errors are discarded, so a failed bind is silent.
- Because that listener starts unconditionally during ordinary leader test construction, repeated `go test` runs invoke `leader.test.exe` repeatedly. On Windows this produces Windows firewall rules for `leader.test.exe` and leaves tests dependent on host network policy.
- `internal/testutil/consul/helper.go:47-81`, `StartHelperProcess`, uses `exec.Command(os.Args[0])` to re-exec the test binary as a long-lived host helper. `test/integration/bootstrap_consul_fault_test.go:22-27`, `TestMain`, dispatches it via `consul.RunHelperProcess`.
- `test/integration/bootstrap_consul_fault_test.go:376-419`, `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`, and `test/integration/bootstrap_consul_fault_test.go:496-520`, `TestBootstrapConsulWaiterRecoversAfterExpiry`, call that helper and kill the host process to simulate a crash.
- `internal/testutil/consul/docker.go:15-26`, `LabelKey = "helios-consul-fault"` and `StartCluster`/`CleanupLabelled` provide run-labelled Docker container/network ownership that the helper must reuse.
- `Makefile:24-41` defines `unit`, `race`, `integration`, and `consul-integration`; `Makefile:65-67` defines `make ui` as `go run ./cmd/ui/` after unit tests. `make ui` remains an interactive host-side TUI.

### Owner rule

Only the CLI and interactive TUI may run directly on the host. Leader, worker, daemon, and integration-test helper processes must run as containerized workloads. Tests must not bypass this boundary by re-executing the test binary as a host helper daemon or by binding host listeners as a side effect of production component construction.

Ordinary in-process unit tests remain valid when they do not open listeners, spawn host helper daemons, or require firewall access. A test that needs the real Consul network must run its helper as a Docker container attached to that test network, never as `os.Args[0]`.

### Current gap

There are two host-process leaks in the test suite:

1. Normal leader test construction reaches `initOtel`, which starts a Prometheus `http.ListenAndServe` on `:2222`; repeated Windows runs created Windows firewall rules for `leader.test.exe`.
2. `StartHelperProcess` starts the test binary itself and leaves it running until the test kills it. The two Consul crash/waiter tests therefore run a long-lived helper process directly on the host.

Separately, repeated unchanged plan/apply/reconcile paths must not create duplicate provider mutations, operations, or process starts. HELIOS-222 (#35) owns stable reconciliation behavior and HELIOS-231 (#39) owns the Docker lifecycle no-op gate. This story owns the listener/process isolation and regression evidence that ties those invariants to host-side effects.

### Scope

Use a test-first approach. First add regressions that fail against the current listener/process leaks and capture the expected zero-side-effect behavior. Then make test construction listener-free and move the Consul crash helper into Docker while preserving the exact kill, session-expiry, lock-delay, and recovery semantics.

For the leader path, add a safe testability seam for `initOtel`/`NewActorSysController` or the test construction path so unit tests can disable HTTP metrics listening without disabling the rest of the production construction being tested. Keep production metrics serving intact. The regression must count provider mutations, durable operations, and process/listener starts across repeated unchanged `PlanUpdate`, `ApplyPlan`/no-op apply, and reconciliation passes.

For the helper path, replace host re-execution of `os.Args[0]` with a Docker container built or selected by the test utility and attached to the same run-scoped Consul test network. Preserve the helper's JSON session/PID handshake, the ability to kill it at the exact logical point used to simulate a crash, and the existing timing assertions.

### Acceptance criteria

The story has two explicit acceptance parts. Both are required.

#### Part 1 — Listener-free leader tests and no duplicate side effects

- [ ] A regression test fails on the current tree by detecting a metrics listener or process/listener side effect from `TestNormalLeaderInitializesRegistryStoresAndReadiness`, and passes after the fix. Acceptable detection includes an injected listener/metrics factory that fails on use, a port check, or Windows firewall-rule comparison.
- [ ] `TestNormalLeaderInitializesRegistryStoresAndReadiness` constructs a non-stub leader with empty `Conf.ManifestPath` without causing `http.ListenAndServe` on `:2222` or any other host listener. Unit leader construction is listener-free/container-safe.
- [ ] Ordinary unit tests fail if the injected listener/metrics factory is invoked unexpectedly. Metrics can be exercised through an in-memory/test handler; production leader metrics serving remains available when a real containerized leader chooses to start it.
- [ ] Repeated unchanged `PlanUpdate` calls are no-ops and do not mutate provider state, operation state, or process/listener counts.
- [ ] Repeated unchanged `ApplyPlan` and reconciliation passes produce zero provider create/start/stop/remove mutations, zero duplicate operation records/submissions, and zero additional process or listener starts after the initial convergence. The test must count these side effects across at least three consecutive unchanged passes, not merely assert one no-op plan.
- [ ] Ordinary unit and race CI are verified listener-free for the same package set as CI. On Windows, repeated runs must leave no new `leader.test.exe` firewall rules; on Linux CI, no listener may be bound on the metrics port. A silent bind failure is not accepted as proof.
- [ ] The regression coverage names and cross-links HELIOS-222 (#35) for reconciliation and HELIOS-231 (#39) for no-op reapply/Docker lifecycle behavior rather than duplicating those stories.

#### Part 2 — Containerized Consul crash helper

- [ ] `internal/testutil/consul/helper.go` no longer uses `exec.Command(os.Args[0])` or `RunHelperProcess` as a host test-binary entrypoint for the crash/waiter tests. The helper runs only as a Docker container attached to the test Consul network.
- [ ] The container helper preserves the session/PID handshake and can be killed at the same logical point in `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`. That test preserves its session-expiry assertion, lock-delay assertion, and bounded replacement-acquisition timing.
- [ ] `TestBootstrapConsulWaiterRecoversAfterExpiry` invokes the helper only via Docker and preserves its waiter recovery timing assertion, including the 45-second bound.
- [ ] Both named tests invoke the helper only via Docker. There is no host fallback when Docker is unavailable; existing environment-failure behavior is preserved and reported as an environment failure, not a product failure.
- [ ] Helper containers/networks use the run-scoped label/run-ID ownership in `internal/testutil/consul/docker.go`. Success, failure, and timeout paths clean up helper containers and networks, leave no host helper process, and never remove ambient Docker resources.
- [ ] The helper contract documents image/build source, network attachment, labels/run-ID ownership, startup readiness, kill behavior, log capture, and timeout/cleanup behavior.
- [ ] `make ui`/`cmd/ui` remains a local interactive TUI exception. Only the CLI and interactive TUI may run on the host.

### Test-first approach

1. Add the part 1 regression harness first. Run it against the current implementation and record failure evidence: normal leader construction invokes listener/metrics startup, repeated unchanged passes are observable through provider/operation/process counters, and Windows records new `leader.test.exe` firewall rules.
2. Add the part 2 Docker-helper contract tests next. Demonstrate that the current host re-exec path fails the Docker-only assertion because the helper is a child of the host test binary rather than a container attached to the run network.
3. Implement only the isolation seams and helper packaging needed to make those tests pass: injectable listener/metrics startup, Docker-only helper launch/cleanup, and mutation/process-start counters. Do not change reconciliation or deployment product semantics in this story.
4. Re-run the focused tests repeatedly, then run the full unit, race, and Docker integration commands below. Attach command output and Windows firewall before/after evidence to the implementing issue.

### Verification

Run the exact commands from a clean checkout. Docker-dependent verification requires Docker and must be recorded separately from host unit/race checks:

```bash
# Test-first proof: add the regressions and confirm they fail on the current tree.

# Ordinary unit and race suites must be listener-free.
go test ./pkg/...
go test -race ./pkg/... ./cmd/...

# Compile and run the Docker-backed integration suites.
go test -run '^$' ./test/integration/...
make integration
make consul-integration

# Focused real-Consul fault coverage for both helper-using tests.
HELIOS_CONSUL_FAULT_TESTS=1 go test -v -count=1 -timeout 900s ./test/integration/... -run 'TestBootstrapConsul(CrashExpiryAndLockDelayRecovery|WaiterRecoversAfterExpiry)$'

# Focused leader regressions, repeated to expose duplicate side effects.
go test -count=1 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness|TestNoChangeApplyPersistsConfigSnapshotForRestart' -v
go test -count=10 ./pkg/service/leader -run 'TestNormalLeaderInitializesRegistryStoresAndReadiness' -v
```

On Windows, run the targeted leader test repeatedly and compare `Get-NetFirewallRule`/`Get-NetFirewallApplicationFilter` output for `leader.test.exe` before and after the fix. The post-fix result must contain no new rules, and the test process must not bind `:2222`. On Linux, verify that unit/race jobs expose no metrics-port listener and that Docker integration runs leave no helper containers or networks with the current run label.

Environment note: Docker-dependent verification must be run where Docker is available. Unit/race tests must not require Docker. On Windows, record firewall/listener evidence before and after the targeted test; do not treat an unrun Windows check as passing.

### Relationship to existing work

| Existing story or issue | Relationship |
|---|---|
| HELIOS-222 (#35) | Owns leader-gated reconciliation and no duplicate operations/resources on unchanged state. This story supplies process/listener isolation and regression evidence for repeated plan/apply/reconcile. If the regression proves a reconciliation product defect, fix it under #35 rather than broadening this story. |
| HELIOS-231 (#39) | Owns Docker lifecycle no-op reapply and end-to-end verification. This story supplies the listener-free and Docker-only helper harness so #39's evidence is not polluted by host re-exec helpers or firewall prompts. If the Docker lifecycle suite proves a product defect, fix it under #39. |
| HELIOS-257 (#70) | Owns coordination failure injection; this story does not replace those scenarios. |
| HELIOS-298 (#118) | Exercises real Consul fault behavior; helper containerization must preserve those test semantics. |
| `make ui` | Interactive local TUI exception; remains unchanged. |

### Out of scope

- Starting implementation before the owner authorizes it, including in this backlog-proposal branch.
- Changing production reconciliation, leader metrics serving, or Docker lifecycle behavior except for a proven testability seam.
- Containerizing the CLI or interactive TUI. `make ui` remains a local interactive exception.
- Rewriting unrelated tests or adding new long-lived host daemons.
- Duplicating HELIOS-222/231 acceptance criteria instead of adding process/listener isolation evidence.
- Broad Windows CI enablement beyond the listener/firewall verification required here; a new Windows CI lane would need separate runner/image ownership.

### Verification evidence

Record on the implementing issue: the failing pre-fix regression output, post-fix `go test ./pkg/...`, `go test -race ./pkg/... ./cmd/...`, `make integration`, `make consul-integration`, focused two-test output, Windows firewall/listener evidence, and a final `docker ps -a --filter label=helios-consul-fault` / `docker network ls --filter label=helios-consul-fault` check showing no residual helper resources.