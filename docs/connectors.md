# Connectors and compliance

The ISO 20022, ILPv4/Open Payments, EVM bridge, reconciliation, and compliance
adapters are **libraries**. `internal/connector/settle` is the one pipeline that
wires an adapter to the ledger: it turns a `pacs.008` message into a signed
transfer from the connector's own account, bounded by that connector's exposure
limits. Everything else still expects an embedding service to carry state.

| Package | Purpose | Not implemented |
| --- | --- | --- |
| `internal/connector/iso20022` | build and parse `pain.001`, `pacs.008`, `camt.053` | message transport, bank connectivity |
| `internal/connector/settle` | settle a `pacs.008` into a signed ledger transfer | inbound message transport beyond a polled directory |
| `internal/connector/ilp` | addresses, prepare/fulfill, quotes, grants, escrow, STREAM | a connector daemon and routing |
| `internal/connector/evm` | bridge message guard, finality, limits, pause, replay | an EVM client or relayer |
| `internal/connector/reconcile` | match operations to external confirmations | durable storage |
| `internal/connector/limits` | rolling exposure limits with governed changes; state file for restarts | durable change history |
| `internal/compliance/*` | policy, sanctions, monitoring, travel rule, VC/KYB | provider credentials and a runtime hook |

Python parity lives in `python/arne/iso20022.py`, `settle.py`, `ilp.py`,
`evm_bridge.py`, `connector*.py`, `policy.py`, `monitoring.py`, and `audit.py`. Shared fixtures
are under `spec/vectors/`, and both implementations must reproduce them.

Every JSON sample on this page is executed by `go test ./tests`, so a payload
that no longer parses fails the build.

## ISO 20022

`pacs.008` (customer credit transfer), `pain.001` (payment initiation), and
`camt.053` (bank statement) use pinned schema versions:

| Message | Namespace |
| --- | --- |
| `pacs.008.001.13` | `urn:iso:std:iso:20022:tech:xsd:pacs.008.001.13` |
| `pain.001.001.12` | `urn:iso:std:iso:20022:tech:xsd:pain.001.001.12` |
| `camt.053.001.13` | `urn:iso:std:iso:20022:tech:xsd:camt.053.001.13` |

The mapping is strict because a silent coercion in a payment message is a bug.
It checks text limits in characters, ISO 4217 currency shape, 8- or 11-character
BICs, 5–34 alphanumeric account identifiers, positive decimal amounts with at
most five fraction digits, and RFC 3339 timestamps. Amounts stay decimal
strings; no float is involved.

A transfer maps to both `pacs.008` and `pain.001`:

<!-- arne-sample=iso-transfer -->
```json
{
  "message_id": "ARNE-MSG-0001",
  "end_to_end_id": "ARNE-E2E-0001",
  "created_at": "2026-11-03T10:00:00Z",
  "amount": {"currency": "TZS", "value": "1500.50"},
  "debtor": {
    "name": "Amina Hassan",
    "account": "DE89370400440532013000",
    "agent": "DEUTDEFF",
    "country": "TZ"
  },
  "creditor": {
    "name": "John Mwangi",
    "account": "DE89370400440532013001",
    "agent": "DEUTDEFF500",
    "country": "KE"
  },
  "remittance": "invoice 42"
}
```

Go:

```go
transfer := iso20022.Transfer{ /* fields above */ }
raw, err := iso20022.BuildPacs008(transfer)   // or BuildPain001
parsed, err := iso20022.ParsePacs008(raw)    // or ParsePain001
```

`ParsePacs008` and `ParsePain001` reject a document whose root element or
namespace is a different message type (`ErrMessageType`) rather than guessing.
`CountTransactions` reports the number of credit transfers without a full
parse, for routing decisions.

A statement maps to `camt.053`. Balances use `OPBD`, `CLBD`, or `ITBD`; entries
use `CRDT`/`DBIT`, `BOOK`/`PDNG`, and a `YYYY-MM-DD` booking date. Every amount
must use the account currency, and an entry cannot name both a debtor and a
creditor.

