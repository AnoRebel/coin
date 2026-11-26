# Helm chart

A single-writer node Deployment plus an optional ISO 20022 settlement
connector. The chart creates the node, its data volume, a Service, and, with
`connector.enabled=true`, the connector's config, inbox volume, and metrics
Service. It does not install Postgres, Valkey, or an ingress.

```sh
helm install arne deploy/helm/arne \
  --set node.command[0]=devnet
```

For a real network, run `start` and mount a genesis file into the pod:

```sh
helm install arne deploy/helm/arne \
  --set 'node.command={start}' \
  --set 'node.args={--home,/data,--listen,0.0.0.0:8080}'
```

## Connector

The connector pays from one account and owns its inbox volume, so run exactly
one replica; a second one cannot take the state lock and exits. Provide the account mnemonic from a Secret:

```sh
kubectl create secret generic arne-connector --from-literal=mnemonic='...'
helm upgrade --install arne deploy/helm/arne \
  --set connector.enabled=true \
  --set connector.existingSecret=arne-connector
```

Drop `pacs.008` XML files into the connector's inbox volume. Copy one in with:

```sh
kubectl cp pacs008.xml arne-arne-connector-<pod>:/inbox/
```

The default `connector.config` maps TZS onto the devnet's native asset, so the
`spec/vectors/iso20022/pacs008.xml` sample settles with a devnet mnemonic. Replace `connector.config` with the real
ISO currency to ledger asset table for a deployment. See
[`docs/connectors.md`](../../../docs/connectors.md) for the fields.

The metrics Service is annotated from `connector.service.annotations`; set your
Prometheus scrape annotations there. Reservations live in `limits.json` on the
inbox volume, so a pod restart keeps exposure. Files in the inbox are moved to
`done/` or `failed/` after one attempt. After reconciling a payment, release
its reservation; the running connector applies it on its next pass:

```sh
kubectl exec deploy/arne-arne-connector -- \
  arned connector release --state /inbox/limits.json --id <reservation>
```

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `image.repository` | `ghcr.io/anorebel/coin` | Node image |
| `image.tag` | chart app version | Image tag |
| `node.command` | `["devnet"]` | `arned` subcommand |
| `node.args` | listen and data dir | Flags for the subcommand |
| `node.persistence.enabled` | `true` | Use a PVC instead of `emptyDir` |
| `node.persistence.size` | `10Gi` | Data volume size |
| `connector.enabled` | `false` | Deploy the connector |
| `connector.existingSecret` | empty | Secret with a `mnemonic` key |
| `connector.mnemonic` | empty | Inline mnemonic when no Secret is set |
| `connector.index` | `1` | Account index; the devnet faucet is `1` |
| `connector.config` | USD demo mapping | Settlement config, mounted as JSON |
| `connector.inbox.size` | `5Gi` | Inbox volume size |
| `node.resources` | 500m/1Gi requests, 2/4Gi limits | Node CPU and memory |
| `connector.resources` | 50m/64Mi requests, 500m/256Mi limits | Connector CPU and memory |
| `connector.service.annotations` | `{}` | Scrape annotations for metrics |
