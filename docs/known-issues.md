# Known Issues

Current bugs, dead code, missing functionality, design concerns, and parity gaps. Revalidated against the working tree on 2026-12-16. Items are removed when fixed; each active item is either linked to a backlog story or explicitly marked as deferred.

## Bugs

- **Legacy `AwsCtrl` embeds `CompImpl` with a nil `CtrlShim`** — promoted lifecycle calls can panic. The separate AWS SDK provider is not affected. Tracked by HELIOS-266 (`pkg/controller/compute/aws.go`).
- **`AddTags` value receiver** — tag mutations are silently lost (`pkg/model/compute/node.go`). Tracked by HELIOS-267.
- **Docker build/validation/healthcheck semantics** — the image-plus-context branch in `createNode` is unreachable; build `args`/`target` are parsed but ignored; only the first healthcheck reaches the runtime while Consul registers all of them. Tracked by HELIOS-265 (`pkg/controller/compute/docker.go`, `pkg/provider/docker/provider.go`).
- **`api.dockerfile` references nonexistent `cmd/api/`** — the image build fails (`bin/docker/api.dockerfile`). Tracked by HELIOS-268.
- **Health monitor treats observation errors as healthy** — a Consul health-query failure returns healthy, hiding workload failures. Tracked by HELIOS-263 (`pkg/service/core/health_monitor.go`).
- **Bootstrap lock is not crash-safe or atomic** — a plain KV write/delete can leave a stale lock until external cleanup; normal leaders stop waiting after the 300-second timeout but cannot auto-recover the lock, and acquisition is not CAS-protected. Tracked by HELIOS-262 (`pkg/controller/consul/consul.go`, `pkg/service/leader/leader.go`).
- **CLI plan and apply use different planning paths** — legacy CLI plan compares only a subset of fields while leader apply uses revision-based infrastructure planning. Tracked by HELIOS-269 (`cmd/cli/main.go`, `pkg/service/leader/leader.go`).
- **`WorkerConfig.ProjectDir` is ignored** — worker build paths are hardcoded to `/helios/project`. Deferred low-priority configuration cleanup; no current story.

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
- **Actor-controller abstraction and tests** — deferred until the actor ownership model is settled. `ActorSysController` remains concrete and `pkg/controller/actor` has no tests. `CoreService.Receive` uses a value receiver but currently only logs startup and is not registered as an actor kind, so no mutation is presently lost.
- **GCP compute implementation** — deferred; `pkg/controller/compute/gcp.go` is empty.
- **Storage controller** — deferred; `pkg/controller/storage/` is fully commented out.
- **TUI live integration** — deferred to a separate product track; the TUI remains mock-driven.
- **Read-only AI diagnostics workflow** — deferred to a separate product track, consistent with `docs/requirements.md` and the current backlog's out-of-scope list.
- **AWS default registration** — deferred; the AWS SDK provider is implemented but `NewDefaultRegistry` remains Docker-only. AWS must be explicitly configured and is not the production default.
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
- Advanced build options (`cache_from`, `ssh`, `build.extra_hosts`); basic `args`/`target` are modeled but currently ignored, tracked by HELIOS-265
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