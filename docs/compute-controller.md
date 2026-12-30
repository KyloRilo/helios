# Compute Controller

Backend abstraction for container lifecycle management (`pkg/controller/compute/`).

---

## Architecture

The compute layer uses a two-tier interface pattern. `CtrlShim` (unexported) is the contract that backend implementations satisfy — it has eleven methods: `createNetwork`, `removeNetwork`, `connectNetwork`, `buildImage`, `createNode`, `startNode`, `listNodes`, `stopNode`, `removeNode`, `nodeStatus`, `waitForExit`. `ComputeController` (exported) is the public interface consumed by the service layer with the same operations plus `GetProvider()`, `BuildImage()`, and `WaitForExit()`.

`CompImpl` sits between them. It's the only type implementing `ComputeController`, and it wraps any `CtrlShim` to enforce node status transitions. Every mutating method follows the same flow: validate the node's current status against allowed statuses for that action → delegate to the shim → on success, transition the node to the next status; on failure, set `compute.Error`. See `compute.go` for the full interface definitions and `isValidStatus()` logic.

```
Service Layer → ComputeController → CompImpl (status guard) → CtrlShim → Docker/AWS/GCP
```

## Status Enforcement

Each action (Create, Start, Stop, Remove) defines which node statuses are valid entry points. `CompImpl` dispatches on the node's `EffectiveType()` to select the correct state machine via `getExpectedStatusesForType()`.

**Full-lifecycle resources** (containers, EC2 instances — `IsStartable() == true`): `Create` requires `Ready` or `Destroyed`; `Start` requires `Created` or `Down`; `Stop` requires `Up`; `Remove` requires `Created` or `Down`.

**Create/destroy-only resources** (VPC, subnet, security group, network, volume, IAM — `IsStartable() == false`): `Create` requires `Ready` or `Destroyed`; `Start` and `Stop` are always rejected (return `InvalidNodeStatus`); `Remove` requires `Created` only (no `Down` state exists in this lifecycle).

Invalid transitions return `errors.InvalidNodeStatus`. Any shim error sets the node to `Error`. The model layer defines `ValidTransitions()` and `IsValidTransition()` for reference; `CompImpl` enforces them at the controller layer.

## Factory

`NewComputeController(ctx, ControllerArgs)` selects a legacy compute backend: test stub → AWS shim (if `AwsCreds` is supplied) → Docker (default). It returns `CompImpl{CtrlShim: ctrl}`. Legacy AWS construction validates that static credentials are either both empty (the AWS default credential chain) or a complete access-key/secret-key pair; a session token requires both static fields. It also rejects an already-cancelled context and returns a `legacy AWS compute controller initialization` error. Validation is local shape checking only — no AWS client, network call, or credential verification is performed. This factory does not construct the standalone `pkg/provider/aws` provider; generalized provider composition uses the `pkg/provider` registry described below.

## Backends

**Docker** (`docker.go`) — the only complete implementation. Handles image pull (with local-first fallback — checks if the image exists locally via `ImageInspect` before attempting a remote pull), build-from-context (tar archive), and container lifecycle via the Docker SDK (`github.com/docker/go-sdk`). Empty commands default to `sleep infinity`. Network management: `createNetwork` creates a user-defined bridge network via the SDK's `network.New()` (idempotent — returns nil on "already exists"); `removeNetwork` removes it; `connectNetwork` attaches an existing container to a network (used by the bootstrap leader to join the network it creates). `buildImage` builds a Docker image from a node's build context, forwarding the configured `args` and `target` — if no image name is set on the node, it defaults to `helios:local` (a single shared image for all helios containers). Build arguments and daemon output are not written to logs; Docker client errors have the `buildargs` request value, raw/escaped build-arg values, and echoed daemon-body values redacted before they are returned while safe daemon diagnostics and outer wrapper context are preserved. The sanitized error intentionally exposes no unwrap chain. Used by the worker for delegated builds. When a node has entries in `Networks`, `createNode` uses `container.WithNetworkName` (enabling DNS resolution between containers); otherwise falls back to the default bridge. Volume mounts use `container.WithAdditionalHostConfigModifier` with absolute paths. Host-config mutations use additive modifiers so volumes, restart policy, and resource limits are all preserved; the SDK's `WithHostConfigModifier` replaces the previous callback rather than composing.

