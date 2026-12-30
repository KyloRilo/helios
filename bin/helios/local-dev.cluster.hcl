variable "consul_count" {
  default = 3
}

variable "leader_count" {
  default = 3
}

variable "worker_count" {
  default = 2
}

# Local-only synthetic defaults keep the bootstrap leader's no-overrides
# read working; production manifests must still require tokens explicitly.
variable "consul_token" {
  description = "Consul ACL token for local development"
  default     = "00000000-0000-0000-0000-000000000001"
}

variable "vault_token" {
  description = "Vault token for local development"
  default     = "helios-root-token"
}

locals {
  leader_names    = [for i in range(var.leader_count) : format("helios-%d", i + 1)]
  leader_node_ids = [for i in range(var.leader_count) : format("%d", i + 1)]
  consul_names    = [for i in range(var.consul_count) : format("consul-%d", i + 1)]
  worker_names    = [for i in range(var.consul_count) : format("helios-worker-%d", i + 1)]
  consul_join     = join(",", local.consul_names)
}

object "leader_cfg" {
  for_each = range(var.leader_count)
  body = <<-EOT
  name      = "helios"
  host      = "${local.leader_names[each.value]}"
  port      = 6331
  node_id   = "${each.value + 1}"
  raft_dir  = "/raft/${each.value + 1}"
  raft_bind = "${local.leader_names[each.value]}:6330"

  raft_peers = {
    "1" = "helios-1:6330"
    "2" = "helios-2:6330"
    "3" = "helios-3:6330"
  }

  otlp_endpoint = "otel-collector:4317"
  vault_addr    = "http://vault:8200"
  vault_token   = "${var.vault_token}"

  healthcheck "leader-metrics" {
    http     = "http://localhost:2222/"
    interval = "10s"
    timeout  = "5s"
    deregister_after = "30m"
  }
  EOT
}

object "consul_cfg" {
  for_each = range(var.consul_count)
  body = jsonencode({
    datacenter = "dc1"
    node_name  = format("consul-%d", each.value + 1)
    server     = true
    retry_join = local.consul_names
    ui_config  = { enabled = true }
    connect    = { enabled = true }
    ports      = { grpc = 8502 }
    bind_addr  = "0.0.0.0"
    client_addr = "0.0.0.0"
    acl = {
      enabled                  = true
      default_policy           = "deny"
      enable_token_persistence = true
      tokens = {
        initial_management = var.consul_token
        agent              = var.consul_token
      }
    }
    telemetry = {
      prometheus_retention_time = "60s"
      disable_hostname         = true
    }
  })
}

object "otel_cfg" {
  body = <<-EOT
receivers:
  otlp:
    protocols:
      grpc:
        endpoint: "0.0.0.0:4317"
      http:
        endpoint: "0.0.0.0:4318"
  prometheus:
    config:
      scrape_configs:
        - job_name: "consul"
          scrape_interval: 15s
          metrics_path: "/v1/agent/metrics"
          params:
            format: ["prometheus"]
          authorization:
            type: "Bearer"
            credentials: "$${env:CONSUL_HTTP_TOKEN}"
          static_configs:
            - targets:
%{for name in local.consul_names}
                - "${name}:8500"
%{endfor}

processors:
  batch:
    timeout: 5s
    send_batch_size: 1024

exporters:
  debug:
    verbosity: basic
  prometheus:
    endpoint: "0.0.0.0:8889"

extensions:
  health_check:
    endpoint: "0.0.0.0:13133"

service:
  extensions: [health_check]
  pipelines:
    traces:
      receivers: [otlp]
      processors: [batch]
      exporters: [debug]
    metrics:
      receivers: [otlp, prometheus]
      processors: [batch]
      exporters: [debug, prometheus]
  EOT
}

object "worker_cfg" {
  for_each = range(var.worker_count)
  body = <<-EOT
  name                  = "${local.worker_names[each.value]}"
  cluster_name         = "helios"
  host                 = "${local.worker_names[each.value]}"
  port                 = 6331
  project_dir          = "/helios/project"
  allowed_coordinators = ${jsonencode(local.leader_node_ids)}
  heartbeat_interval   = "10s"
  heartbeat_timeout    = "30s"
  EOT
}

