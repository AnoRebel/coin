output "hosts" {
  description = "Validator host inventory."
  value       = local.hosts
}

output "services" {
  description = "Optional private services on the shared service address."
  value       = local.services
}

output "firewall_rules" {
  description = "Ingress and egress rules, already scoped to public or private sources."
  value       = local.firewall_rules
}
