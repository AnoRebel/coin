# The plan must stay private by default, scale with inputs, and never publish
# a private port. These checks need no provider: the modules only compute data.

run "defaults" {
  command = plan

  assert {
    condition     = length(output.inventory.nodes) == 3
    error_message = "expected three validator hosts"
  }

  assert {
    condition     = length(distinct([for n in output.inventory.nodes : n.ip])) == length(output.inventory.nodes)
    error_message = "node addresses must be unique"
  }

  assert {
    condition     = length([for s in output.inventory.services : s if s.role == "indexer"]) == 1
    error_message = "indexer service missing"
  }

  assert {
    condition     = length([for s in output.inventory.services : s if s.role == "idempotency"]) == 1
    error_message = "valkey service missing"
  }

  assert {
    condition     = !contains([for r in output.firewall_rules : r.name], "api")
    error_message = "API must not be public by default"
  }

  assert {
    condition     = alltrue([for r in output.firewall_rules : !contains(r.source_cidrs, "0.0.0.0/0") if contains(["ssh", "postgres", "valkey", "rpc", "metrics"], r.name)])
    error_message = "SSH, database, cache, RPC, and metrics must not be internet-facing"
  }

  assert {
    condition     = length(distinct([for r in output.firewall_rules : r.name])) == length(output.firewall_rules)
    error_message = "firewall rule names must be unique"
  }
}

run "public_api" {
  command = plan

  variables {
    expose_api = true
  }

  assert {
    condition     = contains([for r in output.firewall_rules : r.name], "api")
    error_message = "expose_api must add the API rule"
  }
}

run "minimal" {
  command = plan

  variables {
    node_count   = 1
    with_indexer = false
    with_valkey  = false
  }

  assert {
    condition     = length(output.inventory.nodes) == 1
    error_message = "node_count must control the inventory"
  }

  assert {
    condition     = length(output.inventory.services) == 0
    error_message = "optional services must be absent when disabled"
  }
}
