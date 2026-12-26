# Known Issues

Current bugs, dead code, missing functionality, design concerns, and parity gaps. Revalidated against the working tree on 2026-12-16. Items are removed when fixed; each active item is either linked to a backlog story or explicitly marked as deferred.

## Bugs

- **Health monitor treats observation errors as healthy** — a Consul health-query failure returns healthy, hiding workload failures. Tracked by HELIOS-263 (`pkg/service/core/health_monitor.go`).
- **`WorkerConfig.ProjectDir` is ignored** — worker build paths are hardcoded to `/helios/project`. Deferred low-priority configuration cleanup; no current story.
- **Provider identity omitted from revisions** — until HELIOS-301/#140, `ConfigRevision` and `ResourceRevisionForDesired` dropped the effective provider, so provider-only changes could be silent noops. Fixed in this branch by including non-default provider identity in both revisions while preserving pre-HELIOS-301 hashes for unchanged `""`/`"docker"` state, so upgrades do not recreate default-provider resources. Because the old hash omitted every provider, the planner also compares recorded `ResourceState.Provider` to catch old non-default state changing to `""`/`"docker"` despite an unchanged legacy hash. Non-default provider state may plan one update when the provider first changes, including toward the default; this entry is retained until merge. Multi-healthcheck coverage remains HELIOS-265, and broad known-issues consolidation remains HELIOS-294.

## Dead Code

No active story is assigned to these items; they are deferred cleanup unless they block a feature story.

- `provider` field never set in `NewComputeController` (`pkg/controller/compute/compute.go`)
- `stateMgrRef *actor.PID` unused in CoreService (`pkg/service/core/core.go`)
- `BaseError.error()` and `ErrorCode` field unused outside tests (`pkg/model/errors/errors.go`)
- `HService.ID` never populated (`pkg/model/config.go`)
- `isECR`/`isDockerHub` helpers unused in production (`pkg/controller/compute/compute.go`)
- `platform`/`authToken` on DockerCtrl never set or read (`pkg/controller/compute/docker.go`)
- `colorBg`/`colorBgLight` unused in TUI styles (`cmd/ui/styles.go`)
- `OptionsApplier` interface never satisfied; its `Apply(Node) error` signature also does not match `NodeOption.Apply(*Node)` (`pkg/model/compute/node.go`)
- `BuildFileEvalContext` duplicates `BuildEvalContext` and has no production callers (`pkg/model/eval/eval.go`)

## Missing Functionality and Explicit Deferrals