<!-- arne-sample=iso-statement -->
```json
{
  "message_id": "ARNE-STMT-0001",
  "created_at": "2026-11-03T10:00:00Z",
  "account": "DE89370400440532013000",
  "currency": "TZS",
  "balances": [
    {"type": "OPBD", "amount": {"currency": "TZS", "value": "10000.00"}, "direction": "CRDT"}
  ],
  "entries": [
    {
      "amount": {"currency": "TZS", "value": "1500.50"},
      "direction": "CRDT",
      "status": "BOOK",
      "booking_date": "2026-11-03",
      "end_to_end_id": "ARNE-E2E-0001",
      "debtor_name": "Amina Hassan"
    }
  ]
}
```

Keep `message_id` and `end_to_end_id` stable across retries: they are the join
keys when a bank confirms or replays a message. A 35-character cap applies to
both.

## Settlement

`internal/connector/settle` is the wiring the ISO 20022 package deliberately
leaves out. One call parses a `pacs.008`, maps its currency to a registered
asset, converts the decimal amount to base units, resolves the creditor's ISO
account to a ledger address, reserves the amount against the connector's
exposure limits, signs a `transfer` from the connector's own account, and
submits it. If signing or submitting fails, the reservation is released.

The connector holds a pre-funded settlement account and its own key, never a
customer's. A compromised connector can therefore only move its float, and
every payment it makes is capped by the limits it was started with.

The configuration file is not secret and can live next to the connector code:

<!-- arne-sample=settle-config -->
```json
{
  "assets": {
    "version": 1,
    "mappings": [
      {
        "external": {"rail": "fiat", "scheme": "iso4217", "code": "TZS"},
        "canonical": "tzs:devnet",
        "decimals": 2,
        "since": 1700000000
      }
    ]
  },
  "limits": [
    {
      "asset": "tzs:devnet",
      "max_exposure": 100000000,
      "max_counterparty_exposure": 10000000,
      "max_transfer": 10000000,
      "rate_count": 60,
      "rate_window": 60
    }
  ],
  "accounts": {"DE89370400440532013001": "arce-devnet1q8t23v9987ns9qmtrxqxs4cqqsqjll0pz5n0e0dx"}
}
```

Run one message through it:

```sh
export ARNE_API=http://127.0.0.1:8080
./bin/arned connector settle --file pacs008.xml --config connector.json \
  --mnemonic "$CONNECTOR_MNEMONIC" --network arne:devnet --max-fee 10000 --wait
```

The command prints the ledger hash, the mapped asset, the base-unit amount, the
creditor address, and the reservation ID. Amounts with more precision than the
asset's `decimals` are refused rather than rounded, because rounding silently
changes a payment; trailing zeros are fine.

### Running as a service

`connector run` settles every `*.xml` file that appears in an inbox directory,
which matches how most banks deliver `pacs.008` files (SFTP or a shared drop).
A paid file moves to `done/` and a refused one to `failed/`. A payment whose
outcome is not known yet stays in the inbox, and the connector waits for it
before it pays anything else. Files also stay in the inbox while the node cannot be
reached or the connector cannot write to its disk. If a file cannot be moved, the connector stops.

### Never paying twice

Before a payment is submitted, the connector writes it to a journal directory:
`<config>.payments`, for both `connector run` and `connector settle` (`--journal`
overrides it). If `connector run` finds a journal of version 0.3.0 or earlier next to
its state file, `<inbox>/limits.payments`, it keeps using that one. If both exist, it
stops and asks you to choose or join them (see below). The entry holds the signed
transaction and is keyed by the network, the debtor's bank, `MsgId`, and `EndToEndId`.

- The same message settled again returns the first payment, marked
  `"duplicate": true`, and sends nothing.
- Different content under the same IDs is refused.
- After a crash, a timeout, or a lost reply, the connector looks up the receipt
  and, if there is none, sends the same signed transaction again. The ledger
  accepts a nonce once, so it cannot pay twice.
