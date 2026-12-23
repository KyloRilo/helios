# Helios First-Class Secret Resources Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-23  
**Scope:** Replace inline `vault:<path>#<field>` secret strings with first-class HCL secret blocks referenced like object resources; seed Vault from sensitive config without persisting plaintext; synchronize, detect drift, support rollback, provide a secure CLI-to-Helios upload path, and offer a separate CLI secret management/rotation surface.

## Review baseline

Checked against `origin/master` at `99bba71`, the canonical backlog, all open and closed GitHub issues/PRs, and [PR #136](https://github.com/KyloRilo/helios/pull/136) at head `da680cdb217fa04531db2042c8fb2ec05649dcdc`:

- PR #136 implements HELIOS-223 (redact secrets from durable state and diagnostics) for inline `vault:<path>#<field>` references. It intentionally does not change the HCL resource model. The owner wants a larger follow-up that replaces inline secret references with first-class secret blocks, outside PR #136.
- The owner has now expanded that follow-up: a secret value may be supplied in config, preferably through a variable passed into the secret block; a reference with no value in config or Vault must error; config values missing in Vault must synchronize; an existing Vault value that differs must require explicit overwrite confirmation; and secret rollback must be supported.
- The owner has further expanded the plan to include a Vault-agnostic CLI upload path: the CLI must not require direct Vault credentials or write Vault itself; secret material must reach Helios over an encrypted/authenticated transport; Helios-side code must perform Vault writes; and a separate CLI secret management/rotation surface must exist.
- The current evaluator extracts `object` blocks into `object.<name>[index].path` before dynamic-block expansion, and exposes only `service` and `cluster` reference namespaces. HCL clusters currently contain only `service` blocks; there is no `secret` block type, secret reference namespace, or secret resource model.
- On the PR #136 head, `pkg/secret/reference.go` parses `vault:<path>#<field>`, `pkg/controller/vault/resolver.go` resolves references, and `pkg/infra/executor.go` resolves env/build-arg values only on a cloned provider-bound node at execution time. `pkg/model/config.go` rejects literal values for sensitive-looking keys; `pkg/model/desired.go`, `config_snapshot.go`, `revision.go`, `resource_state.go`, `operation.go`, and CLI rendering redact or preserve references. These seams are the compatibility baseline.
- The CLI currently talks to the leader through Proto.Actor request messages (`pkg/api/proto/helios.proto` and `pkg/service/leader/leader.go`) over a remote configuration created in `pkg/controller/actor/actor.go`; no TLS, authentication, or secret-upload message exists. The CLI loads manifests with variables but has no secret management command or secure upload channel. This is the baseline for the new transport/CLI stories.
- Existing docs and open PRs #143 (secret-reference docs), #136 (secret redaction), #121 (domain model), #137 (Consul migration), #138 (migration docs), #133/#134/#135 (operation/plan work), and #114 (architecture docs) must be kept aligned. No existing open or closed story proposes first-class secret blocks. HELIOS-223 remains the P0 inline-reference redaction/implementation story; this batch extends its model.
- PR #143 is paused/superseded and must not merge as current guidance. Preserve it as design and migration input for HELIOS-303/307/308/309, and let HELIOS-308 own replacement documentation after the block model lands; do not modify or close PR #143 from this batch.
- HELIOS-301/HELIOS-302 are allocated in merged PR #128. HELIOS-303 through HELIOS-312 were unused in backlog, issues, PRs, and branches at allocation time.
- HELIOS-223 is the P0 security baseline; HELIOS-273/274 own HCL schema/evaluation documentation, HELIOS-276 owns resource identity, HELIOS-277/286 own state/Vault ownership, HELIOS-280/281/284/286/292 own execution and operational documentation, HELIOS-221 owns leader hydration, HELIOS-224 owns Consul migration/rollback, and HELIOS-247 owns declarative observability config.

### Design decisions this batch must resolve

The first story must produce a reviewed design decision before implementation begins. The design must compare at least:

1. **Cluster-level HCL declaration, reference in service config.** A `secret` block with a name, namespace/path metadata, and optional field mapping, referenced through a new namespace such as `secret.<name>`; this is closest to the existing `object` resource convention.
2. **Secret as a provider-managed resource.** A secret resource has lifecycle/ownership analogous to other resources, with explicit decisions about create/read/rotate/delete, import/adopt, and whether Helios writes to a backend.
3. **Config-only secret reference.** The block records only a reference to an externally managed secret store and has no provider lifecycle.

Preserve the owner-requested shape while specifying exact labels/attributes, `for_each`, field selection, dependency inference, validation errors, and where references are allowed (env, build args, provider properties, leader/worker config). The canonical Vault backend path must be derived by Helios from authorized tenant/cluster/namespace/secret identity, not accepted as an arbitrary caller-supplied path. The HCL block may carry logical path metadata but must map to that canonical identity and reject traversal, absolute paths, and cross-namespace/cluster targets before any Vault call. Secret values must not be inline literals; a value may enter only through an explicitly sensitive variable/value input.

The design must also define:

- **Config value handling:** how a variable passed to a secret block is marked/treated sensitive, how it is kept out of HCL-derived desired state, plans, operation history, diagnostics, snapshots, revision identity, and CLI output, and whether the variable is required or optional.
- **Source precedence and missing-value behavior:** a reference-only secret with no value in Vault or config is an error. If a config value is supplied and Vault is absent, synchronize it. If both exist and differ, detect drift and require explicit user confirmation before overwrite.
- **Vault versioning and CAS:** use Vault KV v2 metadata/version and check-and-set semantics where available, with the correct `data`/`metadata` paths. Specify version pinning, races between read and write, unsupported/older-Vault behavior, and safe failure when CAS is unavailable.
- **Drift and confirmation:** how drift is represented without exposing values (fingerprints/version IDs only), and how plan/apply behaves interactively and non-interactively. Automation must never silently overwrite a drifted secret; non-interactive apply must require a pre-approved plan/token or fail.
- **Rollback:** both compensating rollback when synchronization fails partway and explicit rollback to a prior Vault version/value, preserving secret history. Define how cluster/resource rollback interacts with secret rollback, and whether rollback is an operation, CLI action, or separate workflow.
- **Lifecycle:** create, update, delete, import/adopt, missing value, Vault unavailable/sealed/permission denied, and partial-failure cases.
- **CLI-to-Helios transport:** a Vault-agnostic upload path that never requires direct Vault access from the CLI and never puts secret material in manifest-path-only requests or desired-state snapshots. Define the message/API shape, protocol (Proto.Actor/protobuf or another versioned RPC), and how the CLI reaches the leader. Recommend a dedicated secret control-plane endpoint/service with TLS/mTLS plus application-layer envelope encryption, so TLS-terminating proxies cannot read or re-encrypt secret payloads. Specify endpoint identity/CA/hostname verification, certificate rotation, proxy/load-balancer behavior, replay protection, bounded request size/timeouts, and secret-safe errors. Do not claim the existing Proto.Actor remote transport is secure by default.
- **Authenticated envelope-key trust and custody:** the envelope public key must be authenticated independently of the TLS terminator. Recommend a leader key document signed by a trusted CA/identity root, containing leader identity, cluster, monotonically increasing key version, validity window, and public key; the CLI pins the trust root, validates leader identity/key version, and rejects unknown, substituted, expired, or stale keys. Recommend private-key custody in KMS/HSM/Vault transit or an equivalent non-exportable store, with rotation/revocation and failover key selection. A proxy or TLS endpoint must never be able to substitute its own envelope key. Test a malicious TLS terminator substituting a key and leader failover/key rotation.
- **Authentication, authorization, and canonical Vault paths:** recommend an identity model (OIDC/OAuth device flow with short-lived tokens for interactive CLI use and mTLS or workload identity for automation), a server-side authorization policy scoped by cluster/tenant, secret namespace/name, and action (create/read metadata/rotate/delete/rollback), and least-privilege Vault policies held only by Helios. No Vault Admin API, address, or token belongs on user machines or in CLI config. If a proxy forwards identity, trust it only from authenticated proxies with signed assertions; otherwise require end-to-end auth. The server must derive one canonical Vault path from the authorized tenant/cluster/namespace/secret identity, not accept a caller-supplied raw path. Specify normalization and the KV v2 `data`/`metadata` mapping, reject absolute paths, traversal, ambiguous separators, and cross-namespace/cluster targets before any Vault call, and preserve unrelated fields on update. Authorize both the logical identity and the canonical backend path; test traversal, cross-tenant, cross-cluster, and Consul-management-secret writes.
- **Helios-side Vault writes:** the leader owns Vault credentials and writes; the CLI receives only reference/version/status metadata. Define request/response shape for upload, rotation, rollback, and status, including operation ID, request ID, idempotency key, expected version, and safe error codes. Specify synchronous versus asynchronous behavior and how partial/failed batches are reported and retried without duplicate versions. Helios persists only references/metadata after commit.
- **Secret input:** support stdin, file descriptor, file, CI secret/env, and sensitive variable inputs, preferring not to put values in argv. The CLI may hold a config-supplied value locally, but any transfer to Helios must use the same secure channel, never the desired-state snapshot. A variable default in source HCL is user-managed sensitive source content; file/env/CLI overrides are the preferred path.
- **Ephemeral config-value path:** keep evaluated config-supplied values in a protected in-memory secret payload separate from the reference-only `DesiredState` and plan snapshots. The CLI evaluates HCL and sends any secret values only through the secure secret API; the leader must not fall back to re-reading a manifest path to recover them because that would lose CLI variable overrides. Bind the reference-only desired state to the resulting secret version before plan/apply. `helios plan` is read-only: it must never upload, rotate, sync, or otherwise mutate Vault; only an explicit `helios secret` command or a confirmed mutating apply path may do so. Binding a plan to a secret version is a read/validation operation, and a version change before apply must fail or re-enter confirmation rather than silently mutating the planned target. Recommend whether apply invokes sync automatically after confirmation or requires a prior `helios secret` command, with a safe default.
- **Upload and rotation flows:** define upload as authenticate -> authorize -> envelope encrypt -> Helios decrypt in memory -> Vault write/CAS -> reference/version result; define rotation as the same path with expected version, new Vault version, metadata update, and workload rollout/rollback. Define partial/failed batch reporting, idempotency keys/request IDs, and safe retries without duplicate versions.
- **Durable idempotency and crash recovery:** create a durable, leader-failover-safe idempotency record before any Vault mutation, unique on `(principal/cluster/tenant, idempotency key)`, with a request hash, canonical path/action, expected version, state (pending/committed/failed), resulting Vault version, timestamps, and bounded retention. Reject the same key with a different request hash; atomically claim the operation; and after an uncertain commit (leader crash after Vault write but before metadata/response), reconcile by reading the canonical Vault path/version or an operation marker before allowing retry. The recovery path must prove exactly one logical version and must not create a duplicate rotation. Specify what is stored in Consul/Raft/metadata and how it survives leader failover, without storing plaintext.
- **Drift and rotation binding:** bind each drift confirmation to a plan/secret version, config fingerprint, and short-lived approval token, so non-interactive automation cannot approve a different secret/version. Define how rotation creates a new Vault version, updates reference metadata, triggers or defers workload restart/reconciliation, and preserves old versions for rollback.
- **CLI secret management/rotation surface:** separate commands from apply/plan for upload/create, inspect metadata (not value), rotate, rollback, and delete/adopt. Define confirmation, non-interactive flags, idempotent retry, and how rotation updates references without exposing old/new values.
- **Audit and operations:** record principal, cluster/tenant, secret identity/namespace (not value), action, old/new version or keyed fingerprint, request/operation/idempotency IDs, timestamp, and outcome; no secret payload, ciphertext, token, or Vault response body in logs. Define behavior behind proxies and load balancers, including source identity and replay caches.
- **Recommendation and owner decision:** recommend the safest default for each open point; explicitly call out only decisions that genuinely require owner input after the recommendation. Do not invent a decision merely because a question exists.

### Definition of done for this batch

A story is complete only when:

1. The design or implementation is checked against the named source revision and tests, with merged, PR #136, and future behavior explicitly distinguished.
2. Secret material is never persisted or logged; references, redaction, and execution-boundary resolution are covered by negative tests.
3. Config-to-Vault synchronization is idempotent and safe: missing values error, absent Vault values synchronize, and drift requires confirmation before overwrite.
4. Rollback preserves secret history and is tested for both failed synchronization and explicit rollback; interactions with cluster/resource rollback are documented.
5. CLI upload uses encrypted, authenticated transport and Helios-side Vault writes; CLI secret management/rotation is a distinct surface from apply/plan.
6. Compatibility and migration behavior for existing `vault:` references is explicit, including error cases and no silent downgrade.
7. Source anchors, docs, and known-issue references are updated without duplicating other stories' ownership.
8. Verification evidence, including environment limitations, is recorded on the GitHub issue.

### Proposed sequencing

1. **HELIOS-303** locks the resource model, syntax, lifecycle, sync/drift/rollback contract, and compatibility policy before implementation.
2. **HELIOS-304** adds secret blocks, reference semantics, and sensitive variable/value handling in the evaluator, producing reference identities only.
3. **HELIOS-305** carries references through config, desired state, revisions, plans, snapshots, and operation records without plaintext or literal values.
4. **HELIOS-306** resolves references at execution boundaries and wires all provider-bound paths.
5. **HELIOS-307** adds Vault synchronization, CAS/version handling, drift detection/confirmation, lifecycle operations, and rollback.
6. **HELIOS-308** defines and implements the old-syntax/state migration and compatibility window.
7. **HELIOS-309** builds the secure CLI-to-Helios transport and secret upload API.
8. **HELIOS-310** adds the separate CLI secret management/rotation surface on top of that transport.
9. **HELIOS-311** verifies sync/drift/rollback, transport, and CLI security end-to-end, including failure injection.
10. **HELIOS-312** publishes the verified user, operator, synchronization, drift, rotation, and rollback documentation.

HELIOS-306 and the Vault-facing parts of 307 may be developed in parallel only after the reference model is stable; 309 depends on 307; 310 depends on 309; 311 depends on 309/310; 312 lands with the corresponding user-visible capability rather than being left to the end.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-303 | Design the secret resource, synchronization, and rollback contract | P0 | HELIOS-223, HELIOS-273, HELIOS-274 |
| HELIOS-304 | Add secret blocks and reference resolution to the HCL evaluator | P0 | HELIOS-273, HELIOS-274, HELIOS-276, HELIOS-303 |
| HELIOS-305 | Persist secret references without plaintext in config and state | P0 | HELIOS-221, HELIOS-223, HELIOS-276, HELIOS-303, HELIOS-304 |
| HELIOS-306 | Resolve referenced secrets at execution boundaries | P0 | HELIOS-223, HELIOS-255, HELIOS-280, HELIOS-303, HELIOS-305 |
| HELIOS-307 | Synchronize config secrets with Vault and support drift-safe rollback | P0 | HELIOS-223, HELIOS-276, HELIOS-303, HELIOS-304, HELIOS-305, HELIOS-306 |
| HELIOS-308 | Migrate vault syntax and preserve secret compatibility | P1 | HELIOS-223, HELIOS-273, HELIOS-274, HELIOS-303, HELIOS-304, HELIOS-305, HELIOS-307 |
| HELIOS-309 | Build secure CLI-to-Helios secret transport | P0 | HELIOS-223, HELIOS-276, HELIOS-288, HELIOS-303, HELIOS-305, HELIOS-307 |
| HELIOS-310 | Add CLI secret management and rotation commands | P0 | HELIOS-276, HELIOS-303, HELIOS-307, HELIOS-308, HELIOS-309 |
| HELIOS-311 | Verify secret synchronization, transport, and rotation safety | P0 | HELIOS-221, HELIOS-255, HELIOS-303, HELIOS-305, HELIOS-306, HELIOS-307, HELIOS-309, HELIOS-310 |
| HELIOS-312 | Document first-class secret resources and operations | P1 | HELIOS-277, HELIOS-286, HELIOS-288, HELIOS-289, HELIOS-292, HELIOS-303, HELIOS-304, HELIOS-305, HELIOS-306, HELIOS-307, HELIOS-308, HELIOS-309, HELIOS-310, HELIOS-311 |

---

# Phase 21 — First-class secret resources

## HELIOS-303: Design the secret resource, synchronization, and rollback contract

**Priority:** P0  
**Issue type:** Feature  
**Type:** HCL / Security / Architecture

### Current gap

The only supported secret syntax is an inline `vault:<path>#<field>` string in a sensitive env or build-arg value. This is not a resource: it has no name, type, dependency, or shared identity, and the same secret reference must be copied into every consumer. It also couples the user-facing configuration to Vault path conventions. The owner wants a first-class secret block that can carry a sensitive config value (preferably via a variable), synchronize to Vault, detect drift, and support rollback without weakening HELIOS-223's guarantees.

### Scope

Produce and review an architecture/design decision that covers the model, config value handling, source precedence, Vault sync, drift confirmation, rollback, lifecycle, compatibility, and downstream sequencing. Resolve HCL shape, `for_each`, field selection, reference namespace, dependency/reference validation, and which consumers may use references. Specify sensitive variable semantics and how the evaluator prevents literals from leaking into desired state, revisions, plans, snapshots, operation history, diagnostics, or CLI output.

Define Vault KV v2 behavior: version/CAS reads and writes, drift detection using versions or fingerprints, absence versus empty/deleted secret, KV v1/unsupported CAS behavior, and permission errors. Define the interactive confirmation and non-interactive plan/apply contract so automation cannot silently overwrite drift.

Define rollback: compensating a partially failed multi-secret sync, explicit rollback to a prior Vault version, preserving history, and interaction with cluster/resource rollback. Define create/update/delete/import/adopt/missing-value/Vault-unavailable/partial-failure behavior. Preserve the owner-requested shape while allowing only explicitly sensitive variable/value input rather than inline secret literals.

Record the selected design and rejected alternatives in an ADR or equivalent durable document. Include a recommended default for every open decision and explicitly identify any genuine owner decision; otherwise mark it resolved by recommendation.

### Acceptance criteria

- [ ] The decision record compares cluster-level block, provider-managed resource, and config-only reference models, with an explicit selected model and rationale.
- [ ] The selected HCL block/reference syntax is fully specified, including labels, required/optional attributes, `for_each`, field selection, sensitive variable/value input, and env/build-arg examples that use only synthetic variables.
- [ ] Config-only versus provider-managed lifecycle is decided, including who provisions, rotates, deletes, imports/adopts, and whether Helios writes to Vault.
- [ ] A reference-only secret with no config value and no Vault value is defined as an error; missing-value, empty-value, wrong-type, and unavailable-Vault behavior are specified.
- [ ] Config-value handling identifies every point where the value could leak (HCL evaluation, desired state, plans, operation records, snapshots, diagnostics, logs, metrics/traces, CLI output, revision) and the mechanism preventing it.
- [ ] The CLI upload/transport contract is explicit: Vault-agnostic CLI, encrypted/authenticated channel, Helios-side Vault writes, leader identity/authorization, replay/size/timeout limits, and no plaintext fallback.
- [ ] Envelope-key trust is authenticated independently of the TLS terminator: signed leader key document or equivalent trust root, leader identity/key-version binding, private-key custody, rotation/revocation, and unknown/stale-key behavior are specified; malicious key substitution and failover tests are included.
- [ ] The server derives one canonical Vault path from authorized tenant/cluster/namespace/secret identity, rejects traversal/absolute/ambiguous paths and cross-tenant/cluster targets, and preserves unrelated fields on update.
- [ ] A durable, leader-failover-safe idempotency record is specified before Vault mutation, including request-hash comparison, atomic state transitions, bounded retention, and read-back/reconciliation after an uncertain commit.
- [ ] `helios plan` is explicitly read-only with respect to Vault and secret state; version binding is read/validation only, and apply fails or re-confirms if the planned secret version changes.
- [ ] The separate CLI secret management/rotation surface is specified with command boundaries, metadata-only output, safe input methods, non-interactive behavior, rotation/rollback, and downstream workload implications.
- [ ] The precedence matrix covers config present/absent/empty, Vault present/absent/different/same, Vault errors, and non-interactive contexts, with an explicit default action for each.
- [ ] Vault KV v2 version/CAS semantics are specified for read, create, update, delete, and rollback, including path mapping, version pinning, race handling, history preservation, and unsupported-CAS behavior.
- [ ] Drift detection compares config and Vault without exposing values, identifies conflicting versions, and requires explicit user confirmation before any overwrite; non-interactive plans cannot silently overwrite.
- [ ] Rollback semantics cover compensating a partially failed sync and explicit rollback to a prior version/value without destroying later history, and state how cluster/resource rollback interacts.
- [ ] Create, update, delete, import/adopt, missing value, Vault unavailable/sealed/permission denied, and partial-failure behavior are specified, including which operations are idempotent and retryable.
- [ ] The design states the recommended defaults and lists only genuinely owner-required decisions with a recommendation and tradeoff; it does not use an open decision to avoid specifying safe behavior.
- [ ] Compatibility from inline `vault:` references is specified, including mixed syntax, persisted state, rollback, and user-visible errors. PR #143 is paused/superseded design input.
- [ ] Validation/redaction/negative-test strategy covers direct literals, malformed references, missing values, drift, non-interactive overwrite attempts, rollback failure, and all diagnostic surfaces.
- [ ] Downstream sequencing and dependencies are confirmed, and PR #136 head `da680cdb217fa04531db2042c8fb2ec05649dcdc` plus HELIOS-223 are linked as the baseline.

### Verification

```text
Review the decision against current evaluator, desired-state, Vault, and execution boundaries.
Trace env and build-arg references through config-value, absent-Vault, drifted-Vault, and rollback paths.
Verify no proposed artifact includes plaintext and that non-interactive overwrite is impossible without approval.
```

---

## HELIOS-304: Add secret blocks and reference resolution to the HCL evaluator

**Priority:** P0  
**Issue type:** Feature  
**Type:** HCL / Evaluation

### Current gap

`pkg/model/eval.BuildEvalContext` extracts only `object` blocks and resource references for `service` and `cluster`. `HCluster` has only `Services`, so a first-class secret block cannot be declared or referenced. Existing `object` blocks are the closest convention but produce file paths, not secret values. The owner additionally requires a secret value to be supplied in config, preferably via a variable, without that value becoming durable.

### Scope

Implement the evaluator portion of HELIOS-303: parse secret blocks, expose the chosen reference namespace, validate references, and preserve variable/local/object/dynamic-block order. Support the selected sensitive variable/value input and mark or isolate it so it never leaks into evaluated outputs. Keep evaluation deterministic and ensure references are represented as references, not resolved values. Implement the selected missing-config-value behavior and the transition policy from HELIOS-308.

### Acceptance criteria

- [ ] The selected secret block and reference syntax parses in `ParseManifest` and `ParseClusterConfig` paths with identical semantics.
- [ ] `for_each`, labels, field selection, and reference lookup match the selected design and produce deterministic results.
- [ ] Unknown, duplicate, malformed, cross-cluster, or forward references produce actionable validation errors without echoing secret-bearing values.
- [ ] A secret block accepts a sensitive value only through the selected variable/value mechanism; direct inline secret literals are rejected with a safe error.
- [ ] A config value supplied through a variable is marked/isolated as sensitive and cannot appear in evaluated output, desired state, revision, plan, diagnostics, snapshots, operation history, or CLI output.
- [ ] A reference-only secret with no config value is accepted by the evaluator as a reference, while the downstream presence check reports an error if Vault also has no value.
- [ ] Missing or empty config values, wrong types, and invalid variable references produce safe, actionable errors.
- [ ] Existing `object`, `service`, `cluster`, local, variable, and dynamic-block behavior remains unchanged when no secret blocks are present.
- [ ] Any evaluation-time backend access follows the design; otherwise evaluation remains offline and fails closed on invalid references.
- [ ] Tests cover direct references, `for_each`, missing references, invalid shape, duplicate names, invalid fields, sensitive variable handling, and negative plaintext checks.
- [ ] The parser/evaluator handles HELIOS-308's transition policy without silently accepting or dropping legacy syntax.

### Verification

```text
go test ./pkg/model/eval ./pkg/model
Run new secret-block parse/reference tests, including sensitive variable input.
Run existing object/reference/dynamic tests for regressions.
```

---

## HELIOS-305: Persist secret references without plaintext in config and state

**Priority:** P0  
**Issue type:** Feature  
**Type:** Desired state / Security

### Current gap

`DesiredState`, `ServiceSpec`, `LeaderConfigSnapshot`, revision normalization, resource state, plans, and operations have no first-class representation for a secret reference. The current inline model relies on sensitive-key heuristics and string checks to preserve `vault:` values while redacting literals. That approach cannot safely model a named secret resource, its ownership, its references, or an optional sensitive config value.

### Scope

Add a structured, serialization-safe secret-reference representation to the selected config/desired/resource/operation models. Persist only references and non-secret metadata, never config values or resolved values. Update revision, plan, state, leader config, and CLI serialization so new references are stable and deterministic. Ensure a config-supplied secret value is used only by the later Vault sync/resolution path and never becomes part of desired state, revision, plan identity, snapshots, or operation records.

### Acceptance criteria

- [ ] The selected secret reference representation round-trips through HCL-derived desired state, `DesiredState`, `InfraPlan`, resource state, leader config snapshots, operation records, and relevant CLI/API payloads without plaintext.
- [ ] Secret references are represented explicitly rather than inferred from an arbitrary string under a sensitive-looking key, or the design records why another safe representation is equivalent.
- [ ] Revision and plan identity include secret reference identity/path/field/version as selected by HELIOS-303 without including config values, resolved secret material, or unstable Vault data.
- [ ] Config-supplied secret values are consumed only by the sync path and never persisted in desired state, plans, operation tasks, snapshots, logs, or CLI output; redaction tests verify absence.
- [ ] Direct literals, `[REDACTED]`, malformed references, and non-reference values in secret fields fail closed before persistence or provider mutation.
- [ ] Serialization, clone/deepcopy, snapshots, and redaction do not mutate the in-memory reference or leak values through `MarshalJSON`, `String`, errors, or logs.
- [ ] Existing persisted state with inline `vault:` references remains readable or is explicitly rejected/migrated according to HELIOS-308; no mixed behavior is silent.
- [ ] Tests include negative persistence checks for env, build args, provider properties, nested maps/slices, resource state, plans, operations, snapshots, and CLI-rendered JSON.
- [ ] No new secret value field is added to persisted structs, and redaction tests assert both absence of values and preservation of references.

### Verification

```text
go test ./pkg/model ./pkg/infra ./pkg/controller/raft ./cmd/cli
Run negative serialization/redaction tests for every persisted surface, including config-supplied values.
Verify reference-only values survive clone and round-trip.
```

---

## HELIOS-306: Resolve referenced secrets at execution boundaries

**Priority:** P0  
**Issue type:** Feature  
**Type:** Execution / Vault / Security

### Current gap

On the PR #136 head, resolution is limited to string values in `node.Env` and `node.Context.Args` through `ResolveNodeSecrets`, with direct-create and health-restart paths routed through the same helper. First-class references must be resolved at the same or a stronger boundary, including any newly supported provider properties or resource types, without leaking into the plan, operation, or caller state.

### Scope

Implement execution-time resolution for the new reference representation. Resolve references only on cloned, provider-bound runtime inputs, integrate with the existing `secret.Resolver`/`vault.Resolver`, and ensure direct create, PlanExecutor, health restart, bootstrap, and any durable-operation paths use the same boundary. Define caching, repeated reference resolution, rotation behavior during an operation, failures, and whether resolution happens per action, per resource, or per plan. Coordinate with HELIOS-307 so config-supplied values are synchronized to Vault before or at execution according to the selected policy, never passed directly from HCL as a shortcut.

### Acceptance criteria

- [ ] All provider-bound paths resolve the new reference type through one shared execution-boundary helper: direct `CreateAndStartNode`, health restart, bootstrap, PlanExecutor actions, and durable/operation execution.
- [ ] Resolution occurs only after planning and on cloned runtime inputs; desired state, plan actions, resource state, operation tasks, and caller-owned maps remain reference-only.
- [ ] A missing resolver, missing secret, missing field, non-string/invalid field, empty value, or vault failure fails before provider mutation with a secret-safe error.
- [ ] Resolved values are added to the execution-scoped redactor before provider calls, and provider errors, logs, metrics, traces, operation history, and CLI output do not contain them.
- [ ] Config-supplied values are never used as a direct execution shortcut; they are synchronized and then resolved through the selected path so validation, drift, and audit behavior are consistent.
- [ ] Behavior is defined for repeated references to one secret, multiple fields from one secret, rotation between operations, and a secret change during a long-running plan.
- [ ] The new reference type is not resolvable by treating an arbitrary string as a reference; direct literals and malformed references fail closed.
- [ ] Tests cover env, build args, any newly supported provider properties, direct/health/bootstrap/durable paths, error cases, and no-write-back guarantees.
- [ ] Existing inline `vault:` execution behavior remains covered during the HELIOS-308 compatibility window, with no duplicate resolution or fallback that hides errors.

### Verification

```text
go test ./pkg/infra ./pkg/controller/vault ./pkg/service/core ./pkg/service/leader ./pkg/controller/raft ./cmd/cli
Run new reference execution-boundary tests and existing secret-redaction suites.
Verify no provider path bypasses the shared resolver.
```

---

## HELIOS-307: Synchronize config secrets with Vault and support drift-safe rollback

**Priority:** P0  
**Issue type:** Feature  
**Type:** Vault / Lifecycle / Security

### Current gap

`pkg/controller/vault/vault.go` supports simple KV v2 read/write but has no version/CAS-aware write, drift detection, import/adopt, or rollback. The owner requires config-supplied values to synchronize to Vault, an error when neither config nor Vault has a value, confirmation before overwriting drift, and secret rollback. None of these behaviors is safe to implement as an unconditional write.

### Scope

Implement the Vault-facing lifecycle selected by HELIOS-303. Read Vault metadata/version, synchronize missing values, detect drift, require explicit confirmation before overwriting existing values, and support rollback. Use KV v2 check-and-set/version semantics where available. Make operations idempotent and safe under concurrency, and return only secret-safe metadata, fingerprints, and version IDs in plans/results.

Define and implement create, update, delete, import/adopt, missing-value, Vault-unavailable, and partial-failure behavior. Support compensating rollback when a multi-secret sync fails and explicit rollback to a prior version without deleting later history. Integrate with the plan/confirmation model and CLI so non-interactive apply cannot silently overwrite drifted secrets; define how cluster/resource rollback invokes or is separated from secret rollback.

### Acceptance criteria

- [ ] A secret with no config value and no Vault value produces an actionable error before any mutation; empty and wrong-type values are handled according to the design.
- [ ] When a config value exists and Vault is absent, the value is written to Vault through the selected path, and the resulting reference/version metadata contains no plaintext.
- [ ] When config and Vault values match, synchronization is a no-op and does not create an unnecessary Vault version.
- [ ] When config and Vault values differ, drift is reported with safe metadata only and overwrite requires explicit user confirmation; the prompt never displays either secret value.
- [ ] The Vault write derives its canonical path from the authorized identity before any backend call; caller-supplied raw paths, traversal, absolute paths, cross-tenant/cluster targets, and writes to Helios-managed paths such as the Consul-management secret are rejected.
- [ ] Non-interactive plan/apply never silently overwrites drift: it fails closed unless an explicit pre-approved change/confirmation mechanism defined by the design is supplied.
- [ ] A durable, leader-failover-safe idempotency record is created before any Vault mutation and used for recovery after an uncertain commit; duplicate retries produce one logical version, and key reuse with a different request hash fails.
- [ ] `helios plan` performs no Vault writes, uploads, rotations, or sync mutations; plan-side tests assert no mutation, and apply re-validates/re-confirms when the bound secret version changes.
- [ ] Vault KV v2 version/CAS semantics are used for writes, including correct `data`/`metadata` path handling, version checks, and race handling; unsupported CAS/Vault versions fail safely.
- [ ] Concurrent sync attempts cannot silently overwrite a newer value; CAS conflicts are retried only when safe or surfaced as drift.
- [ ] Failed multi-secret synchronization compensates already-written secrets to their prior versions or records a precise manual recovery path; partial success is never reported as success.
- [ ] Explicit rollback restores the selected prior Vault value/version while preserving subsequent history, and its interaction with cluster/resource rollback is documented and tested.
- [ ] Delete, import/adopt, Vault unavailable/sealed/permission denied, missing path, malformed response, and partial-failure cases have defined, tested behavior.
- [ ] Plans, operation history, logs, errors, metrics, traces, and CLI output contain only reference identity, version, status, and fingerprints, never secret values or config values.
- [ ] Tests use fake Vault servers/synthetic sentinels and cover create, update, no-op, drift confirmation, non-interactive refusal, CAS conflicts, rollback success/failure, and partial failures.

### Verification

```text
go test ./pkg/controller/vault ./pkg/infra ./pkg/service/core ./pkg/service/leader ./cmd/cli
Run Vault version/CAS and drift tests with synthetic secrets only.
Run non-interactive drift-refusal and rollback failure-injection tests.
```

---

## HELIOS-308: Migrate vault syntax and preserve secret compatibility

**Priority:** P1  
**Issue type:** Task  
**Type:** Migration / HCL / Compatibility

### Current gap

Existing inline `vault:` strings exist in HCL, desired state, resource state, plans, operation records, leader config snapshots, and documentation. Replacing them with named blocks requires a deliberate transition; silently rejecting old manifests or rewriting persisted state would risk outages and secret exposure. Config-to-Vault sync adds new migration cases for old references that have no Vault value or have drifted.

### Scope

Implement the compatibility/migration policy from HELIOS-303. Provide a clear path from inline `vault:` references to named secret resources, preserve compatibility for persisted references where required, and provide validation/migration tooling or diagnostics. Decide whether migration is automatic, manual, or an explicit reapply; do not rewrite historical state silently. Cover mixed syntax, rollback, and the new config-value/Vault-state combinations.

### Acceptance criteria

- [ ] Legacy `vault:<path>#<field>` behavior follows documented phases (supported/deprecated/rejected) and emits an actionable warning or error without leaking values.
- [ ] Existing HCL manifests using inline references have a documented migration to secret blocks, including mapping examples and unsupported cases.
- [ ] Existing persisted desired/resource/config/operation references remain readable or are explicitly migrated/rejected with a safe error; no historical state is silently rewritten or resolved.
- [ ] Mixed old/new syntax behavior is defined and tested, including precedence, duplicate secret identity, and rollback to the previous version.
- [ ] Migration tooling or `validate` output identifies inline references/locations without printing secret values, and a dry-run mode is available if rewriting is supported.
- [ ] Tests cover old state reads, new state writes, old HCL parsing, mixed HCL, invalid references, and compatibility after rollback.
- [ ] Migration handles inline references with Vault absent, Vault present, and config-supplied values without silently writing secrets or losing history.
- [ ] The migration guidance distinguishes evaluation-time references from execution-time resolution and does not require storing plaintext in a migration artifact.
- [ ] HELIOS-223, HELIOS-221, and docs owners receive explicit handoff links; PR #143's inline-reference docs are identified as needing update or compatibility notes.

### Verification

```text
go test ./pkg/model ./pkg/infra ./cmd/cli
Run migration/compatibility tests with synthetic references only.
Check generated docs and diagnostics contain no secret material.
```

---

## HELIOS-309: Build secure CLI-to-Helios secret transport

**Priority:** P0  
**Issue type:** Feature  
**Type:** Security / Transport / API

### Current gap

The CLI currently communicates with the leader through Proto.Actor request messages over a remote configuration created in `pkg/controller/actor/actor.go`; no TLS, authentication, or secret-upload message exists. `PlanUpdateRequest` and `ApplyPlanRequest` support manifest paths and desired-state snapshots, not secret material, and the CLI has no secret upload path. The owner requires a Vault-agnostic CLI path that does not need direct Vault access, with encrypted/authenticated transport and Helios-side Vault writes.

### Scope

Design and implement the secure transport/API selected by HELIOS-303 for CLI-to-Helios secret upload. The CLI must not hold Vault credentials or write Vault directly. It must send secret material only over an encrypted, authenticated channel to the leader/secret service, which performs the Vault write. Add protobuf/RPC message definitions or another versioned API as decided, including request identity, authorization, replay protection, size limits, timeouts, and secret-safe errors. Update actor/remote configuration or provide a documented tunnel/alternative; do not claim the existing plaintext Proto.Actor transport is secure.

Define how the CLI obtains and validates the leader identity, how users are authenticated/authorized, how keys/tokens are stored and rotated, and how errors distinguish auth failure, transport failure, and Vault failure without exposing secret values. Ensure the plaintext value is held only in memory for the request, redacted in all diagnostic surfaces, and never persisted by the transport or operation history.

### Acceptance criteria

- [ ] The CLI can upload a secret to Helios without direct Vault credentials or network access to Vault; the leader/Helios side performs the Vault write.
- [ ] Transport is encrypted and authenticated, with explicit identity and authorization for secret write/read/rotation/delete operations; unauthenticated or unauthorized requests fail closed.
- [ ] The selected API is versioned and defines request/response fields for reference identity, optional value payload, operation ID/idempotency key, expected version, and secret-safe errors.
- [ ] The envelope public key is authenticated independently of the TLS terminator, with a trust root, leader identity/key-version binding, private-key custody, rotation/revocation, and unknown/stale-key rejection; a malicious TLS terminator substituting the key is tested.
- [ ] Replay protection, request size limits, timeouts, idempotency, and retry behavior are defined and tested; duplicate uploads do not create duplicate secrets or versions.
- [ ] A durable idempotency record is created before the Vault write and reconciled after an uncertain commit/leader failover; retrying on another leader produces exactly one logical version, and key reuse with a different request hash fails.
- [ ] Secret values never appear in protobuf debug output, logs, metrics, traces, operation history, CLI output, error strings, or persisted transport state.
- [ ] The leader/Helios side clears or bounds sensitive buffers where practical and never writes the uploaded value to desired state, plans, snapshots, or operation records.
- [ ] The existing actor transport is either upgraded to the selected secure channel or explicitly bypassed/tunneled with a documented secure deployment model; no plaintext fallback is allowed for secret operations.
- [ ] Authentication/authorization failure, leader unavailable, network failure, and Vault failure are distinguishable without leaking secrets; partial failures are idempotent/recoverable.
- [ ] Tests cover encrypted/authenticated transport, unauthorized callers, replay, oversized payloads, timeouts, duplicate requests, secret-safe errors, and no-direct-Vault-from-CLI behavior.
- [ ] The transport contract is compatible with the rotation commands in HELIOS-310 and the sync/drift behavior in HELIOS-307.

### Verification

```text
go test ./pkg/api/proto ./pkg/controller/actor ./pkg/service/leader ./cmd/cli
Run transport security tests with synthetic secrets only.
Verify the CLI cannot reach Vault and that no plaintext appears in wire/test logs.
```

---

## HELIOS-310: Add CLI secret management and rotation commands

**Priority:** P0  
**Issue type:** Feature  
**Type:** CLI / Secret lifecycle

### Current gap

The CLI has no secret-specific command surface. Users must manage Vault directly or pass values through manifests, and there is no safe way to rotate, inspect metadata, delete, or roll back a secret through Helios. The owner wants a separate management/rotation surface that uses the secure transport from HELIOS-309 and Helios-side Vault writes from HELIOS-307.

### Scope

Add distinct CLI commands/subcommands for secret create/upload, metadata inspection, rotation, rollback, and delete/adopt as selected by the design. These commands must not require direct Vault credentials and must never print secret values. They must use the secure transport, support interactive confirmation and explicit non-interactive flags, and return references/versions/status rather than secret material.

Define command syntax, output, idempotency, error handling, rotation semantics (new version, reference update, downstream rollout), and how rotation interacts with drift confirmation, failed sync rollback, and cluster/resource rollback. Ensure old/new values are never both held in logs or output and avoid requiring the user to put values in shell history where possible (stdin/file descriptor/secure prompt alternatives).

### Acceptance criteria

- [ ] CLI provides dedicated secret management commands separate from `apply`/`plan`, with documented syntax for upload/create, metadata inspect, rotate, rollback, and delete/adopt.
- [ ] Commands never require direct Vault access and never print secret values, including in errors, debug output, shell history guidance, or dry-run output.
- [ ] Interactive secret input supports a safe path that avoids command-line arguments where practical; non-interactive usage has explicit, auditable flags and no silent overwrite.
- [ ] Rotation creates a new Vault version, updates the reference/version metadata used by Helios, and triggers or documents the required workload rollout without resolving values into desired state.
- [ ] Rotation and rollback are idempotent and safe under retry, concurrent callers, and leader failover; stale version/CAS conflicts are surfaced as drift, not overwritten.
- [ ] Metadata inspection shows reference, version, status, and non-secret metadata only; unknown/deleted secrets are clearly distinguished from unavailable Vault.
- [ ] Delete/adopt semantics are explicit about whether Vault data, references, and workloads are affected; destructive actions require confirmation.
- [ ] Commands integrate with the secure transport's auth, replay protection, request limits, and secret-safe errors.
- [ ] Tests cover command parsing, output redaction, rotation, rollback, metadata, delete/adopt, non-interactive refusal, auth failure, and transport failure.
- [ ] CLI docs/help clearly state that secret values must not be passed in shell arguments where a secure alternative exists and that Vault credentials belong to Helios, not the CLI.

### Verification

```text
go test ./cmd/cli ./pkg/service/leader ./pkg/controller/vault
Run CLI secret command tests with fake transport and synthetic secrets.
Check help/output/errors for secret absence and safe shell usage guidance.
```

---

## HELIOS-311: Verify secret synchronization, transport, and rotation safety

**Priority:** P0  
**Issue type:** Task  
**Type:** Testing / Security / Reliability

### Current gap

Config-to-Vault synchronization, encrypted CLI transport, and rotation are safety-critical distributed mutations. Unit tests alone cannot prove behavior under Vault latency, CAS conflicts, concurrent writers, leader changes, transport failures, or partial failures. The story must verify that no path silently overwrites drift, leaks config/uploaded values, or loses secret history.

### Scope

Build bounded, deterministic integration and failure-injection coverage for the sync/drift/rollback implementation and the secure CLI transport/management commands, using fake or real Vault and transport test topologies as appropriate. Verify non-interactive behavior, concurrent writes, leader interruption, replay/auth failures, and recovery. Coordinate with HELIOS-257 for general coordinator failure injection and HELIOS-258 for state-store release readiness rather than duplicating their scope.

### Acceptance criteria

- [ ] A test topology exercises Vault version/CAS reads and writes and can inject latency, write failures, stale versions, and concurrent updates.
- [ ] The CLI transport is exercised for encryption/authentication, authorization failure, replay, oversized payloads, timeout, duplicate/idempotent requests, and leader failover without exposing secrets.
- [ ] CLI secret upload, rotation, rollback, metadata, and delete/adopt commands are exercised against the transport and Vault test topology; no command requires direct Vault access.
- [ ] Config-to-Vault create, no-op, and explicit overwrite paths are verified end-to-end, while drift without confirmation never overwrites.
- [ ] Non-interactive plan/apply and secret commands refuse drifted overwrites, while an explicitly approved change follows the designed path and is audited.
- [ ] Missing value in both config and Vault fails before mutation; Vault unavailable/sealed/permission failures fail safely with secret-free errors.
- [ ] Failed multi-secret sync compensates prior writes or records the exact recovery path, with no secret history lost and no false success.
- [ ] Explicit rollback restores the prior value/version and preserves later history; cluster/resource rollback interaction is verified.
- [ ] Leader interruption and concurrent CAS races are tested for eventual safe behavior and no silent data loss.
- [ ] Captured wire/transport data, plans, state, operation history, logs, metrics, traces, CLI output, and errors contain no config/uploaded/resolved secret values.
- [ ] Test output distinguishes product failures from Vault/environment failures and uses only synthetic sentinels.

### Verification

```text
go test ./pkg/controller/vault ./pkg/infra ./pkg/service/core ./pkg/service/leader ./cmd/cli ./pkg/controller/actor
Run sync/drift/rotation/transport failure-injection tests repeatedly.
Record environment, failures, and evidence on the issue.
```

---

## HELIOS-312: Document first-class secret resources and operations

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Security / Operations

### Current gap

The HCL reference, clustering/Vault docs, CLI reference, known-issues guidance, and runbooks currently describe inline `vault:` references and sensitive-key validation, with no secure secret upload/management surface. They must be updated to the new resource model, transport, lifecycle, troubleshooting, and migration, without duplicating canonical ownership in other documentation stories.

### Scope

Document the selected secret block/reference model, sensitive variable/value handling, config-only versus provider-managed lifecycle, provisioning/rotation/deletion, execution-time resolution, config-to-Vault sync, drift confirmation, non-interactive behavior, secure CLI transport, secret management commands, rollback, validation/redaction, compatibility/migration, and operational troubleshooting. Coordinate with HELIOS-273/274 (HCL), HELIOS-276 (resource identity), HELIOS-277/286 (state/Vault), HELIOS-288 (API/messaging), HELIOS-289 (CLI), HELIOS-292 (operations), and PR #143 rather than creating parallel contradictory documentation.

### Acceptance criteria

- [ ] HCL reference documents the secret block, reference syntax, sensitive variable/value input, `for_each`, validation errors, and complete env/build-arg/provider-property examples without real secrets.
- [ ] Operations docs explain how to provision a secret, configure Vault access on the Helios side, supply a config value, synchronize it, reference fields, rotate values, remove references, and verify resolution, including what Helios does and does not manage.
- [ ] CLI docs cover the secret upload/management/rotation commands, secure input alternatives to command-line arguments, authentication/authorization setup, non-interactive flags, output redaction, and the fact that the CLI does not need direct Vault access.
- [ ] Transport/API docs describe the encrypted/authenticated channel, identity model, message contracts, replay protection, limits/timeouts, and failure modes without exposing implementation-sensitive secrets.
- [ ] Sync/drift docs define the precedence matrix, absent-value errors, no-op behavior, confirmation prompts, non-interactive behavior, CAS/version requirements, and safe automation patterns.
- [ ] Rollback docs cover failed-sync compensation and explicit rollback to prior versions, history preservation, CLI rollback commands, and interaction with cluster/resource rollback.
- [ ] Compatibility/migration docs cover old `vault:` syntax, mixed syntax, persisted state, rollback, and the transition timeline from HELIOS-308.
- [ ] Security docs state exact persistence/redaction/execution boundaries and heuristic limitations, and distinguish references, config/uploaded values, resolved values, redaction markers, and provider-bound runtime copies.
- [ ] Troubleshooting covers missing resolver, transport/auth failure, permission denied, missing secret/field, non-string field, invalid block/reference, empty values, drift conflicts, CAS failures, rotation, Vault unavailable, and safe rollback.
- [ ] Source anchors are checked against the implemented revision, and docs identify any behavior that remains unimplemented or PR #136-specific.
- [ ] Cross-links are added to relevant HCL/domain/state/Vault/CLI/operations notes without duplicating canonical explanations; PR #143 and stale inline-reference docs are updated or explicitly superseded.
- [ ] Examples and tests use synthetic sentinels only and are validated against the new parser/executor/CLI.

### Verification

```text
Validate examples against the new parser, execution tests, and CLI help/output.
Check links/anchors and source-revision labels.
Run relevant documentation checks where available and record environment limits.
```

---

## Relationship to existing work

| Existing story or PR | Relationship |
|---|---|
| HELIOS-221 | Leader hydration must preserve secret references and not expect plaintext in leader config snapshots. |
| HELIOS-223 | P0 inline-reference redaction and execution-boundary baseline; PR #136 is the source baseline, not a place for this feature. |
| HELIOS-224 | Owns Consul migration/rollback; Vault secret rollback is separate and must not alter Consul migration semantics. |
| HELIOS-247 | Declarative observability config may consume secret references later; no shared implementation is assumed. |
| HELIOS-255 | Operation/history surfaces must remain secret-free when references become structured and sync operations are recorded. |
| HELIOS-257 / HELIOS-258 | Own general coordination and state-store failure injection/release verification; HELIOS-311 covers secret-specific behavior. |
| HELIOS-273 / HELIOS-274 | Own HCL schema and evaluator documentation. |
| HELIOS-276 | Owns resource identity, references, outputs, and construct boundaries. |
| HELIOS-277 / HELIOS-286 | Own state ownership and Vault authentication/token flow. |
| HELIOS-280 / HELIOS-281 / HELIOS-284 | Own planning, reconciliation, and service execution documentation. |
| HELIOS-288 / HELIOS-289 | Own API/messaging and CLI command documentation, including the secret transport and management commands. |
| HELIOS-292 | Owns local cluster operations and secret provisioning runbooks. |
| PR #114 / PR #121 / PR #143 | Open documentation work must not contradict the new model; PR #143 specifically documents inline references and is paused/superseded. |
| PR #136 | Source baseline for redaction, reference parsing, and execution-boundary behavior. Do not modify it from this batch. |

## Out of scope

- Implementing the feature in this batch; these are backlog stories only.
- Modifying PR #136 or PR #143 or changing HELIOS-223 acceptance criteria.
- Choosing the final HCL syntax before HELIOS-303 records the design decision.
- Persisting or logging config/resolved secret values, or weakening fail-closed behavior to preserve compatibility.
- Automatic overwrite of drifted Vault secrets in non-interactive contexts.
- Expanding into a full secret-management product, multi-cluster federation, or a new secret backend.
- Altering unrelated backlog stories or claiming implementation completion.