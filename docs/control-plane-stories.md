# Helios Control-Plane Evolution: Architecture Stories

**Status:** Proposed backlog\
**Purpose:** A staged set of engineering stories for evolving Helios
from leader-coordinated, dependency-aware deployment orchestration
toward a declarative infrastructure control plane.

This backlog is intended to be imported into the Helios project and
executed by a development AI agent. Stories are deliberately scoped
around observable behavior and acceptance criteria rather than
prescribing every implementation detail.

------------------------------------------------------------------------

## 1. Context and architectural direction

Helios currently has a Go-based, actor-oriented architecture using
Proto.Actor, Consul, Vault, HashiCorp Raft, HCL, and a Docker provider.

The current architecture, as understood when this backlog was written:

-   Helios has multiple leader instances and uses Raft primarily for
    leader election.
-   Each Raft peer maintains its own local BoltDB storage.
-   The elected leader coordinates orchestration and workers.
-   Consul KV stores operational state.
-   The leader compares the environment against operational state in
    Consul KV and uses that information to detect and recover missing or
    unhealthy services.
-   HCL is evaluated into an internal representation/service dependency
    graph.
-   Workers execute assigned tasks.
-   Docker is the functional compute provider. AWS and GCP provider
    implementations are not yet functional.
-   Vault manages certificates and tokens used by Helios.
-   OpenTelemetry and Prometheus instrumentation are present.

The target architecture should preserve the useful parts of this
foundation while making several state and coordination boundaries
explicit.

### Target principles

1.  **HCL defines desired state.** It describes what the customer wants
    Helios to maintain.
2.  **Observed state describes reality.** It records what Helios can
    currently discover about the environment, preferably corroborated by
    the relevant provider.
3.  **Operational state describes work.** It records submitted
    operations, task progress, outcomes, retries, and recovery
    checkpoints.
4.  **Reconciliation compares desired and observed state.** It
    determines what changes are required; it should not blindly replay
    old deployment steps.
5.  **Workers execute; providers perform infrastructure interactions.**
    Keep planning, coordination, execution, and provider-specific
    behavior separated.
6.  **Mutations are serialized per customer cluster.** Independent
    clusters may progress concurrently, but conflicting operations
    against one cluster must not execute concurrently.
7.  **Leadership is not a substitute for operation safety.** Raft
    election identifies the active coordinator; idempotency, durable
    operation records, and fencing protect work across retries and
    leader transitions.
8.  **Do not prematurely turn all application state into a Raft state
    machine.** Keep the current Raft/BoltDB election mechanism unless a
    demonstrated consistency requirement justifies expanding its
    responsibility.

### Important terminology

  -----------------------------------------------------------------------
  Term                                Meaning
  ----------------------------------- -----------------------------------
  Desired state                       The normalized, versioned result of
                                      evaluating a user's HCL
                                      configuration

  Observed state                      The latest known description of
                                      resources actually present in the
                                      target environment

  Operational state                   The state of Helios operations and
                                      their tasks

  Reconciliation                      Comparing desired and observed
                                      state and deriving required changes

  Plan                                A set of proposed changes derived
                                      from a particular desired-state
                                      revision and observed-state
                                      snapshot

  Apply                               Executing an accepted plan

  Cluster                             A customer environment or other
                                      independently managed deployment
                                      boundary

  Fencing token                       A monotonically increasing
                                      ownership generation used to reject
                                      work from a previous coordinator
  -----------------------------------------------------------------------

These are logical models. They do not necessarily require three separate
databases or services.

------------------------------------------------------------------------

## 2. Suggested delivery order

The sequence below is a dependency-aware roadmap, not a requirement to
implement every story in one release.

  -----------------------------------------------------------------------
  Phase                   Focus                   Outcome
  ----------------------- ----------------------- -----------------------
  0                       Architecture inventory  Existing behavior and
                          and contracts           state ownership are
                                                  documented

  1                       State model and         Desired state, observed
                          operation lifecycle     state, and operations
                                                  have explicit
                                                  identities

  2                       Safe mutation           Per-cluster
                          coordination            serialization,
                                                  idempotency, and
                                                  fencing

  3                       Provider observation    Helios can detect drift
                          and reconciliation      and calculate
                                                  corrective actions

  4                       Recovery and resilience A new leader can safely
                                                  recover interrupted
                                                  work

  5                       Hardening and future    Failure behavior is
                          consistency options     tested and storage
                                                  tradeoffs are
                                                  documented
  -----------------------------------------------------------------------

### Priority guidance

-   **P0 --- Foundational:** Needed to make subsequent work safe or
    well-defined.
-   **P1 --- Core capability:** Needed for the intended control-plane
    behavior.
-   **P2 --- Follow-on:** Valuable, but can wait until the foundations
    are validated.

------------------------------------------------------------------------

# Epic 0 --- Establish architectural contracts

## HELIOS-001: Document current orchestration and state ownership

**Priority:** P0\
**Type:** Architecture / Investigation

### Story

