output "inventory" {
  description = "Deployment plan consumed by the provider layer."
  value = {
    environment = var.environment
    network = {
      cidr    = var.network_cidr
      subnet  = var.subnet_cidr
      gateway = module.network.gateway
    }
    nodes    = module.node.hosts
    services = module.node.services
  }
}

output "firewall_rules" {
  description = "Ingress and egress intent; map each rule to a security group or firewall."
  value       = module.node.firewall_rules
}
