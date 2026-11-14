# Provider-agnostic infrastructure skeleton.
#
# Nothing here creates infrastructure. The modules compute the deployment plan
# (addressing, host inventory, firewall intent) and a provider layer maps that
# plan to real resources. Keeping the plan provider-neutral makes sizing and
# exposure reviewable before a cloud is chosen.

terraform {
  required_version = ">= 1.7"
}

module "network" {
  source = "./modules/network"

  network_cidr = var.network_cidr
  subnet_cidr  = var.subnet_cidr
  node_count   = var.node_count
}

module "node" {
  source = "./modules/node"

  environment      = var.environment
  name_prefix      = var.network_name
  subnet_cidr      = var.subnet_cidr
  node_ips         = module.network.node_ips
  node_region      = var.node_region
  node_size        = var.node_size
  node_image       = var.node_image
  data_volume_gb   = var.data_volume_gb
  api_port         = var.api_port
  p2p_port         = var.p2p_port
  rpc_port         = var.rpc_port
  metrics_port     = var.metrics_port
  expose_api       = var.expose_api
  ssh_source_cidrs = var.ssh_source_cidrs
  service_ip       = module.network.service_ip
  with_indexer     = var.with_indexer
  with_valkey      = var.with_valkey
}