As a Helios developer, I want the current orchestration lifecycle and
state ownership documented, so that future changes preserve existing
behavior and do not accidentally conflate Raft leadership, Consul
operational state, actor state, and infrastructure reality.

### Scope

Trace the current path from CLI/API configuration submission through HCL
evaluation, graph construction, leader coordination, worker execution,
provider interaction, and Consul KV updates.

Document: - What is stored in each leader's Raft/BoltDB state. - What is
and is not replicated by Raft. - How leadership is established and how a
leader recognizes that it is no longer authoritative. - Which Consul KV
keys represent service state, cluster state, or other metadata. - Which
component writes and reads each state record. - How health checks and
missing-service recovery currently work. - Whether workers can continue
executing after leader loss. - How duplicate requests and retries
currently behave.

### Acceptance criteria

-   [ ] A current-state architecture diagram exists.
-   [ ] The current apply/deploy lifecycle is documented end to end.
-   [ ] Raft responsibilities are explicitly distinguished from Consul
    KV responsibilities.
-   [ ] Existing Consul KV schemas and key ownership are documented.
-   [ ] The current recovery loop's inputs, decisions, and side effects
    are documented.
-   [ ] Known race conditions, failure windows, and assumptions are
    listed.
-   [ ] The document distinguishes implemented behavior from planned
    behavior.

### Notes

Do not refactor the architecture as part of this story. The goal is to
establish an accurate baseline before changing contracts.

------------------------------------------------------------------------

## HELIOS-002: Define cluster identity and configuration revision semantics

**Priority:** P0\
**Type:** Architecture / Core

### Story

As a Helios operator, I want every managed customer environment and
evaluated configuration to have a stable identity and revision, so that
operations, state records, and reconciliation results can be associated
with an unambiguous target and configuration.

### Scope

Define: - The canonical identity of a managed cluster/environment. - How
an HCL configuration maps to that identity. - How a normalized
configuration is serialized and hashed. - Whether revisions are content
hashes, monotonic revision numbers, or both. - How configuration
changes, formatting-only changes, and evaluation changes affect revision
identity. - How revision history is retained.

### Acceptance criteria

-   [ ] Every managed environment has a stable `ClusterID`.
-   [ ] Every successfully evaluated configuration has a deterministic
    revision or content hash.
-   [ ] Equivalent normalized configurations produce the same content
    hash.
-   [ ] A changed desired configuration produces a different revision.
-   [ ] Operations can reference both `ClusterID` and the exact
    desired-state revision they target.
-   [ ] Revision semantics are documented and covered by tests.
-   [ ] Existing configuration workflows remain compatible or have a
    documented migration path.

------------------------------------------------------------------------

# Epic 1 --- Separate desired, observed, and operational state

## HELIOS-010: Introduce a normalized desired-state model

**Priority:** P0\
**Type:** Core / Architecture

### Story

As the reconciliation engine, I want HCL evaluation to produce a
normalized desired-state representation, so that orchestration logic
consumes a stable model rather than depending directly on HCL parser
structures.

### Scope

Build on the existing HCL evaluation and service-graph generation. The
desired-state model should represent, as applicable: - Cluster identity
and configuration revision. - Resource/service identity and type. -
Provider selection and provider-specific configuration. -
Dependencies. - Desired instance count or equivalent cardinality. -
Desired configuration and lifecycle attributes. - References to secrets
without embedding secret values in persisted state.

Avoid duplicating HCL parsing logic inside controllers or workers.

### Acceptance criteria

-   [ ] HCL evaluation produces a typed desired-state representation.
-   [ ] Each resource has a stable identity within its cluster.
-   [ ] Dependencies refer to stable resource identities.
-   [ ] The representation is independent of parser implementation
    details.
-   [ ] The representation can be serialized and versioned.
-   [ ] The desired-state revision is calculated from normalized
    content.
-   [ ] Secret values are not written into ordinary desired-state
    records or logs.
-   [ ] Existing dependency-aware deployment can consume the new
    representation.

------------------------------------------------------------------------

## HELIOS-011: Define an observed-state model

**Priority:** P0\
**Type:** Core / Architecture

### Story

As the reconciliation engine, I want a consistent observed-state model,
so that Helios can describe what actually exists independently of what a
previous apply operation recorded.

### Scope

Define a provider-neutral representation of discovered resources. It
should support: - Cluster and resource identity. - Resource type and
provider. - Provider-native resource identifier. - Actual configuration
or relevant observed attributes. - Lifecycle status. - Health status,
where available. - Last observation time. - Observation source and any
errors or uncertainty.

The model must distinguish "not found" from "could not determine." A
provider timeout must not be interpreted as proof that a resource does
not exist.

### Acceptance criteria

-   [ ] A versioned observed-state model exists.
-   [ ] Observed resources can be correlated with desired resources
    using stable identities.
-   [ ] Provider-native identifiers are retained where needed.
-   [ ] The model represents unknown, unavailable, and not-found results
    distinctly.
