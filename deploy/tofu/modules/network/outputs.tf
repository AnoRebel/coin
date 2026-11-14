output "gateway" {
  description = "Subnet gateway address."
  value       = local.gateway
}

output "node_ips" {
  description = "One private address per validator host."
  value       = local.node_ips
}

output "service_ip" {
  description = "Private address reserved for optional services (Postgres, Valkey)."
  value       = local.service_ip
}