- A signed payment is valid for 10 minutes. It is given up only when a node answers
  that the ledger has no record of the transfer and that its latest block is past the
  expiry. Both facts come in one answer, so a load balancer in front of several nodes
  is safe. Its exposure is then released. A node of version 0.3.0 or earlier does not
  give its block time, so the payment stays open until you connect to a newer one.
  Do not keep a journal for a network that was reset under the same network ID: its
  old payments would look as if they were never made.
- If the node refuses a payment, for example with `INSUFFICIENT_FUNDS`, or anything else
  goes wrong, the payment stays open until it expires. That is because a proxy can send a
  request twice, and a node that is behind can refuse what another one accepted.
- Meanwhile the payment and the files behind it wait, and the error is printed on every
  pass. A payment that was refused and then expired goes to `failed/`; fix the cause,
  move the file back to the inbox, and it is paid afresh. If the error is `EXPIRED`,
  check the clock of the connector's computer; if it is `UNAUTHORIZED`, check the API
  key.
- If sending a payment gets no answer at all, the message is signed again after the
  expiry. If the third payment gets no answer either, its file goes to `failed/` once
  that payment has expired, so one message cannot hold up the queue for good.
- A failed receipt closes a payment if a fee was charged. A failure without a fee
  may not have used the nonce, so the payment stays open until it has expired.
- A payment that is still open counts toward the exposure limits, also after a
  crash or when another connector that shares the journal opened it.
- One process at a time can use a journal; another one is told it is in use.
- An unreadable journal file stops all payments until you have looked at it.

`connector run` and `connector settle` share a journal when they use the same
`--config` file, so a message sent through both is paid once. With different files,
or if `run` kept the journal of an earlier version, give both the same `--journal`:
separate journals pay such a message twice. A message counts as the same on one
network whichever account signs it, so changing the signing account is safe.

To join two journals:

1. Start the connector on each with `--journal` until neither holds a file that ends in
   `.open.json`, `.hold`, or `.release`. Do not join them before that: an unfinished
   payment could be made twice.
2. Stop every connector and back up both directories.
3. Move the `.json` files of one into the other with `mv -n`, which overwrites nothing.
   A file that stays behind belongs to a message that both had paid; look into it.
4. Remove the old directory, so that `connector run` finds only one.

In a container, put the journal on a volume that outlives it. The Compose file and the
Helm chart keep it with the inbox.

If a payment stays open, the error names its transaction and its
`<key>.open.json` file. Look the transaction up first with
`GET /v1/transactions/<hash>` or `arned history`. Delete
the file only when you know the payment did not and will not happen.

If `connector settle` closes a payment
that `connector run` started, it leaves a small `.hold` or `.release` file in the
journal, and `run` corrects its saved exposure from it before its next payment.
Leave those files alone. If you release a reservation yourself with `connector
release`, do it after `run` has made its next pass, or a `.hold` file adds it back.
Only one `connector run` can use a journal, because two would take each other's notes.
A second one stops with an error, so give each its own `--config` or `--journal`.

Put one document in each file. A file with a second document, or with text
outside the document, is refused. So is a processing instruction other than the XML
declaration, a name that is not ASCII, and a prefix that is not declared. If there are
several remittance lines (`Ustrd`), only the first is read.

Validators reject a block that includes an executed transaction again. If more
than two thirds of the voting power is dishonest, such a repeat can still appear
in account history, live events, and webhooks as a failure without a fee. The
receipt for the transaction hash keeps the real outcome.

Keep the journal with the connector's state and back it up: deleting it removes
this protection. Use one signing account per connector, and do not send other
transactions from that account.

```sh
export ARNE_API=http://127.0.0.1:8080
./bin/arned connector run --inbox /srv/connector/inbox \
  --config connector.json --mnemonic "$CONNECTOR_MNEMONIC" \
  --network arne:devnet --max-fee 10000 --metrics-listen 127.0.0.1:9464
```

Queue a message with `enqueue` rather than copying it in. It checks that the
file is a valid `pacs.008`, writes it under a hidden name and renames it into
place, so the connector never reads half a file, and it names the file by its
content hash, so the same message queued twice is refused rather than paid
twice:

```sh
arned connector enqueue --inbox /srv/connector/inbox --file pacs008.xml
```

