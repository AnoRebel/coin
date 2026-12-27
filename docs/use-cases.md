# Real-world use cases

ARNE is a currency-agnostic settlement network for small teams and connected
organizations. The scenarios below are practical patterns you can run on a
devnet today: each one maps a real workflow to the payments, records, privacy,
or control tools already in the node.

Nothing here is audited or suitable for real money yet. Use these flows for
pilots, integration work, and test networks; see the [launch
checklist](launch-checklist.md) for what must be complete before a network holds
real value.

## Pick a pattern

| Scenario | Typical user | Main building blocks |
| --- | --- | --- |
| Payroll and supplier payouts | Small business finance team | Workspace roles, transfers, encrypted memos, batches, webhooks |
| Online checkout and subscriptions | Merchant or API product | Payment intents, payment links/QR, subscriptions, signed webhooks |
| Marketplace escrow | Freelance platform or cooperative | Escrow accounts, timeout and arbiter rules |
| Cooperative treasury and governance | Member-owned organization | Staked voting, treasury budgets, proposals, workspace audit |
| Cross-border settlement | Bank-adjacent integrator or payment processor | ISO 20022 settlement, connector limits, reconciliation hooks |
| Private treasury proofs | Auditor, lender, or counterparty | Shielded pool, threshold proofs, public reserves |
| Team payment operations | Operations or support team | Team channels, SSE events, workspace roles and audit |

## Start a sandbox

Run one node locally and keep the addresses and mnemonics it prints:

```sh
arned devnet --ephemeral --allow-origin http://localhost:8080
```

In another shell, set the accounts the examples use:

```sh
export MNEMONIC="<devnet funder mnemonic>"
export PAYEE_MNEMONIC=$(arned wallet new --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["mnemonic"])')
export PAYEE=$(arned wallet address --mnemonic "$PAYEE_MNEMONIC")
export API=http://127.0.0.1:8080
arned faucet --address "$PAYEE" --wait
```

The [Try it](demo.md) page has the full sandbox setup, the browser wallet, and
the explorer. The Python node serves the same ledger and API with `uv run arne`.

## 1. Payroll and supplier payouts

**The situation.** A small company pays a handful of contractors and suppliers,
often in different assets. The finance lead needs a clean record of who was
paid, why, and who approved it, without exposing bank details in public memos.

**How it maps.**

- Give each person or service its own workspace key. Members submit payments,
  auditors read records in a granted asset and time window, and the owner
  manages roles.
- Send each payment with an encrypted memo for the purchase order or invoice
  reference. The amount and recipient remain public; the memo text does not.
- Submit the monthly run as one best-effort batch (up to 100 transfers) and
  reconcile each `batch_item` event against the payroll sheet.
- Listen for finalized transactions through SSE or signed webhooks and update
  the payroll system from receipt events, not by polling balances.

Create a workspace file and start the node with it:

```json
{
  "members": {"alice": "owner", "bob": "admin", "carol": "member", "dave": "auditor"},
  "principals": {"key-alice": "alice", "key-bob": "bob", "key-carol": "carol", "key-dave": "dave"}
}
```

```sh
arned devnet --ephemeral --workspace ./workspace.json
arned memo pub --mnemonic "$PAYEE_MNEMONIC"       # share this hex key with payers
arned pay --mnemonic "$MNEMONIC" --to "$PAYEE" \
  --asset arce:devnet --amount 12.5 \
  --memo "PO-2026-014" --memo-to <payee-memo-key> --wait
```

Grant an auditor read access to a particular asset and period:

```sh
curl -X POST -H "Authorization: Bearer key-alice" \
  -d '{"auditor":"dave","assets":["arce:devnet"],"from":1790000000,"until":1798000000,"purpose":"Q1 review"}' \
  "$API/v1/audit/grants"
```

