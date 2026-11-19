
# ☀️ Helios

### Declarative Infrastructure Orchestration for Complete Environments

Helios is a distributed infrastructure orchestration platform written in Go. It aims to simplify the deployment and management of complete application environments through declarative configuration.

Define your services, infrastructure, and dependencies. Helios evaluates the configuration, builds an execution graph, coordinates distributed workers, and manages the lifecycle of your environment.

The long-term vision is to provide a unified infrastructure control plane that abstracts the complexity of provisioning, deploying, and operating environments across different infrastructure providers.

> **Project status:** Active development. Core orchestration capabilities and the local Docker provider are implemented. Cloud provider support and several advanced control-plane capabilities are under development.

---

## ✨ Vision

Modern infrastructure deployments often require assembling and maintaining several independent systems:

- Infrastructure provisioning tools
- Container orchestration platforms
- Service discovery
- Secrets management
- Deployment automation
- Monitoring and observability
- Recovery and lifecycle management

Helios explores a more unified approach.

Rather than requiring users to independently orchestrate these systems, Helios aims to provide a declarative environment definition and coordinate the infrastructure lifecycle behind it.

The goal is to make infrastructure management more accessible without sacrificing the flexibility and control required by complex distributed environments.

### Core principles

- **Declarative:** Define what an environment should look like rather than manually scripting every deployment step.
- **Dependency-aware:** Understand relationships between resources and execute operations in the correct order.
- **Distributed:** Coordinate orchestration across multiple leaders and workers.
- **Provider-agnostic:** Separate infrastructure intent from provider-specific execution.
- **State-driven:** Maintain an understanding of desired, observed, and operational state.
- **Resilient:** Support recovery from failures, interrupted operations, and leadership transitions.
- **Extensible:** Provide a foundation for additional resource types, providers, and orchestration capabilities.

---

## 🏗️ Architecture

Helios uses a distributed actor-based architecture built around leaders, workers, and infrastructure providers.

### High-level architecture

```text
                  User / CLI
                      |
                      v
               HCL Configuration
                      |
                      v
             Configuration Engine
                      |
                      v
              Service Dependency
                    Graph
                      |
                      v
              Helios Leader Tier
                (Raft Election)
                      |
             +--------+--------+
             |                 |
             v                 v
       Coordination       Consul KV
             |           Operational State
             v
        Worker Actors
             |
             v
      Provider Abstraction
             |
        +----+-----+
        |          |
        v          v
      Docker    Cloud Providers
                (Planned)
```

### Leaders and workers

Helios separates orchestration coordination from task execution.

**Leaders**
- Coordinate environment orchestration.
- Manage deployment execution.
- Dispatch work to workers.
- Track operational state.
- Coordinate service recovery.

**Workers**
- Register with the Helios cluster.
- Receive assigned execution tasks.
- Interact with infrastructure providers.
- Report task results to the coordinating leader.

### Distributed coordination

Helios uses HashiCorp Raft for leader election, with each Raft peer maintaining its own local BoltDB storage.

Consul provides cluster membership and discovery integration, as well as operational state persistence through Consul KV.

The current Raft implementation primarily handles leadership coordination; application operational state is maintained separately in Consul.

### State management

The architecture is evolving toward three distinct state models:

| State | Responsibility |
|---|---|
| Desired State | What the user declares Helios should maintain |
| Observed State | What actually exists in the infrastructure environment |
| Operational State | What Helios is currently executing or has completed |

The intended direction is to use desired and observed state to drive reconciliation, while maintaining an independent operational history for deployment execution and recovery.

---

## ⚙️ Configuration Engine

Helios uses HashiCorp Configuration Language (HCL) to define environments and their dependencies.

The configuration engine evaluates expressions and configuration constructs into an internal representation that can be used to construct a service dependency graph.

Supported configuration capabilities include:

- Variables and defaults
- Local values and expressions
- Comprehensions and iteration
- Dynamic resource definitions
- String formatting and interpolation
- Collection functions
- JSON encoding
- Dependency relationships
- Generated configuration artifacts

### Example

The following is illustrative configuration, not a guaranteed representation of the current parser schema:

```hcl
variable "environment" {
  default = "development"
}

locals {
  api_image = "example/api:latest"
}

service "api" {
  image = local.api_image
}
```

### Configuration lifecycle

