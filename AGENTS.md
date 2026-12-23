# CLAUDE.md

> **This file is a directory.** Detailed technical references live in `docs/`. When performing work in any area below, consult the relevant doc first and update it to reflect any changes made during that work.

## Project

Helios is a WIP proof-of-concept AI-first Docker/compute orchestrator written in Go. It reads HCL-based cluster manifests, manages container lifecycle across pluggable compute backends (Docker, AWS ECR, GCP GCR), and coordinates nodes using Proto.Actor for clustering with Consul for service discovery and Raft for consensus.

## Documentation Index

| Document | Summary |
|---|---|
| [Design](docs/design.md) | Architecture principles (cohesion, connascence, layering, error handling, state ownership), two-manifest architecture (internal cluster infra vs user workloads), component overview. Read before adding new packages or refactoring cross-package boundaries. |
| [Model Layer](docs/model.md) | Domain types, HCL config parsing (HManifest → HCluster → HService), compute Node with functional options and status state machine, error types, HCL eval engine (variables, locals, functions, dynamic blocks), DAG graph and plan/diff engine, validation rules. The most mature layer. |
| [Compute Controller](docs/compute-controller.md) | Backend abstraction via CtrlShim → CompImpl → ComputeController delegation pattern. Status-enforcement guardrails, Docker implementation (pull/build/lifecycle), legacy AWS compute shim, GCP empty. Provider support table and compiled Docker + opt-in AWS composition example. Test stub embedding chain pattern. |
| [Service Orchestration](docs/service-orchestration.md) | CoreService composes controllers for cluster lifecycle — create/start/stop/teardown with topological ordering. Graph generation from HService configs. Plan/update diffing. LeaderService (bootstrap, Consul + Raft + Actor setup). WorkerService handles build delegation via Proto.Actor. |
| [Clustering & Infrastructure](docs/clustering.md) | Proto.Actor cluster management, Consul service discovery, Raft consensus (all concrete structs, no interfaces, no tests). Storage controller fully commented out. Docker-compose topology, Dockerfiles, Consul configs, proto definition. |
| [HCL Configuration](docs/hcl-config.md) | Two-manifest scopes (internal cluster infra vs user workloads). Complete HCL schema reference. Variables, locals with topological sorting, 14+ functions, dynamic block expansion, dependency declaration. Annotated examples from local and QA cluster configs. |
| [CLI & TUI](docs/cli-tui.md) | CLI commands (validate, plan, graph, up, down) and their internal flows. Bubble Tea TUI with screens for cluster management and metrics dashboard (currently mock-driven). Leader/worker binary entrypoints. |
| [Development Guide](docs/development.md) | Build commands (make, make cli, make ui), test commands, testing patterns (stub embedding chains), CI pipeline (GitHub Actions on master), config loading (env vars, flags, file paths). |
| [Known Issues](docs/known-issues.md) | Revalidated index of bugs, dead code, missing functionality, design concerns, and Docker Compose/Kubernetes parity gaps. Active items link to backlog stories where applicable or are explicitly marked deferred. |
| [Architecture Baseline](docs/architecture-baseline.md) | HELIOS-001 deliverable. Current-state architecture: deploy lifecycle end-to-end, state ownership (Raft election-only, Consul KV schema, in-memory graph), health monitor recovery loop, Proto.Actor grain topology, node status state machine, known race conditions and failure windows, implemented vs dead/planned code. |
| [Consul KV Guarantees](docs/consul-kv-guarantees.md) | HELIOS-060 deliverable. Consul KV consistency modes (default=leader-forwarded), CAS/transaction capabilities (64-op txns, ModifyIndex-based CAS), session/lock behavior, partition behavior, 512KB value limit. Recommendations: CAS+txns for operations, generation counter for fencing, content-addressed snapshots. Future key schema. |
| [Engineering Backlog](docs/backlog/) | Reviewed backlog batches under `docs/backlog/`; merged batches are synchronized into GitHub issues by the backlog workflow. Current batch is the active code-review-driven remediation backlog. GitHub Issues are the source of truth for completion state; batches contain scope, priority, and dependency indexes only. |
| [Infrastructure Design](docs/infra-design.md) | HELIOS-100 deliverable. Construct system integration design: maps every construct-system concept to the existing type it evolves (Node, CtrlShim, CompImpl, CoreService, ClusterGraph). Subsystem boundaries, type evolution, package layout, migration path. No parallel dead-code paths. |
| [ADR: Raft Scope](docs/adr-raft-scope.md) | HELIOS-061 deliverable. Evaluates three options for Raft log scope: election-only, operations+coordination (chosen), or Consul-only. Minimum consensus state table, failure semantics, rationale for split ownership. |

## Maintenance Rule

When making changes to the codebase, update the canonical doc for the affected subject. Each fact has one home: `model.md` owns domain types, `clustering.md` owns Consul key schema/persistence semantics, `service-orchestration.md` owns lifecycle behavior, `cli-tui.md` owns command behavior, and `architecture-baseline.md` owns current-state/state-ownership analysis. Do not copy key schemas, lifecycle sequences, or API semantics between docs; link to the canonical section instead. If a change spans multiple areas, update each canonical doc but keep the details in their respective homes.