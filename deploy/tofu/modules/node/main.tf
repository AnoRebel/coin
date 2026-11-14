locals {
  hostname_prefix = "${var.name_prefix}-${var.environment}"

  hosts = [for i, ip in var.node_ips : {
    name     = "${local.hostname_prefix}-${i + 1}"
    role     = "validator"
    ip       = ip
    region   = var.node_region
    size     = var.node_size
    image    = var.node_image
    data_gb  = var.data_volume_gb
    p2p_port = var.p2p_port
    api_port = var.api_port
    rpc_port = var.rpc_port
  }]

  services = concat(
    var.with_indexer ? [{
      name = "${local.hostname_prefix}-postgres"
      role = "indexer"
      ip   = var.service_ip
      port = 5432
    }] : [],
    var.with_valkey ? [{
      name = "${local.hostname_prefix}-valkey"
      role = "idempotency"
      ip   = var.service_ip
      port = 6379
    }] : [],
  )

  # Public rules are deliberately short: SSH from the operator's ranges, peer
  # gossip, and the API only when explicitly requested.
  public_rules = concat(
    [{
      name         = "ssh"
      protocol     = "tcp"
      port         = 22
      source_cidrs = var.ssh_source_cidrs
      description  = "operator access"
    }],
    [{
      name         = "p2p"
      protocol     = "tcp"
      port         = var.p2p_port
      source_cidrs = ["0.0.0.0/0"]
      description  = "peer gossip"
    }],
    var.expose_api ? [{
      name         = "api"
      protocol     = "tcp"
      port         = var.api_port
      source_cidrs = ["0.0.0.0/0"]
      description  = "public REST and JSON-RPC API"
    }] : [],
  )

  private_rules = concat(
    [{
      name         = "rpc"
      protocol     = "tcp"
      port         = var.rpc_port
      source_cidrs = [var.subnet_cidr]
      description  = "CometBFT RPC"
    }],
    [{
      name         = "metrics"
      protocol     = "tcp"
      port         = var.metrics_port
      source_cidrs = [var.subnet_cidr]
      description  = "Prometheus scrape"
    }],
    var.with_indexer ? [{
      name         = "postgres"
      protocol     = "tcp"
      port         = 5432
      source_cidrs = [var.subnet_cidr]
      description  = "indexer database"
    }] : [],
    var.with_valkey ? [{
      name         = "valkey"
      protocol     = "tcp"
      port         = 6379
      source_cidrs = [var.subnet_cidr]
      description  = "shared idempotency cache"
    }] : [],
  )

  firewall_rules = concat(local.public_rules, local.private_rules, [{
    name         = "egress"
    protocol     = "all"
    port         = null
    source_cidrs = ["0.0.0.0/0"]
    description  = "outbound"
  }])
}