When another system drops files (an SFTP upload, for example), have it write
under a name that does not end in `.xml` and rename the file when the upload
completes; the connector only picks up `*.xml`.

Each settled file is logged with its end-to-end ID, amount, recipient,
transaction hash, and reservation ID; failures go to standard error.

The process serves its own Prometheus endpoint, because the connector holds its
own state and is not part of the node:

| Metric | Meaning |
| --- | --- |
| `arne_connector_settlements_total{result="settled"\|"duplicate"\|"pending"\|"failed"}` | Attempts, by outcome |
| `arne_connector_settlement_duration_seconds` | Time from reading a file to a confirmed payment |
| `arne_connector_exposure_base_units{asset}` | Exposure held by settled payments, in base units |

A payment is only "settled" in the metric once the ledger executed the
transaction. Reservations are not released after a successful submit; that is
what bounds the connector's cumulative exposure.

Reservations and rate windows are saved to `<inbox>/limits.json` (`--state`
overrides it) before each transaction is signed, so a restart keeps exposure. If
the file cannot be written, the payment is refused. A lock file next to it stops
a second connector from using the same state, and a corrupt file stops the
connector instead of resetting its exposure.

Release a reservation once the external leg reconciles, so its exposure can be
reused. With the connector running, the request is queued and applied on its
next pass; with it stopped, the file is edited directly:

```sh
arned connector release --state /srv/connector/inbox/limits.json \
  --id e1d9b51aea223475ffac7423beb9c977
```

The reservation ID is in each settlement result and in `limits.json`.

The mnemonic can also come from `ARNE_MNEMONIC`, so a container injects it from
a secret instead of its command line:

```sh
export ARNE_API=http://127.0.0.1:8080
export ARNE_MNEMONIC='...'
arned connector run --inbox /srv/connector/inbox --config connector.json
```

### Docker Compose and Helm

`deploy/docker-compose.yml` runs the connector under the `connector` profile
next to the node. Point the inbox at a host directory and give it a funded
devnet mnemonic:

```sh
chown -R 65532 deploy/connector/inbox   # the container runs as nonroot
CONNECTOR_MNEMONIC='...' docker compose -f deploy/docker-compose.yml \
  --profile connector up --build
```

`deploy/connector/config.json` is mounted read-only at `/config/connector.json`.
It maps TZS onto the devnet's native asset, so
`spec/vectors/iso20022/pacs008.xml` settles from the devnet faucet (account
index 1, 10,000 ARCE).
Replace the mapping and the account table for a real deployment. Queue a payment from the host:

```sh
docker compose -f deploy/docker-compose.yml exec -T connector \
  arned connector enqueue --inbox /inbox < spec/vectors/iso20022/pacs008.xml
```

It moves to `done/` once the ledger has executed the payment, or to `failed/`
if it was refused.

For Kubernetes, `deploy/helm/arne` deploys the node and, with
`connector.enabled=true`, one connector replica, its config, and an inbox
volume. The mnemonic comes from a Secret, so it never lands in the chart.
Queue payments with `kubectl exec -i deploy/arne-arne-connector -- arned
connector enqueue --inbox /inbox < pacs008.xml`; the image has no shell or
`tar`, so `kubectl cp` does not work. See `deploy/helm/arne/README.md` for TLS,
the Ingress, network policies, and the disruption budget.

```sh
kubectl create secret generic arne-connector --from-literal=mnemonic='...'
helm install arne deploy/helm/arne \
  --set connector.enabled=true \
  --set connector.existingSecret=arne-connector
```

Run one connector replica. It owns the inbox and its state file; a second
replica on the same volume fails to take the lock and exits. Release a
reconciled reservation from inside the running pod or container:

```sh
kubectl exec deploy/arne-arne-connector -- \
  arned connector release --state /inbox/limits.json --id <reservation>
docker compose -f deploy/docker-compose.yml exec connector \
  arned connector release --state /inbox/limits.json --id <reservation>
```

Go:

```go
cfg, err := settle.LoadConfig(rawConfig)         // rejects unknown fields
pipeline, err := cfg.Pipeline(wallet, client)   // wallet holds the connector key
result, err := pipeline.Settle(ctx, pacs008XML) // parses, limits, signs, submits
```

