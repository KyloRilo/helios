variable "host_dir" {
  description = "Absolute path to the helios project directory on the host"
}

variable "cluster_manifest" {
  description = "Absolute path to the cluster manifest on the host"
}

variable "vault_token" {
  default = "helios-root-token"
}

variable "consul_token" {
  default = "00000000-0000-0000-0000-000000000001"
}

object "bootstrap_cfg" {
  body = <<-EOT
  name = "helios-bootstrap"
  host = "helios-bootstrap"
  port = 6331
  EOT
}

cluster "helios-bootstrap" {
  service "helios-bootstrap" {
    build {
      context    = var.host_dir
      dockerfile = "bin/docker/leader.Dockerfile"
    }

    hostname = "helios-bootstrap"

    environment = {
      "HELIOS_BOOTSTRAP" = "true"
      "HELIOS_HOST_DIR"  = var.host_dir
      "CONSUL_HTTP_TOKEN" = var.consul_token
      "VAULT_ADDR"        = "http://vault:8200"
      "VAULT_TOKEN"       = var.vault_token
    }

    volumes = {
      (var.cluster_manifest)       = "/helios/manifest/cluster.hcl"
      (var.host_dir)               = "/helios/project"
      (object.bootstrap_cfg.path)  = "/helios/config/config.hcl"
      "/var/run/docker.sock"       = "/var/run/docker.sock"
    }
  }
}
