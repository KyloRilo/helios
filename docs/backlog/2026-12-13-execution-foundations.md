# Helios Engineering Backlog

**Status:** Active — integration and correctness iteration  
**Last reviewed:** 2026-12-16  
**Scope:** Convert the existing model, construct, provider, and control-plane building blocks into a runnable, safe, end-to-end system.

This backlog supersedes the previous HELIOS-001 through HELIOS-163 delivery tracker and its phase sections. Those stories produced useful implementations, but a code review found that many acceptance criteria were satisfied only by isolated libraries or tests. In several cases the production path still used the old compute stack, had no provider registered, or did not persist the state required by the new abstractions.

The earlier work is not discarded. Existing code may be reused, repaired, or replaced as these stories are completed. Completion state for every story, including HELIOS-200–206, lives in GitHub Issues rather than this batch.

---

## Review baseline

Verified against the working tree on 2026-12-13:

- `make`, `make build`, `make unit`, `make race`, `go vet ./...`, and `make integration-compile` pass. The four previously failing core tests now pass.
- Docker lifecycle integration still requires the release verification in HELIOS-231; it is not part of the unit baseline.
- `pkg/provider/docker` adapts the existing Docker controller to `infra.Provider`, and `pkg/provider.NewDefaultRegistry` registers it for CLI and leader construction. Executor configuration/state gaps remain.
- The executor now starts startable resources and updates provider IDs, desired revisions, and operation metadata; durable persistence of that state is still covered by HELIOS-220.
- Desired revisions, provider IDs, resource state, and operation history are not consistently persisted.
- Raft operation records, idempotency, per-cluster serialization, fencing, recovery, and retry policy exist largely as unconnected libraries.
- Normal leaders do not hydrate their configuration and resource state before serving plans or mutations.
- Construct scoping, resource references, and revisions now have the shared scoped-key and expansion/reference plumbing in place; remaining hardening edges are tracked in HELIOS-230, while migration/state-store paths remain tracked in HELIOS-220/224.
- Observability is limited to Proto.Actor/OTel setup and a manifest-defined collector. There is no managed collector lifecycle, first-class observability config, workload telemetry discovery, centralized logs, trace storage, or unified telemetry query path.

### Priority definitions

- **P0 — Blocking:** Required for truthful execution, safety, or a usable end-to-end cluster.
- **P1 — Required for the iteration:** Needed for durability, operability, or provider completeness after the blocking path works.
- **P2 — Hardening:** Important edge cases and developer experience that can follow the main integration path.

### Definition of done for this iteration

A story is complete only when:

1. Its behavior is exercised through the production composition path, not only through an isolated unit test.
2. Failure paths return errors instead of silently degrading to success or a no-op.
3. State changes are durable where the story claims durability, and concurrent accesses are synchronized.
4. Secret values are not written to state, logs, plans, operation records, or errors.
5. Relevant unit, integration, and race tests pass.
6. The corresponding documents describe the actual wired behavior and do not claim stronger guarantees than the implementation provides.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---:|---|
| HELIOS-200 | Restore a truthful build and test baseline | P0 | — |
| HELIOS-201 | Provide and register a production Docker provider | P0 | HELIOS-200 |
| HELIOS-202 | Establish canonical scoped resource identity | P0 | — |
| HELIOS-203 | Preserve complete desired resources through planning and execution | P0 | HELIOS-201, HELIOS-202 |
| HELIOS-204 | Correct executor lifecycle and resource-state updates | P0 | HELIOS-203 |
| HELIOS-205 | Make resource revisions complete and canonical | P1 | HELIOS-203 |
| HELIOS-206 | Repair service expansion and resource references | P1 | HELIOS-202, HELIOS-203, HELIOS-205 |
| HELIOS-207 | Make plan and apply errors explicit | P0 | HELIOS-201 |
| HELIOS-210 | Persist and serialize durable operations through Raft | P0 | HELIOS-204 |
| HELIOS-211 | Fix Raft FSM isolation, snapshot, and restore safety | P0 | — |
| HELIOS-212 | Reconcile operation ownership after leadership changes | P0 | HELIOS-210, HELIOS-211, HELIOS-255 |
| HELIOS-213 | Enforce worker fencing and coordinator loss semantics | P0 | HELIOS-210, HELIOS-255 |
| HELIOS-214 | Wire timeout, retry, and intervention policies | P0 | HELIOS-210, HELIOS-212, HELIOS-255 |
| HELIOS-220 | Correct Consul state persistence semantics | P0 | HELIOS-204 |
| HELIOS-221 | Hydrate leader state before serving requests | P0 | HELIOS-201, HELIOS-220, HELIOS-262 |
| HELIOS-222 | Run reconciliation safely as a leader-owned workflow | P0 | HELIOS-201, HELIOS-204, HELIOS-210, HELIOS-220, HELIOS-221, HELIOS-255, HELIOS-256 |
| HELIOS-223 | Remove secrets from durable state and diagnostics | P0 | HELIOS-203, HELIOS-220 |
| HELIOS-224 | Make Consul migration and rollback safe | P1 | HELIOS-220 |
| HELIOS-230 | Harden construct and graph edge cases | P1 | HELIOS-202, HELIOS-206 |
| HELIOS-231 | Verify Docker deployment lifecycle end to end | P0 | HELIOS-207, HELIOS-210, HELIOS-211, HELIOS-212, HELIOS-213, HELIOS-214, HELIOS-220, HELIOS-221, HELIOS-222, HELIOS-223, HELIOS-255, HELIOS-256, HELIOS-262, HELIOS-269 |
| HELIOS-240 | Define the observability architecture and telemetry identity | P1 | HELIOS-202, HELIOS-207 |
| HELIOS-241 | Generate and reconcile managed collector configuration | P1 | HELIOS-201, HELIOS-204, HELIOS-220, HELIOS-222, HELIOS-240, HELIOS-258 |
| HELIOS-242 | Configure telemetry backends and the reference stack | P1 | HELIOS-223, HELIOS-240, HELIOS-241 |
| HELIOS-243 | Implement metrics and health telemetry | P1 | HELIOS-221, HELIOS-223, HELIOS-240, HELIOS-241 |
| HELIOS-244 | Collect and attribute workload logs | P1 | HELIOS-201, HELIOS-223, HELIOS-240, HELIOS-241 |
| HELIOS-245 | Implement tracing and telemetry correlation | P1 | HELIOS-240, HELIOS-241, HELIOS-242, HELIOS-243, HELIOS-244 |
| HELIOS-246 | Expose unified cluster and service operational views | P1 | HELIOS-207, HELIOS-221, HELIOS-241, HELIOS-242, HELIOS-243, HELIOS-244, HELIOS-259 |
| HELIOS-247 | Add declarative observability configuration | P1 | HELIOS-203, HELIOS-205, HELIOS-220, HELIOS-223, HELIOS-241, HELIOS-242 |
| HELIOS-248 | Verify the observability vertical slice | P1 | HELIOS-231, HELIOS-243, HELIOS-244, HELIOS-245, HELIOS-246, HELIOS-247, HELIOS-258, HELIOS-259, HELIOS-260, HELIOS-261 |
| HELIOS-255 | Persist task progress and expose operation history | P0 | HELIOS-210 |
| HELIOS-256 | Resume interrupted operations safely after leader recovery | P0 | HELIOS-212, HELIOS-213, HELIOS-221, HELIOS-255 |
| HELIOS-257 | Verify coordination failure injection and recovery | P0 | HELIOS-210, HELIOS-211, HELIOS-212, HELIOS-213, HELIOS-214, HELIOS-255, HELIOS-256 |
| HELIOS-258 | Verify state-store failure handling and release readiness | P0 | HELIOS-220, HELIOS-221, HELIOS-222, HELIOS-223, HELIOS-231, HELIOS-257, HELIOS-262 |
| HELIOS-259 | Manage collector runtime health and lifecycle | P1 | HELIOS-214, HELIOS-222, HELIOS-241 |
| HELIOS-260 | Route, retain, and secure centralized logs | P1 | HELIOS-242, HELIOS-244 |
| HELIOS-261 | Query logs, metrics, and traces through the CLI | P1 | HELIOS-242, HELIOS-243, HELIOS-244, HELIOS-245, HELIOS-246, HELIOS-260 |
| HELIOS-262 | Make bootstrap coordination crash-safe | P0 | HELIOS-201 |
| HELIOS-263 | Make health monitoring fail safely on observation errors | P1 | HELIOS-221, HELIOS-222 |
| HELIOS-264 | Bound retained operation history | P1 | HELIOS-210, HELIOS-211, HELIOS-255 |
| HELIOS-265 | Correct Docker build, healthcheck, and validation semantics | P1 | HELIOS-201, HELIOS-206 |
| HELIOS-266 | Repair legacy AWS controller shim semantics | P2 | HELIOS-201 |
| HELIOS-267 | Fix Node tag mutation semantics | P2 | HELIOS-205 |
| HELIOS-268 | Remove or repair the broken API container target | P2 | HELIOS-200 |
| HELIOS-269 | Align CLI plan previews with apply planning | P0 | HELIOS-207, HELIOS-221 |
| HELIOS-297 | Bound retained Consul desired-state revisions | P1 | HELIOS-220 |