-   [ ] Observation timestamps and source are recorded.
-   [ ] Provider errors do not silently become resource deletion
    observations.
-   [ ] The model can represent resources that exist but are no longer
    declared in desired state.
-   [ ] Tests cover missing resources, unknown observations, and
    provider failures.

------------------------------------------------------------------------

## HELIOS-012: Define an operation and task lifecycle model

**Priority:** P0\
**Type:** Core

### Story

As an operator, I want every mutating request to have a durable
operation identity and lifecycle, so that Helios can report progress,
prevent duplicate work, and recover after interruption.

### Scope

Define operation and task records. At minimum, an operation should
identify: - Operation ID. - Cluster ID. - Operation type (for example,
apply, destroy, or refresh). - Desired-state revision, when
applicable. - Idempotency key or request identity. - Coordinator fencing
token. - Status and timestamps. - Task identities and task outcomes. -
Error information suitable for diagnosis.

Use explicit, documented states. Avoid ambiguous status transitions.

### Acceptance criteria

-   [ ] Operations have globally unique IDs.
-   [ ] Every operation belongs to exactly one cluster.
-   [ ] Apply operations reference a desired-state revision.
-   [ ] Task records have stable identities within an operation.
-   [ ] Valid state transitions are documented and enforced.
-   [ ] Terminal states are distinguishable from retryable/interrupted
    states.
-   [ ] An operation's history can be queried without reconstructing it
    from transient actor memory.
-   [ ] Sensitive values are excluded from operation records and error
    messages.

------------------------------------------------------------------------

## HELIOS-013: Persist desired-state snapshots and revision history

**Priority:** P1\
**Type:** Persistence

### Story

As a Helios operator, I want accepted desired-state revisions to be
persisted, so that a leader restart or later configuration change does
not erase the configuration associated with an operation.

### Scope

Persist normalized desired-state snapshots or a durable reference to
immutable snapshots. Define retention and migration behavior.

### Acceptance criteria

-   [ ] An accepted revision can be retrieved by cluster ID and
    revision.
-   [ ] An operation can retrieve the exact desired-state snapshot it
    was created against.
-   [ ] A newer configuration does not mutate an older snapshot.
-   [ ] Snapshot schema versions are recorded.
-   [ ] Persistence failures prevent an operation from being accepted as
    durable.
-   [ ] A documented retention policy exists.
-   [ ] Existing Consul KV data is migrated or remains readable through
    a compatibility layer where required.

------------------------------------------------------------------------

# Epic 2 --- Durable operations and safe coordination

## HELIOS-020: Persist operation records and task progress

**Priority:** P0\
**Type:** Persistence / Core

### Story

As a replacement leader, I want to retrieve accepted operations and
their task progress, so that I can determine what was completed and what
requires recovery.

### Scope

Implement a persistence interface for operation records and task
updates. Consul KV may be used initially, but isolate storage access
behind a Helios-owned interface.

Consider: - Atomic creation of an operation record. - Conditional
updates or compare-and-set semantics. - Task progress updates. -
Terminal status updates. - Schema versioning. - Pagination or bounded
history retrieval.

### Acceptance criteria

-   [ ] Operation records survive leader process restarts.
-   [ ] Task progress survives leader process restarts.
-   [ ] Concurrent updates cannot silently overwrite newer operation
    versions.
-   [ ] Writes use Consul KV transaction/CAS capabilities where
    appropriate.
-   [ ] Storage errors are surfaced to the coordinator.
-   [ ] Operation persistence is accessed through an interface rather
    than scattered direct KV calls.
-   [ ] Tests cover conflicting writes and transient Consul failures.

### Design constraint

Do not assume that multiple Consul KV writes and a Raft leadership
decision form one atomic transaction. Document the consistency
guarantees actually provided.

------------------------------------------------------------------------

## HELIOS-021: Serialize mutating operations per cluster

**Priority:** P0\
**Type:** Coordination

### Story

As a customer, I want conflicting operations against the same cluster to
execute in a controlled order, so that simultaneous apply, destroy, or
upgrade requests cannot corrupt the environment.

### Scope

Introduce a per-cluster operation coordinator or equivalent
serialization mechanism.

Required behavior: - At most one conflicting mutating operation is
active for a cluster. - Independent clusters can execute operations
concurrently. - Requests for a busy cluster follow a documented policy:
queue, reject, or coalesce. - Read-only inspection should not be
unnecessarily blocked. - The mechanism remains safe across leader
transitions.

Start with a simple policy. Queueing a distinct later revision and
deduplicating an identical request is a reasonable initial behavior.

### Acceptance criteria

-   [ ] Two simultaneous applies for the same cluster cannot both become
    active.
-   [ ] An apply and destroy for the same cluster cannot execute
    concurrently.
-   [ ] Operations for different clusters can proceed concurrently.
-   [ ] Identical requests can be deduplicated using a stable
    idempotency key or equivalent identity.
-   [ ] Distinct configuration revisions are handled according to the
    documented queue/rejection policy.
