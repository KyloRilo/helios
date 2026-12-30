# HCL Configuration

Reference for the Helios HCL config format.

**Source:** `pkg/model/config.go`, `pkg/model/eval/eval.go`
**Examples:** `bin/helios/local.cluster.hcl`, `bin/helios/local-dev.cluster.hcl`

---

## Two Manifest Scopes

Helios uses the same HCL schema for two distinct purposes:

- **Internal helios manifests** (`bin/helios/*.cluster.hcl`) — define the helios cluster's own infrastructure: leaders, workers, consul servers, vault, otel. These are deployment profiles (light, qa, prod). Maintained by the platform team. The manifest is the source of truth for what the cluster itself is running.

- **User manifests** *(future)* — submitted to a running helios cluster to deploy user workloads. Analogous to Kubernetes YAML. Consumed by an already-running cluster.

Both use the same `manifest > cluster > service` hierarchy. The internal manifest defines _helios itself_; the user manifest defines _what helios orchestrates_.

---

## Schema

Configs follow a `manifest > cluster > service` hierarchy. A manifest may contain one cluster (multi-cluster is not yet supported). Each cluster contains one or more services.

```hcl
cluster "my-cluster" {
  service "db"  { image = "postgres:16" }
  service "api" { image = "nginx:latest"; depends_on = ["db"] }
}
```

### Service Attributes

A service must have either `image` or a `build` block — not both.

| Attribute | Type | Notes |
|---|---|---|
| `image` | string | Container image (required if no `build`) |
| `provider` | string | Optional provider name; defaults to `docker` |
| `build` | block | Has `context`, `dockerfile`, optional `args` and `target` |
| `command`, `entrypoint` | string | Override container defaults |
| `ports` | map | `"host" = "container"` |
| `environment` | map | Env vars |
| `volumes` | map | `"host_path" = "container_path"` |
| `depends_on` | list | Service names this depends on — drives topological ordering |
| `restart` | string | One of: `""`, `no`, `always`, `on-failure`, `unless-stopped` |
| `replicas` | int | Must be >= 0 |
| `healthcheck` | labeled block (repeatable) | Named check — see Healthcheck section below |
| `resources` | block | `cpu_limit`, `memory_limit`, `cpu_reservation`, `memory_reservation` |
| `hostname`, `working_dir`, `user`, `labels`, `networks`, `expose`, `env_file` | various | See `config.go` for types |

## Secret references

Sensitive environment variables and build args use Vault references rather than literal secrets:

```hcl
service "api" {
  image = "example/api:latest"

  environment = {
    APP_ENV     = "production"
    DB_PASSWORD = "vault:secret/data/db#password"
  }

  build {
    context    = "."
    dockerfile = "Dockerfile"
    args = {
      API_TOKEN = "vault:secret/data/build#token"
    }
  }
}
```

The reference format is `vault:<path>#<field>`, where `path` is the Vault API path and `field` selects one string value from that secret's data. For a KV v2 mount named `secret`, the CLI path `secret/db` is read through the API path `secret/data/db`; the example above therefore reads the `password` field written by `vault kv put secret/db password=...`. Paths may not be empty or contain whitespace, and the field may not be empty or contain another `#`.

Helios preserves a valid reference verbatim in configuration and desired state instead of persisting the resolved secret. At the provider execution boundary it resolves the reference into a copy of the environment/build-arg map, so the source configuration is not mutated. Resolution happens only when a provider-bound node is created, including normal plan execution, direct `CreateAndStartNode`, and health-monitor replacements. A plan can display the reference, but the secret value is not fetched for planning or persistence. Resolution fails closed before the provider call if no resolver is configured, Vault cannot return the path, the field is missing or not a string, or the resolver returns an empty value.