---

# Phase 10 — Restore a truthful execution path

## HELIOS-200: Restore a truthful build and test baseline

**Priority:** P0  
**Issue type:** Task
**Type:** Build / Test

### Current gap

Compilation was repaired, but the test suite still contains failures that expose stale expectations around the new Core/reconciler behavior. A green compile must not be mistaken for a working control plane.

### Completed

The planner now treats pending/creating resources without provider IDs as requiring creation, so failed creates are visible as plan/apply failures instead of being marked converged. Health-monitor tests now observe actual restart attempts through a fake-provider generation counter rather than relying on provider IDs changing. The fake provider exposes that counter for test assertions.

`make` now runs build plus unit tests. CI has separate build, unit, race, integration-compile, and manually triggered Docker integration jobs. The default unit path does not require Docker. Integration tests remain explicitly marked as requiring the separate provider/executor work.

### Acceptance criteria

- [x] `make`, `go build ./...`, and `go vet ./...` pass.
- [x] Unit tests pass without relying on stale `CoreArgs.Stub`, graph-based Core, or legacy lifecycle assumptions.
- [x] `TestCreateClusterCreateFails`, `TestStopClusterFails`, `TestHealthMonitorResetRestarts`, and `TestHealthMonitorWarningStatusTriggersRestart` pass.
- [x] Tests that require Docker are clearly separated from unit tests and report environment/setup failures accurately.
- [x] CI distinguishes compilation, unit tests, race tests, and Docker-dependent integration tests.
- [x] No test asserts behavior that is known to be insecure or unreachable in production.

### Verification

```text
make                       PASS
make build                 PASS
make unit                  PASS
make race                  PASS
make integration-compile   PASS
go vet ./...               PASS
```

---

## HELIOS-201: Provide and register a production Docker provider

**Priority:** P0  
**Issue type:** Feature
**Type:** Provider / Composition

### Current gap

`NewCoreService` creates an empty `infra.Registry`, and production callers do not populate it. The existing `DockerCtrl` implements the legacy compute interface, not `infra.Provider`. Core therefore cannot create, start, inspect, or remove resources through its current execution path.

### Scope

Add a Docker adapter implementing `infra.Provider`, including optional `Builder`, `Waiter`, and `NetworkManager` capabilities where supported. Wire a populated registry into CLI, leader, and worker composition roots as appropriate. AWS registration may be included only when explicitly configured.

### Acceptance criteria

- [x] Docker supports the resource types and operations it advertises through capability metadata.
- [x] The CLI and leader construct Core with a registry containing the intended production providers.
- [x] Startup fails clearly when a required provider cannot be initialized.
- [x] Missing providers or unsupported resource types produce errors; they cannot produce an empty successful plan.
- [x] Provider adapter tests exercise actual translation and lifecycle behavior rather than only `Name`/`SupportedTypes`.
- [x] A Docker-backed create/start/inspect/stop/remove test passes against the new provider contract.

### Verification

```text
make unit                                                       PASS
make race                                                       PASS
make build                                                      PASS
make integration-compile                                        PASS
HELIOS_DOCKER_TESTS=1 go test ./pkg/provider/docker -run TestProviderDockerLifecycle
                                                                PASS
```

---

## HELIOS-202: Establish canonical scoped resource identity

**Priority:** P0  
**Issue type:** Task
**Type:** Domain model / State

### Current gap

`ResourceID` supports scope, but graphs, state lookups, planners, and observers key resources by bare `ID.Name`. Same-name resources in different constructs overwrite or merge. Expanded resources also use a cluster UUID where HCL-derived resources use a cluster name.

### Scope

Define one canonical resource key and use it consistently in desired state, observed state, resource state, graph topology, plans, operations, dependencies, and provider dispatch. Separate display name from identity.

### Acceptance criteria

- [x] A canonical scoped key is documented and implemented, with explicit behavior for cluster, scope, and name.
- [x] `ID.Cluster` has one documented meaning and is consistent across HCL and expanded resources.
- [x] Two constructs can each contain a resource named `db` without graph, planner, state, or executor collisions.
- [x] Graph node maps, dependency edges, validation, and serialization use the canonical identity.
- [x] `ResourceByName`, `ResourceMap`, `UpsertResource`, observed correlation, and planner lookups preserve scope.
- [x] Provider operations still receive the correct provider-native ID and display name.
- [x] Tests cover duplicate leaf names in separate scopes and stable identity across serialization.

### Verification

Canonical keys are `scope/name` within a cluster and `cluster/scope/name` across clusters. `ResourceID.Cluster` is the cluster name; `ClusterID` remains the deterministic UUID. Bare-name lookups are compatibility-only and return nil when ambiguous. Provider-facing `Name` remains the display/native resource name.

```text
make unit                  PASS
make race                  PASS
make build                 PASS
make integration-compile   PASS
go vet ./...               PASS
```

---

## HELIOS-203: Preserve complete desired resources through planning and execution

**Priority:** P0  
**Issue type:** Bug
**Type:** Planning / Execution

### Current gap

`InfraAction` does not carry a desired resource specification, and `PlanExecutor` creates an almost empty `compute.Node`. Provider operations therefore lose images, builds, environment, ports, volumes, healthchecks, resources, properties, scopes, and outputs.

### Scope

Carry an immutable desired resource definition or provider translation through the plan into execution. Execute against a fresh copy so provider/runtime mutations cannot alter desired state.

### Acceptance criteria

- [x] Create, update, replace, inspect, and delete actions have access to the complete desired resource definition.
- [x] Provider translation is invoked where required before execution.
- [x] Docker provider calls receive the original image/build, command, environment, ports, volumes, healthchecks, resources, and network configuration.
- [x] AWS provider calls receive their translated properties and resolved resource references.
- [x] Scope and provider attribution are preserved in the action and execution node.
- [x] Planning remains side-effect free and does not mutate desired resources.
- [x] Tests assert the full provider input payload for every lifecycle operation.

### Verification

`InfraAction` now carries a deep-cloned `DesiredResource`. The executor uses the provider's `Translator` (when available) to construct the runtime node from that desired resource, rather than creating an empty node. Docker translation preserves build-only specs without setting an image and preserves service fields/properties; AWS translation preserves provider properties. Plan actions and provider calls are isolated from caller/runtime mutations through deep copies.

```text
make unit                  PASS
make race                  PASS
make build                 PASS
make integration-compile   PASS
go vet ./...               PASS
```

---

## HELIOS-204: Correct executor lifecycle and resource-state updates

**Priority:** P0  
**Issue type:** Bug
**Type:** Execution / State

### Current gap

The executor calls `Create` but never `Start`, marks resources active prematurely, ignores state-transition errors, never advances `DesiredRev` or records the last operation, and Core adds new resource state only after execution has finished.

### Scope

Define and enforce the complete per-resource lifecycle in `PlanExecutor`, including startable and create/destroy-only resources. Update state at the correct point in each operation and expose failures accurately.

### Completed

The executor now executes the complete lifecycle for startable resources: create → start → active. Providers that implement `CreateStartBehavior` (AWS EC2 `RunInstances`) skip the redundant start because create already launches the resource, and `CoreService.StartCluster` uses the same `RequiresStartAfterCreate` check. Create/destroy-only resources skip start/stop. Resource state transitions are checked and surfaced as errors instead of silently ignored. New resources are inserted into cluster state before execution, so provider IDs, desired revisions, and last-operation metadata are recorded as each action succeeds.

`PlanExecutor` and `InfraPlanner` share bounded lock striping for `ClusterResourceState` so planning and execution can safely run concurrently without an unbounded lock registry. Provider lifecycle calls run outside the state lock; per-resource locks preserve same-resource serialization without serializing independent resources. Successful applies now re-plan as no-ops. OperationExecutor passes operation identity into executor updates and ensures resource state exists before task execution.

### Acceptance criteria