-   [ ] The active operation is durably identifiable.
-   [ ] A leader transition cannot cause a second leader to
    independently acquire the same cluster operation.
-   [ ] Concurrency tests exercise simultaneous requests and leadership
    changes.

### Implementation note

A Proto.Cluster virtual actor/grain may be a useful implementation
abstraction for a stable per-cluster coordinator. Its placement and
lifecycle alone must not be treated as a durable distributed lock. The
ownership decision must be backed by durable conditional state or
another mechanism with explicit consistency guarantees.

------------------------------------------------------------------------

## HELIOS-022: Add operation idempotency

**Priority:** P0\
**Type:** Reliability

### Story

As a customer or automation client, I want retries of the same request
to resolve to the same logical operation, so that network retries and
client timeouts do not accidentally trigger duplicate infrastructure
changes.

### Scope

Define idempotency semantics for operation submission and task
execution.

### Acceptance criteria

-   [ ] Operation submission accepts or derives an idempotency key.
-   [ ] Repeating a request with the same key and equivalent payload
    returns the existing operation.
-   [ ] Reusing a key with a materially different payload returns a
    clear conflict.
-   [ ] Task execution can safely detect and handle duplicate
    dispatches.
-   [ ] Provider operations are idempotent where possible, or use
    precondition/read-before-write logic.
-   [ ] Duplicate worker responses do not incorrectly advance or regress
    operation state.
-   [ ] Tests cover client retry, duplicate actor message, worker retry,
    and leader restart scenarios.

### Design note

Do not promise exactly-once external side effects. Aim for durable
intent, at-least-once-safe execution, idempotent provider actions, and
reconciliation of uncertain outcomes.

------------------------------------------------------------------------

## HELIOS-023: Introduce coordinator fencing tokens

**Priority:** P0\
**Type:** Distributed Systems / Reliability

### Story

As Helios, I want each new coordinator ownership generation to receive a
monotonically increasing fencing token, so that work from an obsolete
leader cannot overwrite newer decisions or continue making authorized
mutations.

### Scope

Define how tokens are allocated, persisted, propagated to workers, and
validated at mutation boundaries.

### Acceptance criteria

-   [ ] Each cluster's coordinator ownership has a monotonically
    increasing token or generation.
-   [ ] A newly acquired ownership generation receives a token greater
    than the previous generation.
-   [ ] Operations and task dispatches carry the token.
-   [ ] State updates reject stale tokens.
-   [ ] Workers validate ownership before beginning a mutation and
    before committing results.
-   [ ] Where possible, provider mutations are protected by token-aware
    preconditions or an equivalent ownership check.
-   [ ] Stale workers cannot mark newer operations complete.
-   [ ] Tests simulate a paused old leader/worker resuming after a new
    leader has taken ownership.

### Important limitation

A fencing token is only effective if the system performing the protected
write checks it. Checking the token only when a task is dispatched is
insufficient if an old worker can later perform an external side effect.
For providers that cannot enforce fencing, combine ownership checks with
idempotency, resource identity, and subsequent reconciliation.

------------------------------------------------------------------------

# Epic 3 --- Provider observation and reconciliation

## HELIOS-030: Define provider inspection capabilities

**Priority:** P0\
**Type:** Provider Architecture

### Story

As the reconciliation engine, I want providers to expose a consistent
inspection interface, so that Helios can discover actual infrastructure
state rather than assuming its last recorded operation describes
reality.

### Scope

Review the existing compute-provider abstraction and define the minimum
provider capabilities required for observation.

Potential capabilities: - Discover a resource by Helios resource
identity or provider ID. - Retrieve resource attributes and lifecycle
status. - Determine whether a resource is absent, present, or unknown. -
Enumerate resources managed by a cluster, where supported. - Report
provider/API errors distinctly.

Do not require AWS or GCP implementations as part of this story. Docker
is the first concrete provider.

### Acceptance criteria

-   [ ] Provider inspection contracts are documented.
-   [ ] The Docker provider implements the required inspection
    operations.
-   [ ] Inspection results map into the provider-neutral observed-state
    model.
-   [ ] Missing resources are distinguished from provider/API failures.
-   [ ] Provider timeouts and partial results are represented
    explicitly.
-   [ ] Tests use both real Docker integration tests and deterministic
    provider fakes.
-   [ ] Existing provider execution behavior remains compatible.

------------------------------------------------------------------------

## HELIOS-031: Implement cluster state refresh

**Priority:** P1\
**Type:** Provider / State

### Story

As a Helios operator, I want Helios to refresh observed state from the
provider, so that state comparisons are based on current infrastructure
rather than only on historical KV records.

### Scope

Implement an explicit refresh operation that: 1. Identifies resources
Helios manages for a cluster. 2. Queries the relevant provider. 3.
Normalizes provider results. 4. Persists the observed-state snapshot or
updates. 5. Records observation time and errors.

### Acceptance criteria

-   [ ] A cluster can be explicitly refreshed.
-   [ ] Refresh queries the provider rather than trusting only previous
    KV state.
