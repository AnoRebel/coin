variable "environment" {
  description = "Network class; part of every host name."
  type        = string
}

variable "name_prefix" {
  description = "Prefix for host names."
  type        = string
}

variable "subnet_cidr" {
  description = "Subnet allowed to reach private ports."
  type        = string
}

variable "node_ips" {
  description = "Private address per validator host."
  type        = list(string)
}

variable "node_region" {
  description = "Region label for the provider layer."
  type        = string
}

variable "node_size" {
  description = "Instance size label."
  type        = string
}

variable "node_image" {
  description = "Base image label."
  type        = string
}

variable "data_volume_gb" {
  description = "Per-node data volume size."
  type        = number
}

variable "api_port" {
  description = "REST/JSON-RPC listen port."
  type        = number
}

variable "p2p_port" {
  description = "Peer gossip port."
  type        = number
}

variable "rpc_port" {
  description = "CometBFT RPC port."
  type        = number
}

variable "metrics_port" {
  description = "Prometheus scrape port."
  type        = number
}

variable "expose_api" {
  description = "Publish the REST/JSON-RPC API to the internet."
  type        = bool
}

variable "ssh_source_cidrs" {
  description = "CIDRs allowed to reach SSH."
  type        = list(string)
}

variable "service_ip" {
  description = "Private address reserved for optional services."
  type        = string
}

variable "with_indexer" {
  description = "Include the Postgres read model."
  type        = bool
}

variable "with_valkey" {
  description = "Include the Valkey idempotency cache."
  type        = bool
}