- [x] Newly created startable resources are started before being marked active.
- [x] Create/destroy-only resources are never sent start or stop operations.
- [x] Desired resources are inserted into cluster resource state before execution begins.
- [x] Provider IDs are recorded as soon as create succeeds.
- [x] Successful actions update `DesiredRev`, `LastOperation`, status, and timestamps.
- [x] Invalid state transitions are returned as errors rather than ignored.
- [x] Delete removes or terminalizes state only after provider success.
- [x] Update and replace have explicit resource-specific semantics and do not leave the old provider resource orphaned.
- [x] A second plan after a successful apply is a no-op.
- [x] Tests assert provider call order, full state transitions, provider IDs, revision advancement, and partial failures.

### Verification

```text
make unit                  PASS
make race                  PASS
make build                 PASS
make integration-compile   PASS
go vet ./...               PASS
```

---

## HELIOS-205: Make resource revisions complete and canonical

**Priority:** P1  
**Issue type:** Bug
**Type:** Planning / Identity

### Current gap

`ResourceRevision` omits healthchecks, resources, build context, and tags. `%v`-based property normalization collapses types such as boolean `true` and string `"true"`, and can change after a JSON round-trip.

### Completed

`ResourceRevision` now hashes a canonical node representation that includes identity, resource type, scope, image/build context, command/entrypoint, environment, ports, volumes, labels, networks, dependencies, tags, healthchecks, resources, and typed properties. Property values are encoded via deterministic JSON with sorted map keys, so booleans, strings, numbers, arrays, maps, and `ResourceRef`-shaped values retain distinct type semantics and remain stable across JSON round-trips.

`DesiredResource.ToNode()`/`CanonicalNode()` provides the shared conversion used by `ResourceRevisionForDesired`. The planner computes a per-resource revision from each desired resource rather than comparing the cluster-wide revision, so changing one resource only updates that resource. Synthetic/legacy non-SHA revisions remain supported for backward compatibility.

### Acceptance criteria

- [x] Every desired, deployment-relevant field contributes to the resource revision.
- [x] Properties are encoded with deterministic, type-preserving canonical JSON or an equivalent scheme.
- [x] Map ordering, slice ordering where semantically irrelevant, and JSON round-trips do not change a revision.
- [x] Changing any field covered by the definition changes the revision.
- [x] Runtime fields such as provider ID, status, timestamps, and outputs do not change the desired revision.
- [x] Planner revision comparison uses the corrected resource revision rather than a cluster-wide revision as a proxy.
- [x] Tests cover typed properties, `ResourceRef`, every field class, and marshal/unmarshal stability.