-   [ ] Observed state is updated after a successful refresh.
-   [ ] A failed or partial refresh does not overwrite valid
    observations with false "missing" results.
-   [ ] Refresh can run without applying mutations.
-   [ ] The result exposes resources that are present, missing,
    unhealthy, or unknown.
-   [ ] Refresh behavior is covered by integration tests.

------------------------------------------------------------------------

## HELIOS-032: Implement desired-versus-observed diffing

**Priority:** P1\
**Type:** Reconciliation

### Story

As the reconciliation engine, I want to compare a desired-state revision
with observed state, so that Helios can identify exactly which resources
need to be created, updated, replaced, or removed.

### Scope

Build a deterministic diff engine that produces a plan without
performing mutations.

Initial action categories may include: - Create missing resource. -
Update an out-of-date resource. - Replace a resource when in-place
update is not supported. - Remove an orphaned resource, subject to
explicit deletion policy. - No-op for resources already matching desired
state. - Unknown/manual intervention when observation is insufficient.

### Acceptance criteria

-   [ ] Diffing is a pure or side-effect-free operation.
-   [ ] Given identical desired and observed inputs, the same plan is
    produced.
-   [ ] The plan identifies the desired revision and observed-state
    snapshot/version used.
-   [ ] Missing, changed, matching, orphaned, and unknown resources are
    represented.
-   [ ] Dependencies determine a valid execution order.
-   [ ] Destructive actions are identifiable and can be gated by
    policy/approval.
-   [ ] Provider uncertainty does not produce an unsafe destructive
    action.
-   [ ] Unit tests cover representative graph and drift scenarios.

------------------------------------------------------------------------

## HELIOS-033: Introduce a reconciliation controller

**Priority:** P1\
**Type:** Core / Control Plane

### Story

As a Helios operator, I want a reconciliation controller to repeatedly
compare desired and observed state, so that Helios can converge managed
environments toward their declared configuration without requiring every
recovery action to be manually initiated.

### Scope

Implement a controller that: 1. Loads the current desired-state
revision. 2. Refreshes or obtains sufficiently fresh observed state. 3.
Computes a diff/plan. 4. Submits required work through the operation
coordinator. 5. Observes execution results. 6. Repeats until converged,
blocked, or awaiting intervention.

The controller should not bypass operation serialization or directly
execute provider mutations.

### Acceptance criteria

-   [ ] Reconciliation is separate from provider execution.
-   [ ] Reconciliation uses versioned desired and observed state.
-   [ ] Generated changes are submitted through the durable operation
    lifecycle.
-   [ ] Repeated reconciliation does not create duplicate operations for
    unchanged state.
-   [ ] A cluster can reach a stable "converged" state.
-   [ ] Failed or unknown observations do not trigger unsafe corrective
    actions.
-   [ ] Reconciliation supports backoff and avoids tight retry loops.
-   [ ] Reconciliation can be paused or disabled per cluster.
-   [ ] Tests cover drift correction, no-op convergence, repeated runs,
    and partial failures.

### Scope boundary

Do not attempt a fully general Kubernetes-style controller framework in
this story. Implement the smallest reliable reconciliation loop for the
existing Helios resource model.

------------------------------------------------------------------------

## HELIOS-034: Make deletion and orphan handling explicit

**Priority:** P1\
**Type:** Reconciliation / Safety

### Story

As a customer, I want Helios to handle resources that exist but are no
longer declared in HCL according to explicit lifecycle rules, so that
configuration changes do not unexpectedly delete valuable
infrastructure.

### Scope

Define resource ownership and deletion policy. Distinguish: - A resource
managed by Helios and removed from desired state. - A resource that
Helios discovers but does not own. - A resource whose ownership is
uncertain. - A resource intentionally retained or protected.

### Acceptance criteria

-   [ ] Helios can identify resources it owns.
-   [ ] Undeclared but Helios-owned resources are represented as
    orphans.
-   [ ] Unowned resources are not automatically deleted.
-   [ ] Destructive changes are visible in plans.
-   [ ] A configurable protection/retention policy exists or is
    explicitly deferred with safe defaults.
-   [ ] Destroy behavior is explicit and testable.
-   [ ] Tests verify that unknown or unowned resources are not deleted.

------------------------------------------------------------------------

# Epic 4 --- Recovery and leader transitions

## HELIOS-040: Recover interrupted operations after leader election

**Priority:** P0\
**Type:** Reliability / Distributed Systems

### Story

As Helios, I want a newly elected leader to inspect durable operation
records and recover interrupted work, so that a leader crash does not
leave clusters permanently locked or cause blind duplicate execution.

### Scope

On becoming active: 1. Establish current leadership/ownership. 2.
Acquire or advance relevant fencing generations. 3. Load non-terminal
operations. 4. Determine which tasks completed, failed, or have
uncertain outcomes. 5. Refresh provider state when needed. 6. Resume,
retry, supersede, or mark operations for intervention according to
documented rules.

### Acceptance criteria