The [batch payments](user-guide.md#10-batch-payments) section shows the two
batch modes and the event shape. Workspace API keys protect only the routes
described in the [workspace roles](integration-guide.md#9-workspace-roles)
section; keep the owner key out of integrations.

## 2. Online checkout and subscriptions

**The situation.** A merchant or API product wants a customer to pay a fixed
amount from any compatible wallet, then reconcile the result in its backend.
Recurring plans need a bounded authorization the payer can cancel.

**How it maps.**

- The payee creates a signed payment intent. The customer receives a canonical
  link or QR code that fixes the recipient, asset, amount, and reference.
- The customer pays by intent ID or payment link; the ledger rejects a second
  payment for the same intent and records the transaction hash.
- The merchant watches finalized transactions with signed webhooks or
  `/v1/events`, deduplicates deliveries, and updates the order by the intent's
  recorded status.
- For recurring plans, the payer signs a subscription with a per-period limit
  and a total cap. The merchant charges each period; the payer can cancel at any
  time.

```sh
# Merchant: create and share the request
arned intent create --mnemonic "$PAYEE_MNEMONIC" --asset arce:devnet \
  --amount 12.5 --reference invoice-42 --wait
arned intent link --id <intent-id> --qr invoice-42.png

# Customer: inspect, then pay the exact request
arned preview --mnemonic "$MNEMONIC" --intent <intent-id> --json
arned pay --mnemonic "$MNEMONIC" --intent <intent-id> --yes --wait

# Recurring plan: payer authorizes, merchant charges
arned subscription create --mnemonic "$MNEMONIC" --payee "$PAYEE" \
  --asset arce:devnet --amount-per-period 5 --period 2592000 \
  --total-cap 60 --wait
arned subscription charge --mnemonic "$PAYEE_MNEMONIC" --id <subscription-id> --wait
```

Enable signed delivery to a backend while starting the node:

```sh
arned webhook keygen
arned devnet --ephemeral --webhook https://merchant.example/arne \
  --webhook-key <64-hex-seed>
```

Verify each delivery and store the `delivery_id` so retries are idempotent.
The full verification examples, idempotency conventions, and reconciliation
checklist are in the [integration guide](integration-guide.md).

## 3. Marketplace escrow

**The situation.** A buyer and a seller in a freelance or marketplace workflow
do not want the buyer's funds to reach the seller before the work is accepted,
and they want a neutral arbiter for disputes.

**How it maps.** Escrow locks the buyer's funds immediately. The buyer can
release to the seller, or refund only after the timeout. The seller can claim
after the timeout. An optional arbiter can release or refund at any time.

```sh
arned escrow create --mnemonic "$MNEMONIC" \
  --beneficiary "$PAYEE" --arbiter <arbiter-address> \
  --asset arce:devnet --amount 50 \
  --timeout $(( $(date +%s) + 86400 )) --wait

arned escrow show --id esc_...
arned escrow release --mnemonic "$MNEMONIC" --id esc_... --wait
arned escrow refund  --mnemonic "$PAYEE_MNEMONIC" --id esc_... --wait
```

Read the [escrow rules](user-guide.md#7-escrow) before wiring a business
process around it: expiry does not move funds automatically, and the closer
needs a small fee balance. The escrow ID is derived from the terms, so the
frontend does not need to trust an off-chain database to find the right account.

## 4. Cooperative treasury and governance

**The situation.** A member-owned organization wants transparent spending
limits, shared operational control, and a way to change parameters without
trusting a single administrator.

**How it maps.**

- Use workspace roles for day-to-day operations and the append-only audit log
  for privileged actions. Grant auditors time-boxed access to payment records.
- Bond native ARCE to vote. Proposals are ordinary signed transactions, so the
  CLI or either SDK can submit and monitor the full lifecycle.
- Treasury spending is capped by a per-category budget. Set the budget in one
  proposal, then spend inside it in another; a spend that crosses the limit
  fails with `LIMIT_EXCEEDED` and moves nothing.

```sh
arned stake bond --mnemonic "$MNEMONIC" --amount 50 --wait
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "grants budget" --deposit 1 --activation-height 900 \
  --action '{"type":"set_treasury_budget","params":{"category":"grants","asset":"arce:devnet","limit":50000000000}}'
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "first grant" --deposit 1 --activation-height 900 \
  --action '{"type":"treasury_spend","params":{"category":"grants","asset":"arce:devnet","to":"arce-devnet1...","amount":10000000000}}'
arned governance vote --mnemonic "$MNEMONIC" --id <proposal-id> --option yes
```

Default deposit, voting, and timelock periods are measured in days, a ballot is
capped at 10% of total power, and quorum is 20%. For a quick rehearsal, start a
devnet with shorter governance periods. The [user guide](user-guide.md#16-governance)
covers queueing, execution, cancellation, and refunds.

## 5. Cross-border settlement with bank messages

**The situation.** A payment processor receives ISO 20022 payment instructions
and wants to settle the ledger leg from a pre-funded connector account while
keeping currency mapping and exposure limits outside the node.

**How it maps.**

- Build and parse `pain.001`, `pacs.008`, and `camt.053` with the ISO 20022
  library. The mapping is strict about currencies, accounts, timestamps, and
  decimal amounts.
- Use the settle pipeline to parse a `pacs.008`, map its currency to an asset,
  check rolling exposure limits, and sign a transfer from the connector's own
  account. The config contains the asset map, limits, and account table; keys
  stay with the signer.
- Reconcile external confirmations with the reconciliation library and record
  your own durable state. Message transport, bank connectivity, and a durable
  connector daemon are still integration responsibilities.
- For EVM flows, the bridge guard refuses an asset with no configured limit;
  configure a ceiling per asset rather than relying on an unlimited default.

```sh
arned connector settle --file pacs008.xml --config connector.json \
  --mnemonic "$CONNECTOR_MNEMONIC" --network arne:devnet --wait
```

See [connectors and compliance](connectors.md) for the message formats, EVM
limit rules, ILP/Open Payments helpers, and compliance hooks. Those packages
are libraries; `connector settle` is the single command that posts a ledger
transfer from this path.

## 6. Private treasury proofs for auditors and lenders

**The situation.** A treasury wants to prove that it controls at least a
threshold of funds to an auditor or lender without publishing its full balance
or every transaction.

**How it maps.** The shielded pool hides amounts and assets between deposit and
withdrawal. A threshold proof lets the owner prove a lower or upper bound over
unspent notes for a fresh context supplied by the verifier. The verifier checks
the proof against the chain and sees whether it is valid, not the balances.

```sh
arned shielded keys --mnemonic "$MNEMONIC"
arned shielded deposit --mnemonic "$MNEMONIC" --asset arce:devnet --amount 10
arned shielded prove-threshold --mnemonic "$MNEMONIC" --asset arce:devnet \
  --at-least 12 --context "acme-review:4821" > proof.json
arned shielded verify-threshold --proof proof.json --at-least 12 \
  --context "acme-review:4821"
```

Know the limits before relying on this: the pool hides value, not the existence
or timing of notes; proofs are about 7.5 KiB and cover up to 16 notes; a spent
note stops counting; and the shielded pool has not had a third-party audit. See
[private payments](user-guide.md#15-private-payments-shielded-pool) for the
full workflow, note management, and reserve checks.

## 7. Team payment operations

**The situation.** An operations or support team needs one place to share
payment status updates, invoice references, and incident notes alongside the
ledger, without giving everyone the ability to spend.

**How it maps.**

- Team channels store ordered messages with client-supplied IDs, so retrying a
  publish does not create duplicates. Use them for invoice status, settlement
  notes, or incident updates.
- Subscribe to `stream=messages&channel=<name>` over SSE for a live view, or
  poll the channel messages endpoint from a backend.
- Keep payment permissions separate with workspace roles. Channels are
  readable by configured principals; encrypted channel groups are available
  from the CLI for teams that need end-to-end encrypted chat.

```sh
arned channel publish --channel ops --client-id invoice-42 \
  --sender alice --text "invoice 42 sent"
arned channel read --channel ops --after 0 --limit 50
curl -N "$API/v1/events?stream=messages&channel=ops"
```

Channels are not end-to-end encrypted by default. Use dedicated keys per
person or service, and read [workspace roles](user-guide.md#11-workspace-roles-and-audit)
and [team channels](user-guide.md#14-team-channels-developer-preview) before
connecting them to an operational workflow.

## Choosing the pieces

- **Move value:** transfers, `best_effort` batches, allowances, and escrow.
- **Request value:** payment intents, payment URIs, and subscriptions.
- **Prove something without exposing it:** encrypted memos, the shielded pool,
  and threshold proofs.
- **Control who can act:** workspace roles, time-boxed audit grants, and
  governance proposals.
- **Connect systems:** REST, JSON-RPC, gRPC, SSE, signed webhooks, and the
  ISO 20022/ILP/EVM connector libraries.

Before putting any of these in front of real users, run the integration test
checklist and review the [launch checklist](launch-checklist.md). Until those
items are complete, treat every flow here as a preview on a test network.