> **Qualification (2026-12-23, HELIOS-301/#140):** the completed claim above did not include provider identity: both `ConfigRevision` and `ResourceRevisionForDesired` dropped it, so provider-only changes could be invisible. HELIOS-301 adds provider identity to both revision inputs only when it changes the effective hash: `""` and `"docker"` remain equivalent and preserve their pre-HELIOS-301 hashes, while non-default providers are distinguishable and provider-only changes alter the revision. Unchanged empty/explicit-docker state therefore stays noop across upgrade. Because the pre-change hash omitted provider for every provider, old non-default state can have the same legacy `ResourceState.DesiredRev` as old default state; the planner additionally uses the recorded `ResourceState.Provider` so old non-default state changing to `""`/`"docker"` still updates instead of silently nooping. Non-default provider state may plan one update when its provider first changes, including toward the default; genuinely unchanged default-provider state remains noop. The synthetic/non-SHA revision compatibility path stays provider-independent. Multi-healthcheck coverage remains owned by HELIOS-265; the historical criteria above are qualified, not rewritten.

### Verification

```text
make unit                  PASS
make race                  PASS
make build                 PASS
make integration-compile   PASS
go vet ./...               PASS
```

---

## HELIOS-206: Repair service expansion and resource references

**Priority:** P1  
**Issue type:** Bug
**Type:** Expansion / Providers

### Completed

Expansion now preserves provider attribution and complete service fields (build, healthchecks, resources, replicas, and provider-specific properties) through planning, translation, and execution. Expanded state is marked to prevent re-expansion; Core configures its reconciler with the intended expander registry and preserves user service config instead of replacing it with infrastructure. Provider and expander registries are composition-aligned: Docker is the production default, AWS expansion remains opt-in until AWS is configured.

References now recurse through maps, slices, and arrays for extraction, validation, dependency inference, and execution-time resolution. Expanded dependencies and references are normalized to canonical scoped identities with deduplication and collision checks. Construct public outputs are carried through `DesiredState` and `InfraPlan`, resolved through `ResourceState.Outputs`, and preserved through operation resumes.

AWS output keys now match the provider (`vpc_id`, `subnet_id`, `group_id`, `instance_id`), environment values merge into the label/tag path without mutating caller maps, and security-group ingress rules are deterministic single-port rules accepted by the AWS provider. Full Docker and AWS expansion → planning → provider-input tests assert the actual provider-visible payload.

### Acceptance criteria

- [x] Expanded resources retain provider and all service fields, including build, healthchecks, resources, and replicas.
- [x] Expansion dependencies are preserved and resolve to expanded resource identities.
- [x] Reference extraction, validation, dependency inference, and resolution recurse through maps, slices, and arrays.
- [x] AWS `security_group_ids` and other nested references resolve before provider execution.
- [x] Exposed output names match the keys written by each provider.
- [x] AWS service environment values intended as tags are applied through the provider’s actual tag path.
- [x] Core’s reconciler is configured with the intended expander registry when expansion is enabled.
- [x] Tests verify full Docker and AWS expansion → planning → provider-input behavior, not just resource counts.

### Verification

```text
make unit                  PASS
make race                  PASS
make build                 PASS
make integration-compile   PASS
go vet ./...               PASS
git diff --check           PASS
```

---

## HELIOS-207: Make plan and apply errors explicit

**Priority:** P0  
**Issue type:** Bug
**Type:** API / CLI

### Current gap

Leader planning errors are encoded only in `PlanUpdateResponse.Summary` while `HasChanges` remains false. The CLI interprets that response as “No changes detected,” hiding not-leader and missing-state failures.

### Acceptance criteria

- [ ] Plan responses have an explicit error field or equivalent typed error mechanism.
- [ ] CLI plan/apply returns a non-zero exit status when planning fails.
- [ ] “No changes” is printed only when planning succeeded and no mutating actions exist.
- [ ] Plan and apply are bound to the same desired revision or manifest snapshot.
- [ ] CLI variable overrides are not silently lost when a manifest is re-read by the leader.
- [ ] Tests cover not-leader, missing state, invalid manifest, provider failure, and a genuine no-op plan.

---

# Phase 11 — Make mutation coordination real

## HELIOS-210: Persist and serialize durable operations through Raft

**Priority:** P0  
**Issue type:** Feature
**Type:** Distributed systems / Operations

### Current gap

`OperationExecutor` creates an in-memory operation and Core discards it. No production path writes operations, ownership, idempotency records, or fencing tokens to the Raft FSM, and old leaders are not prevented from mutating providers.

### Scope

Introduce the coordinator primitives through which mutation workflows submit operations: create/deduplicate, acquire per-cluster ownership, allocate fencing tokens, and clear ownership. Core integration is owned by HELIOS-255, reconciliation wiring by HELIOS-222, and executable recovery/resume behavior by HELIOS-256.

### Acceptance criteria

- [x] Accepted operations are persisted before provider mutation begins. (`OperationExecutor.ExecuteDurable` submits through `CmdSubmitOperation` before starting; tests assert provider calls observe the persisted accepted operation.)
- [x] Per-cluster mutating operations are serialized through Raft, not only through a process-local mutex. (`submit_operation` installs active ownership inside the FSM apply path; concurrent different submissions get one owner and `ErrClusterBusy` for losers.)
- [x] Duplicate submissions with the same idempotency key return the original operation; conflicting payloads fail. (Idempotency index checked in the same apply as persistence; `PayloadFingerprint` includes task intents.)
- [x] Active-op fencing tokens are allocated and enforced without read-then-propose races. (Per-cluster generation allocated inside `submit_operation`/`acquire_operation`; task and operation writes require the exact active operation ID and token.)
- [x] Stale leaders cannot commit operation outcomes or provider changes under an older generation. (Executor validates the lease before each provider action; FSM rejects stale outcome writes. HELIOS-213/256 still cover worker enforcement and observation of already-dispatched side effects.)
- [x] Terminal operations clear active ownership only with the matching operation and token. (`complete_operation` applies terminal status and exact-match ownership release in one FSM apply.)
- [x] Concurrent submission tests pass with `-race`. (Concurrent submission tests pass in the race-enabled CI job; local race execution in the Windows workspace remains unavailable because cgo/gcc is not installed.)

---

## HELIOS-211: Fix Raft FSM isolation, snapshot, and restore safety

**Priority:** P0  
**Issue type:** Bug
**Type:** Raft / Concurrency

### Current gap

FSM read methods and snapshots shallow-copy `model.Operation`, leaving `Tasks` aliased to mutable FSM state. Snapshot persistence can race task updates. Restore does not validate schema version, and direct test insertion bypasses the log in production-visible APIs.

### Acceptance criteria

- [ ] `GetOperation`, idempotency lookups, list methods, non-terminal queries, and snapshots deep-copy all slices and mutable fields.
- [ ] Snapshot persistence cannot race with FSM mutations.
- [ ] Restore rejects unsupported schema versions and malformed snapshots.
- [ ] Commands cannot silently overwrite an existing operation ID.
- [ ] Test-only insertion is unavailable or clearly excluded from production composition.
- [ ] Race tests apply task updates concurrently with reads and snapshot persistence.

---

## HELIOS-212: Reconcile operation ownership after leadership changes

**Priority:** P0  
**Issue type:** Feature
**Type:** Recovery / Leadership

### Current gap

Recovery has no production implementation of its store/writer interfaces, is never invoked after election, and uses transitions the FSM rejects. Active locks referencing terminal, missing, or unsuccessfully superseded operations can remain forever.

### Scope

Re-establish operation ownership after an election. This story owns recovery invocation, generation establishment, and lock reconciliation; executable resume decisions and provider observation belong to HELIOS-256.

### Acceptance criteria

- [ ] Recovery runs after leadership acquisition and establishes a new ownership generation before work resumes.
- [ ] Store and writer implementations use the real Raft FSM types and command responses.
- [ ] Recovery uses only valid operation transitions.
- [ ] Active-op records are reconciled independently of the non-terminal operation list.
- [ ] Locks for terminal, missing, stale, or unrecoverable operations are cleared safely.
- [ ] Recovery state and the new ownership generation are visible through operation history.

---

## HELIOS-213: Enforce worker fencing and coordinator loss semantics

**Priority:** P0  
**Issue type:** Bug
**Type:** Worker / Security

### Current gap

`WorkerGuard` rejects only older tokens, so any arbitrary future token is accepted. It is not wired into worker request handling or result persistence, and coordinator loss does not reliably cancel orphaned work.

### Acceptance criteria

- [ ] Task and result validation require the exact established fencing generation, not merely a greater-or-equal token.
- [ ] Future-generation establishment is a separate authenticated coordinator operation.
- [ ] Workers reject unrecognized coordinators and stale task/result messages.
- [ ] Coordinator loss triggers the documented cancellation or checkpoint behavior.
- [ ] Stale workers cannot overwrite operation or resource state created by a newer generation.
- [ ] Results produced after coordinator loss are rejected or handed to HELIOS-256 for observation before acceptance.
- [ ] Concurrent acquire/heartbeat/report/cancel tests pass with `-race`.

---

## HELIOS-214: Wire timeout, retry, and intervention policies

**Priority:** P0  
**Issue type:** Feature
**Type:** Reliability

### Current gap

Retry and timeout policies exist as helpers but are not used by the executor or operation coordinator. Failed task retry bookkeeping also leaves timestamps and attempts misleading.

### Acceptance criteria

- [ ] Operations and provider tasks have configurable, documented timeouts.
- [ ] Retryable and non-retryable errors are distinguishable.
- [ ] Retries have bounded attempts and backoff while preserving stable operation/task identity.
- [ ] Ambiguous outcomes are handed to HELIOS-256 for observation before repeating provider side effects.
- [ ] Exhausted or ambiguous work enters the manual-intervention state.
- [ ] Retry decisions, timestamps, attempts, and errors are persisted in operation history.
- [ ] Context cancellation interrupts in-flight provider calls where the provider supports it.
- [ ] Tests cover timeout, exhausted retries, ambiguous outcomes, and recovery after retry.

---

## HELIOS-255: Persist task progress and expose operation history

**Priority:** P0  
**Issue type:** Feature
**Type:** Operations / State

### Current gap

Operation coordination can persist an accepted operation, but Core does not consistently persist task progress or expose the resulting history through the CLI.

### Acceptance criteria

- [ ] Core passes apply, teardown, and reconciliation work through the durable operation coordinator instead of discarding operation records.
- [ ] Task status, attempts, errors, and provider IDs are persisted as execution progresses.
- [ ] `helios ops` reads real operation history produced by apply, teardown, and reconciliation.
- [ ] Operation and task history survive leader restart.
- [ ] Persistence failures stop mutation and return an error rather than leaving provider side effects unrecorded.

---

## HELIOS-256: Resume interrupted operations safely after leader recovery

**Priority:** P0  
**Issue type:** Feature
**Type:** Recovery / Execution

### Current gap

`RecoveryResume` has no executor. A new leader can reconcile ownership records but cannot turn interrupted work into a safe, executable work set.

### Acceptance criteria

- [ ] Resume decisions produce an executable work set through `OperationExecutor.ResumeOperation`.
- [ ] Uncertain provider side effects are observed through the provider/observer boundary before retry; this story is the sole owner of observation-before-retry for recovery and late worker results.
- [ ] Superseded, interrupted, failed, and needs-intervention outcomes are visible in operation history.
- [ ] Resumed tasks retain stable operation/task identity and are fenced by the new generation.
- [ ] Tests terminate the leader before execution, during execution, and after provider side effects but before result persistence.

---

# Phase 12 — Repair state, reconciliation, and operability

## HELIOS-220: Correct Consul state persistence semantics

**Priority:** P0  
**Issue type:** Bug
**Type:** Persistence / Consul

### Current gap

Single-resource creation has a read-then-put race. Desired revision/current writes are not atomic, ignored CAS failures can point at mismatched content, pruning can delete the current revision, and legacy node saves retain removed nodes and drop revision identity. Core does not save resource state.

### Acceptance criteria

- [ ] Resource state is saved during create, apply, delete, health recovery, and teardown through a production store.
- [ ] New keys use create-only CAS; concurrent updates use bounded read/CAS retries.
- [ ] Immutable revision snapshots are verified before advancing the current pointer.
- [ ] Pruning retains the active revision and rejects negative/unsafe retention values.
- [ ] Deleting a cluster’s desired state also removes or explicitly handles its revision snapshots.
- [ ] Legacy node saves remove deleted nodes and preserve cluster/revision identity.
- [ ] State-store errors propagate to callers and are not only logged.
- [ ] Tests use a real or faithfully emulated Consul KV to cover concurrency, immutability, pruning, deletion, and partial failures.

---

## HELIOS-221: Hydrate leader state before serving requests

**Priority:** P0  
**Issue type:** Task
**Type:** Leader / Recovery

### Current gap

Normal leaders construct Core with no cluster config and do not load desired or resource state. Plans and mutations therefore operate on nil state even though the persistence layer exists.

### Acceptance criteria

- [ ] A normal leader loads the active desired state, resource state, and required config before reporting readiness.
- [ ] Core’s config, desired state, resource state, provider registry, and service discovery adapters are initialized consistently.
- [ ] Missing or malformed state produces an explicit degraded/not-ready status rather than a successful empty cluster.
- [ ] Bootstrap persists all state required by a normal leader.
- [ ] Leader restart reconstructs enough state to plan, report status, and safely resume operations.
- [ ] Tests cover first startup, restart with state, missing state, corrupted state, and bootstrap handoff.

---

## HELIOS-222: Run reconciliation safely as a leader-owned workflow

**Priority:** P0  
**Issue type:** Task
**Type:** Reconciliation / Concurrency

### Current gap

Reconciliation runs only as a one-shot call during `CreateCluster`. There is no production scheduler, normal leader state is empty, and reconciler pause/result/backoff maps are unsynchronized. Unknown observations can collapse into a no-change plan.

### Acceptance criteria

- [ ] A leader-gated reconciliation loop runs at a controlled interval and stops on leadership loss or shutdown.
- [ ] Each pass loads the active desired revision and sufficiently fresh resource/provider observations.
- [ ] Unknown provider observations block destructive or mutating corrective actions.
- [ ] Corrective mutations are submitted through the HELIOS-210 coordinator primitives and recorded through HELIOS-255.
- [ ] Reconciliation starts only after the HELIOS-256 recovery barrier has completed or is explicitly paused.
- [ ] Repeated reconciliation of unchanged state does not create duplicate operations or resources.
- [ ] Report-only, auto-correct, pause, resume, and backoff behavior are externally observable.
- [ ] Reconciler and Core state accesses are synchronized with apply, teardown, and health monitoring.
- [ ] Race tests run reconciliation concurrently with apply and health recovery.
- [ ] Reconciliation can reach and remain in a stable converged state.

---

## HELIOS-223: Remove secrets from durable state and diagnostics

**Priority:** P0  
**Issue type:** Bug
**Type:** Security

### Current gap

Literal environment values are copied into desired state and retained in Consul revision history. Existing tests assert preservation of the value rather than absence. Metrics, logs, operation records, and errors also need explicit redaction rules.

### Acceptance criteria

- [ ] Secret references are persisted instead of resolved secret values wherever supported.
- [ ] Sensitive values are redacted from plans, desired/resource state, operation records, logs, traces, metrics, and errors.
- [ ] Vault-backed credential handling remains functional.
- [ ] Secret resolution occurs only at the execution boundary and is not written back to state.
- [ ] Tests assert configured sensitive values do not appear in serialized state, operation history, logs, or CLI output.
- [ ] Existing insecure tests are replaced with assertions matching the security requirement.

---

## HELIOS-224: Make Consul migration and rollback safe

**Priority:** P1  
**Issue type:** Bug
**Type:** Migration / Operations

### Current gap

Migration writes resources and a global version non-atomically, marks a global version even after partial failure, uses second-resolution backup names, deletes current state before validating rollback input, and maps distinct legacy statuses to active.

### Acceptance criteria

- [ ] Migration progress is recorded per cluster with repeatable, idempotent steps.
- [ ] A failure after writing resource state cannot cause the cluster to be incorrectly skipped or marked complete.
- [ ] Mixed-version and partially migrated behavior is documented.
- [ ] Backups have unique IDs and are validated before any destructive rollback action.
- [ ] Rollback cannot delete current state when the backup is missing, empty, malformed, or for another cluster.
- [ ] Dry-run output is distinguishable from an executed migration.
- [ ] Legacy lifecycle information is preserved or explicitly mapped with documented loss.
- [ ] Tests cover representative v0 data, interruption, retry, malformed records, and rollback.

---

## HELIOS-262: Make bootstrap coordination crash-safe

**Priority:** P0  
**Issue type:** Bug
**Type:** Bootstrap / Consul

### Current gap

The ephemeral bootstrap lock is an unconditional KV write/delete rather than an atomic, session-backed lock. A crash leaves the key behind until external cleanup, and competing writers are not prevented by compare-and-set semantics. Normal leaders stop waiting after 300 seconds, but the key remains and automatic recovery is not possible.

### Acceptance criteria

- [ ] Bootstrap lock acquisition is atomic and ownership is tied to a Consul session with a documented TTL.
- [ ] A crashed bootstrap leader’s lock expires without manual KV deletion.
- [ ] Lock release is ownership-checked so a different bootstrap process cannot delete it.
- [ ] Normal leaders distinguish lock expiry, malformed ownership, and Consul query failures.
- [ ] Bootstrap retries are bounded and cannot run concurrent migrations under different owners.
- [ ] Tests cover crash expiry, competing acquisition, release by non-owner, and Consul interruption.

---

## HELIOS-263: Make health monitoring fail safely on observation errors

**Priority:** P1  
**Issue type:** Bug
**Type:** Health / Reliability

### Current gap

`HealthMonitor.isNodeHealthy` returns healthy when the Consul health query fails. This avoids restarts during Consul outages but hides genuine workload failures and can leave the control plane reporting an incorrect health picture.

### Acceptance criteria

- [ ] Consul query failures produce an explicit unknown health result rather than healthy.
- [ ] Unknown observations do not trigger destructive restart loops and do not count as confirmed healthy.
- [ ] Provider inspection failures and empty/stale Consul results have documented, distinct behavior.
- [ ] Health status exposes observation freshness and the source of the last successful check.
- [ ] Consecutive observation failures are logged/metered without secret leakage and surface a degraded operational status.
- [ ] Tests cover Consul errors, provider-inspection errors, empty results, stale results, and recovery after observation resumes.

---

# Phase 13 — Harden and verify the platform

## HELIOS-230: Harden construct and graph edge cases

**Priority:** P1  
**Issue type:** Bug
**Type:** Constructs / Graph / API quality

### Current gap

Several edge-case defects remain outside the critical integration path: construct reuse mutates shared nodes, nil inputs panic, output declarations are disconnected from resource outputs, graph unmarshal trusts inconsistent topology, visualization hides cycles, and lifecycle validation is duplicated.

### Acceptance criteria

- [ ] Reusing a construct in multiple clusters cannot mutate shared node state or race concurrent synthesis.
- [ ] Nil constructs/resources/children return actionable errors instead of panicking.
- [ ] Exposed outputs are validated against declared resource outputs and resolve using scoped identity.
- [ ] Cluster graph deserialization validates node/topology agreement, dependencies, duplicate identities, and cycles.
- [ ] Infrastructure graph rendering reports missing dependencies and cycles instead of silently rendering a valid-looking graph.
- [ ] Registry results and graph output are deterministic where exposed through CLI or tests.
- [ ] Legacy and new resource lifecycle guardrails share one transition implementation.
- [ ] `NewNode` can explicitly represent `Init` without confusing it with “status not supplied.”
- [ ] `ResourceRef` deserialization restores its marker consistently.
- [ ] Tests cover these edge cases directly.

---

## HELIOS-231: Verify Docker deployment lifecycle end to end

**Priority:** P0  
**Issue type:** Task
**Type:** Integration / Release gate

### Current gap

Unit and package tests do not prove that a real manifest can move through validation, planning, provider execution, observation, update, and teardown through the production CLI/Core/provider path.

### Acceptance criteria

- [ ] A Docker-backed manifest can be validated, planned, created, started, observed, updated, stopped, and torn down through the real CLI/Core/provider path.
- [ ] A no-op reapply after a successful deployment performs no provider mutations.
- [ ] A config change affects only the intended resources and produces the expected lifecycle operations.
- [ ] `go test -race ./pkg/... ./cmd/...` passes for the affected paths.
- [ ] Docker integration tests are repeatable, clean up after themselves, and distinguish setup failure from product failure.
- [ ] Architecture, orchestration, compute-controller, model, CLI, development, and known-issues docs match the verified behavior.
- [ ] Verification evidence is recorded on the GitHub issue; batch files are not updated to mark completion.

---

## HELIOS-257: Verify coordination failure injection and recovery

**Priority:** P0  
**Issue type:** Task
**Type:** Testing / Distributed systems

### Current gap

Operation coordination, recovery, fencing, and retry policies need verification together at the production FSM and executor boundaries, not only through isolated unit tests.

### Acceptance criteria

- [ ] Duplicate apply/destroy requests and conflicting idempotency payloads are exercised against the real FSM.
- [ ] Leader termination is injected before mutation, during provider work, and before operation completion.
- [ ] Completion persistence failures are injected and leave recoverable operation state.
- [ ] Stale leader and worker messages cannot mutate operation or resource state under a newer generation.
- [ ] Retry, timeout, intervention, and resume behavior are verified through the real coordinator.
- [ ] Coordination tests pass repeatedly with `-race`.

---

## HELIOS-258: Verify state-store failure handling and release readiness

**Priority:** P0  
**Issue type:** Task
**Type:** Testing / Persistence

### Current gap

Lifecycle and coordination verification must include the persistence boundaries that can lose state or leave partially applied work: Consul interruption and malformed records. Migration-specific verification remains in HELIOS-224.

### Acceptance criteria

- [ ] Consul interruption and malformed/partial desired and resource state are exercised through the production composition path.
- [ ] Secret values are absent from persisted state, operation history, control-plane logs, plans, and errors. Telemetry backend verification belongs to HELIOS-248.
- [ ] The lifecycle, coordination, and failure-injection suites pass repeatedly and clean up their own resources.
- [ ] Release verification evidence is recorded on the GitHub issue and linked from the relevant milestone.
- [ ] This is the foundation release gate that must pass before observability implementation begins under Phase 14.

---

## HELIOS-264: Bound retained operation history

**Priority:** P1  
**Issue type:** Task
**Type:** Raft / Operations

### Current gap

The Raft FSM retains every operation and snapshots the full history. Raft log compaction and retaining three snapshot files do not bound logical operation history, so memory and snapshot size grow indefinitely once durable coordination is wired.

### Acceptance criteria

- [ ] A documented retention policy bounds terminal operation history without deleting active or non-terminal operations.
- [ ] Retention is configurable with a safe default and applies consistently to memory, snapshots, and operation queries.
- [ ] Pruning is replicated through Raft and cannot race task completion or recovery.
- [ ] Active-operation ownership and idempotency guarantees for retained operations remain intact.
- [ ] Operational metrics or status expose history size and pruning activity.
- [ ] Tests cover retention boundaries, snapshots, restart, concurrent completion, and preserved active operations.

---

## HELIOS-265: Correct Docker build, healthcheck, and validation semantics

**Priority:** P1  
**Issue type:** Bug
**Type:** Docker / Validation

### Current gap

Docker `createNode` has an unreachable image-plus-context validation branch, build `args` and `target` are parsed but ignored, and only the first healthcheck reaches the runtime while HCL and Consul support repeated healthchecks.

### Acceptance criteria

- [ ] Image-plus-context validation is reachable through direct provider calls as well as HCL validation.
- [ ] Docker builds honor configured `args` and `target` without leaking secret build values into logs.
- [ ] Healthcheck translation behavior is explicit: either every supported healthcheck is applied or unsupported combinations fail validation.
- [ ] Docker runtime healthchecks and Consul health registrations agree for the same service.
- [ ] Revision calculation covers every deployment-relevant healthcheck, and the documented HELIOS-205 canonical-revision claim is qualified until this is fixed.
- [ ] Build-only and image-only behavior remains intact.
- [ ] Tests cover direct node construction, build options, multiple healthchecks, revisions, and invalid image/build combinations.

---

## HELIOS-266: Repair legacy AWS controller shim semantics

**Priority:** P2  
**Issue type:** Bug
**Type:** AWS / Legacy controller

### Current gap

`AwsCtrl` embeds `CompImpl` and therefore satisfies `CtrlShim` through a nil embedded shim. Any promoted lifecycle call can panic. The AWS SDK provider is separate; this story is limited to the legacy compute controller.

### Acceptance criteria

- [ ] `AwsCtrl` cannot satisfy `CtrlShim` with a nil or uninitialized shim.
- [ ] Unsupported legacy AWS lifecycle operations return actionable errors instead of panicking.
- [ ] Construction validates any required credentials/configuration and reports the failed phase.
- [ ] Tests exercise every advertised legacy AWS operation and confirm the separate SDK provider remains unaffected.

---

## HELIOS-267: Fix Node tag mutation semantics

**Priority:** P2  
**Issue type:** Bug
**Type:** Model / Compute

### Current gap

`Node.AddTags` uses a value receiver, so both tag-map initialization and appended tags are lost to the caller.

### Acceptance criteria

- [ ] Mutating tag operations persist on the receiving `Node`.
- [ ] Existing tag initialization and deterministic ordering behavior is preserved.
- [ ] Tests cover adding the first tags, adding to existing tags, and reuse after JSON round-trips.
- [ ] Callers that relied on value-copy behavior are reviewed for aliasing safety.

---

## HELIOS-268: Remove or repair the broken API container target

**Priority:** P2  
**Issue type:** Task
**Type:** Build / Docker

### Current gap

`bin/docker/api.dockerfile` copies and builds nonexistent `cmd/api/` sources. There is no API server implementation in the current scope.

### Acceptance criteria

- [ ] The repository has no Dockerfile target that references nonexistent source paths.
- [ ] Documentation reflects whether the API image is removed or a real API entrypoint exists.
- [ ] If the image is retained, its build is exercised in the build verification path.
- [ ] No unrelated API/server functionality is introduced solely to satisfy the stale Dockerfile.

---

## HELIOS-269: Align CLI plan previews with apply planning

**Priority:** P0  
**Issue type:** Bug
**Type:** CLI / Planning

### Current gap

CLI `plan` uses the legacy graph diff that compares a small field subset, while leader apply uses revision-based infrastructure planning. A user can therefore see a preview that disagrees with the actual apply actions.

### Acceptance criteria

- [ ] CLI plan and leader apply use the same desired-state normalization, revision calculation, and diff implementation.
- [ ] Plan output distinguishes create, update, replace, destroy, and no-op actions consistently with apply.
- [ ] Variable overrides and the selected manifest revision are identical between plan and apply.
- [ ] Previewing does not mutate state or providers.
- [ ] Tests compare CLI plan output with the actions executed by apply for representative changes.

---

## HELIOS-297: Bound retained Consul desired-state revisions

**Priority:** P1  
**Issue type:** Task
**Type:** Persistence / Consul

### Current gap

Current desired-state revision pruning is unsafe and not operator-configurable: it deletes snapshots without CAS/transaction protection or active-revision checks, and cleanup after a successful apply uses a hardcoded retention of 10. HELIOS-220 (PR #66) is addressing the underlying persistence and pruning safety. This follow-up builds on those protections with an operational retention policy, validated configuration, observability, and lifecycle coverage rather than duplicating them. It complements HELIOS-264, which bounds Raft operation history rather than Consul desired-state revisions.

### Acceptance criteria

- [ ] A documented retention policy bounds desired-state revision snapshots with a safe default and an explicit, validated configuration contract replacing the hardcoded apply-time cleanup value.
- [ ] Successful desired-state writes automatically apply retention without a separate manual cleanup step.
- [ ] Retention policy identifies the current revision and any revision required by an in-flight operation, recovery, or rollback as protected from pruning.
- [ ] Retention integrates with HELIOS-220's CAS/transaction-safe pruning so concurrent writers, pruners, and leader changes cannot leave the current pointer referencing deleted content.
- [ ] Pruning remains idempotent and preserves bounded, actionable failure behavior without corrupting current state.
- [ ] Cluster deletion removes or explicitly handles all retained revisions and their retention metadata.
- [ ] Operational status or metrics expose retained revision count, configured retention, pruning activity, and pruning failures.
- [ ] Tests cover retention boundaries, invalid configuration, automatic pruning, restart, concurrent writers/pruners, active/in-flight revision protection, and cluster deletion.

# Phase 14 — Integrated observability

The observability work is a product track, not a claim that the current static OTel setup is already a managed observability platform. It must reuse the repaired provider, desired-state, operation, and reconciliation paths rather than introduce a parallel lifecycle system.

Current foundations worth preserving:

- Proto.Actor metrics and tracing are wired through OpenTelemetry in `pkg/controller/actor/otel.go`.
- Leaders can expose a Prometheus endpoint and send OTLP metrics/traces to a configured endpoint.
- `infra.Metrics` and `infra.OpLogger` define operation and reconciliation instruments/log shapes, but production construction and end-to-end export are incomplete.
- The local-dev manifest contains a collector and an `otel_cfg` object. That is useful reference configuration, not proof that Helios owns collector lifecycle or telemetry routing.
- Consul already performs service discovery and health checks; it is not a telemetry database.

The initial reference stack remains OpenTelemetry Collector, Prometheus, Grafana Loki, Grafana Tempo, and Grafana. Backends are replaceable integrations, not permanent dependencies. The first supported workload provider target is Docker. AWS/GCP observability portability follows their provider readiness and is not implied by the existence of an AWS SDK provider.

## HELIOS-240: Define the observability architecture and telemetry identity

**Priority:** P1  
**Issue type:** Feature
**Type:** Architecture / Telemetry model

### Current gap

Observability concerns are spread across the actor controller, static manifest objects, and unconnected infra helpers. There is no independent subsystem boundary or canonical resource schema shared by metrics, logs, traces, and operational views.

### Scope

Define the observability package boundary, lifecycle ownership, supported configuration inputs, backend interfaces, and telemetry resource attributes. Keep Proto.Actor and Raft internal. Standardize OpenTelemetry resource identity without requiring application-specific SDKs.

The canonical attribute set should include, where available:

- `helios.cluster`, `helios.service`, `helios.instance`, `helios.worker`, and `helios.deployment`.
- OpenTelemetry `service.name`, `service.version`, and `deployment.environment`.
- Provider/resource identity as a low-cardinality, separately namespaced attribute when needed for debugging.

### Acceptance criteria

- [ ] An observability subsystem boundary is documented and implemented without creating a second resource/provider lifecycle path.
- [ ] Control-plane code configures observability through interfaces rather than owning collector/backend implementation details.
- [ ] A versioned telemetry resource-attribute schema is defined and applied consistently to metrics, logs, and traces.
- [ ] Cluster, service, instance, worker, deployment, and OTel service identity can be correlated without relying solely on provider-native IDs.
- [ ] Existing actor metrics and trace propagation are preserved and mapped into the schema.
- [ ] Workload telemetry does not depend on Proto.Actor.
- [ ] OTLP is the primary ingestion/transport contract; Prometheus scraping and backend-specific storage remain optional integrations.
- [ ] Consul is used for discovery/operational metadata, not long-term telemetry storage.
- [ ] Backend configuration does not leak into workload orchestration interfaces.
- [ ] Customer-facing APIs do not expose Raft or Proto.Actor concepts.

---

## HELIOS-241: Generate and reconcile managed collector configuration

**Priority:** P1  
**Issue type:** Feature
**Type:** Observability infrastructure

### Current gap

The local-dev manifest starts an OpenTelemetry Collector from a static object and service definition. Helios does not generate, validate, or reconcile that collector as a distinct managed capability.

### Scope

Represent the collector as desired observability infrastructure managed through the same provider/executor/operation path as other resources. This story exposes an internal desired-state API; user-facing HCL configuration is added later by HELIOS-247. Generate deterministic OTLP, Prometheus scraping, enrichment, and pipeline configuration. Runtime health and failure policy are covered by HELIOS-259.

### Acceptance criteria

- [ ] A cluster can declare a managed collector without hand-writing its container configuration.
- [ ] Collector configuration is generated, versioned, validated, and reproducible.
- [ ] Configuration supports independent metrics, logs, and traces pipelines where enabled.
- [ ] OTLP ingestion and Prometheus scraping can be configured together.
- [ ] Resource attributes from HELIOS-240 are added consistently at collection time.
- [ ] Configuration changes are reconciled through durable operations; failed changes are observable.
- [ ] Collector resources are removed during cluster teardown without deleting unrelated/user-managed containers.
- [ ] Integration tests verify a configuration reload or replacement and teardown, not just container existence.

---

## HELIOS-259: Manage collector runtime health and lifecycle

**Priority:** P1  
**Issue type:** Feature
**Type:** Observability infrastructure

### Current gap

A managed collector can be rendered and reconciled, but its runtime health, restart behavior, and failure isolation are not surfaced through Helios operational state.

### Acceptance criteria

- [ ] Collector instances are discoverable and have health checks.
- [ ] Collector restarts and failures follow the normal recovery policy.
- [ ] Collector/backend failure does not block unrelated workload scheduling or reconciliation.
- [ ] Collection failures are surfaced operationally without secret-bearing configuration or logs.
- [ ] Collector health is exposed as a signal that HELIOS-246 can include in cluster/service operational views.
- [ ] Tests cover collector restart, persistent failure, recovery, and leader changes.

---

## HELIOS-242: Configure telemetry backends and the reference stack

**Priority:** P1  
**Issue type:** Feature
**Type:** Backend integration / Security

### Current gap

The reference stack is documented in the README, but backend lifecycle, routing, credentials, persistence, and disablement are not implemented. There is no supported distinction between Helios-managed and externally managed telemetry destinations.

### Scope

Add backend configuration for Prometheus metrics, Loki logs, Tempo traces, and Grafana visualization. Keep backend interfaces replaceable. Support external OTLP-compatible and supported Prometheus-compatible destinations where practical.

### Acceptance criteria

- [ ] The reference backend stack has explicit desired-state and lifecycle ownership.
- [ ] Metrics, logs, and traces can be enabled and disabled independently.
- [ ] Each enabled backend has a health/readiness signal surfaced through Helios.
- [ ] Persistent storage and retention defaults are documented and configurable where supported.
- [ ] Collector routing can be changed without modifying workload resources.
- [ ] External destination endpoints and authentication/TLS settings can be configured.
- [ ] Credentials are stored as Vault-backed references or equivalent secret references, never plaintext desired state or operation records.
- [ ] Backend failure is reported without interrupting workload lifecycle operations.
- [ ] Backend data and configuration survive ordinary container/collector restarts when persistence is enabled.
- [ ] Resource requests/limits can be configured for collectors and bundled backends.

---

## HELIOS-243: Implement metrics and health telemetry

**Priority:** P1  
**Issue type:** Feature
**Type:** Metrics / Health

### Current gap

Existing actor metrics and infra metric helpers are not a complete cluster telemetry path. The infra `Metrics` and `OpLogger` are not consistently constructed in production, workers are not instrumented, and health results are not exported as a standardized telemetry series.

### Scope

Standardize Helios control-plane, worker, provider, reconciliation, operation, collector, and resource-health metrics. Add workload endpoint discovery through Consul and support Prometheus scrape targets and OTLP metric ingestion. Keep high-cardinality identifiers out of metric labels.

### Acceptance criteria

- [ ] Existing Proto.Actor metrics remain available with consistent resource attributes.
- [ ] Operation counts/durations/outcomes, active/queued operations, reconciliation duration/errors, and convergence metrics are emitted through the production path.
- [ ] Workers, leaders, providers, and observability components expose health/operational metrics.
- [ ] Resource health-check results are exposed as metrics while operational health remains authoritative for orchestration.
- [ ] Infrastructure metrics are available without workload instrumentation.
- [ ] Eligible workload Prometheus endpoints and OTLP metrics can be discovered and attributed to the correct service/instance.
- [ ] Instance creation and removal update scrape targets without manual collector edits.
- [ ] Scrape interval, endpoint path, timeout, and enablement are configurable.
- [ ] Metric names, units, and labels are documented and tested for cardinality-sensitive identifiers.
- [ ] Operation, reconciliation, and workload metrics can be queried through the configured backend.

---

## HELIOS-244: Collect and attribute workload logs

**Priority:** P1  
**Issue type:** Feature
**Type:** Logging / Workload telemetry

### Current gap

Helios does not collect or persist container logs. Core and infra logs are ordinary process output, often with interpolated errors and no standardized resource attributes or redaction.

### Scope

Collect stdout/stderr from managed workloads through the Docker provider or a provider-appropriate agent and attach stable telemetry identity. Routing, retention, and backend delivery policy are covered by HELIOS-260.

### Acceptance criteria

- [ ] Managed container stdout and stderr can be collected and attributed to cluster, service, and instance.
- [ ] Application log content is not unnecessarily rewritten or parsed into a proprietary format.
- [ ] Helios-owned logs use a documented structured format with severity, timestamp, and stable resource/operation correlation fields.
- [ ] Existing log timestamps and severity are preserved where available.
- [ ] Log collection can be enabled per cluster and service.
- [ ] Container restart and log rotation do not permanently break collection.
- [ ] Sensitive values are redacted from Helios-owned logs and telemetry metadata; known secrets are never emitted.
- [ ] Collection failures are surfaced operationally without interrupting workloads.
- [ ] Tests verify actual log collection and metadata at the provider boundary, not only collector provisioning.

---

## HELIOS-245: Implement tracing and telemetry correlation

**Priority:** P1  
**Issue type:** Feature
**Type:** Tracing / Correlation

### Current gap

OTLP trace export exists for actor-instrumented components when an endpoint is configured, but there is no managed trace backend, workload ingestion path, sampling configuration, or log/metric correlation.

### Scope

Enable OTLP trace ingestion across workers, support W3C Trace Context propagation for instrumented applications, and correlate traces with Helios resource identity, logs, and metrics through the reference backend.

### Acceptance criteria

- [ ] Applications can submit traces over supported OTLP transports and have them routed to configured storage.
- [ ] Helios resource attributes and deployment identity are attached consistently to traces.
- [ ] Sampling policy is configurable and documented.
- [ ] Trace ingestion works across multiple workers.
- [ ] W3C Trace Context propagation is supported and documented for application instrumentation.
- [ ] Helios does not require a proprietary tracing SDK.
- [ ] Logs can include trace/span IDs when instrumentation provides them.
- [ ] Reference dashboards/backend links can navigate between correlated logs, metrics, and traces where supported.
- [ ] Trace/pipeline failures are surfaced without affecting workload orchestration.
- [ ] Tests use an instrumented multi-service workload and verify a connected trace and its service metadata.

---

## HELIOS-260: Route, retain, and secure centralized logs

**Priority:** P1  
**Issue type:** Feature
**Type:** Logging / Backend integration

### Current gap

Collected workload logs have no supported routing, retention, or backend lifecycle. Collector or storage failures must not become workload-lifecycle failures.

### Acceptance criteria

- [ ] Log routing is configurable independently of collection and supports the reference and external destinations.
- [ ] Retention/default behavior is documented and reconciled where the backend supports it.
- [ ] Collector routing can change without modifying workload resources.
- [ ] Credentials for external destinations use Vault-backed references or equivalent secret references.
- [ ] Routing or destination failure is surfaced without interrupting workloads.
- [ ] Tests verify delivery to Loki and at least one external OTLP-compatible destination.
- [ ] Tests verify actual log delivery and metadata, not only collector provisioning.

---

## HELIOS-246: Expose unified cluster and service operational views

**Priority:** P1  
**Issue type:** Feature
**Type:** CLI / API / Dashboards

### Current gap

`status` exposes a node table and `convergence` exposes state separately. There is no service-level operational inspection or managed dashboard integration. Existing status is not a reliable source of truth until state hydration and plan error handling are repaired.

### Scope

Extend existing CLI/proto conventions rather than creating a separate telemetry API. Add a unified cluster health view, service inspection, telemetry references, and provisioned reference dashboards. Log, metric, and trace retrieval is owned by HELIOS-261.

### Acceptance criteria

- [ ] Cluster status distinguishes desired state, observed provider state, workload health, worker availability, and observability-component health.
- [ ] Status remains useful when a telemetry backend is unavailable and reports that degradation explicitly.
- [ ] Users can inspect a service and its instances, health, deployment metadata, and available telemetry.
- [ ] CLI commands do not require users to contact Docker hosts directly.
- [ ] Grafana data sources and reference infrastructure, workload, and collector dashboards are provisioned repeatably.
- [ ] Dashboard reconciliation preserves user modifications through a documented ownership or copy-on-write policy.

---

## HELIOS-261: Query logs, metrics, and traces through the CLI

**Priority:** P1  
**Issue type:** Feature
**Type:** CLI / Telemetry query

### Current gap

The operational views expose health and telemetry references, but there is no unified user-facing retrieval path for service logs, metrics, or traces across configured backends.

### Acceptance criteria

- [ ] `helios logs <service>` supports instance and time filters plus follow/streaming mode where the backend supports it.
- [ ] Log and telemetry query output supports readable and structured formats and reports backend errors clearly.
- [ ] Metrics and traces can be queried by service and time range with their source identified.
- [ ] Backend-specific query languages remain available through explicit native interfaces rather than being poorly reimplemented.
- [ ] Query credentials and responses follow the secret-redaction rules and do not expose backend credentials.
- [ ] CLI commands do not require users to contact Docker hosts or backend storage directly.

---

## HELIOS-247: Add declarative observability configuration

**Priority:** P1  
**Issue type:** Feature
**Type:** HCL / Desired state / Secrets

### Current gap

The HCL schema has no `observability`, `telemetry`, or `provider` blocks. Existing observability settings are controller config or manifest-specific object content. Service telemetry overrides and external destinations are not represented in desired state.

### Scope

Extend the HCL schema only after the underlying execution and secret paths are reliable. Add cluster-level observability defaults and service-level telemetry settings to the normalized desired state, preserving the existing two-manifest model.

Illustrative direction, subject to the actual HCL decoder and validation design:

```hcl
cluster "production" {
  observability {
    enabled = true

    metrics {
      enabled  = true
      interval = "15s"
    }

    logs {
      enabled   = true
      retention = "7d"
    }

    tracing {
      enabled  = true
      sampling = 0.1
    }
  }

  service "api" {
    image = "my-api:latest"

    telemetry {
      metrics {
        endpoint = "/metrics"
      }
    }
  }
}
```

### Acceptance criteria

- [ ] Cluster-level observability and each telemetry signal can be enabled/disabled independently.
- [ ] Supported service-level settings override cluster defaults, including scrape endpoint, log collection, and tracing enablement.
- [ ] Defaults, interval/duration ranges, sampling bounds, and unsupported combinations are validated before provisioning.
- [ ] Invalid configuration produces actionable errors and does not modify live resources.
- [ ] Observability configuration participates in the same desired revision and diff/plan lifecycle as workloads.
- [ ] Changing telemetry config does not restart or redeploy unrelated workloads.
- [ ] External destinations support endpoint, TLS, and Vault-backed authentication references.
- [ ] Secret values are absent from HCL-derived desired state, plans, logs, and operation history after persistence.
- [ ] Configuration changes are reconciled through durable operations.
- [ ] HCL docs and examples are updated to match the implemented schema exactly.

---

## HELIOS-248: Verify the observability vertical slice

**Priority:** P1  
**Issue type:** Task
**Type:** Integration / Product validation

### Current gap

No test proves that a user can deploy a workload and inspect real telemetry through Helios. Existing docs describe the intended experience, but there is no managed collector/backend path or telemetry-aware CLI workflow to exercise.

### Acceptance criteria

- [ ] A Docker-backed test deploys a cluster with observability and an instrumented sample service.
- [ ] Helios provisions or reconciles the managed collector and required reference backends.
- [ ] An infrastructure metric and a workload metric reach the metrics backend with correct resource attributes.
- [ ] A workload log reaches the logging backend and can be retrieved through the CLI by service and instance.
- [ ] A multi-service trace reaches the tracing backend and is correlated with the participating services.
- [ ] Cluster and service views expose health and telemetry references while distinguishing operational state from telemetry availability.
- [ ] Collector/backend failure is surfaced without stopping the workload.
- [ ] Disabling a telemetry signal updates routing without deleting unrelated workloads.
- [ ] Destroying the cluster removes only Helios-managed observability resources and preserves configured external data.
- [ ] Secret values are absent from collected logs, metrics, traces, backend configuration, and CLI query output.
- [ ] The test cleans up containers, volumes, networks, and temporary state and runs repeatably in the integration environment.

---

## Historical disposition

The previous backlog’s major implementation themes map to this iteration as follows:

| Previous theme | Current disposition |
|---|---|
| Desired/observed/operation/resource models | Retained as building blocks; correctness and persistence gaps are covered by HELIOS-202, 204, 205, 211, and 220 |
| Raft operation persistence, idempotency, serialization, fencing | Requires production integration through HELIOS-210–214, 255, and 256 |
| Constructs, graph, provider registry, translation | Requires identity, execution, and edge-case remediation through HELIOS-202, 203, 206, and 230 |
| Planning, execution, destruction, drift, reconciliation | Reopened through HELIOS-203–207, 222, and 269 |
| Leader recovery, worker coordination, retry policy | Reopened through HELIOS-212–214, 255, and 256 |
| Service expansion and graph visualization | Reopened through HELIOS-206 and HELIOS-230 |
| Operation/convergence APIs and telemetry | Must be revalidated after durable coordination and reconciliation are wired; release verification is HELIOS-231 and HELIOS-257–258 |
| Test fixtures and distributed failure tests | Existing fixtures are reusable, but the required production-boundary and real-FSM coverage is HELIOS-231 and HELIOS-257–258 |
| Consul migration | Reopened through HELIOS-224 |
| Observability roadmap (OBS/OPS/CFG) | Folded into HELIOS-240–248 and the collector/logging/query splits HELIOS-259–261 after correcting its dependency on the real provider, desired-state, operation, and reconciliation paths |

---

## Out of scope for this iteration

- Multi-region federation and multi-tenant control-plane partitioning.
- A general Kubernetes-style scheduler or controller framework.
- Automatic rollback of arbitrary infrastructure deployments.
- Resource import/adoption and cross-provider migration.
- A complete AWS/GCP/Azure provider suite beyond the selected validation path.
- Exactly-once execution of arbitrary external infrastructure side effects.
- Multi-cloud constructs spanning several providers.
- General-purpose workflow execution or remote provider execution.
- AI-assisted diagnostics or remediation. The read-only AI workflow in `docs/requirements.md` remains a later product track, not part of this backlog batch.
- Wiring the TUI to live cluster state and management operations; it remains a separate product track after the CLI/API surface is stable.
- Automatic instrumentation of arbitrary application runtimes; applications use standard OpenTelemetry instrumentation.
- A proprietary telemetry storage or query engine.
- Docker Compose/Kubernetes parity expansions beyond the explicit stories in this batch. The parity lists in `docs/known-issues.md` remain a deferred roadmap, not unowned bug work.
- Rolling-update orchestration (`maxSurge`/`maxUnavailable`-style policies) and one-command rollback; current behavior is replacement/recreate only.
- Multi-instance `replicas` scheduling; the field remains modeled but runtime execution creates one resource instance per desired resource.
- AWS default registration and provider-name-based dispatch; AWS remains explicitly configured/opt-in until that design is implemented.

---

**Iteration end state:** Helios can bootstrap a cluster through the real provider path, preserve complete desired configuration, execute safe dependency-aware lifecycle operations, persist truthful state and operation history, reject stale coordinators, recover after leader loss, and reconcile without silent success or unsafe mutation. Once those foundations are verified, Helios can also provision its telemetry pipeline, collect and correlate workload telemetry, and expose operational health through CLI and managed dashboards without requiring users to assemble the observability stack themselves.