The pipeline holds no files itself. Set `pipeline.Save` to store the book after
each reservation, as `connector run` does; a save failure refuses the payment.
`Book.MarshalState`/`LoadState` (Python `marshal_state`/`load_state`) read and
write the same JSON. Reconcile both legs as described below.

## ILPv4 and Open Payments

Addresses are at most 1023 bytes, at least two dot-separated segments, each
1–64 characters of `[A-Za-z0-9_~-]`; a single trailing dot is the address-prefix
form. Times are unix seconds in the model and ISO 8601 on the wire, so adapters
convert at the boundary and expiry comparisons stay exact.

A prepare carries a 32-byte SHA-256 execution condition; the receiver fulfills
it by revealing the preimage. Hex is shown here for readability; the Go and
Python models carry bytes.

<!-- arne-sample=ilp-prepare -->
```json
{
  "prepare": {
    "amount": 1500,
    "expires_at": 200,
    "condition": "630dcd2966c4336691125448bbb25b4ff412a49c732db2c8abc1b8581bd710dd",
    "destination": "g.arne.testnet.amina"
  },
  "fulfillment": "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
  "now": 100
}
```

Go:

```go
prepare := ilp.Prepare{Amount: 1500, ExpiresAt: 200, Condition: condition,
    Destination: "g.arne.testnet.amina"}
if err := prepare.Validate(now); err != nil { /* expired or malformed */ }
fulfillment, err := prepare.Fulfill(now, preimage)
```

`Fulfill` fails after expiry or when the preimage does not hash to the
condition (`ErrCondition`). `NewReject` validates the three-character
`F`/`T`/`R` code and the 512-character message. `Quote` requires positive
amounts, an optional zero fee, and a future expiry; `Grant` requires a token,
unique access types (`incoming-payment`, `quote`, `outgoing-payment`), known
actions, and a future expiry, and `Check` enforces the action. `NewEscrow`
builds an HTLC that can only be claimed with the fulfillment before expiry or
refunded after it. `NewStream` totals receipts and rejects a replay.

## EVM bridging

The bridge guard is stateful and not safe for concurrent use: serialize
submissions, because replay and rate-limit decisions depend on earlier ones. It
expects an observed chain event; it has no client and signs nothing.

<!-- arne-sample=evm-submission -->
```json
{
  "config": {
    "chain_id": 1,
    "finality": 12,
    "limits": [{"asset": "arce:testnet/arce", "max": 2000, "window": 60}]
  },
  "message": {
    "id": "ac69a86fd83506132a6f884b2619e71a",
    "direction": "inbound",
    "chain_id": 1,
    "block_number": 1000,
    "tx_hash": "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "log_index": 0,
    "asset": "arce:testnet/arce",
    "amount": 1500,
    "sender": "0x1111111111111111111111111111111111111111",
    "recipient": "amina",
    "confirmations": 12
  },
  "now": 100
}
```

The ID is not free-form: the guard recomputes it from
`chain_id`, `tx_hash`, and `log_index` and rejects a mismatch. It also enforces
the configured chain, a 0x-prefixed 64-character lowercase hash, at least
`finality` confirmations, a positive amount, and a rolling per-asset limit.
An asset with no configured limit is refused with `ErrUnlisted`
(`no configured limit` in Python), distinct from an exceeded limit; the refusal
records no replay state and charges no limit. An empty limit list is valid and
refuses every asset. There is no unlimited setting: to allow a very high
ceiling, configure it explicitly (for example `18446744073709551615`) so it
shows up in review.
`Pause(reason)` refuses every later submission without losing state;
`Resume` clears it. `ErrReplay` means the same log was submitted twice, not
that the transfer failed.

Do not credit a recipient on one observation. Wait for finality, submit once
under a durable idempotency key, and reconcile the ARNE leg as described below.

## Reconciliation

