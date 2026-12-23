# Helios First-Class Secret Resources Backlog

**Status:** Proposed for review  
**Last reviewed:** 2026-12-23  
**Scope:** Replace inline `vault:<path>#<field>` secret strings in workload configuration with first-class HCL secret blocks referenced like object resources, while keeping secret values out of desired state, plans, operation records, logs, errors, metrics, traces, and CLI output.

## Review baseline

Checked against `origin/master` at `99bba71`, the canonical backlog, all open and closed GitHub issues/PRs, and [PR #136](https://github.com/KyloRilo/helios/pull/136) at head `da680cdb217fa04531db2042c8fb2ec05649dcdc`:

- PR #136 implements HELIOS-223 (redact secrets from durable state and diagnostics) for inline `vault:<path>#<field>` references. It intentionally does not change the HCL resource model. The owner wants a larger follow-up that replaces inline secret references with first-class secret blocks, outside PR #136.
- The current evaluator extracts `object` blocks into `object.<name>[index].path` before dynamic-block expansion, and exposes only `service` and `cluster` reference namespaces. HCL clusters currently contain only `service` blocks; there is no `secret` block type, secret reference namespace, or secret resource model.
- On the PR #136 head, `pkg/secret/reference.go` parses `vault:<path>#<field>`, `pkg/controller/vault/resolver.go` resolves references, and `pkg/infra/executor.go` resolves env/build-arg values only on a cloned provider-bound node at execution time. `pkg/model/config.go` rejects literal values for sensitive-looking keys; `pkg/model/desired.go`, `config_snapshot.go`, `revision.go`, `resource_state.go`, `operation.go`, and CLI rendering redact or preserve references. These seams are the compatibility baseline for any new syntax.
- Existing docs and open PRs #143 (secret-reference docs), #136 (secret redaction), #121 (domain model), #137 (Consul migration), #138 (migration docs), #133/#134/#135 (operation/plan work), and #114 (architecture docs) must be kept aligned. No existing open or closed story proposes first-class secret blocks. HELIOS-223 remains the P0 inline-reference redaction/implementation story; this batch extends its model rather than reopening or duplicating it.
- PR #143 is paused/superseded and must not merge as current guidance. Preserve it as design and migration input for HELIOS-303/307, and let HELIOS-308 own the replacement documentation after the block model lands; do not modify or close PR #143 from this batch.
- HELIOS-301/HELIOS-302 are already allocated in draft PR #128. HELIOS-303 through HELIOS-308 were unused in backlog, issues, PRs, and branches at allocation time.
- HELIOS-223 is the P0 security baseline; HELIOS-273/274 own HCL schema/evaluation documentation, HELIOS-276 owns resource identity, HELIOS-277/286 own state/Vault ownership, HELIOS-280/281/284/286/292 own execution and operational documentation, HELIOS-247 owns declarative observability config, and HELIOS-221 owns leader hydration.

### Design decisions this batch must resolve

The stories below intentionally do not hard-code a syntax that the current parser cannot support. The first story must produce a reviewed design decision before implementation begins. The design must at least compare:

1. **Cluster-level HCL declaration, reference in service config.** For example, a `secret` block with a name and a source path/field, referenced through a new namespace such as `secret.<name>`; this is closest to the existing `object` resource convention.
2. **Secret as a provider-managed resource.** A secret resource has a lifecycle/ownership model analogous to other resources, with explicit decisions about whether it is created/read/rotated/deleted by Helios, only read at execution, or out-of-band provisioned.
3. **Config-only secret reference.** The block records only a reference to an externally managed secret store and has no provider lifecycle, while still being a first-class resource for validation, dependency, naming, and documentation purposes.

The design must specify exact HCL block labels/attributes, reference syntax for `for_each`, field selection, dependency inference, validation errors, and whether references are allowed in env, build args, provider properties, and leader/worker config. It must also decide whether secret values may ever be inline in a block (the default should remain: never) and how existing `vault:` strings are handled during a compatibility window.

### Definition of done for this batch

A story is complete only when:

1. The design or implementation is checked against the named source revision and tests, with merged, PR #136, and future behavior explicitly distinguished.
2. Secret material is never persisted or logged; references, redaction, and execution-boundary resolution are covered by negative tests.
3. Compatibility and migration behavior for existing `vault:` references is explicit, including error cases and no silent downgrade.
4. Source anchors, docs, and known-issue references are updated without duplicating other stories' ownership.
5. Verification evidence, including environment limitations, is recorded on the GitHub issue.

### Proposed sequencing

1. **HELIOS-303** locks the resource model, syntax, lifecycle, and compatibility contract before implementation.
2. **HELIOS-304** adds the HCL block and reference semantics, producing reference identities only.
3. **HELIOS-305** carries those identities through config, desired state, revisions, plans, snapshots, and operation records without plaintext.
4. **HELIOS-306** resolves identities at execution boundaries and wires all provider-bound paths.
5. **HELIOS-307** defines and implements the old-syntax/state migration and compatibility window.
6. **HELIOS-308** publishes the verified user, operator, and migration documentation.

Steps 304 and 305 may be developed in parallel only after 303 is accepted; 306 depends on 305, and 307 can begin once the reference model is stable. 308 should land with the corresponding implementation rather than being left until the end if a capability becomes user-visible earlier.

---

## Story index

GitHub Issues are the source of truth for completion state. This index records scope, priority, and dependencies only.

| Story | Title | Priority | Depends on |
|---|---|---|---|
| HELIOS-303 | Design the secret resource model and reference contract | P0 | HELIOS-223, HELIOS-273, HELIOS-274 |
| HELIOS-304 | Add secret blocks and reference resolution to the HCL evaluator | P0 | HELIOS-273, HELIOS-274, HELIOS-276, HELIOS-303 |
| HELIOS-305 | Persist secret references without plaintext in config and state | P0 | HELIOS-221, HELIOS-223, HELIOS-276, HELIOS-303, HELIOS-304 |
| HELIOS-306 | Resolve referenced secrets at execution boundaries | P0 | HELIOS-223, HELIOS-255, HELIOS-280, HELIOS-303, HELIOS-305 |
| HELIOS-307 | Migrate vault syntax and preserve secret compatibility | P1 | HELIOS-223, HELIOS-273, HELIOS-274, HELIOS-303, HELIOS-304, HELIOS-305 |
| HELIOS-308 | Document first-class secret resources and operations | P1 | HELIOS-277, HELIOS-286, HELIOS-292, HELIOS-303, HELIOS-304, HELIOS-305, HELIOS-306, HELIOS-307 |

---

# Phase 21 — First-class secret resources

## HELIOS-303: Design the secret resource model and reference contract

**Priority:** P0  
**Issue type:** Feature  
**Type:** HCL / Security / Architecture

### Current gap

The only supported secret syntax is an inline `vault:<path>#<field>` string in a sensitive env or build-arg value. This is not a resource: it has no name, type, dependency, or shared identity, and the same secret reference must be copied into every consumer. It also couples the user-facing configuration to Vault path conventions and the `vault:` prefix. The design must replace it with a first-class resource block and reference model without regressing HELIOS-223's redaction and execution-boundary guarantees.

### Scope

Produce and review an architecture/design decision that covers:

- Exact HCL shape for a secret block, its labels/attributes, source/path/field semantics, `for_each`, and errors.
- Reference namespace and expression shape, including whether references mirror `object.<name>[index].path` and how env/build-arg/provider-property values consume them.
- Config-only versus provider-managed lifecycle, ownership, rotation, deletion, and whether secrets are ever written to a backend by Helios.
- Dependency inference, ordering, reference validation, unknown/missing references, and whether secrets can depend on services or vice versa.
- Persistence and revision representation at a high level, with detailed implementation owned by later stories.
- Evaluation-time Vault access: whether the evaluator reads Vault, must stay offline, or resolves only at execution; how credentials are supplied; and failure behavior.
- Compatibility/transition from inline `vault:` references, including a migration window, deprecation/error policy, mixed syntax, and whether existing persisted references remain readable.
- Validation, redaction, negative testing, docs, and operator experience.
- Non-goals and explicit unsupported scenarios.

Record the selected design and rejected alternatives in an ADR or equivalent durable document. The design must be reviewed against PR #136's implementation and HELIOS-223 before the follow-on implementation stories begin.

### Acceptance criteria

- [ ] The decision record compares at least the cluster-level block, provider-managed resource, and config-only reference models, with an explicit selected model and rationale.
- [ ] The selected HCL block/reference syntax is fully specified, including labels, required/optional attributes, `for_each`, field selection, validation errors, and examples for env and build args.
- [ ] Config-only versus provider-managed lifecycle is decided, including who provisions, rotates, and deletes secrets, whether Helios writes to a secret backend, and how references behave when the backing secret changes.
- [ ] Reference resolution timing is explicit: HCL evaluation, desired-state construction, planning, and execution boundaries are distinguished, with no plaintext captured into desired state, revision, or plan artifacts.
- [ ] The existing `vault:` syntax has a documented compatibility and migration policy: accepted/deprecated/rejected phases, mixed-syntax behavior, persisted-state compatibility, and user-visible errors.
- [ ] Validation, redaction, and negative-test strategy covers direct literals, malformed references, missing secrets, wrong fields/types, cross-cluster references, and error/log/plan/state surfaces.
- [ ] The decision names the downstream stories and their sequencing, including dependencies on HELIOS-223, HELIOS-221, HELIOS-255/280 execution, and documentation owners.
- [ ] PR #143 is treated as paused/superseded design input, not current documentation: its inline-reference material is retained for migration guidance and must not merge as the target model.
- [ ] The design explicitly states unsupported cases and does not silently weaken HELIOS-223's requirement that secret values never persist or appear in diagnostics.
- [ ] PR #136 head `da680cdb217fa04531db2042c8fb2ec05649dcdc` and HELIOS-223 are linked as the baseline; any later merged/base changes are called out.

### Verification

```text
Review the decision against current evaluator, desired-state, and execution boundaries.
Trace one proposed env reference and one build-arg reference end-to-end on paper.
Confirm follow-on stories have unambiguous implementation ownership.
```

---

## HELIOS-304: Add secret blocks and reference resolution to the HCL evaluator

**Priority:** P0  
**Issue type:** Feature  
**Type:** HCL / Evaluation

### Current gap

`pkg/model/eval.BuildEvalContext` extracts only `object` blocks and resource references for `service` and `cluster`. `HCluster` has only `Services`, so a first-class secret block cannot be declared or referenced. Existing `object` blocks are the closest convention but produce file paths, not secret values.

### Scope

Implement the evaluator portion of the selected HELIOS-303 design: parse the new secret blocks, expose the chosen reference namespace, validate references, and preserve the existing variable/local/object/dynamic-block order. Keep evaluation deterministic and ensure a secret reference is represented as a reference, not a resolved value. Any backend access must follow the design; absent an explicit decision, evaluation must remain offline and fail closed on invalid references.

### Acceptance criteria

- [ ] The selected secret block and reference syntax parses in both `ParseManifest` and `ParseClusterConfig`/`ParseClusterConfig`-equivalent paths with the same semantics.
- [ ] `for_each`, labels, field selection, and reference lookup match the selected design and produce deterministic results.
- [ ] Unknown, duplicate, malformed, cross-cluster, or forward references produce actionable validation errors without echoing secret-bearing values.
- [ ] Secret references in env and build args resolve to reference identities at evaluation time and cannot be evaluated to plaintext by HCL.
- [ ] Existing `object`, `service`, `cluster`, local, variable, and dynamic-block behavior remains unchanged when no secret blocks are present.
- [ ] If the design permits evaluation-time backend reads, they are authenticated, bounded, redacted on error, and explicitly tested; otherwise no network or Vault dependency is introduced in the evaluator.
- [ ] Tests cover direct references, `for_each`, missing references, invalid block shape, duplicate names, invalid fields, and no plaintext in evaluated output/diagnostics.
- [ ] The parser/evaluator handles the transition policy from HELIOS-307 rather than silently accepting or dropping legacy syntax.

### Verification

```text
go test ./pkg/model/eval ./pkg/model
Run new secret-block parse/reference tests.
Run existing object/reference/dynamic tests for regressions.
```

---

## HELIOS-305: Persist secret references without plaintext in config and state

**Priority:** P0  
**Issue type:** Feature  
**Type:** Desired state / Security

### Current gap

`DesiredState`, `ServiceSpec`, `LeaderConfigSnapshot`, revision normalization, resource state, plans, and operations have no first-class representation for a secret reference. The current inline model relies on sensitive-key heuristics and string checks to preserve `vault:` values while redacting literals. That approach cannot safely model a named secret resource, its ownership, or its references, and any unrecognized key can bypass the boundary.

### Scope

Add a structured, serialization-safe secret-reference representation to the selected config/desired/resource/operation models. Persist only references, never resolved values. Update revision, plan, state, leader config, and CLI serialization so new references are stable and deterministic, while legacy `vault:` values follow the compatibility policy. Replace the "preserve string if it looks like a Vault reference" assumptions with an explicit type or equivalent validation.

### Acceptance criteria

- [ ] The selected secret reference representation round-trips through HCL-derived desired state, `DesiredState`, `InfraPlan`, resource state, leader config snapshots, operation records, and relevant CLI/API payloads without plaintext.
- [ ] Secret references are represented explicitly rather than inferred from an arbitrary string under a sensitive-looking key, or the design records why another safe representation is equivalent.
- [ ] Revision and plan identity include secret reference identity/version/path/field as selected by HELIOS-303 without including resolved secret material or unstable data.
- [ ] Direct literals, `[REDACTED]`, malformed references, and non-reference values in secret fields fail closed before persistence or provider mutation.
- [ ] Serialization, clone/deepcopy, snapshots, and redaction do not mutate the in-memory reference or leak values through `MarshalJSON`, `String`, errors, or logs.
- [ ] Existing persisted state with inline `vault:` references remains readable or is explicitly rejected/migrated according to HELIOS-307; no mixed behavior is silent.
- [ ] Tests include negative persistence checks for env, build args, provider properties, nested maps/slices, resource state, plans, operations, snapshots, and CLI-rendered JSON.
- [ ] No new secret value field is added to persisted structs, and redaction tests assert both absence of values and preservation of references.

### Verification

```text
go test ./pkg/model ./pkg/infra ./pkg/controller/raft ./cmd/cli
Run negative serialization/redaction tests for every persisted surface.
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

Implement execution-time resolution for the new reference representation. Resolve references only on cloned, provider-bound runtime inputs, integrate with the existing `secret.Resolver`/`vault.Resolver`, and ensure direct create, PlanExecutor, health restart, bootstrap, and any durable-operation paths use the same boundary. Decide and document caching, repeated reference resolution, rotation behavior during an operation, failures, and whether resolution happens per action, per resource, or per plan.

### Acceptance criteria

- [ ] All provider-bound paths resolve the new reference type through one shared execution-boundary helper: direct `CreateAndStartNode`, health restart, bootstrap, PlanExecutor actions, and durable/operation execution.
- [ ] Resolution occurs only after planning and on cloned runtime inputs; desired state, plan actions, resource state, operation tasks, and caller-owned maps remain reference-only.
- [ ] A missing resolver, missing secret, missing field, non-string/invalid field, empty value, or vault failure fails before provider mutation with a secret-safe error.
- [ ] Resolved values are added to the execution-scoped redactor before provider calls, and provider errors, logs, metrics, traces, operation history, and CLI output do not contain them.
- [ ] Behavior is defined for repeated references to one secret, multiple fields from one secret, rotation between operations, and a secret change during a long-running plan.
- [ ] The new reference type is not resolvable by treating an arbitrary string as a reference; direct literals and malformed references fail closed.
- [ ] Tests cover env, build args, any newly supported provider properties, direct/health/bootstrap/durable paths, error cases, and no-write-back guarantees.
- [ ] Existing inline `vault:` execution behavior remains covered during the HELIOS-307 compatibility window, with no duplicate resolution or fallback that hides errors.

### Verification

```text
go test ./pkg/infra ./pkg/controller/vault ./pkg/service/core ./pkg/service/leader ./pkg/controller/raft ./cmd/cli
Run new reference execution-boundary tests and existing secret-redaction suites.
Verify no provider path bypasses the shared resolver.
```

---

## HELIOS-307: Migrate vault syntax and preserve secret compatibility

**Priority:** P1  
**Issue type:** Task  
**Type:** Migration / HCL / Compatibility

### Current gap

Existing inline `vault:` strings exist in HCL, desired state, resource state, plans, operation records, leader config snapshots, and documentation. Replacing them with named blocks requires a deliberate transition; silently rejecting old manifests or rewriting persisted state would risk outages and secret exposure.

### Scope

Implement the compatibility/migration policy from HELIOS-303. Provide a clear path from inline `vault:` references to named secret resources, preserve compatibility for persisted references where required, and provide validation/migration tooling or diagnostics. Decide whether migration is automatic, manual, or an explicit reapply; do not rewrite historical state silently. Cover mixed syntax and rollback behavior.

### Acceptance criteria

- [ ] Legacy `vault:<path>#<field>` behavior follows the documented phases (supported/deprecated/rejected) and emits an actionable warning or error without leaking values.
- [ ] Existing HCL manifests using inline references have a documented migration to secret blocks, including mapping examples and any unsupported cases.
- [ ] Existing persisted desired/resource/config/operation references remain readable or are explicitly migrated/rejected with a safe error; no historical state is silently rewritten or resolved.
- [ ] Mixed old/new syntax behavior is defined and tested, including precedence, duplicate secret identity, and rollback to the previous version.
- [ ] Migration tooling or `validate` output identifies inline references/locations without printing secret values, and a dry-run mode is available if rewriting is supported.
- [ ] Tests cover old state reads, new state writes, old HCL parsing, mixed HCL, invalid references, and compatibility after rollback.
- [ ] The migration guidance distinguishes evaluation-time references from execution-time resolution and does not require storing plaintext in a migration artifact.
- [ ] HELIOS-223, HELIOS-221, and any docs owner receive explicit handoff links; PR #143's inline-reference docs are identified as needing an update or compatibility note.

### Verification

```text
go test ./pkg/model ./pkg/infra ./cmd/cli
Run migration/compatibility tests with synthetic references only.
Check generated docs and diagnostics contain no secret material.
```

---

## HELIOS-308: Document first-class secret resources and operations

**Priority:** P1  
**Issue type:** Task  
**Type:** Documentation / Security / Operations

### Current gap

The HCL reference, clustering/Vault docs, known-issues guidance, and runbooks currently describe inline `vault:` references and sensitive-key validation. They must be updated to the new resource model, including lifecycle, troubleshooting, and migration, without duplicating canonical ownership in other documentation stories.

### Scope

Document the selected secret block/reference model, config-only or provider-managed lifecycle, provisioning/rotation/deletion, execution-time resolution, validation/redaction behavior, compatibility/migration, and operational troubleshooting. Coordinate with HELIOS-273/274 (HCL), HELIOS-276 (resource identity), HELIOS-277/286 (state/Vault), HELIOS-280/281/284 (execution/reconciliation), HELIOS-292 (operations), and PR #143 rather than creating parallel contradictory documentation.

### Acceptance criteria

- [ ] HCL reference documents the secret block, reference syntax, `for_each`, validation errors, and complete env/build-arg/provider-property examples without real secrets.
- [ ] Operations docs explain how to provision a secret, configure Vault access, reference fields, rotate values, remove references, and verify resolution, including what Helios does and does not manage.
- [ ] Compatibility/migration docs cover old `vault:` syntax, mixed syntax, persisted state, rollback, and the transition timeline from HELIOS-307.
- [ ] Security docs state the exact persistence/redaction/execution boundaries and heuristic limitations, and clearly distinguish references, resolved values, redaction markers, and provider-bound runtime copies.
- [ ] Troubleshooting covers missing resolver, permission denied, missing secret/field, non-string field, invalid block/reference, empty values, rotation, and safe rollback.
- [ ] Source anchors are checked against the implemented revision, and docs identify any behavior that remains unimplemented or PR #136-specific.
- [ ] Cross-links are added to relevant HCL/domain/state/Vault/CLI/operations notes without duplicating canonical explanations; PR #143 and any stale inline-reference docs are updated or explicitly superseded.
- [ ] Examples and tests use synthetic sentinels only and are validated against the new parser/executor.

### Verification

```text
Validate examples against the new parser and execution tests.
Check links/anchors and source-revision labels.
Run relevant documentation checks where available and record environment limits.
```

---

## Relationship to existing work

| Existing story or PR | Relationship |
|---|---|
| HELIOS-221 | Leader hydration must preserve secret references and not expect plaintext in leader config snapshots. |
| HELIOS-223 | P0 inline-reference redaction and execution-boundary baseline; PR #136 is the source baseline, not a place for this feature. |
| HELIOS-247 | Declarative observability config may consume secret references later; no shared implementation is assumed. |
| HELIOS-255 | Operation/history surfaces must remain secret-free when references become structured. |
| HELIOS-273 / HELIOS-274 | Own HCL schema and evaluator documentation. |
| HELIOS-276 | Owns resource identity, references, outputs, and construct boundaries. |
| HELIOS-277 / HELIOS-286 | Own state ownership and Vault authentication/token flow. |
| HELIOS-280 / HELIOS-281 / HELIOS-284 | Own planning, reconciliation, and service execution documentation. |
| HELIOS-292 | Owns local cluster operations and secret provisioning runbooks. |
| PR #114 / PR #121 / PR #143 | Open documentation work must not contradict the new model; PR #143 specifically documents inline references. |
| PR #136 | Source baseline for redaction, reference parsing, and execution-boundary behavior. Do not modify it from this batch. |

## Out of scope

- Implementing the feature in this batch; these are backlog stories only.
- Modifying PR #136 or changing its HELIOS-223 acceptance criteria.
- Choosing the final HCL syntax before HELIOS-303 records the design decision.
- Persisting or logging resolved secret values, or weakening fail-closed behavior to preserve compatibility.
- Expanding into a full secret-management product, multi-cluster federation, or a new secret backend.
- Altering unrelated backlog stories or claiming implementation completion.