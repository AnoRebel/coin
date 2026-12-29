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

Run one node locally. It prints a mnemonic for the funder account on first
start; keep it:

```sh
arned devnet --ephemeral
```

In another shell, set the accounts the examples use:

```sh
export ARNE_API=http://127.0.0.1:8080
export MNEMONIC="<mnemonic the node printed>"
export PAYEE_MNEMONIC=$(arned wallet new --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["mnemonic"])')
export PAYEE=$(arned wallet address --mnemonic "$PAYEE_MNEMONIC")
arned faucet --address "$PAYEE" --wait
```

Some sections need the node started with other flags. Stop the running node
first, because it holds the port, and pass the same mnemonic so your funder
account stays the same:

```sh
arned devnet --ephemeral --mnemonic "$MNEMONIC"
```

`--ephemeral` forgets all balances and history on restart, so run the faucet
command again.

## See it run

Every use case has a simulation: you play each person in a story and see
what each step does underneath. The people and the money are made up. The node, the
signatures, and the webhooks are real: each story starts its own throwaway
node and then uses only the public API, the Go SDK, and the `arned`
command, as your own system would. From the repository root:

```sh
make install                         # once, installs arned
go run ./examples/usecases           # then open http://127.0.0.1:8090
go run ./examples/usecases --auto    # or play every story in the terminal
```