**Docker healthchecks:** `createNode` selects at most one `test`-type entry from the node's `Healthchecks` collection and calls `buildHealthConfig` to convert it into Docker's `HealthConfig` (using `CMD-SHELL` format). Fields: `Test` (shell command), `Interval`, `Timeout`, `StartPeriod` (parsed from Go duration strings), `Retries` (int). This is the Docker-container-level probe only — it covers the `test` check type from the HCL config. Other check types (HTTP, TCP, gRPC, UDP, script) are handled by Consul's agent at the service registration layer, not embedded in the container. Validation rejects mixed check types within one block and multiple `test` blocks per service.

**Container config passthrough:** `createNode` wires the following Node fields directly into the Docker container configuration:
- `WorkingDir` → `Config.WorkingDir`
- `User` → `Config.User`
- `Labels` → `Config.Labels`
- `Expose` → merged into `Config.ExposedPorts` (alongside ports from `WithExposedPorts`)
- `Restart` → `HostConfig.RestartPolicy` (supports `always`, `unless-stopped`, `on-failure`, `no`; parsed by `parseRestartPolicy`)
- `Resources` → `HostConfig.Resources` — `CPULimit` maps to `NanoCPUs` (float parsed, multiplied by 1e9), `MemoryLimit`/`MemoryReservation` use `docker/go-units.RAMInBytes` (supports suffixes like `512m`, `1g`), `CPUReservation` maps to `CPUShares` (float multiplied by 1024)
- `EnvFile` → loaded by `loadEnvFile` (reads `KEY=VALUE` lines, skips comments and blanks), merged into container env via `WithEnv`

**Node status:** `nodeStatus` calls `ContainerInspect` and maps Docker container state to compute statuses: `running` → `Up` (but `unhealthy` → `Error`), `created` → `Created`, `exited`/`dead` → `Down`. Used as a fallback by the health monitor when no Consul `HealthQuerier` is available (e.g., local dev without Consul).

**Wait for exit:** `waitForExit` uses Docker's `ContainerWait` API with `WaitConditionNotRunning` to block until a container exits, returning the exit status code. Used by the CLI's `helios up` to wait for the ephemeral bootstrap leader to finish creating infrastructure.

**Legacy AWS compute shim** (`aws.go`) — `AwsCtrl` exists with an `AwsCreds` struct but implements all eleven `CtrlShim` methods explicitly, so it no longer embeds the nil-shim panic path. Every operation returns `ErrLegacyAWSUnsupported` naming the operation and pointing to `pkg/provider/aws`. Construction accepts either the default credential chain (empty static fields) or a complete static credential pair with optional session token; invalid combinations and cancelled contexts fail during initialization. These are local validation checks, not AWS credential verification. The separately implemented standalone AWS provider in `pkg/provider/aws/` remains the supported AWS resource-provider path.

**GCP** (`gcp.go`) — empty file, package declaration only. No standalone GCP provider is implemented or registered.

## Test Patterns

Tests use an embedding chain of stub types rooted in `TestCompCtrl` (all no-ops). Specific stubs like `CreatePasses`, `StartPasses`, `StopFailed` override individual methods to return success or error. This lets tests drive nodes through lifecycle stages and verify status transitions at each step. See `compute_test.go`.

## Generalized Provider System

The `pkg/infra/` package provides the generalized evolution of the `CtrlShim`/`CompImpl` pattern for multi-cloud, multi-resource-type orchestration. See [Infrastructure Design](infra-design.md) for the full mapping.