Matching is explicit. An operation has a retry identity (`key`) and a
cross-rail identity (`correlation`); a replayed key returns the first operation
unchanged. The first confirmation for a correlation settles it exactly once,
an identical repeat is ignored, and a differing amount, asset, or reference
turns it into a conflict for a human. `Reconcile` ages pending operations past
their timeout according to policy and reports missing confirmations.

<!-- arne-sample=reconcile-pair -->
```json
{
  "operation": {
    "key": "op-1",
    "correlation": "corr-1",
    "asset": "arce:testnet/arce",
    "amount": 1500,
    "created_at": 100,
    "timeout": 200
  },
  "confirmation": {
    "correlation": "corr-1",
    "asset": "arce:testnet/arce",
    "amount": 1500,
    "reference": "ext-9",
    "at": 110
  },
  "now": 110
}
```

Go:

```go
ledger := reconcile.New(reconcile.Policy{})
state, outcome := ledger.Submit(op)        // Accepted, Duplicate, Invalid
state, outcome = ledger.Confirm(c, now)    // Settled, Conflict, Unknown
report := ledger.Reconcile(now)            // matched, exceptions, totals
```

Treat `Conflict` and `Unknown` as manual work, not retries. The report's
per-asset totals are the numbers to reconcile against the external statement.

## Compliance providers

Policies are versioned by activation height. The version with the highest
activation height at or below the block height wins; ties go to the higher
version number. **Before the first activation the decision is deny**
(`no-active-policy`); there is no implicit allow. Rules are ordered by
descending priority, then by ID, and a rule's empty match list matches anything.
Amounts are base units and `max_amount: 0` is unbounded.

<!-- arne-sample=policy-evaluation -->
```json
{
  "policy": {
    "network": "arne:devnet",
    "versions": [
      {
        "version": 1,
        "activation_height": 0,
        "default": {"decision": "allow", "reason": "no restrictions", "requirements": []},
        "rules": [
          {
            "id": "high-value-hold",
            "priority": 100,
            "decision": "hold",
            "reason": "travel rule review",
            "requirements": ["travel_rule"],
            "match": {
              "assets": [],
              "originator_jurisdictions": [],
              "beneficiary_jurisdictions": [],
              "transfer_types": [],
              "min_amount": 1000000000,
              "max_amount": 0
            }
          }
        ]
      }
    ]
  },
  "height": 0,
  "context": {
    "asset": "arce:devnet",
    "amount": 1000000000,
    "originator_jurisdiction": "SE",
    "beneficiary_jurisdiction": "SE",
    "transfer_type": "transfer"
  },
  "expected": {"decision": "hold", "rule_id": "high-value-hold"}
}
```

Go:

```go
set, err := policy.Parse(raw)         // unknown fields are rejected
outcome := set.Evaluate(height, ctx)  // decision, rule, version, requirements
```

Sanctions screening fails closed. A provider error, an unknown result, or a
missing provider yields `deny`; a potential match yields `hold` with
`RequiresReview`; only a clear result allows. `ListProvider` screens against a
versioned local list, and any other service implements the same `Provider`
interface (`Name`, `Screen`). Record the provider name, list version, matches,
and reason with the decision.

The other packages follow the same pattern: `monitoring` evaluates
threshold/velocity rules and freezes only rule IDs named in the freeze policy;
`travelrule` carries originator and beneficiary data; `vc` verifies
verifiable-credential presentations for issuer, subject, and expiry;
`profile` implements the `fatf`, `mica`, and `iso20022` compliance profiles.
See [security](security.md) for the threat model and what each control does
not cover.

## Wiring checklist

If you embed these adapters in a settlement service:

- Persist operations, confirmations, bridge windows, and sanctions decisions
  before acting on them; every guard here is in memory.
- Serialize bridge submissions and reconciliation per asset, and use a durable
  idempotency key for both the EVM and ARNE legs.
- Match on stable identifiers (`message_id`, `end_to_end_id`, bridge message
  ID, correlation), never on amount alone.
- Treat `hold`, `deny`, `conflict`, and provider-unavailable as manual review.
- Reconcile the external statement against the report totals, not the sum of
  operations you remember sending.
- Do not describe a transfer as settled until the ARNE receipt is successful
  and the external leg is confirmed; the reverse also holds.
