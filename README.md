
# ☀️ Helios

### Build, deploy, and understand distributed systems.

Helios is a declarative infrastructure orchestration platform written in Go. It aims to simplify how distributed systems are defined, deployed, and operated by bringing infrastructure management, workload orchestration, and observability into a cohesive platform.

Define your environment using HCL. Helios evaluates your configuration, resolves service dependencies, constructs an execution plan, and orchestrates the lifecycle of your infrastructure.

The broader vision is to make distributed systems easier to build and operate without requiring developers to independently assemble and maintain an ecosystem of infrastructure and operational tooling.

> **Project status:** Active development. The Docker provider, HCL configuration engine, dependency-aware execution, cluster lifecycle management, and foundational telemetry integrations are implemented. An opt-in AWS provider is implemented for explicitly configured application registries. The broader observability experience and additional infrastructure providers are evolving.

---

## Why Helios?

Operating distributed systems involves more than deploying containers.

Developers often need to assemble several independent technologies to provision infrastructure, coordinate workloads, discover services, manage secrets, collect telemetry, and understand application behavior.

Helios explores a more cohesive approach.

Rather than treating these as entirely separate concerns, Helios aims to provide a unified platform where infrastructure definitions, workload orchestration, and operational visibility work together.

### Core Principles

- **Declarative Infrastructure:** Define the desired environment instead of manually scripting deployment procedures.
- **Dependency-Aware Orchestration:** Understand relationships between resources and execute operations in the correct order.
- **Integrated Observability:** Make infrastructure and workload behavior visible through consistent telemetry and operational interfaces.
- **Provider Agnostic:** Separate infrastructure intent from provider-specific execution.
- **State-Driven Operations:** Maintain an understanding of desired, observed, and operational state.
- **Resilient Execution:** Account for infrastructure failures, interrupted operations, and recovery.
- **Extensible Architecture:** Build on established technologies and provide abstractions for additional providers and capabilities.

---

## ✨ Core Capabilities

### Declarative Configuration

Helios uses HashiCorp Configuration Language (HCL) to describe infrastructure environments and their dependencies.

The configuration engine supports variables, expressions, locals, dynamic blocks, comprehensions, generated configuration artifacts, and dependency resolution.

### Dependency-Aware Orchestration

Helios evaluates service dependencies and constructs a directed acyclic graph (DAG) to determine execution order.

Operations are performed according to dependency relationships, allowing independent services to be processed concurrently while respecting required ordering.

### Infrastructure Management

Helios provides a common compute abstraction for managing infrastructure through provider implementations.

The Docker provider currently supports:
- Container image pulling and building.
- Container creation and lifecycle management.
- Networking and volume configuration.
- Environment variables and resource constraints.
- Container health checks.
- Service deployment and teardown.

### Integrated Observability

Observability is a central part of the Helios product direction.

Helios already incorporates OpenTelemetry instrumentation and Prometheus-compatible metrics collection into its internal infrastructure. Consul provides service discovery and health-check integration.

The longer-term objective is to make observability a first-class part of the deployment experience.

This includes:
- Infrastructure and workload metrics.
- Centralized container logging.
- Distributed tracing.
- Telemetry collection and routing.
- Unified operational visibility.

The goal is to make understanding a distributed system as approachable as deploying one.

### Service Discovery and Health

Helios integrates with Consul for service registration, discovery, and health checking.

Health information is used by the orchestration layer to monitor workloads and support recovery when services become unhealthy.

### Secrets Management

Helios integrates with HashiCorp Vault for managing infrastructure credentials, certificates, and tokens.

---

## 🏗️ Architecture

Helios is organized around a separation of concerns between configuration, orchestration, infrastructure execution, and operational capabilities.

### High-Level Architecture

```text
                  Developer
                      |
                      v
                 Helios CLI
                      |
                      v
              HCL Configuration
                      |
                      v
              Configuration Engine
                      |
                      v
             Dependency Graph / Plan
                      |
                      v
              Helios Control Plane
                      |
          +-----------+-----------+
          |           |           |
          v           v           v
      Compute     Service     Observability
      Providers   Discovery   Subsystem
          |           |           |
          v           v           v
       Docker      Consul      OpenTelemetry
       (Current)               Collector
          |
          v
     Distributed
      Workloads
```

### Configuration Engine

The configuration engine transforms HCL definitions into an internal representation of the desired environment.

The resulting dependency graph drives infrastructure execution and lifecycle operations.

### Control Plane

The control plane coordinates infrastructure operations, manages service lifecycles, and maintains operational state.

It is responsible for deployment execution, service management, and recovery.

### Infrastructure Providers

Provider implementations abstract infrastructure-specific operations behind a common interface.

Docker is the default provider and is registered by `provider.NewDefaultRegistry`. The standalone AWS provider is implemented for VPC, subnet, security-group, route-table, EC2, EBS, network-interface, and IAM resources, but it is opt-in: applications must explicitly configure `aws.Config`, call `aws.New`, and register it in an application-built registry. GCP is planned, not implemented.