- **`Provider` interface** (`infra/provider.go`) — generalizes `CtrlShim` with `Create`/`Start`/`Stop`/`Remove`/`Inspect`/`List` plus `Capabilities()` for per-type operation advertisement. Optional interfaces: `CreateStartBehavior`, `Builder`, `Waiter`, `NetworkManager`, `Translator`. `CreateStartBehavior` lets a provider declare that `Create` already leaves a resource running (for example AWS EC2 `RunInstances`). The shared `RequiresStartAfterCreate` helper applies this consistently to both `PlanExecutor` and `CoreService.StartCluster`, so neither path issues a redundant start.
- **`Translator` interface** (`infra/translate.go`) — optional provider interface for converting normalized `DesiredResource` definitions into provider-specific `ResourceTranslation` outputs (containing `compute.Node` + provider config) without executing provisioning. `ValidateResource` checks configuration validity. `UnsupportedResourceError` for actionable rejection of unsupported configs. Translation is testable independently of cloud credentials.
- **`Registry`** (`infra/registry.go`) — maps resource types to providers. Multiple providers active simultaneously. `ValidateNode()` and `ValidateOperation()` reject unsupported types/operations before execution.
- **`ResourceController`** (`infra/controller.go`) — wraps a `Registry` with status guardrails (same pattern as `CompImpl`). Dispatches to the correct provider per node, validates capabilities and status transitions, sets error/success states. `TranslateResource`/`TranslateAll` dispatch to provider `Translator` implementations for pre-execution translation. `ValidateResource` delegates to provider validation. This is the execution path for the construct system; `CompImpl` remains for backward compatibility with existing `CtrlShim`-based code.
- **Docker Provider** (`pkg/provider/docker/`) — production `infra.Provider`, `Builder`, `Waiter`, `NetworkManager`, and `Translator` adapter over the existing Docker `ComputeController`. Supports container lifecycle, image builds, network operations, container observation, and service-spec translation. `NewWithController` allows fake-controller tests. `pkg/provider.NewDefaultRegistry(ctx)` registers the real Docker provider and is used by both the CLI and leader composition roots. Startup fails if Docker cannot be initialized, so production Core no longer silently starts with an empty registry. Both composition roots depend on the injectable `provider.RegistryFactory` seam; tests substitute a failing factory to verify that CLI commands exit non-zero and leader bootstrap/normal startup return before constructing a service. Provider initialization errors preserve `Unwrap` while sanitizing the text shown to users and logs, redacting common secret assignments and AWS access key IDs. The provider's optional Docker lifecycle test is gated by `HELIOS_DOCKER_TESTS=1`; standard unit tests use a fake controller. `Provider.Inspect` calls `Controller.InspectNode` once, which reuses Docker's `ContainerInspect`; observation attrs always include `status` and include the exact configured image string from `Container.Config.Image` when non-empty (never the top-level image ID), so image drift works with `DefaultComparator`. `ports` is intentionally absent because desired ports do not encode host IP, protocol, exposed-versus-published, or daemon-assigned bindings and no comparator contract exists. `env` is intentionally absent because Docker returns resolved environment values that may contain secrets; raw inspect responses are never logged or copied into observations. This key contract and its [PR #121 evidence](https://github.com/KyloRilo/helios/pull/121#issuecomment-7958659051) are tracked by HELIOS-302 / [#141](https://github.com/KyloRilo/helios/issues/141).
- **AWS Provider** (`pkg/provider/aws/`) — first standalone `infra.Provider` + `infra.Translator` implementation. Supports 9 resource types: VPC, Subnet, SecurityGroup, RouteTable, EC2 Instance, EBS Volume, NetworkInterface, IAM Role, IAM Instance Profile. Uses AWS SDK Go v2 with interface-based API clients (`EC2API`, `IAMAPI`) for mock testing. `ProviderError` wraps AWS errors with operation/resource context. `Config` supports endpoint URL override for AWS emulator testing (`EmulatorConfig()` for `https://127.0.0.1:9297`). Credentials managed via `Config` struct, never embedded in resource definitions. `AWSExpander` (`pkg/provider/aws/expand.go`) implements `infra.ServiceExpander` for service-to-resource expansion: takes a service spec and produces a construct tree with VPC, subnet, security group, and EC2 instance. Service image maps to AMI, command to user_data, exposed host ports to single-port security-group ingress rules, environment to instance tags. Cross-resource dependencies use `ResourceRef` (subnet→vpc, sg→vpc, instance→subnet+sg). Configurable defaults for AMI, instance type, VPC/subnet CIDRs via `WithDefaultAMI()`/`WithDefaultInstanceType()`. Exposes outputs (instance_id, vpc_id, subnet_id, security_group_id) for cross-service references.
- **`InfraPlanner`** (`infra/planner.go`) — compares `DesiredState` against `ClusterResourceState` (and optionally `ObservedState`) to produce an `InfraPlan`. Pure function — no infrastructure is created or modified. `InfraOp` types: `create` (new resource), `update` (revision changed or drifted), `replace` (failed resource), `delete` (removed from desired), `noop` (unchanged), `unknown` (observation inconclusive). Safety: provider uncertainty (`ObsUnknown`) produces `InfraOpUnknown` rather than destructive actions. `DestructiveActions()` returns delete/replace actions for approval gating. `Summary()` for human-readable output. Dependencies preserved from desired state for topological execution ordering. Accepts optional `WithTranslator(ResourceController)` for content-hash-based revision comparison.
- **`PlanExecutor`** (`infra/executor.go`) — executes an `InfraPlan` through the `ResourceController`, respecting dependency ordering and updating `ClusterResourceState` as operations complete. Nested `ResourceRef` values (including AWS `security_group_ids`) resolve from active resource outputs before provider execution, and provider-produced outputs are copied into `ResourceState.Outputs`. Each action carries a deep-cloned `DesiredResource`; the executor resolves it through the provider's `Translator` when available, so provider calls receive the complete image/build, service fields, properties, scope, and dependency configuration rather than a blank node. Deletes fall back to recorded resource state when desired state is absent. Delete actions stop startable resources before calling `Remove` because providers such as Docker reject removal of a running container; a stop failure fails the delete task before any remove call, while create/destroy-only resources skip stop. Startable resources are started after create/update/replace and before being marked active unless their provider implements `CreateStartBehavior` for that resource type; create/destroy-only resources skip start/stop. State transitions are validated, provider IDs/desired revisions/last-operation metadata are recorded on success, and invalid transitions fail the action. New resource state is inserted before execution. A successful apply re-plans as a no-op. Builds topological levels from action dependencies: create/update/replace actions execute in forward dependency order, delete actions execute in **reverse** dependency order (dependents removed before their dependencies). Each level runs with concurrent independent operations (configurable via `WithConcurrency(n)`, default 4). The cluster-state lock covers state reads/mutations only; per-resource lifecycle locks serialize operations on the same resource while provider calls for independent resources proceed concurrently. Failed operations cascade: if a delete fails, resources that depend on it are skipped (can't delete a VPC while its subnet still exists). `ActionResult` captures per-resource outcome (success/failure, provider ID, error). `ExecutionResult` aggregates all results with `HasFailures()`, `FailedResources()`, `Interrupted` flag. Context cancellation interrupts remaining operations between levels.
- **`InfraPlanner.DestroyPlan`** (`infra/planner.go`) — generates a full cluster teardown plan from `ClusterResourceState`. Only includes Helios-managed resources (`Managed=true`). Skips terminal resources. Preserves `DependsOn` from resource state so the executor can destroy in reverse order. The plan carries a destroy idempotency key scoped to `ClusterResourceState.Incarnation`, so a recreate/teardown cycle gets a fresh operation while a retry within the same incarnation still deduplicates; apply operations are likewise incarnation-scoped to avoid replaying an earlier lifetime's matching revision. `OrphanedResources()` identifies resources observed by providers but not in desired state or tracked resource state — these are never auto-deleted.
- **Resource ownership** — `ResourceState.Managed` (default `true` for `NewResourceState`) tracks whether Helios created the resource. Unmanaged resources (discovered but not owned) are never included in delete plans. `ResourceState.DependsOn` preserves dependency edges for destruction ordering.
- **`OperationExecutor`** (`infra/operation_executor.go`) — wraps `PlanExecutor` with the Operation/Task model for durable execution tracking and recovery. `ExecuteDurable()` submits before provider mutation, fences each provider action, and persists task progress and completion through the coordinator. Cancellation remains in force for provider work, but post-execution task updates and completion use a 10-second cancellation-detached context (`context.WithoutCancel`) so an interrupted operation commits its terminal outcome and releases ownership without hanging forever on a failed coordinator; it returns `ErrOperationInterrupted` after that commit. The same bounded cleanup covers cancellation after submit but before start completes; a Start failure that cannot be represented in the FSM (for example leadership loss) clears ownership and returns the original error while leaving the accepted record for recovery. `ExecuteWithOperation()` creates an Operation from the plan, generates a Task per actionable plan action (noop/unknown excluded), executes through PlanExecutor, and tracks task statuses (dispatched → running → succeeded/failed). A progress or completion persistence failure makes a bounded best-effort `Clear` of the active-op lock before returning, so one failed coordinator write does not permanently block later mutations; the stored operation may remain non-terminal for recovery. Operation status reflects aggregate outcome: succeeded (all tasks pass), failed (any task fails), interrupted (context cancelled). `ResumeOperation()` re-executes a previously failed or interrupted operation — skips tasks that already succeeded, resets failed/unknown tasks to pending, and re-runs only the remaining plan actions. The Operation state machine allows `OpFailed → OpRunning` for resume support. Idempotency keys derived from (cluster, op type, revision) tuple detect duplicate submissions.
- **`WorkerGuard`** (`infra/worker_guard.go`) — tracks coordinator generation and provides fencing token validation for worker task execution. `SetCoordinator()` establishes/advances the coordinator generation — a higher fencing token cancels all in-flight tasks from the previous generation. `AcquireTask()` returns a cancellable context validated against the current token. `ValidateRequest()`/`ValidateResult()` reject stale fencing tokens. `CheckCoordinatorHealth()` detects coordinator loss via heartbeat timeout (configurable via `WithHeartbeatTimeout()`, default 30s) and cancels in-flight tasks. `TaskRequest`/`TaskResult` carry fencing tokens for end-to-end validation. Same-token re-registration does not cancel tasks (idempotent heartbeat). Three sentinel errors: `ErrStaleToken`, `ErrCoordinatorLost`, `ErrNoCoordinator`.
- **`OperationRecovery`** (`infra/recovery.go`) — coordinates recovery of interrupted operations after leader election. Called once by the new leader. Enumerates non-terminal operations from the Raft FSM, groups by cluster for per-cluster serialization, and decides per-operation: `resume` (operation can be retried), `supersede` (newer operation exists or op never started), `needs_intervention` (uncertain provider state). For running/interrupted operations with uncertain task outcomes (dispatched/running/unknown), queries providers via `ClusterObserver` to verify actual state before deciding. Clears stale active-op locks held by dead leader's operations. `OperationStore` interface reads from FSM, `OperationWriter` interface persists decisions through Raft log. `RecoveryResult` aggregates all decisions and errors.
- **`Reconciler`** (`infra/reconciler.go`) — observe-plan-execute reconciliation loop. Integrates `ClusterObserver`, `DriftDetector`, `InfraPlanner`, and `OperationExecutor` into a single pass: observe provider state → detect drift → mark drifted resources in `ClusterResourceState` → plan corrective actions → execute (or report-only). Two policies: `PolicyReportOnly` (detect and plan without executing) and `PolicyAutoCorrect` (execute corrective plans through durable operations). Optional `WithExpanders(ExpanderRegistry)` runs service-to-resource expansion before planning — desired state is expanded through provider-specific `ServiceExpander` implementations, so the planner and executor see infrastructure-level resources even when the input is service-level. Safety: unknown observations block execution. Per-cluster pause/resume. Exponential backoff on consecutive failures (configurable initial/max). `ReconcileResult` captures status (converged, drifted, corrected, failed, blocked, paused), drift report, plan, execution result, and operation record. `ShouldReconcile()` checks pause state and backoff timing. Failed operations remain recoverable through `OperationExecutor.ResumeOperation`.
- **`DriftDetector`** (`infra/drift.go`) — compares desired state against observed state to identify configuration drift without mutating infrastructure. Categorizes every desired resource into one of four buckets: drifted (observed but attrs differ), missing (not found by provider), unknown (provider error), or clean (no changes). `DriftReport` contains per-resource drift details with field-level diffs (`DriftField`: field name, expected, actual). `DriftComparator` interface enables provider-specific comparison strategies — `DefaultComparator` checks well-known ServiceSpec fields (image, command, entrypoint, working_dir, user, hostname, restart) against observed `Attrs`. Empty desired fields and absent attr keys are not flagged. Image drift is detected when Docker supplies the `image` key; keys a provider does not emit are not treated as checked fields. `WithComparator()` registers provider-specific comparators. Health status included in drift reports for operational context.
- **`ClusterObserver`** (`infra/observer.go`) — queries providers for the actual state of a cluster's resources, producing an `ObservedState` snapshot. Each resource is queried independently via `Provider.Inspect()` — a provider error for one resource does not abort the observation of others. Terminal (destroyed) resources are skipped. Pending/creating resources with no provider ID are reported as `ObsNotFound` without a provider call, so first-time creates do not become spurious unknown observations. Per-resource timeout via `WithObserverTimeout()` (default 30s). Three methods: `Observe()` (read-only snapshot), `ObserveAndUpdate()` (snapshot + update `ClusterResourceState` with observation snapshots), `RefreshCluster()` (observe + update + correlate with desired state). Errors are recorded per-resource as `ObsUnknown` — never as `ObsNotFound`, preserving the distinction between "confirmed missing" and "unable to check." Multi-provider dispatch via `ResourceController` — a single observation pass can query Docker containers and AWS VPCs simultaneously.

