# API reference

The same OpenAPI document is rendered interactively with Scalar at
<https://coin.anorebel.net/api>.

Protocol `arne/1`, API `v1`, transaction version `1`.

- Base URL: `http://127.0.0.1:8080`
- Request body limit: 2 MiB
- Content types: `application/json`, `application/cbor`
- Errors: `{"error": {"code": "...", "message": "..."}}`
- Auth: `Authorization: Bearer <key or JWT>` on protected operations; reads are public
- gRPC: the same API as `arne.v1.NodeService` when the node runs with
  `--grpc-listen` (see [gRPC](#grpc))

Every node also serves a read-only HTML explorer at `/explorer` (and `/`
redirects to it) and a self-custody wallet at `/wallet`. Neither is part of this
document: they call the same public `/v1` endpoints, and the wallet's only write
is a signed transaction. See
[operator guide](operator-guide.md#read-only-explorer) and
[operator guide](operator-guide.md#self-custody-wallet).

## Authentication

Reads are public. These operations require a credential when the node has one
configured:

| Operation | Scope |
| --- | --- |
| `POST /v1/transactions` | `write` |
| `POST /v1/transactions/simulate` | `write` |
| `POST /rpc` (`arne_sendRawTransaction`) | `write`; workspace `payment.write` with target `/rpc` |
| `POST /v1/faucet` | `write` |
| `POST /v1/blocks/produce` | `admin` |
| `/v1/workspace*` | workspace principal key |
| `/v1/audit/grants*` | workspace owner |

Credentials are checked in this order:

1. **API key** — `--api-key key=read,write[,admin]`. Send it as
   `Authorization: Bearer <key>`. `admin` implies `write` and `read`.
2. **OIDC access token** — when `--oidc-issuer`, `--oidc-audience`, and
   `--oidc-jwks` are set. The node accepts RS256 JWTs whose `kid` is a named RSA
   key in the static JWKS file, whose `iss` and `aud` match exactly, and whose
   `sub` is non-empty. Expired tokens and tokens before `nbf` are rejected, as
   are `alg: none`, HS256, and unknown keys. Scopes come from the `scope` string
   and the `scp` string or array.
3. **Mutual TLS** — with `--tls-client-ca`, a client certificate verified
   against that bundle authenticates the caller as admin on
   `POST /v1/blocks/produce`. It does not grant `write` or `read`.

A missing or invalid credential is `401 UNAUTHORIZED`; a valid credential
without the required scope is `403 FORBIDDEN`. When no credential is configured
the API is open, which is the devnet default, except that admin routes outside
devnet return `401 AUTH_REQUIRED`. A bearer token for a workspace principal
authenticates as that member with `read` and `write` but never `admin`.

`--rate-limit` applies per full credential identity (kind plus the full SHA-256
digest for an API key) and falls back to the connection address for anonymous
requests. Exceeding it returns `429 RATE_LIMITED`. The node uses the connection
address and does not read `X-Forwarded-For`, so anonymous callers behind a
proxy share one budget; enforce per-client limits at the proxy or bind the API
to localhost. The Python node limits by client address only. Each limiter keeps
at most 65,536 entries, drops entries once they have been idle long enough to
refill completely, and when full drops the least recently used entry. A caller
at the cap gets a fresh burst rather than being refused.

## REST `/v1`

`GET /v1/openapi.json` serves the OpenAPI 3.1 document for this API. The same
file is committed at `spec/openapi/openapi.json`, and a contract test fails when the
document and the live routes disagree. The document regenerates nothing at
runtime: rebuild the node after editing it.

List endpoints share one pagination shape:

- `limit` is the page size, capped at 1,000.
- `cursor` is the opaque `next_cursor` from the previous page and is exclusive.
- `order` is `asc` or `desc`; the default is `desc` (newest or highest first).
- `next_cursor` appears only when another page exists.
- Unknown query parameters are rejected with `400 INVALID_ARGUMENT`, so a
  misspelled filter never silently returns unfiltered data.

### Health and discovery

| Method | Path | Description |
| --- | --- | --- |
| GET | `/v1/health` | `200 {"status":"ok","height":N}`; `503` with `"status":"halted"` |
| GET | `/v1/openapi.json` | OpenAPI 3.1 description of every public route |
| GET | `/v1/version` | `{"protocol":"arne/1","tx_version":1,"api":"v1","cbor":"deterministic","state":"smt-sha256"}` |
| GET | `/v1/status` | Node status |
| GET | `/v1/webhooks/key` | `{"algorithm":"ed25519","public_key":"…"}`, or `404 NOT_FOUND` when webhooks are disabled |

`/v1/status` response:

```json
{
  "network": "arne:devnet", "chain": "arne-devnet-1",
  "height": 42, "state_root": "…64 hex…", "time": 1793151119,
  "mempool": 0, "devnet": true, "protocol_version": "arne/1",
  "signature_suites": ["ed25519-v1"]
}
```

`halted` is present only when the node halted, with the reason.

### Workspace roles and audit

Enable with `--workspace <file>`. When enabled, every workspace/payment request
needs `Authorization: Bearer <key>` where the key appears in the file's
`principals` map. Without a workspace these routes behave as before
(`/v1/workspace*` returns `404`).

| Method | Path | Permission | Description |
| --- | --- | --- | --- |
| GET | `/v1/workspace` | authenticated | Caller identity, role, and permission list |
| GET | `/v1/workspace/members` | `member.read` | `{"items":[{"id","role"}…]}` |
| PUT | `/v1/workspace/members/{id}` | `member.manage` | Body `{"role":"owner\|admin\|member\|auditor"}` |
| DELETE | `/v1/workspace/members/{id}` | `member.manage` | `204`; also drops that member's principals |

Membership writes accept `Idempotency-Key`; see [Idempotency](#idempotency).
| GET | `/v1/workspace/audit?after=N&limit=M` | `audit.read` | Audit entries with `seq > after` |

Roles and permissions:

| Permission | owner | admin | member | auditor |
| --- | --- | --- | --- | --- |
| `channel.read` | yes | yes | yes | yes |
| `channel.write` | yes | yes | yes | — |
| `channel.manage` | yes | yes | — | — |
| `payment.read` | yes | yes | yes | yes |
| `payment.write` | yes | yes | yes | — |
| `member.read` | yes | yes | yes | yes |
| `member.manage` | yes | yes | — | — |
| `settings.manage` | yes | — | — | — |
| `audit.read` | yes | yes | — | yes |

Audit entry:

```json
{"seq":3,"time":1793441482,"actor":"alice","action":"member.manage",
 "target":"bob","result":"ok","detail":"member -> admin"}
```

`result` is `ok`, `accepted`, or `denied`. Denied permission checks are audited
too. Only an owner may change or remove an owner; the last owner cannot be
removed or demoted (`409 LAST_OWNER`).

### Auditor access grants

When a workspace is configured, auditors are restricted to the assets and time
window granted to them. Other roles are not scoped here. Grants are stored in
`--audit-grants <file>`; without that flag they live in memory and are lost on
restart. Every check, allowed or denied, is appended to `<file>.log.jsonl`.

| Method | Path | Permission | Description |
| --- | --- | --- | --- |
| GET | `/v1/audit/grants` | `audit.read` | Auditors see their own grants; others see all |
| POST | `/v1/audit/grants` | `settings.manage` | Create a grant; owner only |
| DELETE | `/v1/audit/grants/{id}` | `settings.manage` | Revoke a grant; `204` |
| GET | `/v1/audit/grants/log?after=N&limit=M` | `settings.manage` | Access log; owner only |

Create body:

```json
{"auditor":"dave","assets":["usd:devnet"],"from":1790000000,"until":1798000000,"purpose":"Q1 audit"}
```

`from`/`until` are unix seconds and the window is half-open: `from <= t < until`.
`assets` is 1–32 asset IDs, deduplicated and sorted. `purpose` is required (1–256
characters). The grant ID is deterministic: the first 16 bytes of
`SHA-256("arne-grant-v1" || 0 || auditor || 0 || purpose || 0 || from || 0 || until || 0 || sorted-assets)`.
Recreating an identical grant returns `409 GRANT_EXISTS`.

Access log entry:

```json
{"seq":4,"time":1793441500,"auditor":"dave","action":"access",
 "grant":"62be2c5fb24b575b5cc9bd5227f1d216","asset":"usd:devnet","result":"allowed"}
```

`result` is `allowed`, `no-grant`, `expired`, `not-yet-active`, or
`out-of-scope`; lifecycle events use `action` `grant`/`revoke`. An auditor read
outside scope returns `403 AUDIT_SCOPE` and is logged.

### Assets

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/assets` | `limit`, `cursor`, `order`, `class`, `issuer` | Filtered, paginated assets |
| GET | `/v1/assets/{asset-id}` | — | One asset, or `404 UNKNOWN_ASSET` |
| GET | `/v1/supply/{asset-id}` | — | `{"asset":"…","supply":N,"burned":N}` |

`cursor` is the last asset ID of the previous page; `class` matches the exact
asset class (`fiat`, `crypto`, `stablecoin`, …) and `issuer` matches the issuing
address exactly.

Asset object:

```json
{
  "id": "usd:devnet", "class": "fiat", "symbol": "USD", "name": "Demo US Dollar",
  "decimals": 2, "policy": "capped", "max_supply": 10000000000,
  "issuer": "arce-devnet1…", "metadata": {"iso4217": "USD"},
  "registered": 0, "supply": 0, "burned": 0
}
```

Asset ID shape: `^[a-z][a-z0-9]{1,15}:[a-z0-9][a-z0-9/-]{0,63}$`, and the suffix
must match the network short name (`devnet`, `mainnet`, `testnet`, or the
consortium name).

### Shielded pool

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/shielded/reserves` | — | `{"reserves":[{"asset":"…","amount":N}]}`, one entry per asset held by the pool |
| GET | `/v1/shielded/notes` | `owner`, `after`, `limit` | Notes addressed to one owner key, paged by commitment |
| GET | `/v1/shielded/notes/{commitment}` | — | One stored note record, or `404 UNKNOWN_NOTE` |
| GET | `/v1/shielded/circuits` | `height` | Every committed circuit, or the highest circuit active at `height` as `{"circuit":…}` |
| GET | `/v1/shielded/circuits/{version}` | — | One committed circuit, or `404 UNKNOWN_CIRCUIT` |
| GET | `/v1/shielded/policy` | — | The committed shielded-transfer policy and the version active now, or `{"policy":null}` |
| POST | `/v1/shielded/threshold/verify` | — | Check that notes hold at least or at most an amount, without learning it |

A commitment is a 48-byte compressed G1 point in lowercase hex. The note record
returns `commitment`, `asset`, `owner`, `cv`, `d`, `enc` (hex), and `spent`. The
list takes `owner` as a 48-byte point and returns `notes` plus `next_cursor`
(empty on the last page); pass it back as `after`.

`/threshold/verify` takes `{commitments, direction, bound, context, proof}`:
up to 16 note commitments (hex, in the order the proof was made for),
`direction` `at_least` or `at_most`, `bound` in base units, and `proof` hex
from `arned shielded prove-threshold`. The node reads each note's `cv` and owner
from the chain and binds its own network. It answers `200` with `valid` and,
when false, a `reason`: notes with different owners or assets, a spent note, or
a proof that does not show the claim. Totals are never returned. An unknown
note is `404 UNKNOWN_NOTE`.

A circuit record returns `version`, `digest`, `activated_at`, and
`deprecated_at` (0 when still current). The digest is the verification-key
commitment: a SHA-256 over the curve, range width, domains, generator labels,
and proof kinds. Proofs name the version they were made for, and the node
refuses one whose version it has not committed. `?height=N` answers which
circuit a new proof should target at that height; deprecated circuits still
verify their historical proofs and stay retrievable by version.
Reads are public like the rest of `/v1`; they expose the owner key, which the
protocol treats as public, never the amount.

The policy endpoint returns the exact JSON document governance committed under
`policy`, plus `active`, the version in force at the current height (or `null`
before activation). When no policy is set the body is `{"policy":null}`. A
policy can attach `attestation:<64-hex Ed25519 key>` requirements to `shield`,
`shielded_transfer`, or `unshield`; a transaction supplies signatures in its
optional `compliance` array. Missing or invalid signatures fail with
`COMPLIANCE_REQUIRED` or `INVALID_ATTESTATION`, and deny or hold rules fail with
`POLICY_DENIED` or `POLICY_HOLD` before any balance moves.

### Accounts

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/accounts/{address}` | — | Balances, nonce, auth |
| GET | `/v1/accounts/{address}/proof` | `asset` | State proof for a balance, or the nonce if `asset` is omitted |
| GET | `/v1/accounts/{address}/transactions` | `limit` (1–200, default 50), `cursor` | The account's transactions, newest first |
| GET | `/v1/proofs/{key}` | — | Proof for any namespaced state key (the key may contain `/`) |

```json
{
  "address": "arce-devnet1…", "exists": true, "nonce": 3,
  "auth": "ed25519-v1", "balances": {"arce:devnet": 123456789}
}
```

`/transactions` lists every retained transaction the account signed, failed
ones included because they still pay a fee, and every transaction whose events
name it, such as an incoming transfer or a subscription charge. Each item is a
receipt plus the block `time`, its `index` in the block, and the `signer`.
Pass `next_cursor` back as `cursor` for older entries; it is absent on the last
page. A node started with `--keep-blocks` only answers for the blocks it keeps.

```json
{
  "items": [
    {
      "hash": "1240de86…", "height": 42, "index": 0, "time": 1795724236,
      "signer": "arce-devnet1qx8e…", "success": true,
      "fee": 1000, "fee_asset": "arce:devnet",
      "events": [{"type": "transfer", "attrs": {"from": "arce-devnet1qx8e…",
        "to": "arce-devnet1qygq…", "asset": "arce:devnet", "amount": "10000000000"}}]
    }
  ],
  "next_cursor": "41-0"
}
```

Unknown accounts return `200` with `"exists": false` and empty balances; they are
not an error.

Proof shape:

```json
{
  "key": "balance/arce-devnet1…/arce:devnet",
  "value": "0000001792f86480", "included": true,
  "depth": 6, "terminal": "…64 hex…",
  "siblings": ["…64 hex…", "…"]
}
```

`value` is hex of the stored bytes. `included: false` with a valid proof shows the
key is absent at the returned `state_root`. If `terminal` is not all zeros, the
path ends at another key's leaf, and the proof also has `leaf_path` and
`leaf_value` (that leaf's path and value hash). Check that they hash to
`terminal`, that `leaf_path` shares the first `depth` bits of your key's path,
and that it is not your key's path. Without those checks, a key that exists can be
made to look absent.

### Escrows and allowances

| Method | Path | Description |
| --- | --- | --- |
| GET | `/v1/escrows/{id}` | Escrow object, or `404 ESCROW_NOT_FOUND` |
| GET | `/v1/intents/{id}` | Payment intent, or `404 INTENT_NOT_FOUND` |
| GET | `/v1/subscriptions/{id}` | Recurring authorization, or `404 SUBSCRIPTION_NOT_FOUND` |
| GET | `/v1/transfers/{hash}` | Indexed payment transfer, or `404 TRANSFER_NOT_FOUND` with the `chain` and the `block_time` of the node's latest block. Once that is past a transaction's `expires_at`, the transfer never happened and never will |
| GET | `/v1/allowances/{owner}/{spender}/{asset}` | `{"owner","spender","asset","remaining","expires_at"}` |

```json
{
  "id": "esc_…", "payer": "…", "beneficiary": "…", "arbiter": "…",
  "asset": "arce:devnet", "amount": 5000000000, "timeout": 1793237519,
  "status": "open", "created_at": 1793151119
}
```

`status` is `open`, `released`, or `refunded`.

### Governance

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/governance/params` | — | Live governance parameters |
| GET | `/v1/governance/proposals` | `limit`, `cursor`, `order`, `status` | Proposals, newest first by default |
| GET | `/v1/governance/proposals/{id}` | — | One proposal, or `404 PROPOSAL_NOT_FOUND` |

Reads are open; there is no write route. Submit, vote, queue, execute, and
cancel with the signed transactions `submit_proposal`, `vote_proposal`,
`queue_proposal`, `execute_proposal`, and `cancel_proposal`.

The node keeps every open proposal and the 100 most recent finished ones; use an
indexer for older history. `limit` is 1–500 (default 50), `cursor` is the exclusive proposal ID from the
previous page, and `status` is one of `deposit`, `voting`, `passed`, `rejected`,
`timelock`, `executed`, `cancelled`, or `failed`. A proposal ID is always 32
lowercase hex characters.

Proposal object:

```json
{
  "id": "6f1c…32-hex", "network": "arne:devnet", "kind": "parameter",
  "proposer": "arce-devnet1…", "nonce": 3, "title": "lower the base fee",
  "actions": [{"type": "set_parameter", "params": {"name": "base_fee", "value": 1000}}],
  "deposit": 100000000, "status": "voting",
  "created_at": 1760000000, "voting_start": 1760259200, "voting_end": 1760864000,
  "timelock_end": 0, "activation_height": 900,
  "total_power": 6000000000, "yes": 3000000000, "no": 0, "abstain": 0,
  "votes": {"arce-devnet1…": {"option": "yes", "weight": 3000000000, "at": 1760300000}},
  "refunded": false
}
```

Vote weight is derived on chain from bonded stake and delegations, never from
the transaction.

### Validators

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/validators` | — | The consensus validator set at the latest committed height |

The set comes from the node's CometBFT, not from a second registry, so it
matches what consensus is using. A node without a consensus engine, such as the
devnet ledger loop, returns `503 UNAVAILABLE`.

```json
{
  "height": 42, "total": 2,
  "items": [
    {"address": "ABC…", "pub_key_type": "tendermint/PubKeyEd25519",
     "pub_key": "…base64…", "voting_power": 10, "proposer_priority": 0}
  ]
}
```

### Staking

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/staking/accounts/{address}` | — | Bonded stake, delegation, and pending unbonds |

```json
{
  "address": "arce-devnet1…", "stake": 500000000,
  "delegation": "arce-devnet1…",
  "unbonding": [{"amount": 100000000, "release": 1762000000}]
}
```

`stake` is bonded native ARCE in base units, `release` is the Unix time when an
unbond becomes withdrawable, and `delegation` is omitted when the account votes
for itself. The position comes from the ledger, so the route works on a node
without a consensus engine. Bond, unbond, delegate, and withdraw with the
signed transactions `bond`, `unbond`, `delegate`, and `withdraw_unbonded`.

### Blocks and transactions

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/blocks` | `limit` (default 50), `cursor`, `order`, `sort`, `proposer` | Paginated blocks |
| GET | `/v1/blocks/{height}` | — | One block, or `404 BLOCK_NOT_FOUND`; `410 PRUNED` outside the retention window |
| GET | `/v1/transactions/{hash}` | — | Receipt, or `404 TX_NOT_FOUND` |
| GET | `/v1/transactions/{hash}/status` | — | Deprecated alias of the receipt; sends `Deprecation`, `Sunset`, and `Link` headers |

`/v1/blocks` sorts by `height` only (`sort=height`); `cursor` is the last
returned height and is exclusive in either direction. `proposer` matches the
block proposer address exactly. The deprecated status alias has the same body
as `/v1/transactions/{hash}`; its `Sunset` header is
`Tue, 04 May 2027 00:00:00 GMT` and `Link` points at the successor.

Block page:

```json
{"items": [{"height": 7, "hash": "…", "proposer": "…", "…": "…"}],
 "next_cursor": 5}
```

Block:

```json
{
  "height": 7, "hash": "…", "time": 1793151119, "proposer": "arce-devnet1…",
  "prev_root": "…", "state_root": "…", "tx_root": "…",
  "tx_hashes": ["…"], "cursor": 6
}
```

Receipt:

```json
{
  "hash": "…", "height": 7, "success": true,
  "fee": 1000, "fee_asset": "arce:devnet",
  "events": [{"type": "transfer", "attrs": {"from": "…", "to": "…", "asset": "arce:devnet", "amount": "1250000000"}}]
}
```

Failures add `"code"` and `"error"`.

### Channel messages

| Method | Path | Query | Description |
| --- | --- | --- | --- |
| GET | `/v1/channels/{channel}/messages` | `after`, `limit` (default 100, max 500) | Page messages after an exclusive sequence cursor |
| POST | `/v1/channels/{channel}/messages` | — | Publish one message; accepts `Idempotency-Key` |

`POST` body:

```json
{"client_id": "invoice-42", "text": "invoice sent"}
```

`sender` is optional only when no workspace is configured; a workspace member
publishing under another sender gets `403 FORBIDDEN`. `kind` is `text`,
`payment`, `notice`, or `file`. `payment` and file `hash` are 64 lowercase hex
characters, `file` carries `{"hash","pointer","size","name"}`, and
`ciphertext` is base64 up to 64 KiB and excludes the plaintext fields. A retry
with the same `client_id` and content returns the stored message with
`"duplicate": true`; different content is `409 CONFLICT`.

Page:

```json
{"items": [{"id": "…", "channel": "team", "sender": "alice", "client_id": "invoice-42",
            "seq": 1, "time": 1793151119, "kind": "text", "text": "invoice sent"}],
 "next_cursor": 1}
```

A cursor older than the channel retention window is
`410 CURSOR_EXPIRED`; restart from `after=0`.

### Channel groups

One MLS-style group per channel: a per-epoch secret rotated on every membership
change. The node stores only the public document, so it cannot read plaintext
and has no route that seals or opens a message.

| Method | Path | Description |
| --- | --- | --- |
| GET | `/v1/channels/{channel}/group` | Public document: members, epoch, sealed secrets |
| POST | `/v1/channels/{channel}/group` | Store a document built by a client |
| POST | `/v1/channels/{channel}/group/commits` | Apply a signed add, remove, or update |

A document carries member public keys and the current epoch secret sealed to
each member:

```json
{"v": 1, "group": "team", "epoch": 0,
 "members": [{"id": "alice", "identity": "<base64 Ed25519 public key>",
              "key": "<base64 memo public key>"}],
 "wrapped": {"alice": "<base64 sealed epoch secret>"}}
```

`identity` is the member's Ed25519 public key and `key` the memo public key;
both are public. A new group starts at `epoch: 0` and must name every member in
`wrapped`. A commit is the signed transition produced by a member's client:

```json
{"commit": {"v": 1, "group": "team", "base_epoch": 0, "epoch": 1,
  "action": "add", "members": [{"id": "alice", "identity": "…", "key": "…"}],
  "wrapped": {"alice": "…"}, "signer": "alice",
  "identity": "<base64>", "sig": "<base64>"}}
```

The node verifies the signature and the member-list diff against the stored
document, then stores the new epoch. It cannot unwrap the new epoch secret. A
workspace member cannot sign as somebody else. Byte fields are base64 because
they are Go `[]byte` in JSON. Clients seal and open messages locally; there is
no node route for it.

| Status | Code | When |
| --- | --- | --- |
| 404 | `GROUP_NOT_FOUND` | The channel has no group |
| 409 | `GROUP_EXISTS` | The channel already has a group |
| 404 | `MEMBER_NOT_FOUND` | The named member is not in the group |
| 409 | `MEMBER_EXISTS` | `add` names a current member |
| 409 | `STALE_EPOCH` | A commit does not extend the current epoch |
| 403 | `NOT_GROUP_MEMBER` | The signer is not a member |
| 403 | `BAD_SIGNATURE` | The commit signature does not verify |
| 400 | `INVALID_GROUP` | Malformed document, member, or group state |

`arned start` stores group documents under `<home>/state/groups` and
`arned devnet` under `<data-dir>/state/groups`, so they survive a restart.
`--ephemeral` keeps them in memory.

### Events

`GET /v1/events` streams `text/event-stream`. `stream` selects the feed:
`blocks` (default) sends one `block` event per finalized block,
`transactions` sends one `transaction` event per transaction with its receipt,
and `messages` sends channel messages when `channel=<name>` is also given.

```text
id: 7
event: block
data: {"type":"block","height":7,"time":…,"hash":"…","tx_hashes":["…"]}

id: 7-0
event: transaction
data: {"type":"transaction","height":7,"time":…,"hash":"…","index":0,
       "receipt":{"hash":"…","success":true,"fee":1000,"events":[…]}}
```

- Event ids are the block height for `blocks` and `<height>-<index>` for
  `transactions`. Send the last id back as `Last-Event-ID` to resume after it,
  or use `?from=<height>`, which is inclusive and replays from that height.
- `Last-Event-ID` wins over `from`. A transaction cursor resumes inside its
  block, so two transactions in one block do not duplicate after a reconnect.
- Replay covers the last 1,000 retained blocks. A cursor older than that gets
  `event: cursor_expired` with `{"stream":"…","earliest":"…"}` before the
  available events; reconnect from that cursor. Blocks pruned by the node's
  retention policy are also reported this way.
- One caller can hold 256 streams open and a node 4,096; more are refused with
  `429 RATE_LIMITED`.
- The stream starts live after any replay. Slow subscribers drop events instead
  of blocking consensus; reconcile from the chain after a long disconnect.
- A quiet `transactions` stream also sends `event: heartbeat` with
  `{"height":N}` when blocks finalize, at most every 10 seconds. It has no `id`,
  so it never moves your cursor. Treat it as proof the chain is moving: if
  neither events nor heartbeats arrive for 30 seconds, the node is halted or
  unreachable.
- Every stream opens with `retry: 3000`, sent as soon as the headers are, so
  a browser reports the connection open at once instead of after the first
  event, and reconnects three seconds after a drop.

```sh
curl -N "http://127.0.0.1:8080/v1/events?from=120"
curl -N -H "Last-Event-ID: 481-2" "http://127.0.0.1:8080/v1/events?stream=transactions"
```

Python also accepts `from_height`.

The message stream uses sequence numbers as event ids and supports `?from=`
(inclusive) or `Last-Event-ID` (exclusive):

```text
id: 3
event: message
data: {"type":"message","message":{"id":"…","channel":"team","sender":"alice",
       "client_id":"m3","seq":3,"time":…,"kind":"text","text":"invoice sent"}}
```

A cursor older than retention gets one `cursor_expired` event carrying
`{"stream":"messages","channel":"…","earliest":"…"}`, then replay restarts
from the earliest retained message. `channel` is required; a missing or invalid
channel is `400 INVALID_ARGUMENT`.

```sh
curl -N "http://127.0.0.1:8080/v1/events?stream=messages&channel=team&from=1"
```

### Webhook deliveries

With `--webhook` configured, the node POSTs one signed event per finalized
transaction. Delivery is at-least-once; retries reuse `delivery_id`.

```http
POST /your-endpoint
Content-Type: application/json
X-Arne-Delivery: 9f0c…            (stable across retries)
X-Arne-Timestamp: 1793151119
X-Arne-Signature: <hex Ed25519>

{"delivery_id":"9f0c…","type":"transaction","created_at":1793151119,
 "data":{"block_height":42,"block_hash":"…","time":1793151118,
         "receipt":{"hash":"…","success":true,"fee":1000,"events":[…]}}}
```

The signature covers `<timestamp>\n<body>`. Reject timestamps outside 5 minutes
and deduplicate `X-Arne-Delivery`. 2xx acknowledges; 429/5xx retry with
exponential backoff (5 attempts); other 4xx are final. The queue holds 256
events; overload drops new events, so reconcile from the chain after downtime.

### Writes

| Method | Path | Auth | Description |
| --- | --- | --- | --- |
| POST | `/v1/transactions` | `write` | Submit canonical CBOR or `{"tx":"base64-or-hex"}`; `202 {"hash":"…","status":"accepted"}`; accepts `Idempotency-Key` |
| POST | `/v1/transactions/simulate` | `write` | Dry run; returns a receipt, never commits |
| POST | `/v1/blocks/produce` | `admin` | Produce a block now (devnet/operator use); accepts `Idempotency-Key`; `409 CONSENSUS` on a node under consensus |
| POST | `/v1/faucet` | `write` | Devnet only; body `{"address":"…"}`; `202 {"hash":"…"}`; accepts `Idempotency-Key` |

Submitting does not mean success. Poll the receipt or watch events.

### Idempotency

Every REST write except JSON-RPC accepts one optional `Idempotency-Key` header:
1–128 ASCII letters, digits, `_`, `.`, `:`, or `-`. This covers transaction
submission, faucet calls, block production, workspace membership changes, and
auditor-grant creation or revocation. `/rpc` has its own request ids; a retry is
only safe if the JSON-RPC method is itself idempotent.

- Retry the same method, path, and body with the same key. A JSON body counts
  as the same when only key order or whitespace differ, so a REST call and a
  gRPC call (which re-encodes the body) can share a key. A replay returns the
  original status, headers, and body with `Idempotent-Replay: true` and does not
  run the handler again.
- Reusing a key for a different method, path, or body in the same credential
  returns `409 IDEMPOTENCY_CONFLICT`. A concurrent request with the same key
  while the first is still running also returns `409`; retry shortly.
- Only successful (`2xx`) responses are cached, so a validation failure or an
  authorization failure leaves the key free for a corrected retry.
- Successful writes retain a key for 24 hours, without extending expiry on
  retries. Expired keys are reusable.
- The cache holds at most 10,000 entries, and at most 1,000 for one credential
  or, without credentials, one client address. If either limit is reached, a new
  key returns `503 IDEMPOTENCY_FULL` rather than evicting a live record.
- The cache is per process unless the node runs with `--valkey-url`; then all
  instances share one view and a claim still running elsewhere returns `409`.
  With a shared cache that cannot answer, keyed writes fail closed with
  `503 IDEMPOTENCY_UNAVAILABLE` instead of risking a repeated write.

Transaction submission has one extra rule: a retry after finalization returns
`200 {"hash","status":"finalized","receipt":{…}}` with the original receipt
while the node retains it, instead of the cached `202`. Raw CBOR and a JSON
wrapper containing the same bytes refer to the same request, and a transaction
key is scoped by credential, network, and signer.

The cache is process-local and is lost on restart unless the node runs with
`--valkey-url`, which shares keys between API instances; use one instance per
retry sequence only when no shared cache is configured. It is not a durable job
queue and does not guarantee that an accepted transaction will finalize.
Intent state and account nonces still prevent duplicate execution after cache
loss. Receipt lookup follows the node's pruning policy; retain accounting
receipts in your integration.

## Transaction envelope

Canonical CBOR map:

| Field | Type | Notes |
| --- | --- | --- |
| `v` | uint | must be `1` |
| `network` | text | e.g. `arne:devnet` |
| `chain` | text | must match `types.chain_id(network)` |
| `type` | text | see below |
| `signer` | text | Bech32m address |
| `nonce` | uint | exact account nonce |
| `created_at` | uint | unix seconds |
| `expires_at` | uint | `0` = no expiry; must be ≤ now + 30 days |
| `fee_asset` | text | asset ID |
| `max_fee` | uint | base units |
| `priority_fee` | uint | optional, default 0 |
| `payload` | map | type-specific |
| `signatures` | array | `{"suite":"ed25519-v1","pubkey":bytes,"sig":bytes}`; the suite may be `hybrid-ed25519-mldsa65-v1` where `signature_suites` in the status lists it |

Signature payload:
`{"dom":"arne-sig-v1","network","chain","suite","purpose","expires_at","body"}`,
where `body` is the envelope without signatures and with `v` as uint.

`memo_enc` is the canonical CBOR map
`{"v":2,"ct":bytes}` sealed to the recipient's 1,216-byte memo public key (the
ML-KEM-768 key followed by the X25519 key). `ct` is the single-shot output of
HPKE ([RFC 9180](https://www.rfc-editor.org/rfc/rfc9180.html)) in base mode: the
1,120-byte encapsulated key, then the ciphertext and tag.

| HPKE parameter | Value |
| --- | --- |
| KEM | MLKEM768-X25519, also called X-Wing (`0x647a`) |
| KDF | HKDF-SHA-256 (`0x0001`) |
| AEAD | ChaCha20-Poly1305 (`0x0003`) |
| `info` | `arne-memo-v2` |
| `aad` | empty |

The private key is the 32-byte X-Wing seed `SHA-256("arne-memo-v2" || seed)`,
where `seed` is the account's Ed25519 seed. `spec/vectors/memo.json` has a key
and envelope to test against.

Version 1, `{"v":1,"epk":bytes32,"nonce":bytes12,"ct":bytes}`, uses X25519 alone
and is still accepted. It is what a sender gets when sealing to an older 32-byte
key. The ledger cannot decrypt either version and rejects malformed envelopes or
plaintexts above 256 bytes.

The envelope and each signature object are closed schemas in `v: 1`: any field
not listed above is rejected with `INVALID_SCHEMA` before signature
verification, so a relay cannot add uncommitted fields to a signed transaction.
New envelope fields require a new version. The `payload` map is typed per
transaction; unknown payload keys are currently ignored.

### Transaction types

| Type | Payload |
| --- | --- |
| `transfer` | `asset`, `to`, `amount`, optional `intent` ID, optional `refund_of` (transaction hash, or `hash:index` for a batch item), optional `memo` (text ≤256 bytes) or `memo_enc` (sealed bytes; mutually exclusive) |
| `create_intent` | `reference` (1–64 ASCII letters, digits, `_`, `-`), `asset`, positive `amount`, optional future `expires_at`, optional `memo` (≤256 UTF-8 bytes; no NUL, CR, LF) |
| `create_subscription` | `payee`, `asset`, positive `amount_per_period`, positive `period` (seconds), positive `total_cap`, optional future `expires_at` — signed by the payer |
| `charge_subscription` | `id`, positive `amount` — signed by the payee |
| `cancel_subscription` | `id` — signed by the payer |
| `batch` | `items`: 1–100 × `{asset, to, amount}` with an optional `memo` or `memo_enc` each, as in `transfer`; optional `mode`: `atomic` (default) or `best_effort` |
| `register_asset` | `asset`: full asset map without supply |
| `create_escrow` | `asset`, `beneficiary`, `arbiter` (may be empty), `amount`, `timeout` |
| `release_escrow` | `id` — payer or arbiter anytime, beneficiary after `timeout` |
| `refund_escrow` | `id` — payer after `timeout`, arbiter anytime |
| `approve_allowance` | `spender`, `asset`, `amount`, optional `expires_at` |
| `transfer_from` | `from`, `to`, `asset`, `amount` |
| `revoke_allowance` | `spender`, `asset` |
| `mint` | `asset`, `to`, `amount` (issuer only, policy permitting) |
| `burn` | `asset`, `amount` (burnable policy only) |
| `shield` | `asset`, positive `amount`, `outputs` (1–8), `net_r` — moves a public balance into notes |
| `shielded_transfer` | `asset`, `inputs` (1–8 × `{cm, nf, proof}`), `outputs` (1–8), `net_r` |
| `unshield` | `asset`, positive `amount`, `to`, `inputs`, optional `outputs` (change), `net_r` |

Any transaction payload may include `max_arce_fee` (positive integer, ARCE base
units). When the fee is paid in another asset, the converted ARCE amount must
not exceed it; otherwise the transaction is rejected with `LIMIT_EXCEEDED`
before any fee is charged. For a native fee it caps the fee directly.

`amount` is always integer base units and must be > 0 where an amount is
required. An `atomic` batch rolls back entirely if any item fails. In a
`best_effort` batch each item is validated and applied independently; failures
are skipped and reported as `batch_item` events with `success: "false"` and a
`code`, while successful items commit. The event of a paid item carries
`transfer`, its reference `hash:index`: the batch's transaction hash and the
item's position counted from 0, without leading zeros.

### Payment intents

Submit a `create_intent` transaction signed by the payee through the existing
transaction endpoint. Creation charges the usual transaction fee. The stable
ID is the first 16 bytes, in lowercase hex, of
`SHA-256("arne-intent-v1\0" + network + "\0" + payee + "\0" + reference)`.
The same payee/reference cannot be created twice on one network.

`GET /v1/intents/{id}` returns `id`, `payee`, `reference`, `asset`, `amount`,
`expires_at`, `status`, and `created_at`, plus `memo` when present. Omitted
creation expiry is stored as `0` (no expiry). A payment includes the ID in its
`transfer` payload; its recipient, asset, and amount must exactly match. Expiry
is evaluated at block time (payment is rejected when block time is greater
than `expires_at`). Successful payment records `status: "paid"`, `payer`,
`tx_hash`, and `paid_at`, and emits `intent_paid`. Creation emits
`intent_created`. Simulation and failed payments do not consume the intent.

This on-chain guard prevents a second payment. A keyed retry of the original
signed transfer returns its original result as described above; a new transfer
attempting to pay that intent fails with `INTENT_PAID`.

`arned intent link --id <id>` and `arne intent link --id <id>` resolve the
stored request and output the same canonical `arne:` URI, including `network`,
`intent`, recipient, asset, amount, and optional memo/expiry. Amounts omit
unnecessary fractional zeros. Add `--qr <new-file.png>` for a local PNG QR code.

### Refunds

A refund is a `transfer` whose payload adds `refund_of`: the 64-character
lowercase hex hash of an earlier direct transfer, or `hash:index` for one item of
a batch. It must be signed by that
transfer's recipient, return the same asset to the original payer, and not
exceed the amount still refundable.

`GET /v1/transfers/{hash}` returns the index entry used by both CLIs:

```json
{
  "hash": "…64 hex…", "from": "arce-devnet1…", "to": "arce-devnet1…",
  "asset": "arce:devnet", "amount": 500000000,
  "refund_of": "", "refunded": 200000000, "refundable": 300000000,
  "memo_enc": "…base64…"
}
```

`memo` or `memo_enc` is present if the payment carried one and the node still keeps
its block.

`refunded` is cumulative for that original hash; `refundable` is `amount -
refunded`. A refund transaction itself is indexed with `refund_of` set, so a
refund of a refund is rejected. Combining `intent` and `refund_of` is
`INVALID_PAYLOAD`. Successful refunds emit a `refund` event with `refund_of`,
`from`, `to`, `asset`, `amount`, and `remaining`. Direct `transfer` and
`transfer_from` records and paid batch items are indexed; escrow releases are not.

### Subscriptions

A subscription is an on-chain authorization: the payer signs
`create_subscription`, then only the named payee may submit
`charge_subscription` within its limits. The payer may cancel at any time.

```json
{
  "id": "…32 hex…", "payer": "arce-devnet1…", "payee": "arce-devnet1…",
  "asset": "arce:devnet", "amount_per_period": 500000000,
  "period": 2592000, "total_cap": 6000000000,
  "charged_period": 0, "charged_total": 0, "period_start": 1793151119,
  "expires_at": 0, "status": "active", "created_at": 1793151119
}
```

The ID is
`SHA-256("arne-sub-v1\0" + network + "\0" + payer + "\0" + payee + "\0" + asset + "\0" + nonce)`
truncated to 16 bytes, where `nonce` is the payer's creation nonce. Derive it
from the signed transaction rather than inventing one; the CLIs print it.

Rules:

- `amount_per_period` caps the total charged inside one period. When the block
  time reaches `period_start + period`, the counter resets and `period_start`
  advances by whole periods. Unused periods do not accumulate.
- `total_cap` caps all charges for the life of the authorization.
- `expires_at` (optional) rejects charges after that block time.
- `status` is `active` or `cancelled`. Cancellation is immediate; later charges
  and a second cancellation return `SUBSCRIPTION_CLOSED`.
- A charge transfers `amount` from payer to payee and emits
  `subscription_charged` with `charged_period`, `charged_total`,
  `remaining_total`, and `period_start`.
- Creation emits `subscription_created`. Cancellation emits
  `subscription_cancelled`.
- The payee pays the transaction fee; the payer pays the charged amount.
- `payee` must differ from `payer`; zero amounts, periods, or caps are
  `INVALID_PAYLOAD`.

Charges are ordinary transactions for nonces, fees, and receipts. There is no
automatic scheduler: the payee (or a payroll job) submits each charge.

## JSON-RPC

`POST /rpc` with a single object or an array (batch). Notifications omit `id` and
return `204`. Params is always an object. A batch holds at most 50 calls; a
larger one is refused with `-32600`.

| Method | Params | Result |
| --- | --- | --- |
| `arne_status` | — | `{network, chain, height, state_root, mempool, halted}` |
| `arne_chainId` | — | Same as `arne_status` (compatibility alias) |
| `arne_blockNumber` | — | height |
| `arne_getBlockByNumber` | `{height}` | block |
| `arne_getBalance` | `{address, asset}` | base units |
| `arne_getAccount` | `{address}` | `{address, nonce, balances, exists}` |
| `arne_listAssets` | — | asset ID array |
| `arne_sendRawTransaction` | `{tx}` base64 or hex | transaction hash (requires `write` and workspace `payment.write`) |
| `arne_getTransactionReceipt` | `{hash}` | receipt |
| `arne_getProof` | `{key}` | proof |

Read methods stay public when API keys or a workspace are configured. Each
`arne_sendRawTransaction` call applies the same checks as
`POST /v1/transactions`: `write` scope when credentials are configured, and
workspace `payment.write` with target `/rpc` when a workspace is configured.
Authorization is decided per call in a batch, so reads beside a refused write
still succeed. A refused call does not submit and returns error `-32001` with
`data` set to the REST error code (`UNAUTHORIZED`, `FORBIDDEN`, or
`RATE_LIMITED`); HTTP status stays 200 (204 for a notification). Accepted
workspace submissions are audited like REST. Every call after the first in a
batch spends one additional rate-limit token.

RPC error codes: `-32700` parse, `-32600` invalid request, `-32601` method not
found, `-32602` invalid params, `-32000` ledger rejection (with `data` = ledger
code), `-32001` refused submission (with `data` = REST code: `UNAUTHORIZED`,
`FORBIDDEN`, or `RATE_LIMITED`), `-32004` block/transaction not found, `-32005`
block pruned (message includes the oldest available height), `-32603` internal.

## gRPC

Run a node with `--grpc-listen 127.0.0.1:9090` (Go: `arned devnet`, `arned
start`; Python: `arne devnet`, `arne serve`, `arne.abci`) to serve the API over
gRPC as well. The contract is `spec/proto/arne/v1/node.proto`.

- One RPC per REST operation, named after its `operationId`: `GetStatus`,
  `ListBlocks`, `SubmitTransaction`, `ListAccountTransactions`,
  `VerifyThresholdProof`, and so on, 52 in all. Only `/rpc` (JSON-RPC is its
  own protocol) and `/v1/openapi.json` have no RPC; gRPC server reflection
  describes the service instead.
- Path and query parameters are request fields, a JSON body is the `body`
  field, and a transaction is raw canonical CBOR in `tx`. Responses are the
  same objects as the REST JSON, field for field. Scalar fields use proto3
  `optional`, so a field the REST reply omits is unset, not zero.
- Each RPC runs the REST handler for its route. Authentication, workspace
  roles, rate limits, idempotency, and validation are the REST ones. Send
  headers as metadata: `authorization`, `idempotency-key`, `last-event-id`,
  `traceparent`. Reply headers such as `idempotent-replay` and `retry-after`
  come back as header metadata.
- `StreamEvents` is server-streaming: one message per event-stream frame with
  `id`, `event`, and a typed `data`.
- Errors map HTTP statuses to gRPC codes (400 `INVALID_ARGUMENT`, 401
  `UNAUTHENTICATED`, 403 `PERMISSION_DENIED`, 404 `NOT_FOUND`, 409 `ABORTED`,
  429 `RESOURCE_EXHAUSTED`, 503 `UNAVAILABLE`, otherwise `INTERNAL`). The REST
  error code is the `google.rpc.ErrorInfo` reason, with domain `arne.network`
  and the HTTP status in its metadata.
- The listener uses the API's TLS settings (`--tls-cert`, `--tls-key`,
  `--tls-client-ca`), so a client certificate that is the admin credential
  over REST is the admin credential over gRPC. The standard health service
  (`grpc.health.v1.Health`) and reflection are always on.
- Field numbers are recorded in `spec/proto/arne/v1/field_numbers.json` and
  never reused, so a field added to the REST API never renumbers an existing
  one.

```sh
grpcurl -plaintext 127.0.0.1:9090 list arne.v1.NodeService
grpcurl -plaintext -d '{"address":"arce-devnet1..."}' \
  127.0.0.1:9090 arne.v1.NodeService/GetAccount
grpcurl -plaintext -H 'authorization: Bearer <key>' -d '{"stream":"transactions"}' \
  127.0.0.1:9090 arne.v1.NodeService/StreamEvents
```

Generated clients: Go `github.com/anorebel/coin/internal/grpcapi/arnev1` (or
generate your own from the proto), Python `arne.v1.node_pb2_grpc`.

## Error codes

Branch on `code`.

| Code | Meaning | HTTP |
| --- | --- | --- |
| `INVALID_SCHEMA` | Malformed envelope, bad version, expiry too far future | 400 |
| `INVALID_PAYLOAD` | Missing/wrong-typed payload field, bad address | 400 |
| `BAD_SIGNATURE` | Signature or public key does not verify | 400 |
| `WRONG_NETWORK` | Transaction or address for another network/chain | 400 |
| `EXPIRED` | Past `expires_at` | 400 |
| `BAD_NONCE` | Nonce is not exactly the account nonce | 400 |
| `MEMPOOL_CONFLICT` | In-process mempool already has an equal/higher-priority transaction at this signer/nonce | 409 |
| `IDEMPOTENCY_CONFLICT` | Key reused with different signed bytes in the same scope, or its first request is still running | 409 |
| `CONSENSUS` | Consensus produces this node's blocks, so it refuses to make one on request | 409 |
| `IDEMPOTENCY_FULL` | No free or expired idempotency cache slot | 503 |
| `IDEMPOTENCY_UNAVAILABLE` | Shared idempotency cache (Valkey/Redis) cannot answer; admission fails closed | 503 |
| `FEE_TOO_LOW` | Required fee above `max_fee` | 400 |
| `NO_FEE_ROUTE` | No route or empty `fee_swap` pool for the fee asset | 400 |
| `INSUFFICIENT_FUNDS` | Balance too low, including pool underfunding | 400 |
| `UNKNOWN_ASSET` | Asset not registered | 404 |
| `ASSET_EXISTS` | Asset ID already registered | 400 |
| `INTENT_NOT_FOUND` | Intent does not exist | 404 for GET; 400 for transfer submission |
| `INTENT_PAID` | Intent already paid; query it for the original transaction hash | 400 |
| `INTENT_EXPIRED` | Block time is past the intent expiry | 400 |
| `INTENT_EXISTS` | Payee/reference already registered | 400 |
| `INTENT_MISMATCH` | Recipient, asset, or amount differs from the intent | 400 |
| `REFUND_NOT_FOUND` | `refund_of` does not name an indexed transfer | 404 |
| `REFUND_MISMATCH` | Wrong payer/asset destination, or refunding a refund | 400 |
| `REFUND_EXCEEDED` | Refund is larger than the remaining original amount | 400 |
| `SUBSCRIPTION_NOT_FOUND` | Subscription does not exist | 404 |
| `SUBSCRIPTION_EXISTS` | Derived subscription ID already exists | 400 |
| `SUBSCRIPTION_CLOSED` | Authorization is already cancelled | 400 |
| `SUBSCRIPTION_EXPIRED` | Block time is past the authorization expiry | 400 |
| `SUBSCRIPTION_LIMIT` | Charge exceeds the per-period or total cap | 400 |
| `UNAUTHORIZED` | Wrong issuer/arbiter/owner for the action | 403 |
| `SUPPLY_LIMIT` | Fixed-supply or cap exceeded | 400 |
| `ESCROW_NOT_FOUND` | Unknown escrow ID | 404 |
| `ESCROW_CLOSED` | Escrow already released/refunded | 400 |
| `ALLOWANCE_EXCEEDED` | Over limit or expired allowance | 400 |
| `LIMIT_EXCEEDED` | Batch too large, priority fee capped, mempool full | 429 / 400 |
| `CONSERVATION_VIOLATION` | Supply invariant broken (node halts) | 400 |
| `INVARIANT_VIOLATION` | Internal/state invariant broken (node halts) | 400 |
| `LAST_OWNER` | Cannot remove or demote the last workspace owner | 409 |
| `AUDIT_SCOPE` | Auditor read outside the asset or window of an active grant | 403 |
| `GRANT_EXISTS` | An identical auditor grant already exists | 409 |

Non-ledger API errors: `INVALID_ARGUMENT` (400), `BODY_TOO_LARGE` (413),
`FORBIDDEN` (403, missing scope or workspace permission), `ORIGIN_REJECTED`
(403, a browser sent a write from an origin the node does not accept; the CometBFT
RPC and the connector's metrics port refuse reads from such origins too),
`HOST_REJECTED` (403, a node without credentials was opened by a name it does not
know),
`AUDIT_SCOPE` (403), `RATE_LIMITED` (429),
`NOT_FOUND` (404, disabled faucet or unconfigured workspace),
`TX_NOT_FOUND`/`BLOCK_NOT_FOUND`/`TRANSFER_NOT_FOUND` (404), `PRUNED` (410, block
outside `--keep-blocks`), `UNSUPPORTED` (500).

## Mempool and nonce rules

These rules apply to the in-process node. Under `arned start`, the
`mempool` count in `/v1/status` is CometBFT's, and the app-side check below runs
on every `check_tx`; proposal building keeps the same nonce rule.

- `CheckTx` accepts nonces in `[current, current + 64]` to allow pipelining.
- Block selection only includes the exact next nonce per signer, in order.
- A higher-priority transaction with the same signer and nonce replaces the
  mempool entry.
- A different transaction with equal or lower priority at that nonce is
  rejected with `MEMPOOL_CONFLICT`, not reported as accepted.
- Mempool limit: 10,000 transactions.

## Not implemented

Idempotency for JSON-RPC writes, WebSocket, and contract APIs. Channel writes
do accept `Idempotency-Key`. Streaming is SSE, or a server stream over gRPC;
there is no WebSocket endpoint. The Python node does not serve the shielded-pool
routes, `/v1/validators`, `/v1/staking/accounts/{address}`, or
`/v1/admin/log-level`, over REST or gRPC; those answer `NOT_FOUND` there.
