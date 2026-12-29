# User guide

This guide uses a devnet. Nothing here is audited or suitable for real money.

All commands exist in both nodes:

- Go: `arned ...`
- Python: `uv run arne ...`

`arned` is the node binary. Download it from the
[releases page](https://github.com/AnoRebel/coin/releases), install it with
`go install github.com/anorebel/coin/cmd/arned@latest`, run it in Docker
(`docker run ghcr.io/anorebel/coin:<version> --help`), or from a checkout
install it with `make install`, or build it with `make build` and add `bin/`
to your `PATH`. Working from a checkout without
installing, run `go run ./cmd/arned` in place of `arned`. Run `arned --help`
for the command list and `arned <command> --help` for any single command.

The Python node installs from PyPI with `uv tool install arne` (or `pipx
install arne`) and is then just `arne`.

Examples show the Go form; replace with `uv run arne` for Python. The Python CLI
adds `--wait` to `faucet`, and `proof --key` for arbitrary state keys.

## 1. Create a wallet

```sh
arned wallet new --network arne:devnet --json
```

Output:

```json
{
  "mnemonic": "abandon abandon ... about",
  "address": "arce-devnet1qxqew...",
  "network": "arne:devnet"
}
```

Write the mnemonic down. It is the only backup; the project cannot recover it.
Addresses are network-scoped: a `arce1...` mainnet address is rejected on
devnet, which prevents cross-network loss.

Derive more accounts from the same mnemonic (BIP-44 path
`m/44'/9999'/0'/0/<index>`):

```sh
arned wallet address --mnemonic "..." --index 1
```

### Hybrid accounts (opt-in)

A hybrid account adds a second, quantum-resistant signature to every transaction.
It uses the same recovery phrase but has a different address:

```sh
arned wallet address --hybrid --mnemonic "$MNEMONIC"
```

First check that your network accepts them. `arned status --json` must list
`hybrid-ed25519-mldsa65-v1` under `signature_suites`; until it does, money sent
to a hybrid address cannot be spent. Then move your funds with a normal payment,
and add `--hybrid` to later commands to spend from the new account:

```sh
arned pay --mnemonic "$MNEMONIC" --to <your hybrid address> \
  --asset arce:devnet --amount 10 --wait
arned pay --hybrid --mnemonic "$MNEMONIC" --to <address> \
  --asset arce:devnet --amount 1 --wait
```

Your old address keeps working. Stakes, allowances, and escrows stay with the
account that made them. The browser wallet cannot open hybrid accounts yet.

### The browser wallet

Every node serves a self-custody wallet at `/wallet` with the same features as
the CLI: create or restore a wallet, check balances, receive, send, read your
history in plain words, and bond or unbond. The recovery phrase is generated in the browser
and stays there, so it is the easiest way to try a devnet without copying a
mnemonic around. See the operator guide for the trust model.

### The team workspace

`/workspace` on the same node is where a team works: encrypted channels,
invoices, one-shot payroll, member roles, and the audit trail. Connect with a
workspace API key, or with a display name on a node that has no workspace file.
Invoices and payroll sign with the wallet key from `/wallet` on that origin, so
create or restore a wallet first. Channels take a shared passphrase: with one,
messages are sealed in the tab before they reach the node; without one, the node
stores plaintext. That passphrase encryption is interim group encryption, not
the full MLS protocol, and the operator guide says exactly what it does and does
not hide.

## 2. Get devnet funds

```sh
arned faucet --address arce-devnet1...
```

The faucet queues a transfer and prints the transaction hash. On the Python
node add `--wait` to block until it is confirmed. Otherwise wait for the next
block (about two seconds) and check the balance.

The faucet sends 100 ARCE per request and only works on devnet. It refuses once
its own balance runs low.

## 3. Check a balance

```sh
arned balance --address arce-devnet1... --asset arce:devnet
arned balance --mnemonic "..."            # all assets, JSON with --json
```

Amounts are stored as integer base units (8 decimals for ARCE, per-asset
otherwise). The CLI converts to human units. The API always returns base units.

To see what an account has done, newest first:

```sh
arned history --address arce-devnet1...
```

```text
2026-11-26 23:21  moved 1.00000000 ARCE into the private pool
2026-11-26 23:20  received 100.00000000 ARCE from arce-devnet1qx8e...
```

History lists everything the account signed and everything sent to it. A
transaction that failed still shows, because it still paid its fee. Pass the
printed `--cursor` to see older entries. The browser wallet shows the same list
under **History**.

## 4. Send a payment

```sh
arned pay \
  --mnemonic "..." \
  --to arce-devnet1... \
  --asset arce:devnet \
  --amount 12.5 \
  --memo "invoice 42"
```

- `--amount` accepts decimals up to the asset's precision.
- `--memo` alone is **public and permanent**. It is capped at 256 bytes. Use
  `--memo-to` to encrypt it (see below) before putting anything sensitive in it.
- The fee defaults to ARCE and is capped at `max_fee` (the CLI uses 10,000 base
  units = 0.0001 ARCE).
- A transaction refused before it runs (wrong nonce, bad signature, expired,
  or not enough to pay the fee) costs nothing. One that runs and then fails,
  such as a transfer larger than your balance, still pays its fee, and nothing
  else changes. `arned pay` previews the transfer first, so you see the failure
  before signing.

### Encrypted memos (opt-in)

A memo can be encrypted to a recipient's memo key. The recipient publishes that
key once; senders do not need it on chain:

```sh
arned memo pub --mnemonic "<recipient mnemonic>"        # share this hex key
arned pay --mnemonic "<sender>" --to arce-devnet1... \
  --asset arce:devnet --amount 12.5 \
  --memo "invoice 42" --memo-to <recipient memo key>
```

Seal and open without sending a payment:

```sh
arned memo seal --recipient <recipient memo key> --text "invoice 42"
arned memo open --mnemonic "<recipient mnemonic>" --sealed <hex or base64>
```

Open the memo of a payment you received, by its transaction hash, or
`<hash>:<row>` for one payment of a batch:

```sh
arned memo open --mnemonic "<recipient mnemonic>" --transfer <hash>
```

The node reads the memo from the block, so ask one that still keeps it: a node with
`--keep-blocks` drops old blocks and their memos.

The memo is sealed with a hybrid of X25519 and ML-KEM-768, so someone who copies
the chain today cannot open it later unless both are broken. Only the
recipient's wallet seed derives the matching key. The chain stores the
ciphertext in `memo_enc` (bytes) and never sees the plaintext. Limits and
caveats:

- Memo keys are long: 2,432 hex characters. Copy them whole, or share a file.
- Keys from version 0.2.0 and earlier are 64 characters. They still work, but
  without the post-quantum half, so the CLI prints a warning. Run `memo pub`
  again and share the new key. Your wallet still opens memos sent to the old one.
- Plaintext is capped at 256 bytes; the sealed envelope is validated for shape
  and size before it is accepted. A transaction may carry `memo` or `memo_enc`,
  never both.
- Amount, asset, sender, recipient, and time remain public. Encryption hides
  the memo text only.
- Losing the wallet seed loses the memo; there is no recovery.
- `--memo` without `--memo-to` prints a public-memo warning and stores the text
  in clear.

### Payment URIs

Wallets can exchange a single `arce:` or `arne:` URI instead of separate fields:

```sh
arned uri build --to arce-devnet1... --asset arce:devnet --amount 12.5 \
  --memo "invoice 42" --expires 1700003600
arned uri parse --uri 'arce:arce-devnet1...?amount=12.5&asset=arce%3Adevnet&network=arne%3Adevnet'
arned pay --uri '<uri>' --yes
```

Parsing is strict: only `network`, `asset`, `amount`, `memo`, `expires`, and `intent` are
accepted, each at most once. The scheme must be lowercase `arce` or `arne`, the
recipient must be valid for the URI's network, the asset must be a canonical
asset ID, and the amount must be a plain positive decimal with no exponent or
leading zeros. Expired URIs and fragments are rejected.

`pay --uri` prints the network, recipient, asset, amount, memo, and expiry, then
stops unless `--yes` is also passed. Conflicting explicit `--amount`, `--to`,
`--asset`, or `--network` values are refused rather than guessing which value
you meant. Memos from URIs are shown as inert text; markup such as `<script>` is
warning-tagged and never executed. `--memo-to` still applies if you want to seal
the memo.

An optional `intent` is a 32-character lowercase hex payment-intent ID. Both
CLIs resolve it on the declared network, compare the link's recipient, asset,
and amount with the stored request, and preserve the ID in the signed transfer.
You can also pass `--intent <id>` to `pay`, `preview`, or `uri build`; an explicit
ID conflicting with the URI is rejected.

### Payment intents

Create a request as the payee, then share its link or PNG QR code:

```sh
arned intent create --mnemonic "<payee mnemonic>" --asset arce:devnet \
  --amount 12.5 --reference invoice-42 --memo "invoice 42" --wait
# Copy the printed intent ID into these commands:
arned intent show --id <intent-id>
arned intent link --id <intent-id> --qr invoice-42.png
```

`intent create` charges the usual transaction fee. References must contain
1–64 ASCII letters, digits, `_`, or `-` and cannot be reused by that payee on
the same network. Add `--expires <unix-seconds>` for an expiry; omit it for no
expiry. The optional memo is public, at most 256 UTF-8 bytes, and cannot contain
NUL, carriage returns, or newlines.
Request expiry is separate from transaction validity: the wallet caps a
payment's signed transaction at one hour (or the earlier request/link expiry),
so a long-lived request remains payable without signing a long-lived transfer.

Pay without manually copying the request's amount and recipient:

```sh
arned preview --mnemonic "<payer mnemonic>" --intent <intent-id> --json
arned pay --mnemonic "<payer mnemonic>" --intent <intent-id> --yes --wait
arned pay --mnemonic "<payer mnemonic>" --uri '<payment-link>' --yes --wait
```

The wallet checks that the API serves the declared network and shows the
resolved request before confirmation. Explicit recipient, asset, or amount
values must agree with the request. The ledger independently enforces expiry
and exact matching, records the payment transaction hash, and rejects a second
payment without moving value. `intent show` includes that hash after payment.
Simulation and failed payments leave the request open.

Python provides the same commands through `uv run arne`; use `--url` or
`ARNE_API` to select its node. Both implementations generate the same canonical
link and encode it locally in the QR image. `--qr` refuses to overwrite an
existing file. No mnemonic or payment link is sent to a QR-generation service.

Integrations can use `Idempotency-Key` on transaction submission to retrieve
the original result when retrying the **same signed bytes**. This is not a way
to rerun a wallet command with a new nonce or timestamp; see the
[integration guide](integration-guide.md#3-idempotency-and-retries) for cache
retention and restart limits.

### Refunds

A refund is a new `transfer` signed by the original recipient and linked to
the original transaction hash. History stays immutable: the original payment
and its transfer record are never edited.

```sh
# Original recipient refunds part or all of a payment.
arned pay --mnemonic "<original recipient mnemonic>" \
  --refund-of <original-tx-hash> --amount 5 --wait
# Omit --amount to return everything still refundable.
arned preview --mnemonic "<original recipient mnemonic>" --refund-of <hash>
```

The wallet reads `GET /v1/transfers/{hash}` and fills the destination with the
original payer, the original asset, and the remaining refundable amount.
Explicit `--to`, `--asset`, or `--amount` values must agree with that record.

The ledger enforces the same rules independently:

- only the original recipient may sign the refund;
- value returns to the original payer, in the original asset;
- the sum of refunds may not exceed the original amount;
- a refund of a refund is rejected;
- `intent` and `refund_of` cannot be combined in one transfer.

Refunds pay the usual transaction fee from the refund signer's balance. An
original recipient who holds only the received amount cannot return the last
units until the wallet has a small fee balance; fund it first or refund
slightly less.

Refunds are ordinary transfers for fees, nonces, and receipts. Each successful
refund emits a `refund` event carrying `refund_of`, `from`, `to`, `asset`,
`amount`, and the `remaining` refundable amount. For one payment of a batch, use
its own reference, `--refund-of <hash>:<row>`; the batch's hash alone names no
payment. Batches from before 0.4.0 and escrow releases cannot be named by
`refund_of`.

### Subscriptions

A subscription is a bounded, on-chain authorization for recurring charges. The
payer signs it; the payee charges against it; the payer cancels it.

```sh
# Payer: allow up to 5 ARCE per 30 days and 60 ARCE in total.
arned subscription create --mnemonic "<payer mnemonic>" \
  --payee <payee-address> --asset arce:devnet \
  --amount-per-period 5 --period 2592000 --total-cap 60 --wait

# Payee: charge. Omit --amount to take what this period still allows.
arned subscription charge --mnemonic "<payee mnemonic>" \
  --id <subscription-id> --wait

# Anyone can inspect; only the payer can cancel.
arned subscription show --id <subscription-id>
arned subscription cancel --mnemonic "<payer mnemonic>" \
  --id <subscription-id> --wait
```

- One period is `period` seconds. Reaching the next period resets the
  per-period counter; unused periods do not accumulate.
- No charge may exceed `amount_per_period` in its period or `total_cap` over
  the authorization.
- `--expires <unix-time>` optionally stops charges after that block time.
- Cancellation is immediate and permanent; later charges are rejected.
- Only the named payee may charge, and only the payer may cancel.
- The payee pays the transaction fee; the payer pays the charged amount.
- Nothing charges automatically. The payee or a payroll job submits each charge.

`arne` accepts the same commands. Both CLIs print the subscription ID at
creation; it is derived from the payer, payee, asset, and creation nonce.

### Preview before signing

`preview` signs a transfer, dry-runs it against current state, and prints what
would happen. It never submits the transaction:

```sh
arned preview --mnemonic "..." --to arce-devnet1... \
  --asset arce:devnet --amount 12.5 --json
arned preview --mnemonic "..." --uri '<uri>' \
  --known arce-devnet1trustedaddress --json
```

The preview reports the resolved network, signer, recipient, asset, amount, fee,
and memo, plus warnings:

- the recipient is your own address;
- the recipient resembles a `--known` contact (shared prefix and suffix) without
  being exactly that contact — verify the full address;
- the asset is not registered on the network;
- the memo is public, so use `--memo-to` for sensitive text;
- the simulated transaction would fail (for example `INSUFFICIENT_FUNDS`).

`ok` is false when the transfer could not execute, but the preview itself still
succeeds. Scripts should check `ok` and `warnings` in `--json` output. Fee is the
simulated fee, which is charged even if the transfer then fails.

Track the receipt:

```sh
arned status --json          # height, mempool, state root
curl -s http://127.0.0.1:8080/v1/transactions/<hash>
```

## 5. Pay fees in another asset

A registered asset can pay fees only when the operator has set a
`route/<asset>` rate (ARCE base units per 1e8 units of that asset) and funded
the `fee_swap` pool. Otherwise the node returns `NO_FEE_ROUTE`; nothing is
charged because the whole transaction rolls back.

The rate is a governance/operator action today; there is no CLI command for it.
It will be a governed transaction in a later change.

## 6. Register your own asset

```sh
arned asset register \
  --mnemonic "..." \
  --id eur:devnet --symbol EUR --name "Demo Euro" \
  --decimals 2 --policy capped --max-supply 1000000
```

Policies:

| Policy | Meaning |
| --- | --- |
| `fixed` | Minted once at genesis/registration; no further minting |
| `capped` | Issuer may mint up to `max_supply` |
| `mintable` | Issuer may mint without a cap |
| `burnable` | Holders may burn their own balance |

Classes: `fiat`, `crypto`, `stablecoin`, `commodity`, `security`, `point`, or
`other`. Optional standards metadata is carried in the asset map:

| Key | Standard | Shape |
| --- | --- | --- |
| `iso4217` | Currency code | three uppercase letters, e.g. `TZS` |
| `iso24165` | Digital token identifier | 9–32 uppercase alphanumerics |
| `iso17442` | Legal entity identifier | 20 uppercase alphanumerics |
| `ucum` | Unit code | UCUM characters, e.g. `kg` |

Malformed known keys and unknown classes are rejected with `INVALID_PAYLOAD`.
The identifier, class, decimals, and issuer are fixed at registration; a second
registration of the same ID fails with `ASSET_EXISTS`, so precision can never
silently change. Unknown metadata keys are stored as opaque strings.

Only the issuer recorded at registration may mint. `burn` requires the asset
policy to allow it. Listing:

```sh
arned asset list
```

The Python CLI derives the asset ID from `--symbol` and the network:
`uv run arne asset register --symbol EUR --name "Demo Euro" ...`.

## 7. Escrow

An escrow locks funds until released to the beneficiary, refunded, or expired.
The ID is deterministic:
`esc_` plus the first 16 bytes of the SHA-256 of the canonical escrow fields.

Create one with the CLI. `--timeout` is a Unix timestamp. `--arbiter` is
optional: omit it and nobody can arbitrate, so only the payer and beneficiary
rules below apply.

```sh
arned escrow create --mnemonic "$MNEMONIC" \
  --beneficiary arce-devnet1... --arbiter arce-devnet1... \
  --asset arce:devnet --amount 50 \
  --timeout $(( $(date +%s) + 86400 )) --wait
```

Inspect, release, or refund:

```sh
arned escrow show --id esc_...
arned escrow release --mnemonic "$MNEMONIC" --id esc_... --wait
arned escrow refund  --mnemonic "$MNEMONIC" --id esc_... --wait
```

The Python CLI has the same four commands
(`uv run arne escrow ...`). Add `--wait` to print the receipt; without it the
command prints only the transaction hash.

If you are the beneficiary, check the amount, asset, arbiter, and timeout with
`arned escrow show` before you start work.

Rules:

- The amount leaves the payer's spendable balance immediately.
- The payer may release to the beneficiary at any time, but may only refund
  after `timeout`.
- The beneficiary may release after `timeout`.
- The arbiter, when one is set, may release or refund at any time.
- Anyone else, or any of these actions before its allowed time, gets
  `UNAUTHORIZED` and no state change.
- The closer must hold ARCE for the transaction fee. With no ARCE, the attempt
  fails with `INSUFFICIENT_FUNDS` before the escrow itself is examined.
- Closing twice fails with `ESCROW_CLOSED`.
- Expiry does not move funds by itself; after `timeout` the beneficiary or payer
  submits the release or refund. Automatic sweeping is planned.

## 8. Allowances (delegated spending)

Allow a spender to move up to a limit of your funds:

1. Submit `approve_allowance` with `spender`, `asset`, `amount`, `expires_at`.
2. The spender submits `transfer_from` with `from` (owner), `to`, `asset`,
   `amount`.
3. Revoke with `revoke_allowance`.

`expires_at` is checked against the time of the block carrying the spend, not
wall clock. An allowance is reduced by each spend and can never exceed its
limit; over-spending or spending after expiry returns `ALLOWANCE_EXCEEDED` and
changes nothing. Revocation zeroes the remaining allowance immediately.

There is no CLI command for allowances yet; use the HTTP API with a signed
transaction (see the integration guide) or the example client as a template.

## 9. Verify a payment with a state proof

Every balance and account field is a leaf in the state tree. The proof binds a
key and value to the state root in `/v1/status`.

```sh
arned proof --address arce-devnet1... --asset arce:devnet
```

Python node (any key):

```sh
uv run arne proof --key "balance/arce-devnet1.../arce:devnet"
```

To verify independently, fetch `/v1/status`, take `state_root`, and verify the
siblings with the Python or Go SMT implementation (the [repository
map](developer-guide.md#repository-map) names both). A proof with
`"included": false` proves the key is absent at that root.

## 10. Batch payments

Pay up to 100 people in one signed transaction, from a CSV file:

```sh
cat > payments.csv <<EOF
name,to,amount,memo
Amina,arce-devnet1...,12.5,PO-7
Juma,arce-devnet1...,8,
EOF
arned batch --mnemonic "<sender>" --file payments.csv --asset arce:devnet --dry-run
arned batch --mnemonic "<sender>" --file payments.csv --asset arce:devnet --wait
```

The first line names the columns, in any order:

| Column | Meaning |
| --- | --- |
| `to`, `amount` | Required |
| `asset` | Asset of this row; `--asset` covers rows without one |
| `name` | Shown only to you, never sent |
| `memo` | Up to 256 bytes, public unless `memo_to` is set |
| `memo_to` | The payee's memo key; encrypts the memo to them |

`--dry-run` checks the file and shows the total without paying. By default the run
is all or nothing: if one payment fails, nobody is paid. With `--best-effort` the
payments that can be made are made, and the others are listed with the reason. In
both cases the command fails if anyone was left unpaid.

Running the same file again pays everyone again. After a partly paid run, put only
the failed rows in a new file. If the command stops before it shows a result, the run
may still be paid: it prints the transaction hash to look up, and until when. Check
that before you pay again.

The fee is charged once for the transaction. Each paid row gets the reference
`<hash>:<row>`, counted from 0, for [refunds](#refunds) and for `memo open
--transfer`.

Through the API, `mode` is `"atomic"` (default) or `"best_effort"`, and the receipt
carries one `batch_item` event per item with `index`, `success`, and either
`transfer` (the reference) or `code`. Scheduled runs are still planned.

## 11. Workspace roles and audit

A node started with `--workspace <file>` enforces team roles on payments and
payment records. The file maps API keys to member IDs and member IDs to roles:

```json
{
  "members": {"alice": "owner", "bob": "admin", "carol": "member", "dave": "auditor"},
  "principals": {"key-alice": "alice", "key-bobby": "bob", "key-carol": "carol", "key-dave": "dave"}
}
```

Every request then needs its key. Members can pay, auditors can only read,
admins manage members below owner, and owners manage everyone:

```sh
curl -H "Authorization: Bearer key-carol" http://127.0.0.1:8080/v1/workspace
curl -H "Authorization: Bearer key-dave"  http://127.0.0.1:8080/v1/workspace/audit
curl -X PUT -H "Authorization: Bearer key-alice" \
  -d '{"role":"admin"}' http://127.0.0.1:8080/v1/workspace/members/bob
```

Privileged attempts, including denials, are appended to
`<workspace-file>.audit.jsonl` with actor, action, target, time, and result. The
last owner cannot be removed or demoted.

Auditors do not see payment records by default. An owner grants an asset and a
time window:

```sh
curl -X POST -H "Authorization: Bearer key-alice" \
  -d '{"auditor":"dave","assets":["usd:devnet"],"from":1790000000,"until":1798000000,"purpose":"Q1 audit"}' \
  http://127.0.0.1:8080/v1/audit/grants
```

Reads outside that window or asset fail with `AUDIT_SCOPE`, and the attempt is
logged. Access stops at `until` without any manual cleanup.

Audit records can be exported as a hash-chained log: each record commits to the
previous one, so an edited, reordered, or removed entry fails verification.
This export is a library today (see [hash-chained audit
logs](developer-guide.md#hash-chained-audit-logs)); the workspace JSONL file is
not chained yet. Anchoring the newest hash somewhere external is what detects
truncation.

## 12. Recovery and key safety

- Restore with the mnemonic and the same network ID and account index.
- The same mnemonic produces different addresses on mainnet and devnet; this is
  intentional, not a bug.
- Keys live only where you sign. The node never needs your mnemonic.
- Passkeys and hardware-signer workflows are specified but not implemented.
- Social recovery is a wallet library workflow today: guardians sign a recovery
  request, a threshold of at least two makes it ready, a delay must pass, and
  the owner can cancel before execution. The node does not yet change an
  account key from a recovery, and there is no CLI or REST route.
- Session keys are scoped library grants: an app gets named scopes, allowed
  assets, a cumulative spending limit, and an expiry. A watch-only account can
  read balances and history but cannot sign. Neither is exposed in `arned` yet.
- External signers use one interface: the device displays the canonical
  network, recipient, asset, amount, fee, nonce, and expiry, then signs those
  exact bytes. A device integration is not shipped; the adapter contract is.
- Passkeys authorize a scoped session or one transaction. The wallet asks the
  authenticator to sign a challenge derived from that scope, so an approval
  cannot be reused for another payment. A different site origin, a different
  relying party, an expired request, or a replayed signature counter is
  rejected. Passkeys are a wallet library today; no CLI or web route is wired.
  Enrollment parses the credential fields; attestation formats are not
  implemented.

## 13. What to do when something fails

- `BAD_NONCE`: another transaction from the same account was confirmed first.
  Re-read the account nonce and re-sign.
- `INSUFFICIENT_FUNDS`: the amount plus fee exceeds the balance.
- `EXPIRED`: the transaction's `expires_at` passed before inclusion.
- `NO_FEE_ROUTE`: the chosen fee asset has no rate or the swap pool is empty.
- `LIMIT_EXCEEDED`: the converted fee exceeds your `max_arce_fee`, or a batch
  or priority fee is above its cap.
- `UNKNOWN_ASSET`: wrong ID or wrong network suffix.
- `WRONG_NETWORK`: address or transaction built for another network.

Full error table: [API reference](api-reference.md#error-codes).

## 14. Team channels (developer preview)

Team channels are available from the REST API, the `arned channel` CLI, and
both SDKs. The node always creates an in-memory message log; `--channel-retention`
sets the default retention window (24 hours unless overridden).

```sh
arned channel publish --channel team --client-id invoice-42 --sender alice \
  --text "invoice sent"
arned channel read --channel team --after 0 --limit 50
```

`POST /v1/channels/{channel}/messages` takes `client_id` plus any of `kind`,
`text`, `payment`, `notice`, `file`, and `ciphertext`. When a workspace is
configured the sender is the authenticated member and a conflicting `sender`
is `403 FORBIDDEN`. Without a workspace, `sender` is required. A duplicate
`client_id` with identical content returns the stored message with
`"duplicate": true`; different content is `409 CONFLICT`.
`GET /v1/channels/{channel}/messages?after=<seq>&limit=<n>` pages forward and
returns `next_cursor`.

What the log guarantees today:

- A sender retries with the same client ID and the message is stored once. The
  retry returns the original message instead of creating a duplicate.
- Members page through messages with a sequence cursor and can catch up after
  being offline. A cursor older than the channel retention window fails with
  `cursor_expired`, so the member restarts from the oldest available message.
- A message can carry text, a payment reference, a system notice, or a file
  pointer. File bytes stay off the channel; only the content hash and a
  retrieval pointer are stored.
- Retention is per channel. Expired messages are no longer returned.

The workspace page is **not end-to-end encrypted**: the browser passphrase
seals messages in the tab, but every member shares the same key and the node
still sees sender, order, and size. The channel group mode below is different:
keys and epoch secrets stay on each member's machine, so the node cannot read
the messages. `arned start` keeps the channel log and group documents under its
home and `arned devnet` under its data directory; `--ephemeral` keeps both in
memory.

### Encrypted channel groups

Each channel can have an MLS-style group: one epoch secret shared by the
members and rotated on every add, remove, or key update. Member keys and epoch
secrets stay on the members' machines; the node stores only the public member
list and the epoch secret sealed to each member, so it cannot read the channel.

```sh
ALICE=$(arned channel group keygen --id alice --out alice.key)
BOB=$(arned channel group keygen --id bob --out bob.key)
arned channel group create --channel team --member "$ALICE" --member "$BOB"

arned channel group join --channel team --id alice --key alice.key
arned channel group join --channel team --id bob --key bob.key

arned channel group seal --state team-alice.group --text "invoice 42 sent"
arned channel group open --state team-bob.group --ciphertext "<base64 from seal>"
```

`keygen` writes a private key file (`0600`) and prints a public token that is
safe to share. `join` fetches the group, proves the key belongs to that member,
and writes a state file with the member's keys and epoch secrets. Keep both
files private; re-run `join` to catch up after other members commit. A group is
only protected against future quantum computers when every member uses a token
from version 0.3.0 or later; remove a member with an older, shorter token and add
them again with a new one.

Adding and removing members works the same way from any member's state file:

```sh
CAROL=$(arned channel group keygen --id carol --out carol.key)
arned channel group join --channel team --id carol --key carol.key
arned channel group commit --state team-alice.group --action add --member "$CAROL"
arned channel group commit --state team-alice.group --action remove --member bob
arned channel group show --channel team
```

A removed member keeps the epochs it already saw, so old messages stay readable;
removal protects later epochs only. `update` replaces a member's key and rotates
the epoch. The group is not RFC 9420 on the wire. `arned start` keeps group
documents under its home and `arned devnet` under its data directory, so they
survive a restart; `--ephemeral` keeps them in memory. Use the workspace
passphrase for the chat page.

`commit` actions are `add`, `remove`, and `update`; `update` rotates one
member's keys. Messages sealed before a commit stay readable, so removal
protects later messages only. Group documents hold no keys, so the node can
store them.

## 15. Private payments (shielded pool)

The shielded pool hides the amount and the asset of a payment. The recipient's
owner key is public, and the node stores a note record per output, but nobody
reading the chain learns what was sent or how much.

Move funds in, around, and out of the pool:

```sh
arned shielded keys --mnemonic "$MNEMONIC"
arned shielded deposit --mnemonic "$MNEMONIC" --asset arce:devnet --amount 10
arned shielded notes --mnemonic "$MNEMONIC"
arned shielded send --mnemonic "$MNEMONIC" --asset arce:devnet --amount 4 \
  --to <recipient owner key> --to-incoming <recipient incoming key>
arned shielded scan --mnemonic "$MNEMONIC"
arned shielded withdraw --mnemonic "$MNEMONIC" --asset arce:devnet --amount 3 \
  --to arce-devnet1...
```

`deposit` is the only step with a public amount, because it debits your public
balance. `send` hides both ends and the amount, and `withdraw` publishes the
amount again when the funds land in a public balance. Give the recipient both
keys from `shielded keys`: the 48-byte owner key authorizes spends and the
incoming key decrypts the note. The incoming key is long (2,432 hex
characters); an older 64-character one still works, without post-quantum
protection.

When you receive a note, run `shielded scan`. It asks the node for the notes
addressed to your owner key, decrypts each envelope with your incoming key, and
adds it to your local file.

The wallet page at `/wallet` does the same without a terminal. Open the
“Private pool” card to find three forms: **Shield**, **Send privately**, and
**Unshield**. The card shows your owner and incoming keys with copy buttons so
you can hand them to a sender, lists every note this browser can read, and adds
up your shielded total per asset. Proving happens in the page and takes about a
second per output; the recovery phrase never leaves the browser.

Notes live in `shielded-notes-<owner prefix>.json` in the current directory, one
file per shielded key, mode `0600`; `--file` overrides the path. That file holds
the note randomness, so back it up with the mnemonic: losing it means losing the
funds even though the node still stores the ciphertext. Notes are local to the
machine and network; the node never sees your keys.

Limits to know:

- One transaction spends at most 8 notes. Payments use your largest notes
  first, so this only matters when a balance is spread over many small notes.
  Then merge them first; each round folds up to 8 notes into one:

  ```sh
  arned shielded consolidate --mnemonic "$MNEMONIC" --asset arce:devnet
  ```

  In the browser wallet, press **Merge notes** on the private pool card. It
  appears only when an asset is split across several notes.
- Change comes back to you as a fresh note, so `notes` shows the new balance.
- The pool hides value, not the fact that a note exists or that it was spent.
  The recipient's owner key is visible.
- Every new note, including your change, costs 100 times the base fee: 0.001
  ARCE each at the default fee. Nodes must check a 7.4 KiB proof for each one. A
  withdrawal of whole notes, with no change, costs the ordinary fee.

The pool's per-asset reserves are public at `GET /v1/shielded/reserves`, and a
single note record is at `GET /v1/shielded/notes/{commitment}`.

### Prove an amount without revealing it

An auditor, lender, or counterparty sometimes needs to know that your private
balance is at least (or at most) some amount, not the amount itself. Ask them
for a context, such as their name and a fresh number, then prove it over every
unspent note of the asset:

```sh
arned shielded prove-threshold --mnemonic "$MNEMONIC" --asset arce:devnet \
  --at-least 12 --context "acme-audit:4821" > proof.json
```

Send them `proof.json`. It names your notes and holds the proof, not the
amounts. They check it against the chain with the bound and context they asked
for:

```sh
arned shielded verify-threshold --proof proof.json --at-least 12 \
  --context "acme-audit:4821"
# valid: the 2 notes hold at least 12.00000000 ARCE in total
```

- The proof shows only that the claim holds. It fails for any other bound,
  context, set of notes, or network, so it can't be passed on to someone else.
- Only the notes' owner can make it: it is signed with your spend key, which a
  sender of the notes doesn't have. It doesn't reveal anything that would let
  the verifier see when you later spend the notes.
- If you spend one of the notes, the proof stops counting.
- You can't prove a claim that isn't true: the command refuses.
- Use `--at-most` for an upper bound, and `--note <commitment>` (repeatable)
  to prove about specific notes instead of a whole asset. One proof covers up
  to 16 notes; merge them first if you have more. A proof is about 7.5 KiB.

## 16. Governance

ARCE holders with bonded stake can propose, vote on, and execute parameter,
treasury, asset-policy, and code-upgrade changes. Proposals are ordinary signed
transactions, so the CLI and either SDK drive them.

Start by bonding stake; voting power comes from bonded stake plus any stake
delegated to you:

```sh
arned stake bond --mnemonic "$MNEMONIC" --amount 50
```

Open a proposal. The deposit is escrowed and returned when the proposal passes,
is rejected, or is cancelled before anyone votes:

```sh
arned governance submit --mnemonic "$MNEMONIC" --kind parameter \
  --title "lower the base fee" --deposit 1 --activation-height 900 \
  --action '{"type":"set_parameter","params":{"name":"base_fee","value":1000}}'
```

The command prints the proposal ID. Inspect proposals at any time:

```sh
arned governance params
arned governance proposals --status voting
arned governance show --id <proposal-id>
```

When the deposit period ends, voting opens. Cast one ballot:

```sh
arned governance vote --mnemonic "$MNEMONIC" --id <proposal-id> --option yes
```

After the voting period, a passed proposal enters a timelock; anyone may queue
and then execute it once the timelock ends:

```sh
arned governance queue --mnemonic "$MNEMONIC" --id <proposal-id>
arned governance execute --mnemonic "$MNEMONIC" --id <proposal-id>
```

The proposer may cancel before execution. The deposit is refunded only if
nobody voted.

Defaults are a 1 ARCE minimum deposit (it doubles for every 25 unfinished
proposals), a 3-day deposit period, a 7-day voting
period, and a 2-day timelock, so plan for waits. A ballot is capped at 10% of
total power (`max_voter_bps`) and a quorum of 20% must participate. A one-person
network cannot pass anything until the parameters change.

Treasury spending needs a budget first. A treasury proposal sets one, then a
second treasury proposal spends inside it:

```sh
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "grants budget" --deposit 1 --activation-height 900 \
  --action '{"type":"set_treasury_budget","params":{"category":"grants","asset":"arce:devnet","limit":50000000000}}' --wait
arned governance submit --mnemonic "$MNEMONIC" --kind treasury \
  --title "first grant" --deposit 1 --activation-height 900 \
  --action '{"type":"treasury_spend","params":{"category":"grants","asset":"arce:devnet","to":"arce-devnet1...","amount":10000000000}}' --wait
```

Budgets are cumulative per category and asset, so the second spend counts
against the first. A category with no budget, or a spend that would cross its
limit, fails with `LIMIT_EXCEEDED` and moves nothing.

`execute_proposal` succeeds even when an action fails: the proposal is recorded
as `failed` with an error code in `execution_error`, partial changes are rolled
back, and a `proposal_failed` event carries the full message.