- **`ServiceExpander`** (`infra/expand.go`) — interface for converting high-level service definitions into provider-specific infrastructure resources. This is Core's internal expansion mechanism — users declare services at docker-compose level, expanders produce the low-level resource graph through constructs. `ExpanderRegistry` maps provider names to expanders. `ExpandServices()` transforms a service-level `DesiredState` into an infrastructure-level `DesiredState` for the planner: each service resource is expanded through its provider's expander, producing construct trees that are synthesized via `ClusterConstruct`; unknown providers pass through unchanged. `DockerExpander` converts service specs into container resources, preserving all fields (image, command, ports, env, volumes, healthcheck, resources, dependencies). The expansion layer enforces the config boundary: HCL parsing stays at CLI level producing `DesiredState`, Core never imports HCL types, and provider-specific resource types (VPC, subnet, etc.) are internal implementation details never surfaced to user config.
- **`RetryPolicy`** (`infra/retry.go`) — configurable timeout and retry behavior for operations and tasks. `RetryableError` wraps errors with a `Retryable` flag; `IsRetryable()` defaults to true for unknown errors (safe assumption for transient infra failures). `RetryPolicy` defines `MaxAttempts` (default 3), `InitialBackoff` (5s), `MaxBackoff` (2m), `BackoffMultiplier` (2.0), `TaskTimeout` (5m), `OperationTimeout` (30m). `ShouldRetry()` checks attempt count and error retryability. `BackoffFor()` computes exponential backoff capped at max. `TaskRetryEvaluator` applies policy to failures: `Evaluate()` returns a `RetryRecord` with decision (retry, needs_intervention, abandon) and next retry time. `EvaluateOperation()` aggregates task-level decisions — any non-retryable task escalates the whole operation to intervention. `IsOperationTimedOut()`/`IsTaskTimedOut()` check elapsed time against policy limits. `RetryRecord` captures task ID, attempt count, last error, decision, and scheduled retry for operation history visibility.