Literal non-empty values under recognized sensitive keys are rejected during configuration validation and again at execution. The key check is a heuristic covering common names and aliases such as `PASSWORD`, `DB_PASS`, `TOKEN`, `API_KEY`, `PRIVATE_KEY`, `CREDENTIALS`, and `AUTH`; it cannot recognize every possible secret name, so sensitive values should always use references. Vault errors identify the reference path and field without embedding the Vault token or secret payload. See [Vault secrets management](clustering.md#vault-secrets-management) for setup, KV v2 writes, and resolution details.

## Healthchecks

Each service can have zero or more `healthcheck` blocks. Each block has a **name label** and defines a single check type. Multiple blocks allow different check types on the same service.

```hcl
service "api" {
  image   = "myapp:latest"
  restart = "always"

  healthcheck "api-http" {
    http     = "http://localhost:8080/health"
    interval = "10s"
    timeout  = "3s"
  }

  healthcheck "api-grpc" {
    grpc     = "localhost:9090"
    interval = "15s"
    timeout  = "5s"
  }
}
```

### Check Types

Set exactly one per block:

| Attribute | Type | Description |
|---|---|---|
| `test` | string | Docker CMD-SHELL command (runs inside the container) |
| `http` | string | HTTP GET endpoint URL |
| `tcp` | string | TCP address (`host:port`) |
| `udp` | string | UDP address (`host:port`) |
| `grpc` | string | gRPC health check endpoint (`host:port`) |
| `args` | list | Script command + arguments |

### Common Attributes

| Attribute | Type | Default | Description |
|---|---|---|---|
| `interval` | string | — | Check frequency (e.g., `"10s"`) |
| `timeout` | string | — | Check timeout (e.g., `"5s"`) |
| `method` | string | GET | HTTP method (only for `http` checks) |
| `tls_skip_verify` | bool | false | Skip TLS cert verification |
| `grpc_use_tls` | bool | false | Use TLS for gRPC checks |
| `deregister_after` | string | — | Auto-deregister if critical for this long (e.g., `"30m"`) |
| `success_before_passing` | int | 0 | Consecutive successes before marking passing |
| `failures_before_critical` | int | 0 | Consecutive failures before marking critical |

### Docker-Specific Attributes

Only used when `test` is set:

| Attribute | Type | Description |
|---|---|---|
| `retries` | int | Number of retries before marking unhealthy |
| `start_period` | string | Grace period after container start |

### How Checks Flow

- **`test`-type checks** do double duty: they configure Docker's container-level `HEALTHCHECK` instruction *and* register as a Consul script check (executed inside the container via Docker exec).
- **All other types** (HTTP, TCP, gRPC, UDP, script) are registered with Consul's agent, which performs the checks natively. They do not affect the Docker container configuration.
- A service with multiple healthcheck blocks gets multiple Consul checks — all must pass for the service to be considered healthy.

## Leader Configuration

The leader binary reads a separate top-level `leader` config file (not the `cluster` manifest). It accepts an optional desired-state revision retention setting:

```hcl
desired_state_retention = 10
```

| Attribute | Type | Default | Bounds | Description |
|---|---|---|---|---|
| `desired_state_retention` | int | `10` | 1–100 | Desired-state revision snapshots to retain per cluster; protected revisions are retained in addition to this bound |

Omitted or explicit `0` uses the default; negative and over-100 values fail validation. Retention runs after each successful desired-state write. Canonical storage, protection, and pruning semantics are in [Consul KV State Store](clustering.md#consul-kv-state-store).

## Variables

Declare with `variable` blocks at the top level. Access via `var.<name>`.

```hcl
variable "env" {
  description = "Deployment environment"
  default     = "dev"
}

variable "region" {}  // no default — must be supplied externally
```

### Supplying Variable Values

Values can be provided through multiple mechanisms. When the same variable is set by more than one source, the highest-precedence source wins.

**Precedence (highest → lowest):**

1. **`-var` CLI flag** — `helios up manifest.hcl -var 'env=production'`
2. **`HE_VAR_*` environment variables** — `HE_VAR_REGION=us-west-2 helios up manifest.hcl` (name is lowercased: `HE_VAR_REGION` → `var.region`)
3. **`-var-file` CLI flag** — `helios up manifest.hcl -var-file prod.hevars`
4. **`*.auto.hevars` files** — any files matching `*.auto.hevars` in the manifest's directory are loaded automatically in alphabetical order
5. **`default` in the variable block** — used when no external value is provided

A variable with no `default` and no externally-supplied value produces an error.

### `.hevars` File Format

Variable files use HCL attribute syntax — plain `key = value` assignments:

```hcl
env    = "production"
region = "us-east-1"
count  = 3
tags   = ["web", "api"]
```

**Source:** `eval.LoadVarFile`, `eval.CollectEnvVars`

## Locals

Computed values in a `locals` block. Can reference `var.*` and other locals (topologically sorted before evaluation). Access via `local.<name>`.

```hcl
locals {
  names    = [for i in range(var.consul_count) : format("consul-%d", i + 1)]
  join_cmd = join(" -retry-join=", local.names)
}
```

## Object Blocks

Define file artifacts inline in the manifest. Objects are evaluated after locals but before dynamic blocks, so dynamic service blocks can reference object paths.

```hcl
object "name" {
  source   = "path/to/file"      # reference an existing file
  body     = "file content..."   # create a temp file with this content
  for_each = range(3)            # optional: generate multiple objects
}
```

**Rules:**
- Exactly one of `source` or `body` must be set (mutually exclusive).
- `source` paths are resolved relative to the manifest directory.
- `body` content is written to `.helios/tmp/<name>` (or `.helios/tmp/<name>-<index>` with `for_each`). Replacement is atomic (same-directory temp file + rename) and preserves mode `0644`, so a host-writable directory can replace a file created by another UID. Temp files are cleaned on `helios up` (before eval) and `helios down` (after teardown).
- Without `for_each`: reference as `object.<name>.path`
- With `for_each`: reference as `object.<name>[index].path`

### Example: Leader Config (heredoc body)

```hcl
object "leader_cfg" {
  for_each = range(var.leader_count)
  body = <<-EOT
  name      = "helios"
  host      = "helios-${each.value + 1}"
  port      = 6331
  node_id   = "${each.value + 1}"
  raft_bind = "helios-${each.value + 1}:6330"
  EOT
}
```

Referenced in a dynamic service block's volumes:
```hcl
volumes = {
  object.leader_cfg[each.value].path = "/helios/config/config.hcl"
}
```

### Example: Consul Config (jsonencode body)

```hcl
object "consul_cfg" {
  for_each = range(var.consul_count)
  body = jsonencode({
    datacenter  = "dc1"
    node_name   = format("consul-%d", each.value + 1)
    server      = true
    retry_join  = local.consul_names
    bind_addr   = "0.0.0.0"
    client_addr = "0.0.0.0"
  })
}
```

## Functions

The eval engine provides built-in functions in four categories — **string** (`upper`, `lower`, `format`, `join`, `split`, `replace`, `trimspace`, `substr`, `strlen`), **collection** (`concat`, `coalesce`, `lookup`), **numeric** (`range`), and **encoding** (`jsonencode`). Standard HCL expressions (`for`, conditionals, interpolation `${}`) also work. See `pkg/model/eval/eval.go` for the full list and implementations.

## Secrets

Cluster-scoped `secret "name"` blocks declare a named reference and, optionally, a sensitive value:

```hcl
variable "db_credentials" {
  sensitive = true
  default   = "set-via-var-or-secret-channel"
}

cluster "prod" {
  secret "db" {
    namespace = "apps"
    field     = "password"
    value     = var.db_credentials
  }

  service "api" {
    environment = {
      DB_PASSWORD = secret.db.password
    }
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args       = { DB_PASSWORD = secret.db.password }
    }
  }
}
```

The sensitive `default` above is a local placeholder only. Supply real values through the override mechanisms in [Supplying Variable Values](#supplying-variable-values) rather than committing them in the manifest.

- `value` may be only a direct traversal of a variable marked `sensitive = true` (optionally `var.creds[index]` or `var.creds[each.key]` for `for_each`); inline literals, templates, functions, locals, and non-sensitive variables are rejected. Sensitive variables are omitted from the general `var` namespace and cannot be read indirectly or as a whole object.
- String values default to field `value`; `field` selects another single field and cannot be combined with `fields`. Flat non-empty maps with non-empty string values may omit `fields`, in which case their keys form the field set; when `fields` is supplied, it must match the key set exactly. A declaration without `value` is reference-only and must declare non-empty `fields`; no backend access occurs during evaluation.
- `for_each` supports list/tuple/set/map/object/number forms. `each.key` and `each.value` are available in `namespace`, `field`, and `fields` metadata, but a sensitive value index may use only `each.key` or a literal, not `each.value`. Declarations expand to deterministic logical names and are referenced as `secret.<name>["key"].<field>` or `secret.<name>[index].<field>`.
- References are allowed only in `service.environment` and `service.build.args`. They are rejected in labels, image, command, deps, healthchecks, dynamic metadata, and every other sink. Only evaluator-produced `secret.*` traversals become structured references; an ordinary string such as `"secret.db.password"` remains a plain string. Unknown, malformed, cross-cluster, and forward references fail validation, including dynamic content that uses `each.key` in an index such as `secret.later[each.key].token`.
- Inline `vault:<path>#<field>` remains readable during the transition and records a source-located deprecation warning in `SecretWarnings`; the CLI does not currently print these warnings. A named declaration plus inline ownership of the same canonical backend path is `ambiguous_secret_ownership`. KV-v2 mount/data prefixes are normalized only for a single mount segment at the mount-prefix position, so a namespace literally named `data` remains distinguishable and a legacy path with an embedded `data/helios/default/` directory is not rewritten.

At this head, named declarations and references are evaluator/model metadata: they are validated and carried through desired-state and revision identity, but Vault presence checks, secret sync, and execution-time resolution remain follow-up work. Runtime resolution still handles inline `vault:` references; named references are not yet resolved at execution.

## Dynamic Blocks

Generate multiple service blocks from an iterable. Use `each.key` and `each.value` inside `content`. The `labels` attribute controls generated block names.

```hcl
dynamic "service" {
  for_each = range(var.consul_count)
  labels   = [local.names[each.value]]
  content {
    image = "hashicorp/consul:latest"
    ports = { "850${each.value}" = "8500" }
  }
}
```

Supports lists, maps, and numbers as `for_each` values. See `local-dev.cluster.hcl` for a full example — all 3 leaders and all 3 Consul servers are generated via dynamic blocks.

## Dependencies

Services declare ordering via `depends_on`. Values can be string literals, resource refs (`service.db`), or computed expressions (`local.names`). The dependency graph is validated for missing targets and cycles during `HCluster.IsValid()`.

## Validation Summary

- **Manifest:** max 1 cluster
- **Cluster:** name required, >= 1 service, acyclic dependency graph with no missing targets
- **Service:** exactly one of `image`/`build`, valid restart policy, non-negative replicas

## Config Loading

| Function | Input | Validates |
|---|---|---|
| `ParseManifest` / `ReadManifestFile` | string / path → `*HManifest` | No |
| `ParseClusterConfig` / `ReadClusterConfigFile` | string / path → `*HCluster` | Yes (both) |
| `ParseLeaderConfig` / `ReadLeaderConfigFile` | string / path → `*LeaderConfig` | No |
| `ParseWorkerConfig` / `ReadWorkerConfigFile` | string / path → `*WorkerConfig` | No |

The parse pipeline runs: parse HCL → resolve variables (overrides then defaults, with sensitive values isolated from `var`) → evaluate locals → extract objects → extract secret declarations and ephemeral sensitive inputs → validate secret traversal identity → expand dynamic blocks (with secret-aware sink checks) → revalidate references → extract resource refs → decode into Go structs. `BuildEvalContext` accepts variadic `map[string]cty.Value` override layers; later maps take precedence.
