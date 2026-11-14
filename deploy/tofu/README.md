# OpenTofu skeleton

This directory plans an ARNE deployment without creating anything. The modules
compute an inventory — addresses, hosts, and firewall intent — and a provider
layer maps that inventory to real resources. Sizing, exposure, and naming stay
reviewable before a cloud is chosen, and the plan is testable offline.

No providers are required, so `init`, `validate`, and `test` work with no
credentials and no network.

## Layout

| Path | Purpose |
| --- | --- |
| `main.tf` | Root module composing the network and node modules |
| `variables.tf` | Inputs: environment, sizing, ports, exposure, optional services |
| `outputs.tf` | `inventory` and `firewall_rules` for the provider layer |
| `modules/network` | Address plan: gateway, validator addresses, service address |
| `modules/node` | Host inventory and firewall rules |
| `main.tftest.hcl` | Plan tests: private by default, unique addresses, optional services |

## Commands

```sh
tofu init -backend=false
tofu fmt -recursive -check
tofu validate
tofu test
tofu plan
```

`tofu test` needs no provider and asserts that:

- the API is not published unless `expose_api = true`
- SSH, Postgres, Valkey, RPC, and metrics never accept `0.0.0.0/0`
- node addresses are unique and scale with `node_count`
- Postgres and Valkey disappear when their flags are off
- firewall rule names are unique

## Defaults

| Input | Default | Notes |
| --- | --- | --- |
| `environment` | `devnet` | `devnet`, `testnet`, or `mainnet` |
| `node_count` | `3` | Validator hosts, addressed from `.10` |
| `network_cidr` | `10.20.0.0/16` | Private network |
| `subnet_cidr` | `10.20.1.0/24` | Validators and services |
| `ssh_source_cidrs` | `10.0.0.0/8` | Never open this to the internet |
| `expose_api` | `false` | Public REST/JSON-RPC |
| `with_indexer` | `true` | Postgres read model on the service address |
| `with_valkey` | `true` | Shared idempotency cache on the service address |
| `data_volume_gb` | `100` | Per-node ledger volume |

`p2p_port` (26656) is the only rule open to the internet by default.

## Outputs

`inventory` carries the environment, network block, `nodes`, and `services`:

```json
{
  "environment": "devnet",
  "network": { "cidr": "10.20.0.0/16", "subnet": "10.20.1.0/24", "gateway": "10.20.1.1" },
  "nodes": [
    { "name": "arne-devnet-1", "role": "validator", "ip": "10.20.1.10",
      "region": "local", "size": "small", "image": "debian-13",
      "data_gb": 100, "p2p_port": 26656, "api_port": 8080, "rpc_port": 26657 }
  ],
  "services": [
    { "name": "arne-devnet-postgres", "role": "indexer", "ip": "10.20.1.5", "port": 5432 },
    { "name": "arne-devnet-valkey", "role": "idempotency", "ip": "10.20.1.5", "port": 6379 }
  ]
}
```

`firewall_rules` is a list of `{name, protocol, port, source_cidrs, description}`
objects. The `egress` rule has `port = null`, meaning all ports.

## Adding a provider layer

Keep this module as the plan and add a sibling root that consumes it:

```hcl
module "arne" {
  source      = "../../deploy/tofu"
  environment = "mainnet"
  node_count  = 5
  expose_api  = true
}

# Illustrative: any provider works because the inventory is plain data.
resource "hcloud_server" "node" {
  for_each = { for n in module.arne.inventory.nodes : n.name => n }

  name       = each.key
  server_type = each.value.size
  image      = each.value.image
  location   = each.value.region
}
```

Map `firewall_rules` to security groups or a cloud firewall. Keep secrets out
of this tree: pass database and cache credentials from a secret manager, never
from `.tfvars` committed to the repository.

## Deliberately absent

No provider, state backend, DNS, TLS, cloud-init, or secret storage. Those
belong to the provider layer, which also has to choose an image pipeline and a
backup target. `tofu apply` here only records output values in local state, so
do not run it in production.

## Verification

```sh
cd deploy/tofu
tofu init -backend=false
tofu validate
tofu test
```

Expected: `3 passed, 0 failed`.