- **`Metrics`** (`infra/metrics.go`) — OTel-based instrumentation for reconciliation and operation lifecycle. Uses the global meter/tracer providers (set up by `actor/otel.go`). Instruments: `helios.operation.count` (counter by type/outcome), `helios.operation.duration_seconds` (histogram), `helios.operation.active` (gauge), `helios.operation.queued` (gauge), `helios.reconcile.count` (counter), `helios.reconcile.duration_seconds` (histogram), `helios.reconcile.errors` (counter). Trace spans: `operation.execute` (per operation with cluster/type/id/revision attributes), `task.execute` (per task with id/resource/action). Nil-safe: all methods are no-ops on a nil receiver for code paths without metrics configured. Wired into `Reconciler` via `WithMetrics()` option, and into `OperationExecutor` via `NewOperationExecutorWithMetrics()`. `OpLogger` (`infra/logger.go`) provides structured log lines with stable identifiers (operation ID, cluster name, revision, task ID) for all lifecycle events. No secrets or sensitive config values are emitted — only IDs, types, statuses, and durations.

- **`InfraGraph`** (`infra/graph_inspect.go`) — inspection and visualization of expanded resource graphs. `BuildInfraGraph(DesiredState)` constructs a graph with topological levels, `ByType()`/`ByScope()` for grouping. `RenderText()` produces human-readable output with level numbers, resource types, provider names, scopes, and dependency edges. `RenderDOT()` produces Graphviz DOT output with resource-type-colored nodes. CLI integration: `helios graph --infra <manifest>` shows the expanded infrastructure graph, `--dot` for Graphviz output. No provisioning is performed — purely structural analysis of the desired-state resource graph.

