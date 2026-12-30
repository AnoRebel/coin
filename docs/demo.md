# Try it

Everything on this page runs against a node you control, from a terminal. The
panel below reads a running node directly in the browser, so you can watch
blocks, assets, and governance parameters change as you work through the
recipes. For end-to-end business scenarios built from these pieces, see
[real-world use cases](use-cases.md), or run the
[simulations](use-cases.md#see-it-run): seven stories you can click through, from a
payroll to a cooperative's vote.

<client-only>
  <demo-network></demo-network>
</client-only>

Nothing here is audited or suitable for real money.

## 1. Start a sandbox

Two commands are enough. With Docker Compose, from the repository root:

```sh
docker compose -f deploy/docker-compose.yml up --build
```

Or install the Go node and run it in memory:

```sh
make install
arned devnet --ephemeral --allow-origin http://localhost:3000
```

The Python parity node runs the same ledger and API:

```sh
uv run arne devnet --ephemeral
```

The node prints its funder and faucet addresses. The funder (account index 0)
holds 1,000 ARCE; the faucet (index 1) hands out devnet funds. Use the mnemonic
the node printed for both accounts.

Then open <http://127.0.0.1:8080/wallet> for a self-custody wallet served by the
same node: create a wallet, press "Get devnet funds", and send a payment without
copying a mnemonic into a terminal. Its "Private pool" card also shields a
balance, sends a private note, and unshields again, all proved in the browser.
The explorer is at `/explorer`, and `/workspace` is the team page: channels,
invoices, payroll, roles, and audit.

Set these shell variables once so the rest of the page works unchanged:

```sh
export MNEMONIC="<the devnet mnemonic>"
export ALICE=$(arned wallet address --mnemonic "$MNEMONIC")
# A second organisation with its own keys, funded from the faucet below.
export BOB_MNEMONIC=$(arned wallet new --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["mnemonic"])')
export BOB=$(arned wallet address --mnemonic "$BOB_MNEMONIC")
export API=http://127.0.0.1:8080
```

## 2. A payment, end to end

```sh
arned status
arned faucet --address "$BOB" --wait
arned balance --address "$BOB" --asset arce:devnet
arned pay --mnemonic "$MNEMONIC" --to "$BOB" --asset arce:devnet \
  --amount 12.5 --memo "invoice 42" --wait
arned balance --address "$BOB" --asset arce:devnet
curl -s "$API/v1/transactions/<hash>" | python3 -m json.tool
```

You should see the balance move by 12.5 ARCE and a receipt with `success`,
`fee`, `events`, and the block height. `arned pay` prints the transaction hash;
paste it into the last command.

## 3. Prove a balance

```sh
arned proof --address "$BOB" --asset arce:devnet
```

The response is a sparse Merkle proof: the key, value, terminal, and the
sibling hashes from the leaf to the root. Compare the state root with
`GET /v1/status`.

## 4. Private memos

```sh
arned memo pub --mnemonic "$BOB_MNEMONIC"
arned memo seal --recipient <bob-memo-public-key> --text "wire reference 9981"
arned memo open --mnemonic "$BOB_MNEMONIC" --sealed <sealed-hex>
```

The public key is 2,432 characters long, because it protects memos against
future quantum computers. Memos are opt-in: attach the sealed value with `--memo-to <bob-public-key>` on
`arned pay`. The plaintext never reaches the chain or the API.

## 5. Private payments (shielded pool)

Deposit into the pool, send a hidden note, and withdraw back to a public
balance. Both sides need their shielded keys first:

```sh
arned shielded keys --mnemonic "$MNEMONIC"
arned shielded keys --mnemonic "$BOB_MNEMONIC"
arned shielded deposit --mnemonic "$MNEMONIC" --asset arce:devnet --amount 10
arned shielded notes --mnemonic "$MNEMONIC"
arned shielded send --mnemonic "$MNEMONIC" --asset arce:devnet --amount 4 \
  --to <bob-owner-key> --to-incoming <bob-incoming-key>
arned shielded scan --mnemonic "$BOB_MNEMONIC"
arned shielded withdraw --mnemonic "$BOB_MNEMONIC" --asset arce:devnet \
  --amount 4 --to "$BOB"
```

Only the deposit and the withdrawal show an amount; the transfer between notes
hides both the amount and the asset. `shielded scan` collects what Bob received:
it lists the notes addressed to his owner key and decrypts them locally.
`shielded notes` reads his file (`shielded-notes-<owner prefix>.json`, mode
`0600`), so keep it with the mnemonic. Watch the
pool's public reserves while you work:

```sh
curl -s "$API/v1/shielded/reserves"
```

## 6. Escrow, intents, and subscriptions

```sh
arned escrow create --mnemonic "$MNEMONIC" --beneficiary "$BOB" \
  --asset arce:devnet --amount 5 --timeout $(( $(date +%s) + 86400 )) --wait
```

Read `escrow_created.id` from the receipt returned by
`curl -s "$API/v1/transactions/<hash>"`, then inspect or close it:

```sh
arned escrow show --id <escrow-id>
arned escrow release --mnemonic "$MNEMONIC" --id <escrow-id> --wait
```

A payee requests money with a signed intent; the payer pays it by ID, so the
recipient, asset, and amount cannot drift:

```sh
arned intent create --mnemonic "$BOB_MNEMONIC" \
  --asset arce:devnet --amount 4 --reference invoice-1001 --wait
arned intent link --id <intent-id>
arned pay --mnemonic "$MNEMONIC" --intent <intent-id> --wait
```

Recurring charges are authorized by the payer and pulled by the payee:

```sh
arned subscription create --mnemonic "$MNEMONIC" --payee "$BOB" \
  --asset arce:devnet --amount-per-period 2 --period 2592000 --total-cap 12 --wait
arned subscription charge --mnemonic "$BOB_MNEMONIC" --id <subscription-id> --wait
arned subscription cancel --mnemonic "$MNEMONIC" --id <subscription-id> --wait
```

## 7. Allowances and batch payments

A batch pays many people in one transaction, from a CSV file with a header:

```sh
printf 'name,to,amount,memo\nBob,%s,12.5,rent\nBob again,%s,8,lunch\n' "$BOB" "$BOB" > payments.csv
arned batch --mnemonic "$MNEMONIC" --file payments.csv --asset arce:devnet --wait
```

An allowance lets another key spend up to a limit until an expiry. It has no CLI
command yet, so it runs from the SDK:

```go
approve := arne.Allowance{Spender: bob, Asset: "arce:devnet", Amount: 500_000_000,
    ExpiresAt: uint64(time.Now().Add(24 * time.Hour).Unix())}
```

See [developer guide](developer-guide.md#sdks) for the `Allowance`,
`AllowanceTransfer`, and `Batch` payloads in Go and Python. A batch is either
`atomic` (all items apply or none) or `best_effort` with one `batch_item` event
per item.

## 8. Your own asset

```sh
arned asset register --mnemonic "$MNEMONIC" --id eur:devnet \
  --symbol EUR --name "Demo Euro" --decimals 2 --policy capped --max-supply 1000000
arned asset list
```

Mint and burn with a signed transaction through either SDK, then pay in it with
`--asset eur:devnet`. Fees can be paid in any registered asset; the node
converts at the on-chain reserve rate.

## 9. Team channels

```sh
arned channel publish --channel team --client-id invoice-42 \
  --sender alice --text "invoice sent"
arned channel read --channel team --after 0 --limit 50
```

Publishing the same `client-id` twice returns the stored message with
`"duplicate": true` instead of creating a second one. `arned devnet` writes
channels under `<data-dir>/state/channels` and `arned start` under
`<home>/state/channels`; `--ephemeral` keeps them in memory. Channels are not
end-to-end encrypted.

## 10. Governance

Bond native ARCE to gain voting power. Two stakeholders are needed for a ballot
to reach quorum because one ballot is capped at 10% of total power:

```sh
arned stake bond --mnemonic "$MNEMONIC" --amount 50 --wait
arned faucet --address "$BOB" --wait
arned stake bond --mnemonic "$BOB_MNEMONIC" --amount 50 --wait
arned governance params
```

Submit a parameter change:

```sh
arned governance submit --mnemonic "$MNEMONIC" --kind parameter \
  --title "lower the base fee" --deposit 1 --activation-height 900 \
  --action '{"type":"set_parameter","params":{"name":"base_fee","value":1000}}'
arned governance proposals
arned governance show --id <proposal-id>
arned governance vote --mnemonic "$MNEMONIC" --id <proposal-id> --option yes
```

Deposit and voting periods default to days. For a fast end-to-end run, start a
test node with shorter `governance.Params`, then `queue` and `execute` after the
timelock. See [user guide](user-guide.md#16-governance) for the full
lifecycle and the refund rules.

## 11. Watch the network

Server-sent events stream blocks, transactions, and channel messages:

```sh
curl -N "$API/v1/events?stream=blocks"
curl -N "$API/v1/events?stream=transactions"
curl -N "$API/v1/events?stream=messages&channel=team"
```

`Last-Event-ID` resumes after the last event you saw. Webhooks deliver the same
events with an Ed25519 signature over `<timestamp>\n<body>`; see
[integration guide](integration-guide.md#10-webhooks-and-connectors).

## 12. Interoperability and compliance

A connector describes its versions, assets, and health in a handshake file;
`negotiate` picks the highest common version and returns the session:

```sh
cat > handshake.json <<'JSON'
{
  "adapter": {
    "name": "iso20022", "versions": [1, 2],
    "assets": ["arce:devnet", "eur:devnet"], "health": "healthy"
  },
  "request": { "versions": [2], "assets": ["eur:devnet"], "network": "arne:devnet" }
}
JSON
arned connector negotiate --file handshake.json
```

The ISO 20022, ILPv4/Open Payments, EVM bridge, reconciliation, and compliance
adapters are libraries an embedding service calls. They do not move ledger
balances on their own; `arned connector settle` is the one command that turns a
`pacs.008` into a ledger transfer. See [connectors](connectors.md) for what
each one covers.

## 13. Backup, restore, and snapshots

```sh
arned snapshot create --data-dir .arne-devnet --out demo.snapshot
arned snapshot verify --in demo.snapshot
arned snapshot restore --in demo.snapshot --data-dir .arne-restored
ARNE_BACKUP_PASSPHRASE=change-me arned backup --home .arne-devnet --out demo.backup
ARNE_BACKUP_PASSPHRASE=change-me arned restore --home .arne-restored-2 --in demo.backup
```

Stop the node before snapshotting or backing up. A snapshot verifies its
digest, block chain, transaction roots, and state root before restoring; a
tampered file is refused.

## 14. Query it without the CLI

Every read above is also REST, and the full OpenAPI document is browsable at
<https://coin.anorebel.net/api>:

```sh
curl -s "$API/v1/status"
curl -s "$API/v1/assets?limit=10"
curl -s "$API/v1/blocks?limit=5"
curl -s "$API/v1/governance/params"
```

See [API reference](api-reference.md) for filters, pagination, error codes,
and the JSON-RPC methods.

## What is not a live demo

MLS group messaging is available from the CLI (`arned channel group`), not in
the browser workspace. A Helm chart ships for the node and connector; the
Terraform plan is a provider-agnostic skeleton, and automatic validator key
rotation is not built. The shielded pool is live in the CLI and the browser
wallet, but limited: range proofs are about 7.4 KiB per output, inputs are
named by commitment, and there is no third-party audit.
The explorer, the browser wallet, the team workspace, and the read-only API are
live on every node. Each guide marks what is real, and the code wins over the
docs.