-   [ ] The new leader can enumerate non-terminal operations.
-   [ ] Recovery does not assume that an unrecorded task failed.
-   [ ] Uncertain external side effects are checked against provider
    state before retry.
-   [ ] Stale fencing tokens are invalidated.
-   [ ] Recovery respects per-cluster serialization.
-   [ ] Recovery decisions are recorded in operation history.
-   [ ] A cluster is not left permanently blocked by a dead leader's
    operation lease.
-   [ ] Integration tests kill the active leader at multiple points in
    an operation and verify safe recovery.

------------------------------------------------------------------------

## HELIOS-041: Define worker behavior during coordinator loss

**Priority:** P0\
**Type:** Reliability / Actors

### Story

As Helios, I want workers to behave predictably when their coordinator
becomes unavailable or loses leadership, so that orphaned tasks cannot
continue making uncontrolled changes.

### Scope

Define task lease/ownership behavior, cancellation semantics, and what
workers do when they cannot confirm their coordinator remains
authoritative.

### Acceptance criteria

-   [ ] Workers can detect loss of coordinator communication or
    authorization.
-   [ ] Workers do not accept new mutations from an unrecognized
    coordinator generation.
-   [ ] Long-running tasks have a documented cancellation/checkpoint
    policy.
-   [ ] Workers report task outcomes when connectivity returns, without
    overwriting newer operation state.
-   [ ] A stale worker cannot commit a result using an obsolete fencing
    token.
-   [ ] Tests cover coordinator loss before execution, during execution,
    and after provider side effects but before result persistence.

### Design note

Cancellation cannot undo every infrastructure side effect. Recovery must
be able to inspect reality and reconcile from it.

------------------------------------------------------------------------

## HELIOS-042: Add operation timeout, retry, and manual-intervention policies

**Priority:** P1\
**Type:** Reliability

### Story

As an operator, I want predictable timeout and retry policies, so that
transient failures are retried safely while persistent or ambiguous
failures are surfaced for intervention.

### Acceptance criteria

-   [ ] Operations and tasks have configurable or documented timeout
    behavior.
-   [ ] Retryable and non-retryable errors are distinguishable.
-   [ ] Retries use bounded attempts and backoff.
-   [ ] Retried tasks preserve stable task identity and idempotency
    semantics.
-   [ ] Ambiguous outcomes trigger observation/reconciliation before
    repeating side effects.
-   [ ] Operations can enter a manual-intervention state.
-   [ ] Retry decisions and errors are visible in operation history.
-   [ ] Tests cover exhausted retries, timeouts, and recovery after
    uncertain outcomes.

------------------------------------------------------------------------

# Epic 5 --- API, observability, and operability

## HELIOS-050: Expose operation status and history

**Priority:** P1\
**Type:** API / CLI

### Story

As a Helios user, I want to inspect operation status and history, so
that I can understand what Helios is doing and diagnose failed or
stalled deployments.

### Scope

Expose: - Operation ID and cluster ID. - Operation type and desired
revision. - Status and timestamps. - Task-level progress. - Current
blocker or failure reason. - Whether the operation is queued, active,
retrying, or awaiting intervention.

Use the existing CLI/API conventions where possible.

### Acceptance criteria

-   [ ] A user can retrieve an operation by ID.
-   [ ] A user can list recent operations for a cluster.
-   [ ] Task progress and errors are visible.
-   [ ] Terminal and non-terminal states are clearly distinguishable.
-   [ ] Output does not expose secrets or sensitive provider
    credentials.
-   [ ] Tests cover successful, failed, queued, and interrupted
    operations.

------------------------------------------------------------------------

## HELIOS-051: Expose desired, observed, and convergence status

**Priority:** P1\
**Type:** API / CLI / Observability

### Story

As a Helios user, I want to inspect desired state, observed state, and
their differences, so that I can understand whether an environment
matches its configuration.

### Acceptance criteria

-   [ ] A user can inspect the active desired-state revision.
-   [ ] A user can inspect the latest observed-state timestamp and
    status.
-   [ ] A user can see resources that are missing, changed, unhealthy,
    orphaned, or unknown.
-   [ ] A cluster-level convergence status is exposed.
-   [ ] Stale observations are identified as stale rather than presented
    as current.
-   [ ] Output is useful even when some provider observations fail.

------------------------------------------------------------------------

## HELIOS-052: Instrument reconciliation and operation lifecycle

**Priority:** P1\
**Type:** Observability

### Story

As a Helios operator, I want metrics, traces, and structured logs across
reconciliation and operation execution, so that I can diagnose delays,
retries, contention, and failures.

### Acceptance criteria

-   [ ] Metrics exist for operation counts and durations by outcome.
-   [ ] Metrics exist for reconciliation duration, errors, and
    convergence.
-   [ ] Metrics exist for queued/active operations and per-cluster
    contention.
-   [ ] Traces correlate operation, task, actor, and provider calls
    where practical.
-   [ ] Logs include stable operation, cluster, task, and revision
    identifiers.