## Provider Composition

### Provider support and registration

`provider.NewDefaultRegistry(ctx)` is intentionally Docker-only. It calls `docker.New(ctx)`, which initializes the Docker compute controller, and registers the Docker provider for `container` resources. Both production CLI and leader composition roots use this default registry through `provider.RegistryFactory`; failure to initialize Docker stops startup before Core or leader services are constructed.

`provider.NewDefaultExpanderRegistry()` is also Docker-only. An application that enables AWS must build its own registry, register `aws.NewAWSExpander()` explicitly, and pass both registries to Core. The CLI's `helios graph --infra` path registers the AWS expander for graph rendering even though it does not make AWS part of the production default registry.

| Provider | Implemented | Default-enabled | Opt-in | Planned |
|---|---|---|---|---|
| Docker (`pkg/provider/docker`) | Yes: `infra.Provider`, `Builder`, `Waiter`, `NetworkManager`, `Translator` | Yes: `NewDefaultRegistry` and `NewDefaultExpanderRegistry` | No | No |
| AWS (`pkg/provider/aws`) | Yes: standalone `infra.Provider` and `Translator`, plus `AWSExpander` | No | Yes: construct with `aws.New(ctx, aws.Config{...})` and register it with `NewRegistry` or `infra.Registry.Register` | No |
| GCP | No | No | No | Yes; no implementation |
| Legacy AWS compute shim (`pkg/controller/compute/aws.go`) | No; explicit unsupported-operation errors | No | No | Superseded for resource-provider use by `pkg/provider/aws` |