- **Rolling updates and one-command rollback** — deferred; `ApplyPlan` uses replacement/recreate only.
- **Multiple runtime instances for `replicas`** — deferred; the field is modeled and diffed but execution creates one resource instance per desired resource.
- **Actor-controller abstraction and tests** — deferred until the actor ownership model is settled. `ActorSysController` remains concrete; `pkg/controller/actor` has a client-shutdown regression test, but the controller remains unabstracted. `CoreService.Receive` uses a value receiver but currently only logs startup and is not registered as an actor kind, so no mutation is presently lost.
- **GCP compute implementation** — deferred; `pkg/controller/compute/gcp.go` is empty.
- **Storage controller** — deferred; `pkg/controller/storage/` is fully commented out.
- **TUI live integration** — deferred to a separate product track; the TUI remains mock-driven.
- **Read-only AI diagnostics workflow** — deferred to a separate product track, consistent with `docs/requirements.md` and the current backlog's out-of-scope list.
- **AWS default registration** — deferred; the AWS SDK provider is implemented but `NewDefaultRegistry` remains Docker-only. AWS must be explicitly configured and is not the production default.
- **Docker ports/env drift observation** — HELIOS-302 / [#141](https://github.com/KyloRilo/helios/issues/141) now emits `status` and the configured image, but intentionally leaves `ports` and `env` out of Docker observations. Ports need a normalized desired/runtime comparison contract; env can contain resolved secrets. See the [Docker key contract](compute-controller.md#generalized-provider-system). This does not change multi-healthcheck coverage, which was separately handled under [HELIOS-265 / PR #127](https://github.com/KyloRilo/helios/pull/127); final indexing belongs to HELIOS-294 / [#110](https://github.com/KyloRilo/helios/issues/110).
- **Compose/Kubernetes parity expansions** — deferred unless explicitly represented by a backlog story; the lists below are a roadmap, not unowned active bug work.

## Docker Compose Parity Gaps

Configuration options supported by Docker Compose but not yet in the Helios HCL schema or Docker backend.

**High Impact:**
- **`depends_on` with `condition:`** — currently string-list only; no way to gate startup on `service_healthy` or `service_started`
- **Logging config** (`logging.driver`, `logging.options`) — no control over log routing (json-file, syslog, fluentd, etc.)
- **Named volumes / volume drivers** — volumes are flat `host:container` bind mounts only; no named volumes, tmpfs, or driver config
- **Network configuration** (aliases, ipv4_address, driver, subnet, gateway) — `networks` is a string list; no per-service aliases, static IPs, or network-level IPAM
- **Security options** (`cap_add`, `cap_drop`, `privileged`, `read_only`, `security_opt`) — no Linux capability or privilege controls

**Medium Impact:**
- `dns`, `dns_search`, `extra_hosts` — no custom DNS or `/etc/hosts` entries
- `sysctls`, `ulimits` — no kernel param tuning or file descriptor limits
- `shm_size` — can't resize `/dev/shm`
- `pid`, `ipc`, `network_mode` — no host PID/IPC/network sharing
- `init` — no init process for zombie reaping
- `stop_grace_period`, `stop_signal` — no shutdown behavior control
- `tty`, `stdin_open` — no interactive container support
- `profiles` — no selective service startup tags
- `platform` — hardcoded to `linux/amd64` in `docker.go`
- `pull_policy` — always pulls if not cached; no `never`/`always`/`build` control

**Low Impact / Nice-to-have:**
- `deploy` orchestration policies (placement, rollback, update config) — `replicas` exists but does not create multiple instances
- Advanced build options (`cache_from`, `ssh`, `build.extra_hosts`); basic `args`/`target` are forwarded to Docker builds
- `x-*` extensions — no custom metadata blocks

## Kubernetes Parity Gaps

Orchestration behaviors and configuration from the Kubernetes Pod/Deployment spec not yet in Helios. Excludes K8s-specific abstractions (Namespace, RBAC, PVC/StorageClass/CSI, CRDs, ServiceAccount, runtimeClass) that are out of scope or covered by Helios's Consul/Vault integration.

**Container Lifecycle:**
- **Distinct probe semantics** — healthchecks support several probe types but no user-selectable liveness, readiness, or startup behavior
- **Lifecycle hooks** (`postStart`, `preStop`) — run commands on container start/stop for graceful drain or setup
- **`imagePullPolicy`** — K8s has `Always`/`Never`/`IfNotPresent`; Helios always does local-first-then-pull with no user control
- **Per-container security context** — `runAsNonRoot`, `readOnlyRootFilesystem`, `capabilities`, `allowPrivilegeEscalation`
- **`volumeMounts` with `subPath`** — mount a single file from a volume instead of the whole directory

**Service-level (K8s pod-level):**
- **Init containers** — run-to-completion containers before the main service starts (DB migrations, config seeding)
- **Sidecar containers** — co-located helper processes (log shippers, proxies) sharing networking/storage with the main container
- **Configurable shutdown timeout** (`terminationGracePeriodSeconds`) — no `stop_grace_period` equivalent
- **Volume types beyond bind mounts** — `tmpfs`/`emptyDir`; config-from-object (K8s ConfigMap/Secret — Helios could use HCL object blocks)

**Workload-level:**
- **Rolling update strategy** — `maxSurge`/`maxUnavailable` for zero-downtime deploys; Helios only has recreate (`ApplyPlan`)
- **`minReadySeconds`** — wait after healthy before considering a container available
- **Rollback UX/orchestration** — desired-state revision storage exists, but there is no rollback operation, CLI, or API

**Multi-node / Production (relevant later):**
- Node selection (`nodeSelector`, affinity, tolerations) — schedule to specific hosts
- Kubernetes-style Service abstraction (ClusterIP/NodePort/LoadBalancer), Ingress/Gateway API, and NetworkPolicy — Consul registration and Connect intentions cover part of this space, but not these APIs
- HPA/VPA — auto-scaling based on metrics
- PodDisruptionBudget — availability guarantees during maintenance
- Resource quotas / limit ranges — per-cluster resource governance