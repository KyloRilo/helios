# Helios Test Process Isolation Backlog

**Status:** Proposed for review
**Last reviewed:** 2026-12-23
**Scope:** One P1 tech-debt task that keeps ordinary test execution listener-free and free of OS security/permission prompts on every supported development and CI host, and replaces long-lived host test helpers with a dedicated containerized helper, preserving existing no-op, reconciliation, crash-recovery, and explicitly allowed short-lived CLI test behavior.
**Implementation plan:** [2026-12-23-test-process-isolation-plan.md](2026-12-23-test-process-isolation-plan.md)

## Review baseline

Checked against `origin/master` at `a1197d1b62ad3b6d4d3a4a8cd84897b5160db0d3`, existing backlog batches, open and closed GitHub issues, all pull requests, and local/remote branches on 2026-12-23:

- HELIOS-313 is unallocated in `docs/backlog/`, issue titles/bodies, PR titles, and local/remote branches. HELIOS-301 and HELIOS-302 are allocated in merged PR #128; HELIOS-303 through HELIOS-312 are allocated in `2026-12-23-first-class-secret-resources.md`. This batch therefore uses HELIOS-313 and must be renumbered before merge if another branch claims it first.
- HELIOS-222 (#35, phase 12, open) owns leader-gated reconciliation and the existing requirement that repeated reconciliation of unchanged state creates no duplicate operations or resources.
- HELIOS-231 (#39, phase 13, open) owns the real Docker lifecycle release gate, including no-op reapply after a successful deployment and no provider mutations from that reapply.
- This story is additive to #35/#39: it supplies process-isolated regression evidence and removes host test side effects. It does not redefine reconciliation, plan/apply, or Docker lifecycle product behavior.
- CI runs `go test ./pkg/... ./cmd/...`, `go test -race ./pkg/... ./cmd/...`, and integration compilation in `.github/workflows/ci.yml`. Docker integration and real-Consul fault suites run in scheduled/manual jobs in `.github/workflows/docker-integration.yml`, with the `consul-integration` job executing `make consul-integration` on Docker-enabled Ubuntu. Until the leader test fix lands, local `go test ./pkg/... ./cmd/...` is not a safe pre-fix reproduction path because non-stub leader tests can start a host listener.
- The Makefile's `make ui` target remains `go run ./cmd/ui/`, a local interactive TUI. It is explicitly exempt from containerization.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, developer safety, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this batch

A story is complete only when:

1. Pre-fix regressions run only in a disposable CI/container job; ordinary unit and race commands are used only after the suite is listener-free.
2. Every non-stub test leader/actor construction path is audited and listener-free; inert stubs remain inert and future additions are guarded.
3. Repeated unchanged plan/apply/reconcile passes are proven not to duplicate provider mutations, operation records, or process starts without requiring a non-stub leader.
4. The Consul crash helper is a separate container command with Docker-only lifecycle, a container-reachable Consul address, preserved timing semantics, and exact cleanup of its container, run-labelled network/resources, and image retention.
5. Production metrics serving remains covered by a real containerized leader smoke test while unit tests remain listener-free. The smoke test is metrics-only: readiness means containers/processes up and a successful scrape, not leader readiness/hydration/Raft. It inherits the entrypoint token from `bin/docker/leader-entrypoint.sh:44`, uses a run-labelled metrics network and a recorded leader image identity, and verifies exact network/image cleanup or a documented labelled retention policy.
6. Cross-platform ordinary unit/race results demonstrate no host listener, elevation, firewall/security exception, or OS permission change is required, with optional OS-specific observations recorded separately from Docker-backed integration results; host-direct long-lived helper execution is never an accepted path.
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

All references below were re-checked against `origin/master` at `a1197d1b62ad3b6d4d3a4a8cd84897b5160db0d3`:

- `pkg/service/leader/leader.go:996-1107`, `NewLeader`, computes `normalLeader := !args.Stub && args.Conf != nil && args.Conf.ManifestPath == ""` at line 1016, skips the manifest/bootstrap early return, and calls `actor.NewActorSysController` at lines 1092-1099. `leader.go:1304` contains a second production `NewActorSysController` call in the bootstrap path.
- `pkg/controller/actor/actor.go:121-145`, `NewActorSysController`, defaults zero `MetricsPort` to `2222` at lines 130-133, builds `OtelConfig`, and calls `initOtel` at line 140.
- `pkg/controller/actor/otel.go:34-80`, `initOtel`, creates a Prometheus handler and starts `http.ListenAndServe(fmt.Sprintf(":%d", port), mux)` in a goroutine at lines 71-80. Listener startup errors are discarded, so a failed bind is silent.
- `internal/testutil/consul/helper.go:20-24` defines the `HelperProcess{Cluster, Session, PID}` handshake. `helper.go:26-45`, `RunHelperProcess`, acquires the bootstrap lock and blocks. `helper.go:47-81`, `StartHelperProcess`, currently returns `*exec.Cmd` and re-executes `os.Args[0]` as a host helper.
- `pkg/controller/consul/bootstrap_lock.go:136-143` creates the session with `BootstrapLockSessionTTL = 15s`, `SessionBehaviorRelease`, and `BootstrapLockSessionLockDelay = 1s`. `bootstrap_lock.go:151-185` starts `maintainSession` in a goroutine; `maintainSession` at lines 210-243 renews every TTL/2 (7.5s) until the process/lease stops, and the goroutine stops renewal/destroys the session when it exits. `AcquireBootstrapLock` returns a lease whose `Lost()` combines lock loss and session loss at lines 432-437; `Release` at lines 495-506 unlocks and stops renewal. Therefore `RunHelperProcess` keeps the session alive only while its process is alive. Killing that process stops renewal and Consul invalidates the session after the TTL, after which the lock-delay/handoff semantics apply.
- `test/integration/bootstrap_consul_fault_test.go:22-27`, `TestMain`, dispatches `consul.RunHelperProcess` whenever `HELIOS_CONSUL_HELPER=1`, before and independently of `-run` filtering. `bootstrap_consul_fault_test.go:29-34` contains `TestHelperProcessBootstrapLock`. The final design removes both the `TestMain` and helper test entirely, leaving no helper dispatch in the test binary; `-run` is not a helper guard.
- `test/integration/bootstrap_consul_fault_test.go:376-419`, `TestBootstrapConsulCrashExpiryAndLockDelayRecovery`, and `bootstrap_consul_fault_test.go:496-520`, `TestBootstrapConsulWaiterRecoversAfterExpiry`, call `StartHelperProcess` and use `cmd.Process.Kill`/`Wait` against a host process.
- `internal/testutil/consul/docker.go:17` defines `LabelKey = "helios-consul-fault"`; `docker.go:42-50` exposes `TestCluster{RunID, Image, Network, Nodes, Addrs}`. `docker.go:52-106`, `StartCluster`, creates the run-labelled network at lines 75-81, attaches Consul nodes at lines 92-99, and gives them `consul-server-N` aliases at lines 95-96 and 109-111. `docker.go:117-122` uses `docker port` to build `TestCluster.Addrs` as host-mapped `http://127.0.0.1:<random>` addresses; `docker.go:134-144` is `hostPort`. Those host addresses are not reachable from a helper container on `TestCluster.Network`.
- `internal/testutil/consul/docker.go:263-280`, `TestCluster.Cleanup`, removes run containers and the network. `docker.go:315-343`, `CleanupLabelled`, removes only resources carrying the exact run ID label.
- `cmd/cli/main_test.go:184-220`, `TestCLIExitsNonZeroOnProviderInitializationFailure`, is a short-lived bounded CLI self-exec (`exec.Command(os.Args[0], ...)` with `HELIOS_CLI_HELPER=1` at lines 203-204), waited on with `CombinedOutput` and expected to exit non-zero. `pkg/service/core/core_test.go:142-146` is a benign `TestMain` that only parses flags, runs tests, and exits. Neither is a long-lived helper/daemon and neither is prohibited by this story.
- `Makefile:25-29` defines `unit` and `race` with `./pkg/... ./cmd/...`; `Makefile:31-41` defines integration compile and Docker-backed `integration`/`consul-integration`; `Makefile:65-67` defines `make ui`.
- `.github/workflows/docker-integration.yml` has a scheduled/manual `consul-integration` job on `ubuntu-latest` running `make consul-integration`; it is the accepted Docker-enabled path for real-Consul helper tests. There is no `.github/workflows/consul-integration.yml` on this baseline; the job of that name lives in `docker-integration.yml`.
- `bin/docker/leader-entrypoint.sh:43-44` exports `CONSUL_HTTP_ADDR=127.0.0.1:8500` and `CONSUL_HTTP_TOKEN="$CONSUL_MGMT_TOKEN"` immediately before `exec ./leader` at line 57. The leader inherits the management token from the entrypoint; the smoke test must not override `CONSUL_HTTP_TOKEN` or require a separate leader token env. Token values must not appear in retained logs or artifacts.

#### Package-wide leader/actor construction audit

The issue must include and maintain an audit of every test `NewLeader`, `NewActorSysController`, and `initOtel` call site. The current baseline is:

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

The table covers every test-file call site under `pkg/service/leader`; it does not claim there are no production callers. Production callers are `pkg/service/leader/leader.go:1092` and `:1304`, `pkg/controller/actor/actor.go:140`, `cmd/leader/leader.go:124`, and `cmd/worker/worker.go:48`. Production defaults must remain intact and be covered by a containerized production metrics smoke test. Acceptance must cover future test additions too: a package-local AST/static audit or equivalently reviewable inventory must fail when a new non-stub construction lacks the telemetry/no-listener seam.

### Owner rule

Only the CLI and interactive TUI may run directly on the host as long-lived products. Leader, worker, daemon, and integration-test helper processes must run as containerized workloads. Tests must not bypass this boundary by re-executing the test binary as a long-lived host helper daemon, by binding host listeners as a side effect of production component construction, or by falling back to a host helper when Docker is unavailable.

This rule does not ban every `os.Args[0]` use. `TestCLIExitsNonZeroOnProviderInitializationFailure` is an explicitly allowed short-lived, bounded CLI exit-path test with `CombinedOutput` and a required non-zero exit; `pkg/service/core/core_test.go:142-146` is an explicitly allowed benign `TestMain`. Ordinary in-process unit tests remain valid when they do not open listeners, spawn long-lived host daemons, or trigger operating-system security/permission controls.

### Current gap

There are two host-process leaks in the test suite:

1. Non-stub normal leader test construction reaches `initOtel`, which starts a Prometheus `http.ListenAndServe` on `:2222`. This is present in both `TestNormalLeaderInitializesRegistryStoresAndReadiness` and `newDurableHistoryLeader`. Building and running that test binary therefore executes a host service with a local network listener, which can trigger operating-system security and permission controls. A Windows firewall prompt/rule for `leader.test.exe` is one observed symptom, not the defect boundary or the only platform behavior to guard.
2. `StartHelperProcess` starts the test binary itself and leaves it running until the test kills it. The two Consul crash/waiter tests therefore run a long-lived helper process directly on the host, and the helper currently receives a host-mapped Consul address.

The helper lifecycle is a test contract, not just a process-spawn detail. The dedicated helper must keep the managed session renewing while it is alive, emit the session in the handshake, and preserve crash semantics when it is killed. The test harness must verify renewal before the kill, observe exit with Docker, and confirm session invalidation/lock handoff through the existing timing assertions. A graceful stop path, if implemented, must stop renewal/release only when explicitly requested; crash tests must use kill, not a graceful release that would change lock-delay semantics.

Separately, repeated unchanged plan/apply/reconcile paths must not create duplicate provider mutations, operations, or process starts. HELIOS-222 (#35) owns stable reconciliation behavior and HELIOS-231 (#39) owns the Docker lifecycle no-op gate. This story owns the listener/process isolation and regression evidence that ties those invariants to host-side effects.


### Scope

Use a test-first red/green/refactor approach. First add regressions in a disposable CI/container job that fail against the current listener/process leaks and capture the expected zero-side-effect behavior. Then make test construction listener-free and replace the test-binary helper with a dedicated containerized helper command while preserving the exact kill, session-expiry, lock-delay, and recovery semantics. Refactor only enough to keep the tests readable and the production path intact.

For the leader path, add a concrete but minimally prescriptive telemetry seam. One acceptable design is to inject a metrics/telemetry factory or listener factory through `LeaderArgs`/actor construction so normal leader setup can run with metrics disabled or backed by a no-op listener. Another is an explicit no-listener/metrics flag. The design choice remains open, but the seam must let every non-stub test construct the normal-leader path while asserting that no listener starts. Production behavior must retain the default `:2222` metrics listener when no test override is supplied, and a real containerized leader smoke test must prove that default remains functional.

The seam must also address test isolation: a test must detect pre-existing `:2222` bind conflicts rather than treating a silent bind failure as success, must not use `t.Parallel()` for tests that touch process-wide telemetry or port state, must avoid global Prometheus registry collisions (for example with an injected/isolated registry or gatherer), and must serialize any remaining process-wide state.

For the helper path, use a dedicated `cmd/consul-test-helper` command (or equivalent documented container command) built from current repository source into a multi-stage Docker image. Its main validates required environment, calls the existing `RunHelperProcess` semantics, emits the same JSON handshake, and blocks. The integration test binary no longer re-executes itself and no longer has helper mode. The test harness starts the helper container on `TestCluster.Network`, reads the handshake from Docker logs, kills/waits through Docker, and removes the exact helper container and run-labelled resources. The host-mapped `TestCluster.Addrs` must not be passed to the helper; use an explicit in-network Consul address such as `http://consul-server-1:8500`.

### Acceptance criteria

The story has two explicit acceptance parts. Both are required.

#### Part 1 — Listener-free leader tests and no duplicate side effects

- [ ] Red tests run only in a disposable CI/container job and fail on the current tree by detecting listener/process side effects from **both** `TestNormalLeaderInitializesRegistryStoresAndReadiness` and `newDurableHistoryLeader`. Detection may use an injected listener/telemetry factory that fails on use or a port/listener assertion. The test must distinguish a real listener from an already-in-use port. OS firewall/security-rule comparisons may supplement diagnosis but are not the acceptance gate.
- [ ] A concrete injectable metrics/telemetry seam exists. One acceptable implementation is a factory passed through leader/actor construction that can create disabled/no-op metrics and listeners for tests while production defaults to the existing `MetricsPort`/`2222` listener. Another is an explicit listener enable flag. The seam must expose whether a listener was started, not merely suppress its error.
- [ ] Every non-stub test construction, including both active leak sites in the audit table, supplies the no-listener/telemetry override. The targeted normal-leader construction regression still exercises normal-leader setup with empty `Conf.ManifestPath`, but causes no `http.ListenAndServe` on `:2222` or any other host listener.
- [ ] All currently stubbed call sites remain inert (`leader_test.go:22`, `:121`, `:135`, `:305`; `hydration_test.go:97`; `plan_apply_test.go:77`). A current/future construction audit covers every test `NewLeader`/`NewActorSysController`/`initOtel` call site under `pkg/service/leader`, separately lists production construction paths, and fails future non-stub additions without the seam.
- [ ] Ordinary unit tests fail if a listener/metrics factory is invoked unexpectedly. Metrics can be exercised through an in-memory/test handler, and the test path must avoid global Prometheus registry collisions (for example by injecting a fresh registry/gatherer or avoiding registration).
- [ ] Tests that touch port or process-wide telemetry state do not use `t.Parallel()` and are serialized where needed. Verification explicitly checks for pre-existing `:2222` binds, fails on unexpected bind attempts, and does not rely on `ListenAndServe`'s discarded error.
- [ ] Repeated unchanged `PlanUpdate` calls are no-ops and do not mutate provider state, operation state, or process/listener counts.
- [ ] Repeated unchanged `ApplyPlan` and reconciliation passes produce zero provider create/start/stop/remove mutations, zero duplicate operation records/submissions, and zero additional process or listener starts after the initial convergence. The test must count these side effects across at least three consecutive unchanged passes, not merely assert one no-op plan.
- [ ] The unchanged plan/apply/reconcile regression does not require constructing a non-stub leader. It uses an inert controller or stub/fake actor/provider/leader seams, for example the existing `newPlanTestLeader`/`newHydrationTestLeader` stub pattern, a fake `infra.Provider`, and recording operation coordinator/store fakes. Only targeted listener-free construction regressions may construct a normal non-stub leader, and they must use the telemetry seam.
- [ ] A real containerized leader smoke test uses the production image/build path (`bin/docker/leader.Dockerfile` and `cmd/leader`) with a test-specific minimal config and an explicitly documented production-like dependency topology, not implicit local-dev fixture assumptions. The leader uses the unmodified production entrypoint with a non-empty `CONSUL_RETRY_JOIN`, starts and waits for its own local Consul agent, and inherits `CONSUL_HTTP_ADDR=127.0.0.1:8500` plus the management token from `bin/docker/leader-entrypoint.sh:43-44` immediately before `exec ./leader`. The test Consul server is configured with that same token via test-specific config. The leader must not override `CONSUL_HTTP_TOKEN`, require a separate leader token env, rely on an injected external `CONSUL_HTTP_ADDR`, or use a bare dev-Consul sidecar; token values must be redacted from retained logs/artifacts. `VAULT_ADDR` is unset and a minimal raft config is supplied. It starts without the test no-listener override and listens on `0.0.0.0:2222` inside the container.
- [ ] The smoke test is metrics-only, not a full leader-readiness test. Readiness means the Consul/leader/curl containers are running and the metrics scrape succeeds; it must not require `leader.Ready()`, successful `Hydrate`, complete Raft leadership, or seeded desired/resource/leader-config state. Because `NewLeader` starts metrics before `WaitAndOrganize`/`Hydrate`, metrics may serve while hydration/Raft is still progressing or degraded; a live leader that remains unhydrated is acceptable for this test. Do not assert that singleton Raft bootstrap succeeds as a gate.
- [ ] The metrics scrape uses a temporary curl container on the same network and returns HTTP 200 with non-empty Prometheus content and the expected production `target_info`/service identity (and any startup Helios metric family that is available without requiring a specific value). A missing listener or wrong/missing metric identity is `PRODUCT_FAILURE`; image build/pull, network, Consul server/local-agent startup, leader container start, and scrape-connection failures are `ENV_SETUP_FAILURE` with logs.
- [ ] The metrics topology records exact identities and cleanup: create `helios-metrics-<runID>` with an explicit run label (for example `consul.LabelKey=RunID`), record its network ID/name, and verify exact removal by that identity rather than name-only or broad label sweeps. Build `helios-leader-metrics:<runID>` with run identity/label, record its exact image ID, and verify either exact image removal or a documented labelled retention/cache policy including label and prune timing. Record and verify retention/removal for the base Consul image and temporary curl image too; no run-labelled containers, networks, or images may remain, and no host leader/helper/long-lived daemon is used.
- [ ] Ordinary local unit and race verification is cross-platform and uses the full CI package sets `./pkg/... ./cmd/...` on each supported host OS. Repeated post-fix runs must start no host listener, require no elevation or firewall/security exception or other OS permission change, and trigger no operating-system security/permission prompt or control. Verification must observe listener/bind behavior directly and must not treat a silently discarded bind failure as success. Host-direct Consul helper tests are not an acceptable verification path on any OS. Optional OS-specific firewall/security-rule observations may be recorded as supplementary evidence only; they are non-gating and cannot substitute for the cross-platform listener/permission gate.
- [ ] The regression coverage names and cross-links HELIOS-222 (#35) for reconciliation and HELIOS-231 (#39) for no-op reapply/Docker lifecycle behavior rather than duplicating those stories.

#### Part 2 — Containerized Consul crash helper

- [ ] The recommended helper is a dedicated `cmd/consul-test-helper` binary/command whose main validates required environment, calls `internal/testutil/consul.RunHelperProcess`, emits the same JSON handshake, and blocks. An equivalent container command is allowed only if it is a separate binary/container and does not re-exec the test binary.
- [ ] `internal/testutil/consul/helper.go` no longer exposes the current host `StartHelperProcess(...) (*exec.Cmd, HelperProcess, error)` contract. The replacement is container-oriented: a helper handle/config records container ID/name, run ID, image identity, network, and in-network Consul address, with `Wait`, `Kill`, `Logs`, and `Remove` semantics backed by `docker kill`/`wait`/`logs`/`rm` or the Docker API. Tests must not receive `*exec.Cmd` or `*os.Process` and must not call `cmd.Process.Kill`/`Wait`.
- [ ] `test/integration/bootstrap_consul_fault_test.go` removes `TestMain` and `TestHelperProcessBootstrapLock` entirely, and no helper-mode dispatch remains in the test binary. The integration package no longer imports or launches a test-binary helper path. Ordinary unit/race packages must not import or launch the helper. With no helper env set, the integration test binary runs its normal tests; there is no helper branch to reach and no host fallback.
- [ ] The helper image/build strategy is concrete and testable: a dedicated multi-stage Dockerfile/target builds the helper command from current repository source; the story records PATH/entrypoint, build context/target/invocation, environment, labels, image naming (for example `helios-consul-crash-helper:<runID>`), image ID/digest logging, and retention/cleanup policy. The default must not bind-mount a host-built test binary.
- [ ] The container environment contract is explicit and validated by the helper command. It includes `HelperAddrEnv`, `HelperClusterEnv`, and `HelperGate` only if the dedicated command still needs it. Missing/invalid env exits non-zero before helper work. The parent test never sets `HelperGate=1` and never starts a host helper. Equivalent commands must provide the same contract.
- [ ] The helper starts with `docker run -d` (or Docker API equivalent) on `TestCluster.Network`, with a unique run-labelled name, `consul.LabelKey=RunID`, and an in-network Consul address such as `http://consul-server-1:8500` (or another explicit address on that network). It must not use host-mapped `TestCluster.Addrs`. Acceptance asserts the helper env and verifies lock acquisition over `TestCluster.Network`; host API clients continue using `Addrs`.
- [ ] Startup is bounded and deterministic: the harness polls Docker logs for the valid JSON `HelperProcess{Cluster, Session, PID}` handshake until the existing 15-second helper startup bound. Readiness means the lock was acquired and a session is present. Missing/malformed handshake, early container exit, or timeout fails with container logs attached.
- [ ] The helper lifecycle preserves session renewal while the helper container is alive. The dedicated command must not return after the handshake: it stays alive so the managed session renewal goroutine started by `AcquireBootstrapLock` continues renewing the 15-second session (TTL/2 interval) and keeps the lease/session valid. The harness must not acquire a second lock or race the helper for the same session.
- [ ] Before the crash kill, a lifecycle check proves renewal is occurring, not merely that a process exists. Acceptable evidence includes observing the session still present/renewed after at least one renewal interval or the full 15-second TTL, combined with helper logs showing no renewal failure. The exact method is recorded in the plan/issue.
- [ ] The crash path uses `docker kill` (or equivalent hard stop), not a graceful release that would change lock semantics. After the kill, `docker wait`/`inspect` observes process exit, logs are captured, and the harness verifies renewal has stopped and the session is invalidated. The existing 45-second session disappearance assertion, `BootstrapLockSessionLockDelay` with 250ms tolerance, replacement acquisition within 45 seconds, and `WaitForBootstrapRelease` 45-second bound must pass. No `*exec.Cmd` or `*os.Process` handle is used.
- [ ] Helper tests include explicit lifecycle cases for renewal before kill, exit/kill stopping renewal, no duplicate lock acquisition, session invalidation and lock-delay handoff, replacement acquisition, and waiter recovery. Startup failure, kill, wait, logs, and cleanup failures all fail closed with container logs. Helper image identity, run label, and retention/removal policy are recorded; no run-labelled helper containers, networks, or images remain after cleanup.
- [ ] Helper lifecycle tests use the names and contracts from the plan: `TestConsulTestHelperRequiresConfig` (missing/invalid env and any retained gate fail before lock acquisition), `TestConsulTestHelperRenewsSessionBeforeKill` (handshake session remains alive beyond a renewal interval/TTL), `TestConsulTestHelperKillInvalidatesSession` (hard kill, exit observed, session nil within 45s), `TestHelperContainerIdentityAndCleanup` (exact ID/labels/network and cleanup on success/failure/timeout/kill), and `TestIntegrationPackageHasNoHelperTestMain` (no TestMain or helper dispatch remains). The session ID is taken from the handshake for session checks; the helper is intentionally long-lived until killed, and the container kill must produce the same session-expiry behavior as the old host process kill.
- [ ] `TestBootstrapConsulCrashExpiryAndLockDelayRecovery` invokes only the container helper and preserves its existing assertions: session disappears within 45 seconds, replacement waits at least `BootstrapLockSessionLockDelay` with the existing 250ms tolerance, and replacement acquires within 45 seconds.
- [ ] `TestBootstrapConsulWaiterRecoversAfterExpiry` invokes only the container helper and preserves its `leader.WaitForBootstrapRelease` assertion and the existing 45-second elapsed-time bound.
- [ ] Both named tests fail closed with no host fallback when Docker is unavailable. Existing `ENV_SETUP_FAILURE` behavior is preserved and Docker/environment failures are distinguished from product failures.
- [ ] Cleanup is exact and ordered: capture the helper container ID from start; assert via Docker inspect that it carries `consul.LabelKey=RunID` and is attached to exactly `TestCluster.Network`; after success, failure, kill, or timeout, capture logs, kill/wait/remove that exact helper ID, assert it is gone, assert no containers/networks/images for the current run label remain, then let cluster cleanup remove the run network and Consul nodes. Do not remove by broad name patterns or ambient labels; fail on cleanup failure. The helper image is recorded with its run label and exact image ID, then either removed exactly or covered by a documented labelled retention/cache policy (label, prune timing, and verification) so no run-labelled images remain.
- [ ] `make ui`/`cmd/ui` remains a local interactive TUI exception. Only the CLI and interactive TUI may run on the host as long-lived products.

### TDD plan

1. **Red — isolated listener reproduction.** In a disposable CI/container job, add the injectable listener/telemetry seam only as far as needed to observe the current defect, then write/execute tests that prove both non-stub normal-leader construction sites currently start a listener and that the test environment reports any pre-existing `:2222` bind. Record failure evidence there. Do not run the leaky test on a local development host of any OS; use disposable CI/container evidence or existing captured evidence.
2. **Red — package-wide construction audit.** Add the audit that enumerates test-file `NewLeader`/`NewActorSysController`/`initOtel` call sites under `pkg/service/leader` separately from production construction paths and classifies stub versus non-stub. Confirm both non-stub leader test paths fail the no-listener assertion and existing stub paths remain inert. Include a future-addition guard.
3. **Red — no-duplicate regression.** Using a stub/inert leader/controller and recording fakes, write repeated unchanged plan/apply/reconcile tests that count provider mutations, durable operation records/submissions, and process/listener starts across at least three consecutive unchanged passes. Demonstrate the current failure or capture missing counter coverage; do not construct a non-stub leader for this test.
4. **Red — dedicated helper contract.** Add tests that require a separate helper binary/container, no `TestMain`/`TestHelperProcessBootstrapLock`, no test-binary helper mode, an in-network Consul address, bounded Docker-logs readiness, Docker kill/wait/logs/rm, and exact cleanup. Demonstrate the current host re-exec path fails these assertions in a disposable CI/container environment only.
5. **Green — minimal implementation.** Implement the no-listener/telemetry seam, construction audit and counting/fakes harness, dedicated helper command/image/testutil API, removal of TestMain/helper-specific test, and exact cleanup required by the tests. Keep production defaults (`:2222` when metrics are enabled), reconciliation semantics, and lock timing behavior unchanged.
6. **Refactor — isolate and document.** Remove host-fallback hooks, make Docker lifecycle/readiness/kill/log/cleanup helpers reusable, document image/entrypoint/env/readiness, and ensure test isolation for parallel tests, global registries, and port conflicts. Re-run focused tests repeatedly before full suites.
7. **Evidence.** Attach red/green output from disposable CI/container jobs, cross-platform ordinary unit/race output with no host listener or OS security/permission prompts/changes, optional non-gating OS-specific observations, Docker-enabled CI job evidence, production metrics scrape output, helper image/build identity, and final exact-ID/label cleanup checks to the implementing issue. For the metrics smoke test, record the unmodified entrypoint's inherited-token flow (without token values), metrics-only readiness/scrape results, the `helios-metrics-<runID>` network label and exact network ID, `helios-leader-metrics:<runID>` image ID, and verified exact removal or documented labelled retention for the metrics network, leader image, base Consul image, and curl image. State explicitly that no run-labelled containers, networks, or images remain.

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

#### Block B — Docker-enabled CI or container-only harness only (any host OS)

```bash
# Accepted real-Consul helper verification, via the scheduled/manual
# consul-integration job in .github/workflows/docker-integration.yml (Ubuntu)
# or an equivalent explicitly Docker-enabled disposable CI/container job on
# any supported host OS. Real networking never uses a host leader/helper.
make integration
make consul-integration

# Focused helper tests, only inside that Docker-enabled CI/container job. The
# helper itself must be a container; never set this env for a host-direct run
# on any OS.
HELIOS_CONSUL_FAULT_TESTS=1 go test -v -count=1 -timeout 900s ./test/integration/... -run 'TestBootstrapConsul(CrashExpiryAndLockDelayRecovery|WaiterRecoversAfterExpiry)$'

# Production-default metrics smoke test (name may be finalized during
# implementation and recorded on the issue), run only in the same container CI.
go test -v -count=1 -timeout 300s ./test/integration/... -run '^TestContainerizedLeaderServesMetricsWithProductionDefaults$'
```

#### Block C — optional OS-specific security-control evidence (post-fix ordinary tests only, non-gating)

This block is optional. It may be run on Windows, macOS, or Linux after the cross-platform listener/permission gate passes, using only post-fix targeted ordinary leader tests. On Windows, compare `Get-NetFirewallRule`/`Get-NetFirewallApplicationFilter` output for `leader.test.exe` before and after repeated runs; on macOS/Linux, use the equivalent host firewall/security-control observation where available. The expected observation is no new rules, exceptions, prompts, elevation, or permission changes, and no `:2222` bind. Detect a pre-existing bind explicitly rather than treating a failed bind as success. Do not set `HELIOS_CONSUL_FAULT_TESTS=1`, do not run helper-using Consul tests, and do not run the leaky pre-fix test on a local host. These observations are supplementary and cannot replace Block A or Block B. If pre-fix OS-specific evidence is ever needed, use a disposable CI/container environment with explicit owner approval and preserve it separately.

Environment note: Docker-dependent verification must run in the Docker-enabled workflow or an explicitly container-only environment. Unit/race tests must not require Docker. The cross-platform local unit/race gate and the Docker-backed real-networking gate are independent required checks; optional OS-specific observations never satisfy either one. Record each result separately and accurately, and do not treat an unrun required gate as passing.

### Relationship to existing work

| Existing story or issue | Relationship |
|---|---|
| HELIOS-222 (#35) | Owns leader-gated reconciliation and no duplicate operations/resources on unchanged state. This story supplies process/listener isolation and regression evidence for repeated plan/apply/reconcile using inert/stub seams. If the regression proves a reconciliation product defect, fix it under #35 rather than broadening this story. |
| HELIOS-231 (#39) | Owns Docker lifecycle no-op reapply and end-to-end verification. This story supplies the listener-free and Docker-only helper harness so #39's evidence is not polluted by host re-exec helpers or OS security/permission prompts. If the Docker lifecycle suite proves a product defect, fix it under #39. |
| HELIOS-257 (#70) | Owns coordination failure injection; this story does not replace those scenarios. |
| HELIOS-298 (#118) | Exercises real Consul fault behavior; helper containerization must preserve those test semantics. |
| `make ui` | Interactive local TUI exception; remains unchanged. |

### Out of scope

- Starting implementation before the owner authorizes it, including in this backlog-proposal branch.
- Changing production reconciliation, default leader metrics serving, or Docker lifecycle behavior except for a proven testability seam. Production metrics must still default to `:2222` when enabled.
- Containerizing the CLI or interactive TUI. `make ui` remains a local interactive exception.
- Running real-Consul helper tests, real-networking tests, or any leaky pre-fix listener reproduction directly on a local development host of any OS, or making host-direct helper execution an accepted verification path.
- Prohibiting the explicitly allowed short-lived `TestCLIExitsNonZeroOnProviderInitializationFailure` self-exec at `cmd/cli/main_test.go:203-204`, or the benign `pkg/service/core/core_test.go:142-146` `TestMain`. Only long-lived host helper/daemon behavior is prohibited.
- Rewriting unrelated tests or adding new long-lived host daemons.
- Duplicating HELIOS-222/231 acceptance criteria instead of adding process/listener isolation evidence.
- Treating an OS-specific firewall/security observation as a mandatory gate or as a substitute for cross-platform listener/permission verification.
- Broad OS-specific CI enablement beyond the required Docker-enabled job; a new runner/image lane would need separate ownership.

### Verification evidence

Record on the implementing issue: red pre-fix regression output from a disposable CI/container job, the package-wide construction audit, green post-fix cross-platform ordinary `go test ./pkg/... ./cmd/...` and `go test -race ./pkg/... ./cmd/...` with no host listener, elevation, firewall/security exception, or OS permission change, focused repeated leader-test output, `make integration`/`make consul-integration` results from a Docker-enabled CI or container-only job, focused two-test output from a container-only job, production-default metrics scrape evidence, optional non-gating OS-specific security-control observations, and final exact-ID/label cleanup checks. Include the helper image/build identity and retention policy, network name, in-network Consul address, labels, readiness timing, kill/wait exit, captured logs, and cleanup result. For metrics, record that `bin/docker/leader-entrypoint.sh:43-44` supplied the localhost Consul address and inherited management token, that the leader `CONSUL_HTTP_TOKEN` was not overridden and no separate token env was required, and that retained evidence contains no token values. Record that the smoke test is metrics-only (containers/processes up plus scrape, with no requirement for `leader.Ready()`, `Hydrate`, Raft leadership, or seeded state), the exact `helios-metrics-<runID>` label/network ID, exact `helios-leader-metrics:<runID>` image ID, and exact removal or labelled retention/prune verification for that network/image, the base Consul image, and the curl image. Explicitly verify that no run-labelled containers, networks, or images remain for the run.