The provider name in an HCL service selects an expander, while the provider registry resolves an expanded resource type to a provider. With the default registries, an `aws`-tagged service has no expander unless the application also registered `AWSExpander`: `ExpandServices` passes such a service through unchanged. Its resource type then defaults to `container`, so it resolves to Docker rather than failing AWS provider validation. An application that wants AWS execution must register the AWS expander and provider; if it registers `AWSExpander` but omits the AWS provider, the expanded AWS resource types fail registry resolution. Provider lookup never falls back from AWS to Docker for an AWS resource type.

### Compiled Docker + AWS example

The complete compile-checked and test-exercised source is `pkg/provider/composition_example_test.go`. The example checks every provider-initialization and registration error before constructing Core, planning, execution, or reconciliation services. It builds a Docker client from the local environment, explicitly configures AWS, validates and translates both Docker and AWS resources, and then constructs the infra services from the populated registry.

```go
dockerProvider, err := docker.New(ctx)
if err != nil {
    return fmt.Errorf("initialize Docker provider: %w", err)
}

awsConfig := aws.Config{
    Region:          "us-east-1",
    AccessKeyID:     os.Getenv("AWS_ACCESS_KEY_ID"),
    SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
    SessionToken:    os.Getenv("AWS_SESSION_TOKEN"),
    EndpointURL:     os.Getenv("HELIOS_AWS_ENDPOINT_URL"),
}
awsProvider, err := aws.New(ctx, awsConfig)
if err != nil {
    return fmt.Errorf("initialize AWS provider: %w", err)
}

registry, err := provider.NewRegistry(dockerProvider, awsProvider)
if err != nil {
    return fmt.Errorf("register providers: %w", err)
}

expanders := provider.NewDefaultExpanderRegistry()
if err := expanders.Register(aws.NewAWSExpander()); err != nil {
    return fmt.Errorf("register AWS expander: %w", err)
}

desired := &model.DesiredState{
    ClusterName: "example",
    Resources: []model.DesiredResource{
        {
            ID:       model.ResourceID{Cluster: "example", Name: "web"},
            Provider: "docker",
            Service:  model.ServiceSpec{Image: "nginx:alpine"},
        },
        {
            ID:       model.ResourceID{Cluster: "example", Name: "api"},
            Provider: "aws",
            Service:  model.ServiceSpec{Image: "ami-12345678"},
        },
    },
}

expanded, err := infra.ExpandServices(desired, expanders)
if err != nil {
    return fmt.Errorf("expand services: %w", err)
}

controller := infra.NewResourceController(registry)
for _, resource := range expanded.Resources {
    if err := controller.ValidateResource(resource); err != nil {
        return fmt.Errorf("validate %s: %w", resource.ID.Name, err)
    }
}
if _, err := controller.TranslateAll(expanded); err != nil {
    return fmt.Errorf("translate desired state: %w", err)
}

planner := infra.NewInfraPlanner(infra.WithTranslator(controller))
executor := infra.NewPlanExecutor(controller)
observer := infra.NewClusterObserver(controller)
operationExecutor := infra.NewOperationExecutor(executor)
reconciler := infra.NewReconciler(
    observer,
    planner,
    operationExecutor,
    infra.WithReconcilePolicy(infra.PolicyReportOnly),
    infra.WithExpanders(expanders),
)
coreSvc := core.NewCoreService(ctx, core.CoreArgs{
    Registry:  registry,
    Expanders: expanders,
})
```