| Story | You play |
| --- | --- |
| [Payday at a small company](#see-it-run-the-payday-simulation) | The bank, the accountant, the director, and the staff |
| [An online shop](#see-it-run-the-shop-simulation) | The shopper and the shop |
| [A freelance marketplace](#see-it-run-the-marketplace-simulation) | The buyer, the seller, and the arbiter |
| [A cooperative votes on its money](#see-it-run-the-cooperative-simulation) | The members, and a neighbour who is not one |
| [A bank's payment files](#see-it-run-the-bank-simulation) | The bank and the payment processor |
| [A loan without showing the books](#see-it-run-the-lender-simulation) | The treasurer and two lenders |
| [A support team and its auditor](#see-it-run-the-team-simulation) | The team, the auditor, and an intruder |

Beside each step the page shows the matching `arned` command and the data that went
over the network. **Start again** throws the network away and makes a new one. The
programs keep their records in memory; a real system would store orders, payments,
sent transactions, and handled webhooks in a database before acting on them.

The [Try it](demo.md) page has the full sandbox setup, the browser wallet, and
the explorer. The Python node serves the same ledger and API with `uv run arne`.

## 1. Payroll and supplier payouts

**The situation.** A small company pays a handful of contractors and suppliers,
often in different assets. The finance lead needs a clean record of who was
paid, why, and who approved it, without exposing bank details in public memos.

**How it maps.**

- Give each person or service its own workspace key. Members submit payments,
  auditors read records of a granted asset while the grant lasts, and the owner
  manages roles.
- Send each payment with an encrypted memo for the purchase order or invoice
  reference. The amount and recipient remain public; the memo text does not.
- Submit the monthly run as one best-effort batch of up to 100 payments, from a
  CSV file with `arned batch` or through an SDK. Each row can carry its own memo,
  encrypted to that payee.
- Every paid row gets its own reference, `<transaction hash>:<row>`. Store it with
  the payslip: it finds the payment again, and a payee can send money back against
  it with `--refund-of`.
- Listen for finalized transactions through SSE or signed webhooks and update
  the payroll system from receipt events, not by polling balances.

### See it run: the payday simulation

This is a small payroll system that runs the scenario from deposit to payslip. Pick
**Payday at a small company** in the [simulations](#see-it-run), or start only this
one:

```sh
go run ./examples/payday      # then open http://127.0.0.1:8090
```

You play each person in turn:

1. The bank issues digital dollars against the company's deposit.
2. The accountant prepares the run but cannot pay it.
3. The director approves, and one signed transaction pays everyone.
4. The deposit was a little short, so one supplier is not paid. Only that row is
   tried again.
5. Each payee opens a payslip that nobody else can read.
6. One person was paid overtime twice and sends the extra back. The refund finds
   its payslip by itself.

You can also compare what an outsider sees of each payment. The code is in
`examples/internal/payday`.

### Do it from a terminal

Pay one invoice with an encrypted memo, on the plain sandbox node:

```sh
PAYEE_MEMO_KEY=$(arned memo pub --mnemonic "$PAYEE_MNEMONIC")   # the payee shares this
arned pay --mnemonic "$MNEMONIC" --to "$PAYEE" \
  --asset arce:devnet --amount 12.5 \
  --memo "PO-2026-014" --memo-to "$PAYEE_MEMO_KEY" --wait
```

Pay a whole run from a file. Only `to` and `amount` are required, and `name` never
leaves your computer:

```sh
cat > october.csv <<EOF
name,to,amount,memo,memo_to
Amina,$PAYEE,12.5,October salary,$PAYEE_MEMO_KEY
Kilimo Print,$SUPPLIER,8,Invoice KP-118,$SUPPLIER_MEMO_KEY
EOF
arned batch --mnemonic "$MNEMONIC" --file october.csv --asset arce:devnet --dry-run
arned batch --mnemonic "$MNEMONIC" --file october.csv --asset arce:devnet --best-effort --wait
```

The payee reads the memo with the reference printed beside their row:

```sh
arned memo open --mnemonic "$PAYEE_MNEMONIC" --transfer "<hash>:0"
```

To add roles, create a workspace file. The keys below are placeholders: use long
random values, for example from `openssl rand -hex 32`. A key shorter than 8
bytes stops the node from starting.

```json
{
  "members": {"alice": "owner", "bob": "admin", "carol": "member", "dave": "auditor"},
  "principals": {"key-alice": "alice", "key-bobby": "bob", "key-carol": "carol", "key-dave": "dave"}
}
```

Stop the sandbox node and restart it with the file:

```sh
arned devnet --ephemeral --mnemonic "$MNEMONIC" --workspace ./workspace.json
```

The `arned` client commands do not send a workspace key, so `arned pay`, the
channel commands, and other protected calls fail with `401` on this node. Use an
SDK or `curl` with `Authorization: Bearer <key>` instead, and keep the CLI
examples in this guide on a plain sandbox node.

Grant an auditor read access to one asset for the next 90 days:

```sh
NOW=$(date +%s)
curl -X POST -H "Authorization: Bearer key-alice" \
  -H "Content-Type: application/json" \
  -d "{\"auditor\":\"dave\",\"assets\":[\"arce:devnet\"],\"from\":$NOW,\"until\":$((NOW + 90*86400)),\"purpose\":\"Q1 review\"}" \
  "$ARNE_API/v1/audit/grants"
```

`from` and `until` limit when the auditor may read, checked against the node's
clock; they do not select payments by date. Grants are lost on restart unless
the node runs with `--audit-grants <file>`. The workspace audit log is a plain
append-only file, not a hash-chained one, so protect it like any other log.

The [batch payments](user-guide.md#10-batch-payments) section shows the file
format, the two batch modes, and the event shape. Workspace API keys protect only the routes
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
- At a till, give each QR code a short life with `--expires`, so an old code
  cannot be paid later.
- To return money, the merchant sends a refund linked to the original payment.
  The ledger caps the total refunded at the amount paid.
- For recurring plans, the payer signs a subscription with a per-period limit
  and a total cap. The merchant charges each period; the payer can cancel at any
  time.

### See it run: the shop simulation

Pick **An online shop** in the [simulations](#see-it-run). A shopper buys coffee
beans and a grinder from a small shop:

1. The shop answers the order with a payment request, shown as a link and a QR code.
2. The shopper pays it, and a webhook marks the order as paid.
3. The shopper presses pay again. The network refuses: `INTENT_PAID`.
4. The grinder is broken, so the shop refunds part of the payment. Try to refund
   more than was paid and the network refuses: `REFUND_EXCEEDED`.
5. The shopper allows a monthly charge with a limit. The shop charges the first
   month, and a second charge in the same month is refused: `SUBSCRIPTION_LIMIT`.
6. The shopper cancels after the second month, and the next charge is refused:
   `SUBSCRIPTION_CLOSED`.

A month lasts 20 seconds in the story. The refusals come from a dry run, so they
cost no fee. The code is in `examples/internal/shop`.

### Do it from a terminal

```sh
# Merchant: create and share the request
arned intent create --mnemonic "$PAYEE_MNEMONIC" --asset arce:devnet \
  --amount 12.5 --reference invoice-42 --wait
arned intent link --id <intent-id> --qr invoice-42.png

# Point of sale: the same request, valid for five minutes
arned intent create --mnemonic "$PAYEE_MNEMONIC" --asset arce:devnet \
  --amount 3 --reference till-7-0001 --expires $(( $(date +%s) + 300 )) --wait

# Customer: inspect, then pay the exact request
arned preview --mnemonic "$MNEMONIC" --intent <intent-id> --json
arned pay --mnemonic "$MNEMONIC" --intent <intent-id> --yes --wait

# Merchant: look up the payment, then refund part of it
curl "$ARNE_API/v1/transfers/<payment-tx-hash>"
arned pay --mnemonic "$PAYEE_MNEMONIC" --refund-of <payment-tx-hash> --amount 5 --wait

# Recurring plan: payer authorizes, merchant charges
arned subscription create --mnemonic "$MNEMONIC" --payee "$PAYEE" \
  --asset arce:devnet --amount-per-period 5 --period 2592000 \
  --total-cap 60 --wait
arned subscription charge --mnemonic "$PAYEE_MNEMONIC" --id <subscription-id> --wait
```

`intent create` and `subscription create` print the ID to use in the next
command.

For signed delivery to a backend, stop the sandbox node and restart it with a
webhook:

```sh
arned webhook keygen
arned devnet --ephemeral --mnemonic "$MNEMONIC" \
  --webhook https://merchant.example/arne --webhook-key <64-hex-seed>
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

### See it run: the marketplace simulation

Pick **A freelance marketplace** in the [simulations](#see-it-run). A buyer orders three jobs
from a freelancer, and each one ends in its own way:

1. The first job is good, so the buyer releases the money.
2. The second is disputed, and the arbiter gives the money back.
3. The buyer never answers about the third. The freelancer cannot take the money
   early, and claims it after the deadline.

The deadline is 15 seconds in the story. The code is in `examples/internal/market`.

### Do it from a terminal

```sh
arned escrow create --mnemonic "$MNEMONIC" \
  --beneficiary "$PAYEE" --arbiter <arbiter-address> \
  --asset arce:devnet --amount 50 \
  --timeout $(( $(date +%s) + 86400 )) --wait
```

The command prints the transaction hash, not the escrow ID. Read the ID from the
receipt's `escrow_created` event:

```sh
ESCROW=$(curl -s "$ARNE_API/v1/transactions/<create-tx-hash>" | python3 -c \
  'import json,sys; print(next(e["attrs"]["id"] for e in json.load(sys.stdin)["events"] if e["type"]=="escrow_created"))')
arned escrow show --id "$ESCROW"
```

The seller should run `arned escrow show` too, before starting work, and check the
amount, the asset, the arbiter, and the timeout. The arbiter can send the money back
at any time, so it must be somebody the seller trusts as well.

Then close it **one** way:

```sh
# The work is accepted: the buyer releases to the seller.
arned escrow release --mnemonic "$MNEMONIC" --id "$ESCROW" --wait

# Or there is a dispute: the arbiter refunds the buyer at any time.
arned escrow refund --mnemonic "$ARBITER_MNEMONIC" --id "$ESCROW" --wait
```

After the timeout, the buyer can run the refund too, and the seller can run the
release. The first close to reach a block wins; any later one fails with
`ESCROW_CLOSED`. The seller can also give the money back, but only after the
timeout. A close before its allowed time fails with `UNAUTHORIZED`.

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
  proposal and execute it, then spend inside it in another. If a spend crosses
  the limit, the execute transaction still succeeds, but the proposal is marked
  `failed` with `LIMIT_EXCEEDED` in `execution_error` and nothing moves.

### See it run: the cooperative simulation

Pick **A cooperative votes on its money** in the [simulations](#see-it-run). Four
members share a treasury of $20,000. This story runs `arned testnet init` with a
short genesis schedule, so a vote takes seconds instead of days:

1. A member proposes a $5,000 budget for grants, $3,000 for a school library, and
   $4,000 for a neighbour's well.
2. The neighbour tries to vote and is refused: `PROPOSAL_POWER`.
3. The members vote. All three proposals pass, and a pause begins.
4. The budget takes effect and the school is paid.
5. The well had the votes too, but it goes over the budget, so nothing is paid.

The code, with the changes to the genesis, is in `examples/internal/coop`.

### Do it from a terminal

```sh
arned stake bond --mnemonic "$MNEMONIC" --amount 50 --wait
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "grants budget" --deposit 1 --activation-height 900 \
  --action '{"type":"set_treasury_budget","params":{"category":"grants","asset":"arce:devnet","limit":50000000000}}' --wait
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "first grant" --deposit 1 --activation-height 900 \
  --action '{"type":"treasury_spend","params":{"category":"grants","asset":"arce:devnet","to":"arce-devnet1...","amount":10000000000}}' --wait
arned governance vote --mnemonic "$MNEMONIC" --id <proposal-id> --option yes
```

These commands show the shape of the flow; one key on `arned devnet` cannot
finish it:

- **Votes.** A ballot is capped at 10% of total power and quorum is 20%, so at
  least two bonded voters must take part.
- **Time.** The defaults are a 3-day deposit period, 7 days of voting, and a
  2-day timelock. `arned devnet` has no flag to shorten them. For a rehearsal,
  run a CometBFT network (`arned testnet init`) and set shorter periods in the
  `governance` block of the genesis `app_state`, identically in every
  validator's home, before the first start.
- **Funds.** The treasury starts empty on a devnet and fills from its share of
  transaction fees. A spend needs both an executed budget and enough in the
  pool.

The [user guide](user-guide.md#16-governance) covers queueing, execution,
cancellation, and refunds.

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
- Run it once per message with `connector settle`, or as a service: `connector
  run` settles files from an inbox directory, and `connector enqueue` adds them
  safely. Put one message in each file; a file with two is refused. The service saves its exposure state, so limits survive a restart.
- Reconcile external confirmations with the reconciliation library. Bank
  connectivity and message transport are still your integration's job.
- For EVM flows, the bridge guard refuses an asset with no configured limit;
  configure a ceiling per asset rather than relying on an unlimited default.

### See it run: the bank simulation

Pick **A bank's payment files** in the [simulations](#see-it-run). It starts a real
`arned connector run` and puts pacs.008 files into its inbox:

1. The first file is paid.
2. The bank sends the same file again, and the inbox refuses it. Then it sends the
   same payment in a new file. The connector has paid those message IDs before, so it
   does not pay, and the file waits in `failed/` for a person.
3. The line breaks after the network took a payment and before the connector heard
   the answer. When the line works again, the connector finds the payment and does
   not pay twice.
4. A payment is over the limit. It is not paid, and its file waits in `failed/`.

The code is in `examples/internal/bank`. The broken line is a small proxy between
the connector and the node.

### Do it from a terminal

The repository has a matching sample message and config. They pay from account 1
of the devnet mnemonic, the faucet account, which already holds funds; your own
connector account must be funded first. From a checkout:

```sh
arned connector settle --file spec/vectors/iso20022/pacs008.xml \
  --config deploy/connector/config.json --mnemonic "$MNEMONIC" --index 1 \
  --network arne:devnet --max-fee 10000 --wait
```

`--max-fee` is in base units and stops the connector from overpaying fees. Run
the command again and it returns the first payment with `"duplicate": true`
instead of paying twice, because it records payments in
`deploy/connector/config.payments`. To run it as a service instead, which uses the
same record, so this message is not paid again:

```sh
mkdir -p inbox
arned connector enqueue --inbox inbox --file spec/vectors/iso20022/pacs008.xml
arned connector run --inbox inbox --config deploy/connector/config.json \
  --mnemonic "$MNEMONIC" --index 1 --network arne:devnet --max-fee 10000
```

See [connectors and compliance](connectors.md) for the message formats, EVM
limit rules, ILP/Open Payments helpers, and compliance hooks. The ILP, EVM, and
compliance packages are libraries; only the ISO 20022 path has commands that
post ledger transfers.

## 6. Private treasury proofs for auditors and lenders

**The situation.** A treasury wants to prove that it controls at least a
threshold of funds to an auditor or lender without publishing its full balance
or every transaction.

**How it maps.** The shielded pool hides amounts and assets between deposit and
withdrawal. A threshold proof lets the owner prove a lower or upper bound over
unspent notes for a fresh context supplied by the verifier. The verifier checks
the proof against the chain and sees whether it is valid, not the balances.

### See it run: the lender simulation

Pick **A loan without showing the books** in the [simulations](#see-it-run). A lender
wants to know that a company has at least $10,000:

1. The treasurer moves $15,000 into the pool and pays a designer privately.
2. The treasurer tries to prove $20,000, which is not true, and gets no proof.
3. The treasurer proves $10,000, and the lender checks it without seeing the balance.
4. Another lender gets the same file. It was made for other words, so it proves
   nothing there.
5. The company pays its rent, and the old proof stops counting.

The code is in `examples/internal/lender`.

### Do it from a terminal

```sh
arned shielded keys --mnemonic "$MNEMONIC"
arned shielded deposit --mnemonic "$MNEMONIC" --asset arce:devnet --amount 15
arned shielded prove-threshold --mnemonic "$MNEMONIC" --asset arce:devnet \
  --at-least 12 --context "acme-review:4821" > proof.json
arned shielded verify-threshold --proof proof.json --at-least 12 \
  --context "acme-review:4821"
```

Know the limits before relying on this:

- Deposit and withdrawal amounts are public. With a single deposit like the one
  above, anyone can see the 15 ARCE going in; only later private transfers hide
  how it is split.
- The pool hides value, not the existence or timing of notes.
- A proof covers up to 16 notes at the moment it is checked and stops counting
  once one of them is spent. It proves control of those notes, not that the
  owner has no debts.
- The command refuses to prove a claim that is not true.
- The pool has had no third-party audit, and its privacy is not
  [post-quantum](security.md#post-quantum-readiness).

See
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
- Keep payment permissions separate with workspace roles. Channels are only
  protected when the node has a workspace: then a key is required and the sender
  is the authenticated member. Without one, anyone who can reach the node can
  read and post, and `--sender` is just a label.
- Encrypted channel groups are available from the CLI for teams that need
  end-to-end encrypted chat.

### See it run: the team simulation

Pick **A support team and its auditor** in the [simulations](#see-it-run). The node
runs with a workspace file that gives three people three roles:

1. A support worker reports a customer who paid twice. The phone sends the message
   again, and it is stored once.
2. The owner pays the customer back.
3. The auditor tries to send a payment that is signed correctly. The node refuses
   the auditor's key: `FORBIDDEN`. A stranger with a guessed key gets `UNAUTHORIZED`.
4. The auditor opens the payment and is refused too, `AUDIT_SCOPE`, until the owner
   allows one asset for 90 days.
5. The owner reads the node's log, which also has the refused attempts.

The code is in `examples/internal/team`.

### Do it from a terminal

```sh
arned channel publish --channel ops --client-id invoice-42 \
  --sender alice --text "invoice 42 sent"
arned channel read --channel ops --after 0 --limit 50
curl -N "$ARNE_API/v1/events?stream=messages&channel=ops"
```

Those commands are for a plain sandbox node. On a workspace node, send the key:

```sh
curl -X POST -H "Authorization: Bearer key-carol" \
  -H "Content-Type: application/json" \
  -d '{"client_id":"invoice-42","text":"invoice 42 sent"}' \
  "$ARNE_API/v1/channels/ops/messages"
curl -N -H "Authorization: Bearer key-carol" \
  "$ARNE_API/v1/events?stream=messages&channel=ops"
```

Channels are not end-to-end encrypted by default. Use dedicated keys per
person or service, and read [workspace roles](user-guide.md#11-workspace-roles-and-audit)
and [team channels](user-guide.md#14-team-channels-developer-preview) before
connecting them to an operational workflow.

## Smaller patterns

- **Proof of payment.** Share the transaction hash. Anyone can look it up at
  `GET /v1/transfers/{hash}`, or check a balance against the state root with
  `arned proof` ([state proofs](user-guide.md#9-verify-a-payment-with-a-state-proof)).
- **Vouchers and loyalty points.** Register your own asset, then issue it with a
  `mint` transaction. Registering creates no supply, and minting is an API or
  SDK call, not a CLI command.

  ```sh
  arned asset register --mnemonic "$MNEMONIC" --id pts:devnet --symbol PTS \
    --name "Shop points" --decimals 0 --policy capped --max-supply 100000
  ```

- **Delegated spending.** An allowance lets a colleague or service spend from
  your account up to a limit and an expiry date, and you can revoke it. It is
  also an API or SDK call ([allowances](user-guide.md#8-allowances-delegated-spending)).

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
