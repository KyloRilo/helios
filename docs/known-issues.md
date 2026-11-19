# Known Issues

Bugs, dead code, missing functionality, and design concerns. Items removed when fixed.

## Bugs

- **AwsCtrl embeds `CompImpl` instead of `CtrlShim`** — any shim call panics (`compute/aws.go`)
- **`AddTags` value receiver** — tag mutations silently lost (`compute/node.go`)
- **`Receive` value receiver on CoreService** — actor state mutations lost (`service/core/core.go`)
- **api.dockerfile references nonexistent `cmd/api/`** — build fails (`bin/docker/api.dockerfile`)
- **Unreachable switch case in Docker `createNode`** — `Image != "" && Context != nil` branch never hits (`compute/docker.go`)

## Dead Code

- `provider` field never set in `NewComputeController`
- `stateMgrRef *actor.PID` unused in CoreService
- `BaseError.error()` and `ErrorCode` field unused outside tests
- `HService.ID` never populated
- `isECR`/`isDockerHub` helpers unused in production
- `platform`/`authToken` on DockerCtrl never set
- `colorBg`/`colorBgLight` unused in TUI styles
- `OptionsApplier` interface never satisfied

## Missing Functionality

- `ApplyPlan` uses recreate strategy only — no rolling updates yet
- No interfaces for actor controller — untestable
- No tests for actor controller
- Worker binary is an empty stub
- GCP compute implementation empty
- Storage controller fully commented out
- Plan diff only compares 5 of 20+ node fields
- TUI entirely mock-driven — no integration with pkg/ types
- `cmd/api/` referenced but never created
- Proto codegen not run — no `.pb.go` files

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
- `deploy` orchestration policies (placement, rollback, update config) — `replicas` exists but no policy fields
- Advanced build options (`cache_from`, `ssh`, `build.extra_hosts`)
- `x-*` extensions — no custom metadata blocks

## Kubernetes Parity Gaps

Orchestration behaviors and configuration from the Kubernetes Pod/Deployment spec not yet in Helios. Excludes K8s-specific abstractions (Namespace, RBAC, PVC/StorageClass/CSI, CRDs, ServiceAccount, runtimeClass) that are out of scope or covered by Helios's Consul/Vault integration.

**Container Lifecycle:**
- **Distinct probe semantics** — Helios has named healthchecks but no distinction between liveness (restart if dead), readiness (stop routing traffic), and startup (don't check until ready) probes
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
- **Revision history and rollback** — track previous deployments and revert

**Multi-node / Production (relevant later):**
- Node selection (`nodeSelector`, affinity, tolerations) — schedule to specific hosts
- Service abstraction (ClusterIP/NodePort/LoadBalancer) — Helios has port mappings but no service layer
- Ingress / Gateway API — L7 routing, TLS termination
- Network policies — firewall rules between services (Consul Connect intentions partially cover this)
- HPA/VPA — auto-scaling based on metrics
- PodDisruptionBudget — availability guarantees during maintenance
- Resource quotas / limit ranges — per-cluster resource governance

## Design Concerns

- No shared service interface across CoreService/LeaderService
- `BuildFileEvalContext` nearly identical to `BuildEvalContext` — redundant
- `WorkerConfig` has no fields beyond embedded `HConfig`
- Ephemeral bootstrap lock uses simple KV write/delete — if the bootstrap leader crashes mid-bootstrap, the lock remains held and real leaders block indefinitely. CLI detects non-zero exit code but cannot auto-recover. Future improvement: Consul session with TTL for auto-release.
