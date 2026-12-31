# Helm chart

A single-writer node Deployment plus an optional ISO 20022 settlement
connector. The chart creates the node, its data volume, a Service, a network
policy, and optionally an Ingress, a pod disruption budget, and node TLS. With
`connector.enabled=true` it adds the connector, its config, inbox volume, and
metrics Service. It does not install Postgres, Valkey, or an ingress
controller.

Tested with Helm 4.3 against Kubernetes 1.35 (k3s): install, rolling restart,
settlement through the connector, network policy enforcement, a drain blocked
by the PDB, and node TLS with a private CA.

```sh
helm install arne deploy/helm/arne
```

For a real network, run `start` and mount a genesis file into the pod:

```sh
helm install arne deploy/helm/arne \
  --set 'node.command={start}' \
  --set 'node.args={--home,/data,--listen,0.0.0.0:8080}'
```

The node is one writer with a `Recreate` strategy, so a restart takes the API
down for a few seconds. Finality that survives a restart needs several
validators, which this chart does not yet lay out.

## Public HTTPS

Terminate TLS at your ingress controller and keep in-cluster traffic on HTTP:

```sh
helm upgrade --install arne deploy/helm/arne \
  --set ingress.enabled=true \
  --set ingress.className=nginx \
  --set ingress.host=coin.example.net \
  --set ingress.tlsSecretName=coin-example-net-tls \
  --set-json 'networkPolicy.apiFrom=[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress-nginx"}}}]'
```

The network policy admits only pods in the release's namespace, so the ingress
controller's namespace must be in `networkPolicy.apiFrom`; the install notes
warn when it is missing. Event streams send `X-Accel-Buffering: no`, so nginx
does not hold back live updates.

To terminate TLS in the node instead, give it a `kubernetes.io/tls` Secret.
The probes then connect over TCP, because the certificate names the Service,
not `127.0.0.1`. The connector switches to `https://` and must trust the
certificate; for a private CA, give it the CA in `connector.caSecret`:

```sh
kubectl create secret tls arne-tls --cert=tls.crt --key=tls.key
kubectl create secret generic arne-node-ca --from-file=ca.crt=ca.crt
helm upgrade --install arne deploy/helm/arne \
  --set node.tls.secretName=arne-tls \
  --set connector.caSecret=arne-node-ca
```

Cover `<release>-arne.<namespace>.svc` in the certificate: the connector calls the
node by that name, and a node without credentials refuses shorter Service names. With node TLS on, run `arned` commands from the connector
pod, not the node pod, whose own CLI speaks plain HTTP. `node.tls.clientCASecret`
adds a client CA: verified client certificates get admin.

## Disruption budget

`node.podDisruptionBudget.enabled=true` blocks voluntary eviction of the node:
a `kubectl drain` waits instead of stopping your only writer. Scale the node
down yourself before maintenance. Leave it off for devnets.

## Connector

The connector pays from one account and owns its inbox volume, so run exactly
one replica; a second one cannot take the state lock and exits. Provide the
account mnemonic from a Secret:

```sh
kubectl create secret generic arne-connector --from-literal=mnemonic='...'
helm upgrade --install arne deploy/helm/arne \
  --set connector.enabled=true \
  --set connector.existingSecret=arne-connector
```

Queue a `pacs.008` message with `enqueue`, which checks the message, writes it
atomically so the connector never reads half a file, and refuses one it has
already queued, settled, or failed:

```sh
kubectl exec -i deploy/arne-arne-connector -- \
  arned connector enqueue --inbox /inbox < pacs008.xml
```

The image has no shell or `tar`, so `kubectl cp` does not work. Each settled
file is logged with its end-to-end ID, amount, recipient, transaction hash, and
reservation ID. After reconciling the external leg, release the reservation:

```sh
kubectl exec deploy/arne-arne-connector -- \
  arned connector release --state /inbox/limits.json --id <reservation>
```

Reservations live in `limits.json` on the inbox volume, so a pod restart keeps
exposure. The default `connector.config` maps TZS onto the devnet's native
asset, so the `spec/vectors/iso20022/pacs008.xml` sample settles from the
devnet faucet (`connector.index: 1`). Replace `connector.config` with the real
ISO currency to ledger asset table for a deployment; see
[`docs/connectors.md`](../../../docs/connectors.md) for the fields.

Put your Prometheus scrape annotations in `connector.service.annotations`, and
your Prometheus namespace in `networkPolicy.metricsFrom`.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `image.repository` | `ghcr.io/anorebel/coin` | Node image |
| `image.tag` | chart app version | Image tag |
| `node.command` | `["devnet"]` | `arned` subcommand |
| `node.args` | listen and data dir | Flags for the subcommand |
| `node.persistence.enabled` | `true` | Use a PVC instead of `emptyDir` |
| `node.persistence.size` | `10Gi` | Data volume size |
| `node.resources` | 500m/1Gi requests, 2/4Gi limits | Node CPU and memory |
| `node.tls.secretName` | empty | `kubernetes.io/tls` Secret; the node serves HTTPS |
| `node.tls.clientCASecret` | empty | Secret with `ca.crt`; verified clients get admin |
| `node.podDisruptionBudget.enabled` | `false` | Block voluntary eviction of the node |
| `ingress.enabled` | `false` | Create an Ingress for the node |
| `ingress.host` | empty | Public host name (required with the Ingress) |
| `ingress.className` | empty | Ingress class |
| `ingress.tlsSecretName` | empty | TLS Secret for the host |
| `ingress.annotations` | `{}` | Ingress annotations, e.g. for cert-manager |
| `networkPolicy.enabled` | `true` | Admit only this namespace plus the peers below |
| `networkPolicy.apiFrom` | `[]` | Extra NetworkPolicyPeers allowed to the API |
| `networkPolicy.metricsFrom` | `[]` | Extra peers allowed to connector metrics |
| `connector.enabled` | `false` | Deploy the connector |
| `connector.existingSecret` | empty | Secret with a `mnemonic` key |
| `connector.mnemonic` | empty | Inline mnemonic when no Secret is set |
| `connector.index` | `1` | Account index; the devnet faucet is `1` |
| `connector.apiURL` | in-cluster Service | Node URL; https when node TLS is on |
| `connector.caSecret` | empty | Secret with `ca.crt` for a private node CA |
| `connector.config` | TZS demo mapping | Settlement config, mounted as JSON |
| `connector.inbox.size` | `5Gi` | Inbox volume size |
| `connector.resources` | 50m/64Mi requests, 500m/256Mi limits | Connector CPU and memory |
| `connector.service.annotations` | `{}` | Scrape annotations for metrics |