### Observability

Observability is designed as an independent subsystem that integrates with infrastructure and workload execution.

OpenTelemetry provides the foundation for standardized telemetry collection and transport, while established observability backends provide storage and visualization.

### Internal Coordination

Helios uses internal distributed coordination mechanisms to manage its own control-plane operations.

These mechanisms are implementation details of Helios and do not impose distributed consistency or consensus requirements on user workloads.

---

## ⚙️ Configuration

Helios uses HCL to describe clusters and services.

A manifest follows a simple hierarchy:

```hcl
cluster "development" {
  service "redis" {
    image = "redis:7-alpine"

    ports = {
      "6379" = "6379"
    }
  }

  service "api" {
    image = "nginx:alpine"

    ports = {
      "8080" = "80"
    }

    depends_on = ["redis"]
  }
}
```

### Configuration Features

| Feature | Description |
|---|---|
| Variables | Reusable configuration inputs with defaults |
| Locals | Computed configuration values |
| Expressions | HCL expressions, interpolation, and conditionals |
| Comprehensions | Generate and transform collections |
| Dynamic Blocks | Generate services programmatically |
| Objects | Generate configuration artifacts |
| Dependencies | Define service execution relationships |
| Health Checks | Configure application health checks |
| Resources | Define container resource constraints |

See the [HCL Configuration Reference](docs/hcl-config.md) for the complete schema and examples.

---

## 🔌 Infrastructure Providers

Helios separates infrastructure definitions from provider-specific execution.

| Provider | Implemented | Default-enabled | Opt-in | Planned |
|---|---|---|---|---|
| Docker | Yes: `infra.Provider`, build, wait, network, translation, and container lifecycle | Yes: `NewDefaultRegistry` and `NewDefaultExpanderRegistry` | No | No |
| AWS | Yes: standalone `infra.Provider` and `Translator` for 9 infrastructure resource types, plus `AWSExpander` | No | Yes: configure `aws.Config`, call `aws.New`, and register the provider and expander | No |
| GCP | No | No | No | Yes; no implementation or registration |

Docker is the primary development and execution environment and requires an accessible Docker daemon.

The provider abstraction is intended to evolve beyond container lifecycle management toward broader infrastructure provisioning capabilities.

---

## 📊 Observability Direction

Helios aims to provide an integrated observability experience rather than requiring users to independently assemble their own telemetry infrastructure.

The initial technology direction builds on established open-source projects.

| Component | Technology | Purpose |
|---|---|---|
| Instrumentation | OpenTelemetry | Standardized telemetry |
| Collection | OpenTelemetry Collector | Telemetry ingestion and routing |
| Metrics | Prometheus | Metrics storage and querying |
| Logging | Grafana Loki | Centralized log storage |
| Tracing | Grafana Tempo | Distributed trace storage |
| Visualization | Grafana | Dashboards and exploration |
| Discovery | Consul | Service discovery and health |

The intended experience is for Helios to provision and manage the observability infrastructure alongside the environment itself.

This is an evolving area of development. The complete reference stack, centralized logging, distributed tracing, and unified operational interface are not yet fully implemented.

---

## 📦 Technology Stack

Helios builds on established infrastructure and distributed-systems technologies.

| Technology | Role |
|---|---|
| Go | Primary implementation language |
| HCL | Declarative configuration |
| Docker | Container execution |
| Consul | Service discovery, health checks, and operational state |
| Vault | Secrets and credential management |
| OpenTelemetry | Telemetry instrumentation and transport |
| Prometheus | Metrics |
| Proto.Actor | Internal actor-based coordination |
| HashiCorp Raft | Internal control-plane coordination |
| BoltDB | Local persistence for internal coordination |

These technologies support Helios internally. The user-facing platform is designed to remain independent of their implementation details.

---

## 🚀 Getting Started

### Prerequisites

- Go 1.26.0
- Docker Engine with an accessible Docker daemon
- Make (optional, but recommended)

The local development environment provisions its supporting infrastructure, including Consul, Vault, and the OpenTelemetry Collector, through Docker.

### Clone the Repository

```bash
git clone https://github.com/KyloRilo/helios.git
cd helios
```

### Build

Build the CLI:

```bash
make cli
```

The binary is generated at:

```text
bin/helios/helios
```

Alternatively, build the project and run its unit tests:

```bash
make
```

### Validate a Configuration

Helios includes a sample integration manifest:

```bash
helios validate bin/helios/integration.cluster.hcl
```

You can also inspect the service dependency graph:

```bash
helios graph bin/helios/integration.cluster.hcl
```

### Bootstrap a Local Cluster

Helios uses a bootstrap manifest to initialize the cluster infrastructure.

The following example starts the local development environment:

```bash
helios up \
  -var "host_dir=$(pwd)" \
  -var "cluster_manifest=$(pwd)/bin/helios/local-dev.cluster.hcl" \
  bin/helios/bootstrap.cluster.hcl
```

The bootstrap process provisions the configured infrastructure, initializes the supporting services, and brings up the Helios cluster.

### Inspect Cluster Status

Once the cluster is running:

```bash
helios status bin/helios/local-dev.cluster.hcl
```

### Apply Configuration Changes

Submit an updated manifest to a running cluster:

```bash
helios apply bin/helios/local-dev.cluster.hcl
```

### Tear Down the Cluster

```bash
helios down bin/helios/local-dev.cluster.hcl
```

Teardown uses persisted cluster state to identify and remove the resources managed by Helios.

---

## 🧰 CLI Reference

| Command | Description |
|---|---|
| `helios validate <manifest>` | Parse and validate a configuration |
| `helios plan <current> <desired>` | Compare configurations and generate an execution plan |
| `helios graph <manifest>` | Display the service dependency graph |
| `helios up <manifest>` | Bootstrap cluster infrastructure |
| `helios down <manifest>` | Tear down a running cluster |
| `helios apply <manifest>` | Apply configuration changes to a running cluster |
| `helios status <manifest>` | Inspect cluster status |
| `helios help` | Display command usage |

### Configuration Variables

Commands that load manifests support variable overrides.

```bash
helios validate manifest.hcl \
  -var "environment=production"
```

Variables can also be supplied through `.hevars` files:

```bash
helios up manifest.hcl \
  -var-file production.hevars
```

Environment variables using the `HE_VAR_` prefix are also supported.

See the [CLI and TUI documentation](docs/cli-tui.md) for additional details.

---

## 🧪 Testing

Helios uses Go's standard testing framework.

### Unit Tests

```bash
make unit
```

Run the race detector with:

```bash
make race
```

### Integration Tests

Integration tests require an accessible Docker daemon.

```bash
make integration
```

### Build and Test Everything

```bash
make
```

See [Development Documentation](docs/development.md) for additional testing and development workflows.

---

## 🗺️ Roadmap

Helios is evolving toward a cohesive platform for defining, deploying, and understanding distributed systems.

### Infrastructure and Orchestration
- [x] HCL configuration and evaluation.
- [x] Dependency graph generation.
- [x] Dependency-aware execution.
- [x] Docker-based infrastructure execution.
- [x] Cluster lifecycle management.
- [x] Service discovery and health-check integration.
- [ ] Expanded desired and observed state management.
- [ ] Continuous infrastructure reconciliation.
- [ ] Expanded provider support.

### Observability
- [x] OpenTelemetry instrumentation foundation.
- [x] Prometheus-compatible metrics integration.
- [x] Consul health-check integration.
- [ ] First-class observability subsystem.
- [ ] Managed OpenTelemetry Collector lifecycle.
- [ ] Centralized workload logging.
- [ ] Distributed tracing.
- [ ] Unified telemetry correlation.
- [ ] Preconfigured observability dashboards.

### Operations
- [x] CLI-based infrastructure management.
- [x] Cluster status inspection.
- [x] Configuration planning and application.
- [ ] Unified operational interface.
- [ ] Service-level telemetry inspection.
- [ ] Integrated log and trace querying.

The roadmap is an evolving development direction rather than a commitment to a fixed release schedule.

---

## 📚 Documentation

| Document | Description |
|---|---|
| [Architecture Design](docs/design.md) | Architectural principles and component boundaries |
| [HCL Configuration](docs/hcl-config.md) | Configuration schema and language features |
| [CLI and TUI](docs/cli-tui.md) | Command-line and terminal interface |
| [Development Guide](docs/development.md) | Building, testing, and CI |
| [Service Orchestration](docs/service-orchestration.md) | Infrastructure lifecycle and orchestration |
| [Compute Controller](docs/compute-controller.md) | Provider abstractions and implementations |
| [Clustering](docs/clustering.md) | Cluster coordination and infrastructure integrations |
| [Known Issues](docs/known-issues.md) | Current implementation limitations |

---

## 🤝 Contributing

Helios is actively evolving, and contributions, architectural discussions, and feedback are welcome.

When contributing:

1. Keep infrastructure orchestration independent of provider-specific implementations.
2. Preserve clear boundaries between configuration, domain models, controllers, and services.
3. Include tests for new functionality and failure scenarios.
4. Consider distributed execution, retries, and recovery when modifying orchestration behavior.
5. Document architectural decisions that affect state ownership or system boundaries.
6. Prefer established standards and integrations over reinventing existing infrastructure capabilities.

---

## 📄 License

See [LICENSE](LICENSE) for licensing information.

---

<p align="center">
  <strong>Helios</strong>
  <br />
  Build, deploy, and understand distributed systems.
</p>