-   [ ] Secrets and sensitive configuration values are not emitted.
-   [ ] Instrumentation follows existing OpenTelemetry/Prometheus
    conventions.

------------------------------------------------------------------------

# Epic 6 --- Storage and consistency decision

## HELIOS-060: Document Consul KV consistency and transaction guarantees

**Priority:** P0\
**Type:** Architecture / Investigation

### Story

As a Helios architect, I want the consistency and atomicity guarantees
of the current Consul KV design documented, so that operation ownership
and state transitions rely only on guarantees the store actually
provides.

### Scope

Evaluate the current Consul deployment and client usage, including: - KV
consistency mode used for reads. - CAS and transaction behavior. -
Session/lock behavior, if used. - Behavior during partitions and leader
failover. - How Consul's own Raft-backed state relates to Helios's
separate Raft cluster. - Whether state writes can be conditionally tied
to a fencing token. - Data size, watch, and transaction limitations
relevant to the intended design.

### Acceptance criteria

-   [ ] Current read/write consistency modes are documented.
-   [ ] Required atomic updates are mapped to supported Consul
    operations.
-   [ ] Lock/lease assumptions are documented and tested if used.
-   [ ] The design identifies which guarantees are unavailable.
-   [ ] A recommendation exists for operation records, ownership,
    desired-state snapshots, and observed state.
-   [ ] The recommendation does not assume that Helios Raft and Consul
    KV participate in one distributed transaction.

------------------------------------------------------------------------

## HELIOS-061: Evaluate whether orchestration decisions belong in the Helios Raft log

**Priority:** P2\
**Type:** Architecture Decision Record

### Story

As a Helios architect, I want to evaluate whether selected authoritative
orchestration decisions should be replicated through the existing Raft
cluster, so that the system can choose an appropriate consistency model
without prematurely expanding Raft's responsibility.

### Scope

Compare at least these options:

1.  **Raft for election only; Consul for application state.**
2.  **Raft for election plus a replicated operation/command log; Consul
    for observed and operational data.**
3.  **Consul as the primary coordination/state authority, with a reduced
    or removed separate Helios Raft responsibility.**

Evaluate: - Failure behavior and split-brain protection. - Atomicity of
operation acceptance and ownership. - Recovery and replay complexity. -
Snapshotting and log compaction. - Consul dependency and operational
burden. - Data volume and write frequency. - Upgrade and schema
migration. - Testing and local development complexity.

### Acceptance criteria

-   [ ] An ADR compares the options and their failure semantics.
-   [ ] The ADR distinguishes election safety from application-state
    consistency.
-   [ ] The ADR identifies the minimum state that actually requires
    consensus.
-   [ ] The ADR considers whether Consul's existing consensus-backed KV
    is sufficient for the required operations.
-   [ ] The ADR includes a recommendation and explicit reasons.
-   [ ] No implementation migration is undertaken without a separate
    approved story.

### Guiding principle

Do not put high-volume health observations, metrics, or every provider
attribute into the Raft log merely because Raft is available. Consensus
should protect authoritative decisions that require it.

------------------------------------------------------------------------

# Epic 7 --- Testing, compatibility, and migration

## HELIOS-070: Build deterministic reconciliation and provider test fixtures

**Priority:** P0\
**Type:** Testing

### Story

As a Helios developer, I want deterministic provider and state fixtures,
so that reconciliation and recovery behavior can be tested without
depending on a live cloud account or nondeterministic infrastructure.

### Acceptance criteria

-   [ ] A fake provider can represent present, missing, changed,
    unhealthy, and unknown resources.
-   [ ] Tests can inject provider timeouts and partial failures.
-   [ ] Desired and observed state fixtures are versioned or easy to
    construct.
-   [ ] Diff and plan tests are deterministic.
-   [ ] Tests verify that uncertain observations do not cause
    destructive actions.
-   [ ] Integration tests exist for the Docker provider.

------------------------------------------------------------------------

## HELIOS-071: Add distributed failure and concurrency tests

**Priority:** P0\
**Type:** Testing / Reliability

### Story

As a Helios developer, I want repeatable tests for concurrent requests,
leader transitions, stale workers, and interrupted provider operations,
so that the control plane's safety properties are demonstrated rather
than assumed.

### Acceptance criteria

-   [ ] Simultaneous apply requests for one cluster are tested.
-   [ ] Independent cluster operations are tested for concurrency.
-   [ ] Apply versus destroy contention is tested.
-   [ ] Active leader termination is tested during an operation.
-   [ ] A stale leader/worker resuming after failover is tested.
-   [ ] Duplicate operation submission and task dispatch are tested.
-   [ ] Consul unavailability and recovery are tested.
-   [ ] Tests assert durable invariants, not merely expected log
    messages.

------------------------------------------------------------------------

## HELIOS-072: Migrate existing Consul operational records

**Priority:** P1\
**Type:** Migration

### Story