### AWS credentials, region, and endpoints

`aws.Config` accepts `Region`, `AccessKeyID`, `SecretAccessKey`, `SessionToken`, `EndpointURL`, and `InsecureSkipVerify`. Region defaults to `us-east-1` when omitted. The credential behavior is:

- Leave `AccessKeyID` empty to use the AWS SDK v2 default credential chain (environment, shared configuration, web identity, or instance/task role, depending on the runtime). In this case `SecretAccessKey` and `SessionToken` are ignored, even if set; the provider does not install static credentials or report an error.
- Set `AccessKeyID` and `SecretAccessKey` together to use static credentials. `SessionToken` is optional and intended for temporary credentials. When `AccessKeyID` is non-empty, all three values are forwarded to the SDK's static credentials provider as-is.
- Partial credentials are not validated and can silently select an unintended mode: `AccessKeyID` without `SecretAccessKey` uses static credentials with an empty secret, while `SecretAccessKey` or `SessionToken` without `AccessKeyID` is ignored and the default credential chain remains active. Set both static fields explicitly, and check that `AWS_ACCESS_KEY_ID` is actually populated when credentials appear to be ignored.

Do not place credentials in manifests, documentation, source, state, or logs—pass them through environment or workload identity. The example reads environment variables directly; `HELIOS_AWS_ENDPOINT_URL` is an example-specific variable, not a name interpreted by the provider.

`EndpointURL` overrides the AWS service endpoint. `aws.EmulatorConfig()` supplies a local emulator configuration (`https://127.0.0.1:9297`, region `us-east-1`, test credentials, and `InsecureSkipVerify`). `InsecureSkipVerify` is only for emulator/self-signed-certificate testing and must not be used against AWS.

## Known Issues

- `provider` field never set in factory — `GetProvider()` always returns `""`
- GCP implementation empty
- `isECR`/`isDockerHub` helpers unused in production code
- `platform`/`authToken` fields on `DockerCtrl` never populated
- No recovery path from `Error` status at the `CompImpl` level (health monitor handles recovery externally by recreating nodes)
