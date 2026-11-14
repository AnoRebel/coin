locals {
  gateway = cidrhost(var.subnet_cidr, 1)
  # Validators start at .10; low addresses stay free for gateways and services.
  node_ips   = [for i in range(var.node_count) : cidrhost(var.subnet_cidr, 10 + i)]
  service_ip = cidrhost(var.subnet_cidr, 5)
}
