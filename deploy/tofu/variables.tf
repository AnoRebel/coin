variable "environment" {
  description = "Network class; devnet and testnet are disposable, mainnet is not."
  type        = string
  default     = "devnet"

  validation {
    condition     = contains(["devnet", "testnet", "mainnet"], var.environment)
    error_message = "environment must be devnet, testnet, or mainnet."
  }
}

variable "network_name" {
  description = "Prefix for host names and resources."
  type        = string
  default     = "arne"
}

variable "network_cidr" {
  description = "Address space for the private network."
  type        = string
  default     = "10.20.0.0/16"

  validation {
    condition     = can(cidrnetmask(var.network_cidr))
    error_message = "network_cidr must be a CIDR block."
  }
}

variable "subnet_cidr" {
  description = "Subnet holding the validators and services."
  type        = string
  default     = "10.20.1.0/24"

  validation {
    condition     = can(cidrnetmask(var.subnet_cidr))
    error_message = "subnet_cidr must be a CIDR block."
  }
}

variable "node_count" {
  description = "Number of validator hosts."
  type        = number
  default     = 3

  validation {
    condition     = var.node_count >= 1 && var.node_count <= 200
    error_message = "node_count must be between 1 and 200."
  }
}

variable "node_region" {
  description = "Region label passed to the provider layer."
  type        = string
  default     = "local"
}

variable "node_size" {
  description = "Instance size label; 4 vCPU / 8 GiB suits a validator."
  type        = string
  default     = "small"
}

variable "node_image" {
  description = "Base image label for the provider layer."
  type        = string
  default     = "debian-13"
}

variable "data_volume_gb" {
  description = "Size of the per-node data volume holding the ledger."
  type        = number
  default     = 100

  validation {
    condition     = var.data_volume_gb >= 20
    error_message = "data_volume_gb must be at least 20."
  }
}

variable "ssh_source_cidrs" {
  description = "CIDRs allowed to reach SSH. Never leave this open to the internet."
  type        = list(string)
  default     = ["10.0.0.0/8"]

  validation {
    condition     = length(var.ssh_source_cidrs) > 0 && alltrue([for c in var.ssh_source_cidrs : can(cidrnetmask(c))])
    error_message = "ssh_source_cidrs must be a non-empty list of CIDR blocks."
  }
}

variable "api_port" {
  description = "REST/JSON-RPC listen port."
  type        = number
  default     = 8080
}

variable "p2p_port" {
  description = "Peer gossip port; the only port that is public by default."
  type        = number
  default     = 26656
}

variable "rpc_port" {
  description = "CometBFT RPC port; private."
  type        = number
  default     = 26657
}

variable "metrics_port" {
  description = "Prometheus scrape port; private."
  type        = number
  default     = 9090
}

variable "expose_api" {
  description = "Publish the REST/JSON-RPC API to the internet. Off by default."
  type        = bool
  default     = false
}

variable "with_indexer" {
  description = "Include the optional Postgres read model."
  type        = bool
  default     = true
}

variable "with_valkey" {
  description = "Include the optional Valkey idempotency cache for multiple API instances."
  type        = bool
  default     = true
}