As an existing Helios operator, I want the current Consul KV operational
records migrated or adapted to the new state models, so that the
architectural changes do not require an unsafe clean-slate deployment.

### Scope

After the new schemas and compatibility requirements are known,
implement a migration or compatibility adapter.

### Acceptance criteria

-   [ ] Existing KV formats are inventoried.
-   [ ] Migration is versioned and repeatable.
-   [ ] Migration does not silently discard existing operational
    information.
-   [ ] A backup/rollback procedure is documented.
-   [ ] Mixed-version behavior is defined if rolling upgrades are
    supported.
-   [ ] Migration is tested against representative existing data.
-   [ ] The system reports incompatible or malformed records clearly.

------------------------------------------------------------------------

# 3. Cross-cutting engineering requirements

Apply these requirements to relevant stories rather than treating them
as optional polish.

## Safety and correctness

-   Never interpret an observation failure as proof that a resource is
    absent.
-   Never allow two conflicting mutations for the same cluster to be
    active simultaneously.
-   Never let stale coordinator generations overwrite newer operation
    state.
-   Do not assume a worker message or provider side effect executes
    exactly once.
-   Do not automatically delete resources whose ownership is uncertain.
-   Do not mark an operation complete solely because all task messages
    were sent; verify the relevant outcomes.

## Identity and idempotency

-   Cluster, resource, operation, and task identities must be stable.
-   Retries must preserve operation/task identity where they represent
    the same logical work.
-   Provider-native IDs should be retained but should not replace Helios
    logical resource identity.
-   A configuration revision must be immutable once accepted.

## Security

-   Persist secret references rather than resolved secret values
    wherever possible.
-   Do not include secret values in logs, plans, state snapshots,
    operation records, or error strings.
-   Preserve Vault-based credential handling.
-   Ensure customer/cluster boundaries are enforced in state access and
    operation lookup as the product evolves.

## Compatibility

-   Preserve the existing Docker deployment path while introducing the
    new abstractions.
-   Do not claim AWS or GCP support until their provider capabilities
    are implemented and tested.
-   Avoid broad rewrites of the actor system as a prerequisite for
    introducing these state boundaries.
-   Keep storage implementations behind interfaces where doing so
    materially reduces coupling.

------------------------------------------------------------------------

# 4. Suggested initial implementation slice

For a first practical development cycle, prioritize a thin vertical
slice rather than implementing every abstraction independently.

1.  **HELIOS-001** --- Document the current lifecycle and state
    ownership.
2.  **HELIOS-002** --- Establish stable cluster and configuration
    revision identity.
3.  **HELIOS-010** --- Introduce normalized desired state from the
    existing HCL evaluator.
4.  **HELIOS-012** --- Define operation and task lifecycle.
5.  **HELIOS-020** --- Persist operation records in the current storage
    foundation.
6.  **HELIOS-021** --- Serialize mutating operations per cluster.
7.  **HELIOS-022** --- Make request submission idempotent.
8.  **HELIOS-030 / HELIOS-031** --- Add Docker-backed observation and
    refresh.
9.  **HELIOS-032** --- Generate a read-only desired-versus-observed
    plan.
10. **HELIOS-040** --- Recover interrupted operations safely.

At the end of this slice, Helios should be able to accept a versioned
configuration, create a durable operation, prevent conflicting applies
to the same cluster, inspect actual Docker resources, and explain the
difference between desired and observed state. It should not yet need a
fully autonomous reconciliation loop or a new Raft state machine.

------------------------------------------------------------------------

# 5. Explicit non-goals for this backlog

Unless later justified by product requirements, these stories do not
attempt to:

-   Reimplement a Kubernetes-style general-purpose scheduler.
-   Build a complete multi-cloud provider suite.
-   Replace Consul or Vault.
-   Replicate every piece of Helios state through Raft.
-   Guarantee exactly-once execution of arbitrary external
    infrastructure side effects.
-   Build a general-purpose workflow engine.
-   Implement automatic destructive drift correction without ownership
    and deletion safeguards.
-   Introduce multi-region federation or multi-tenant control-plane
    partitioning.
-   Redesign the entire Proto.Actor architecture.

These may become future directions, but they should not be prerequisites
for establishing a correct desired/observed/operational state model.

------------------------------------------------------------------------

# 6. Definition of done for control-plane stories

A story in this backlog is complete when:

-   Its acceptance criteria are met and tested.
-   State ownership and failure behavior are documented where relevant.
-   Errors are observable and do not silently degrade into success.
-   Retries and duplicate messages have been considered.
-   Security-sensitive values are not persisted or logged inadvertently.
-   Existing Docker-based Helios workflows remain functional unless the
    story explicitly changes them.
-   Any new persistent schema is versioned.
-   The implementation does not claim guarantees stronger than those
    provided by its storage, actor, and provider dependencies.

**End state:** Helios has a clear separation between desired state,
observed state, and operational history; safely serializes mutations per
customer cluster; can recover interrupted work after leader changes; and
can progressively evolve from deployment orchestration into a
continuously reconciling infrastructure control plane.