1. Parse HCL configuration.
2. Evaluate variables, expressions, and dynamic blocks.
3. Generate the internal configuration representation.
4. Resolve resource dependencies.
5. Construct the execution graph.
6. Dispatch dependency-aware execution tasks.

**Configuration reference:** [TODO: Link to HCL documentation and working examples.]

---

## 🔌 Infrastructure Providers

Helios uses a provider abstraction to separate orchestration logic from infrastructure-specific operations.

The intention is to support multiple execution environments through a common interface.

| Provider | Status |
|---|---|
| Docker | Functional local provider |
| AWS | Planned |
| GCP | Planned |

The provider abstraction is intended to evolve beyond container execution toward broader infrastructure lifecycle management.

**Provider development documentation:** [TODO]

---

## 🔐 Integrations

Helios builds on established infrastructure technologies rather than attempting to independently recreate every supporting capability.

| Technology | Purpose |
|---|---|
| [Proto.Actor](https://proto.actor/) | Distributed actor model and cluster coordination |
| [HashiCorp Raft](https://github.com/hashicorp/raft) | Leader election and distributed coordination |
| [Consul](https://developer.hashicorp.com/consul) | Cluster membership, discovery, and operational state |
| [HashiCorp Vault](https://developer.hashicorp.com/vault) | Certificate and token management |
| [HCL](https://github.com/hashicorp/hcl) | Declarative configuration |
| [OpenTelemetry](https://opentelemetry.io/) | Telemetry and distributed tracing |
| [Prometheus](https://prometheus.io/) | Metrics collection |
| [Docker](https://www.docker.com/) | Local infrastructure execution |

---

## 📊 Current Capabilities

The following summarizes the current implementation and longer-term development direction.

| Capability | Status |
|---|---|
| HCL evaluation engine | ✅ Implemented |
| Service dependency graph | ✅ Implemented |
| Dependency-aware deployment | ✅ Implemented |
| Distributed leader architecture | ✅ Implemented |
| Raft leader election and failover | ✅ Implemented |
| Worker registration and task execution | ✅ Implemented |
| Consul KV operational state | ✅ Implemented |
| Automated service recovery checks | ✅ Implemented |
| Vault-managed certificates and tokens | ✅ Implemented |
| OpenTelemetry instrumentation | ✅ Integrated |
| Prometheus metrics | ✅ Integrated |
| Docker provider | ✅ Functional |
| AWS provider | 🚧 Planned |
| GCP provider | 🚧 Planned |
| HCL Vault secret references | 🚧 Planned |
| Durable operation journal | 🚧 Planned |
| Per-environment operation serialization | 🚧 Planned |
| Desired/observed state reconciliation | 🚧 Planned |
| Natural-language infrastructure assistant | 💡 Future concept |

Implemented capabilities should not be interpreted as a guarantee of production readiness or complete feature coverage.

---

## 🗺️ Roadmap

Helios is evolving from dependency-aware deployment orchestration toward a declarative infrastructure control plane.

The primary architectural development areas are:

### 1. State Management
- Introduce normalized desired-state models.
- Introduce provider-backed observed-state models.
- Separate operational history from environment state.
- Version and persist configuration revisions.

### 2. Orchestration Reliability
- Introduce durable operation records.
- Track task execution and recovery checkpoints.
- Implement idempotent operation submission.
- Serialize conflicting operations per managed environment.
- Introduce fencing tokens to protect against stale leaders and workers.

### 3. Reconciliation
- Inspect actual infrastructure through providers.
- Compare desired and observed state.
- Generate execution plans from state differences.
- Detect and correct infrastructure drift.
- Introduce continuous reconciliation.

### 4. Distributed Resilience
- Recover interrupted operations after leader transitions.
- Improve worker ownership and cancellation semantics.
- Define consistency boundaries between Raft and Consul.
- Test distributed failure and concurrency scenarios.

### 5. Provider Expansion
- Expand infrastructure provider capabilities.
- Introduce cloud infrastructure support.
- Support broader resource types beyond container workloads.

### Architecture Stories

A detailed engineering backlog is maintained in:

[TODO: Link to `helios-control-plane-architecture-stories.md` or the project issue tracker.]

---

## 🚀 Getting Started

> **Development setup:** The instructions below are templates. Replace placeholders with verified repository-specific commands and requirements.

### Prerequisites

- Go: [TODO: Required version]
- Docker Engine: [TODO: Required version]
- Consul: [TODO: Required version]
- Vault: [TODO: Required version]
- Additional dependencies: [TODO]

### Clone the repository

```bash
git clone https://github.com/KyloRilo/helios.git
cd helios
```

### Build

```bash
# TODO: Verify build command and required build tags.
go build ./...
```

### Run tests

```bash
# TODO: Document required integration services and test configuration.
go test ./...
```

### Run locally

[TODO: Document the local development environment, including:]

- Consul startup and configuration.
- Vault startup and initialization.
- Docker provider configuration.
- Helios leader and worker startup.
- Required environment variables.
- Example HCL deployment.

---

## 🧑‍💻 Development

Helios is primarily developed in Go.

### Development guidelines

- Preserve separation between orchestration logic and provider implementations.
- Keep configuration evaluation independent from execution.
- Prefer explicit state transitions over implicit actor-local state.
- Design operations to tolerate duplicate messages and retries.
- Consider leader transitions and worker failures when introducing distributed behavior.
- Avoid assuming external infrastructure operations execute exactly once.
- Add tests for both successful execution and failure scenarios.

### Repository structure

[TODO: Document the current repository structure and responsibilities of major packages.]

### Build and tooling

| Tool | Command / Documentation |
|---|---|
| Build | [TODO] |
| Unit tests | [TODO] |
| Integration tests | [TODO] |
| Linting | [TODO] |
| Code generation | [TODO] |
| Local development | [TODO] |

---

## 🛠️ Operations and Deployment

This section should be completed using the actual deployment configuration and operational procedures maintained in the repository.

### Deployment Architecture

[TODO: Document supported deployment topologies, leader and worker placement, networking, and failure domains.]

### Configuration

[TODO: Document configuration files, environment variables, defaults, and required settings.]

### Raft

[TODO: Document peer bootstrap, joining, local BoltDB persistence, quorum requirements, snapshots, and recovery procedures.]

Each Raft peer maintains its own local persistent storage. Multiple peers must not share a BoltDB data directory.

### Consul

[TODO: Document cluster provider configuration, KV schema, ACL policies, service registration, and health checks.]

### Vault

[TODO: Document authentication, policies, secret paths, certificate lifecycle, and recovery procedures.]

### Observability

[TODO: Document OpenTelemetry configuration, Prometheus endpoints, collector topology, metrics, and tracing.]

### Backup and Recovery

[TODO: Document backup requirements and tested restore procedures for Consul, Vault, Raft peer data, and application state.]

### Troubleshooting

[TODO: Add common startup, cluster membership, leader election, worker registration, provider, and recovery scenarios.]

---

## 🔒 Security

Helios integrates with Vault for managing certificates and tokens required by its components.

Security considerations:

- Never commit credentials, tokens, or private keys.
- Use Vault or an approved secrets-management system for sensitive configuration.
- Avoid persisting resolved secret values in ordinary state records or logs.
- Use least-privilege Consul ACL and Vault policies.
- Protect communication between Helios components and infrastructure providers.
- Treat customer environment boundaries as security boundaries.
- Document certificate issuance, renewal, and revocation.

**Security policy:** [TODO: Link to SECURITY.md or vulnerability reporting instructions.]

---

## 📚 Documentation

| Resource | Description |
|---|---|
| Architecture | [TODO] |
| HCL Reference | [TODO] |
| Provider Development | [TODO] |
| CLI Reference | [TODO] |
| API Reference | [TODO] |
| Local Development | [TODO] |
| Deployment Guide | [TODO] |
| Operations Guide | [TODO] |
| Architecture Decision Records | [TODO] |
| Roadmap | [TODO] |

---

## 🤝 Contributing

Contributions, architectural discussions, and feedback are welcome.

When contributing:

1. Review existing issues and project discussions.
2. Keep changes focused and include appropriate tests.
3. Document changes to configuration behavior and operational requirements.
4. Consider distributed failure scenarios when changing coordination or execution logic.
5. Avoid introducing provider-specific behavior into generic orchestration components.
6. Document architectural tradeoffs for changes that affect state ownership or consistency.

[TODO: Add contribution guidelines, pull request requirements, and code of conduct if applicable.]

---

## 📄 License

[TODO: Specify the project license and link to the repository's `LICENSE` file.]

---

<p align="center">
  <i>Helios — Define your infrastructure. Let Helios orchestrate the rest.</i>
</p>
