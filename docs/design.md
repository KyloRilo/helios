# Design

## Architecture Principles

These principles govern how code is structured across the Helios codebase. Follow them when adding new packages, refactoring, or reviewing PRs.

### Cohesion

Each package owns a single domain and encapsulates the full lifecycle of its concerns. A controller package owns client creation, configuration, and all operations for its backing system — consumers never instantiate clients or import third-party SDKs directly.

**Example:** The `consul` controller owns the Consul client. It exposes domain capabilities (`StateStore()`, `CatalogServices()`) rather than leaking `*api.Client` or `*api.Config`. Consumers interact through Helios-defined interfaces, not third-party types.

**Rule:** If a package exposes a getter that returns a third-party type so another package can do work with it, that work belongs in the package that owns the type.

### Connascence

Minimize the strength of coupling between packages. Prefer connascence of name (shared interfaces) over connascence of type (shared concrete structs) or connascence of algorithm (two packages independently implementing the same protocol).

- **Interfaces live in the consumer package** (`model.StateStore` is defined in `model`, implemented in `consul`) — this keeps the dependency arrow pointing inward.
- **Avoid positional or temporal coupling** — if two calls must happen in a specific order, the package should enforce that order internally rather than requiring callers to know the sequence.
- **No pass-through wiring** — if package A gets a value from package B only to hand it to package C, package B should hand it to C directly, or A should expose an integration point that B and C connect through.

### Controller / Service / Model Layering

```
model/        Domain types, interfaces, validation. No I/O, no side effects.
controller/   Infrastructure adapters (Consul, Docker, Raft). Own their clients.
service/      Orchestration logic. Compose controllers via interfaces.
cmd/          Entry points. Wire dependencies, delegate to services.
```

- **model** has zero dependencies on controller or service packages.
- **controller** packages may depend on model for shared types/interfaces.
- **service** packages depend on model and accept controllers as dependencies.
- **cmd** packages wire everything together — they are the only place where concrete controller types are selected and injected.

### Error Handling

Controllers return errors — they do not `log.Fatal` or `log.Panic`. Fatal decisions belong at the entry point (`cmd/`), not in library code. A controller that crashes on a connection failure is unusable in tests and robs the caller of recovery options.

### State Ownership

State is persisted through the `model.StateStore` interface. The backing implementation (Consul KV, local files) is selected at the entry point and injected into services. Services never directly import a storage backend — they operate on the interface.

---

## Manifest Architecture

Helios uses two distinct manifest scopes:

### Internal Helios Manifest (Cluster Infrastructure)

Files like `bin/helios/local-dev.cluster.hcl` define the helios cluster's own topology — leaders, workers, consul servers, vault, otel collector. These are **deployment profiles**: different files for different environments. A light cluster might have 1 leader, 1 consul, no worker. A full cluster has 3 leaders, 3 consul servers, a worker, vault, and otel.

The internal manifest is the single source of truth for what the helios cluster is running. Every internal service (including workers) must be represented in it. Code should not auto-create services that aren't defined in the manifest.

Think of this like how Kubernetes has different control-plane configurations (single-master dev, HA prod) — but the user doesn't write those configs. They're maintained by the platform team.

### User Manifest (Workloads)

*(Future)* What users submit to a running helios cluster to deploy their own services. Analogous to a Kubernetes YAML. The user's manifest is consumed by an already-running helios cluster and describes the services helios should orchestrate.

The internal and user manifests share the same HCL schema (`HManifest > HCluster > HService`) but serve different purposes in the lifecycle.

---

## Components

### Leader

The Raft-elected cluster coordinator. Owns the `CoreService` lifecycle, handles cluster management via Proto.Actor grain messages, and drives the bootstrap sequence for new clusters. See [Service Orchestration](service-orchestration.md).

### Worker

Build agent for the cluster. Handles image builds delegated by the leader via Proto.Actor (`BuildImageRequest` → `BuildImageResponse`). Has Docker socket and project directory access. Defined in the internal manifest as a service sharing the leader's Dockerfile. See [Service Orchestration](service-orchestration.md).

### CLI

Thin client that creates bootstrap leaders for `up`, tears down via Docker for `down`, and communicates with the cluster via Proto.Actor for `status` and `apply`. See [CLI & TUI](cli-tui.md).

### Consul

Service discovery, health checking, KV state persistence, and cluster provider for Proto.Actor. See [Clustering & Infrastructure](clustering.md).

### Vault

Secret management backend for ACL tokens and general secrets. See [Clustering & Infrastructure](clustering.md).