cluster "local-dev" {
  service "vault" {
    image    = "hashicorp/vault:latest"
    hostname = "vault"
    restart  = "always"
    command  = "server -dev"
    ports = {
      "8200" = "8200"
    }
    env_file = "test/integration/testdata/local-dev-vault.env"
    environment = {
      "VAULT_DEV_LISTEN_ADDRESS" = "0.0.0.0:8200"
      "SKIP_SETCAP"              = "true"
    }

    healthcheck "vault-health" {
      http     = "http://localhost:8200/v1/sys/health"
      interval = "10s"
      timeout  = "5s"
      deregister_after = "30m"
    }
  }

  service "otel-collector" {
    image    = "otel/opentelemetry-collector-contrib:latest"
    hostname = "otel-collector"
    restart  = "always"
    command  = "--config=/etc/otelcol/config.yaml"
    env_file = "test/integration/testdata/local-dev-otel.env"
    volumes = {
      (object.otel_cfg.path) = "/etc/otelcol/config.yaml"
    }
    ports = {
      "4317" = "4317"
      "4318" = "4318"
      "8889" = "8889"
    }

    healthcheck "otel-health" {
      http     = "http://localhost:13133/"
      interval = "10s"
      timeout  = "5s"
      deregister_after = "30m"
    }
  }

  dynamic "service" {
    for_each = range(var.consul_count)
    labels   = [local.consul_names[each.value]]
    content {
      image    = "hashicorp/consul:latest"
      hostname = local.consul_names[each.value]
      command  = format("agent -server -bootstrap-expect=3 -node=%s", local.consul_names[each.value])
      restart  = "always"
      volumes  = {
        object.consul_cfg[each.value].path = "/consul/config/config.json"
      }
      ports = {
        format("850%d", each.value) = "8500"
      }

      healthcheck "consul-http" {
        http     = "http://localhost:8500/v1/status/leader"
        interval = "10s"
        timeout  = "5s"
        deregister_after = "30m"
      }
    }
  }

  dynamic "service" {
    for_each = range(var.leader_count)
    labels   = [local.leader_names[each.value]]
    content {
      build {
        context    = "."
        dockerfile = "bin/docker/leader.Dockerfile"
      }

      hostname = local.leader_names[each.value]
      restart  = "always"
      ports = {
        format("633%d", each.value) = "6330"
        format("634%d", each.value) = "6331"
        format("222%d", each.value) = "2222"
      }
      # Synthetic local-test key material only. Production operators must
      # inject owner/operator-managed coordination keys out of band.
      volumes = {
        object.leader_cfg[each.value].path = "/helios/config/config.hcl"
        "/var/run/docker.sock"                         = "/var/run/docker.sock"
        "test/integration/testdata/local-dev-secrets" = "/run/secrets/helios"
      }
      env_file = "test/integration/testdata/local-dev-leader.env"
      environment = {
        "CONSUL_RETRY_JOIN" = local.consul_join
        "CONSUL_NODE_NAME"  = local.leader_names[each.value]
        "VAULT_ADDR"        = "http://vault:8200"
        "HELIOS_WORKER_COORDINATION_KEY_FILE"          = "/run/secrets/helios/worker-coordination-key"
        "HELIOS_WORKER_COORDINATION_PREVIOUS_KEY_FILE" = "/run/secrets/helios/worker-coordination-previous-key"
      }

      healthcheck "leader-metrics" {
        http     = "http://localhost:2222/"
        interval = "10s"
        timeout  = "5s"
        deregister_after = "30m"
      }

      depends_on = concat(local.consul_names, [service.otel-collector, service.vault])
    }
  }

  dynamic "service" {
    for_each = range(var.worker_count)
    labels = [local.worker_names[each.value]]
    content {
      build {
        context    = "."
        dockerfile = "bin/docker/leader.Dockerfile"
      }

      hostname   = local.worker_names[each.value]
      restart    = "always"
      entrypoint = "./worker-entrypoint.sh"
      # Synthetic local-test key material only. Production operators must
      # inject owner/operator-managed coordination keys out of band.
      volumes = {
        object.worker_cfg[each.value].path = "/helios/config/config.hcl"
        "/var/run/docker.sock"                         = "/var/run/docker.sock"
        "test/integration/testdata/local-dev-secrets" = "/run/secrets/helios"
      }
      env_file = "test/integration/testdata/local-dev-worker.env"
      environment = {
        "CONSUL_RETRY_JOIN" = local.consul_join
        "CONSUL_NODE_NAME"  = local.worker_names[each.value]
        "HELIOS_WORKER_COORDINATION_KEY_FILE"          = "/run/secrets/helios/worker-coordination-key"
        "HELIOS_WORKER_COORDINATION_PREVIOUS_KEY_FILE" = "/run/secrets/helios/worker-coordination-previous-key"
      }

      depends_on = concat(local.leader_names, local.consul_names, [service.otel-collector, service.vault])
    }
  }
}
