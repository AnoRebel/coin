# Operator guide

Scope: running the implemented reference node, either the in-process `devnet`
or the CometBFT-backed `start` node. Multi-node consensus, snapshots,
CometBFT blockstore pruning, and production key management are **not
implemented**; see the "Missing before production" section.

## Build

```sh
make build          # bin/arned
docker build -t arne-node .
```

Python:

```sh
uv sync --no-dev
uv run arne --version
```

The shared Rust crypto core is optional for normal operation. Build and test it
with `make test-crypto`; it needs a Rust toolchain and a C compiler. Without the
`cryptocore` Go build tag the node uses the pure-Go crypto packages.

## Run

Go:

```sh
./bin/arned devnet \
  --network arne:devnet \
  --listen 127.0.0.1:8080 \
  --data-dir /var/lib/arne \
  --block-interval 2s \
  --rate-limit 200 \
  --api-key "ops=read,write,admin" \
  --allow-origin https://app.example
```

Flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--network` | `arne:devnet` | `arne:mainnet`, `arne:testnet`, `arne:devnet`, `arne:consortium/<name>` |
| `--listen` | `127.0.0.1:8080` | REST/JSON-RPC/SSE listen address |
| `--grpc-listen` | none | Also serve the API over gRPC here, e.g. `127.0.0.1:9090`; uses the same TLS flags |
| `--data-dir` | `.arne-devnet` | Pebble directory |
| `--mnemonic` | generated | Deterministic funder/faucet derivation; keep secret |
| `--block-interval` | `2s` | Idle block interval (blocks are also produced when the mempool is non-empty) |
| `--ephemeral` | false | In-memory store; nothing survives restart |
| `--api-key` | none | Repeatable `key=read,write[,admin]`; when set, writes require `Authorization: Bearer <key>` |
| `--oidc-issuer` | none | OIDC issuer URL accepted in RS256 JWTs; requires the two flags below |
| `--oidc-audience` | none | Required JWT audience |
| `--oidc-jwks` | none | Static JWKS file holding the issuer's named RSA keys |
| `--tls-cert` | none | TLS certificate chain for the API; requires `--tls-key` |
| `--tls-key` | none | TLS private key for the API |
| `--tls-client-ca` | none | Client CA bundle; a verified certificate grants admin |
| `--allow-origin` | none | Repeatable CORS allowlist entry; also names the node's own public address, see `HOST_REJECTED` below |
| `--rate-limit` | 200 | Requests/second per credential, or per IP when anonymous; 0 disables |
| `--keep-blocks` | 0 | Keep only the newest N ledger blocks; 0 archives all |
| `--webhook` | none | Repeatable webhook endpoint URL |
| `--webhook-key` | none | Hex Ed25519 seed used to sign webhook bodies; required with `--webhook` |

There is **no config file and no environment-variable config** yet. Flags are
the whole surface. Keep a unit file or Compose file as the source of truth.

Python uses the same flags on `serve`/`devnet`; `--wait` is available on client
commands.

## Consensus node (CometBFT)

`arned start` runs the same ledger as an ABCI 2.0 application under a real
CometBFT node. The app produces no blocks itself: CometBFT orders the mempool,
`PrepareProposal`/`ProcessProposal` filter and accept it, `FinalizeBlock` executes
the decided order, and `Commit` persists the block and state snapshot.

```sh
./bin/arned start \
  --home /var/lib/arne-consensus \
  --network arne:devnet \
  --listen 127.0.0.1:8080 \
  --rpc tcp://127.0.0.1:26657 \
  --p2p tcp://0.0.0.0:26656 \
  --block-interval 1s
```

Flags beyond the `devnet` set:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--home` | `.arne` | CometBFT home: `config/`, `data/`, keys |
| `--profile` | none | Network profile JSON: identity, genesis pin, seeds, release channel |
| `--rpc` | `tcp://127.0.0.1:26657` | CometBFT RPC listen address; refuses host names it does not know, see `HOST_REJECTED` below |
| `--p2p` | `tcp://0.0.0.0:26656` | CometBFT P2P listen address |
| `--block-interval` | `1s` | Consensus `timeout_commit` |
| `--data-dir` | `<home>/app` | Pebble directory for ledger blocks/state |
| `--ephemeral` | false | Temporary home plus in-memory ledger |
| `--keep-blocks` | 0 | Keep only the newest N ledger blocks; 0 archives all |
| `--webhook` | none | Repeatable webhook endpoint URL |
| `--webhook-key` | none | Hex Ed25519 seed used to sign webhook bodies |
| `--time-source` | none | NTP server as `host:port`; empty disables clock monitoring |
| `--clock-warn` | `500ms` | Skew that logs a warning |
| `--clock-unsafe` | `2s` | Skew that stops validator signing |
| `--clock-interval` | `30s` | Time-source sample interval |

Layout under `--home`: `config/genesis.json`, `config/priv_validator_key.json`,
`config/node_key.json`, `data/` (CometBFT blockstore/state), and `app/` (Pebble).

Genesis is created automatically **only for `arne:devnet`**; it funds the funder
and faucet accounts derived from `--mnemonic` (or `ARNE_MNEMONIC`, which keeps
the phrase out of process listings), so pass the same mnemonic on restart if the
faucet must keep working. For every other network, place the
network's `genesis.json` in `<home>/config/` before first start. Genesis
`app_state` must be the canonical ledger genesis with a matching `chain` field.
Genesis supply caps cover allocations and pools for every asset: `genesis review`
fails when an asset exceeds its `max_supply` or a sum falls outside 0 to
2^64−1. `max_supply` 0 means the asset is bounded only by 2^64−1.

REST `/v1` still works as documented; transactions submitted there are forwarded
to CometBFT via `broadcast_tx_sync`. `/v1/status` reports the ledger height and
the CometBFT mempool size. CometBFT's own endpoints (`/status`, `/block`,
`/tx`) are on the RPC address.

Restart the node at the last committed height; do not delete `data/` to "fix" a
startup error. Back up both `data/` and `app/` while stopped.

## Multi-node devnet

`arned multi-devnet` initializes several CometBFT validators under one root,
shares one genesis between them, and points every node's persistent peers at the
others. Each node gets its own home (`node-0`, `node-1`, ...), validator key,
node key, and ports.

```sh
./bin/arned multi-devnet --nodes 2
./bin/arned multi-devnet --nodes 3 --p2p-base 26656 --rpc-base 26657
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--root` | `.arne-multidevnet` | Devnet root directory |
| `--network` | `arne:devnet` | Network ID used in genesis and addresses |
| `--nodes` | 2 | Number of validators |
| `--block-interval` | 300ms | CometBFT `timeout_commit` |
| `--p2p-base` | 0 | First P2P port; 0 picks free ports per node |
| `--rpc-base` | 0 | First RPC port; 0 picks free ports per node |
| `--keep-blocks` | 0 | Keep only the newest N ledger blocks; 0 archives all |

The command prints each node's kind, home, P2P, and RPC address, then runs until
Ctrl-C. With `--p2p-base`/`--rpc-base`, ports are allocated as `base + index`.
Every node uses the Go app by default. Stop the process before deleting the root.

### Mixed Go and Python devnet

`--python-nodes N` runs the first N validators with the Python ABCI app instead
of the Go app, so a single chain has validators executing different
implementations. Consensus only advances while both apps return the same app
hash, which makes any divergence a hard stop rather than a silent fork.

```sh
./bin/arned multi-devnet --nodes 2 --python-nodes 1
```

Run it from the repository root so `uv` can find `pyproject.toml`, or pass an
explicit command:

```sh
./bin/arned multi-devnet --nodes 2 --python-nodes 1 \
  --python-cmd "uv run python -m arne.abci"
```

The Python node stores its ledger under `<node home>/python`; the Go node uses
`<node home>/app`. Both read the same `config/genesis.json`. If the Python
process exits, its node stops producing blocks.

### Validators as separate processes

`multi-devnet` runs every validator in one process. To run each validator on
its own, so they can be stopped, restarted, upgraded, or moved to another
machine independently, write the homes first:

```sh
export ARNE_MNEMONIC="..."   # funds the genesis funder and the devnet faucet
arned testnet init --root .arne-testnet --nodes 2 --python-nodes 1
```

It writes one home per validator with a shared genesis, then prints an
`arned start` command per node, with its ports and `--p2p-anchor` entries for
the others. Run each command in its own terminal.

A Python validator's command carries `--app-cmd "uv run python -m arne.abci"`.
CometBFT still runs inside `arned`, but every block executes in the Python
ledger, which keeps its own store under `<home>/python` and serves the REST
API on `--listen` from that ledger. Payments submitted to that API go into
the consensus mempool through `--rpc`. The Go API and connectors are not
started in this mode. If the API port is taken the Python process exits and
the node does not start.

The Python API enforces `--api-key`. It has no TLS, rate limit, OIDC, workspace,
or webhook options, so `arned start` refuses to run when you combine those flags
with `--app-cmd` instead of ignoring them. Put a reverse proxy in front of the
API for TLS and rate limits. If you start `arne.abci` yourself, pass the keys in
the `ARNE_API_KEYS` environment variable, one `key=scopes` per line.

With two validators of equal power, every block needs both signatures, so the
chain stops while either is down and resumes when it returns.
`make test-mixed` runs this setup with one Go and one Python validator. It
checks payments through both APIs, matching state roots, a stall while the
Python validator is stopped, recovery from its own store, and that stopping
leaves no bridge process behind.

On a devnet, validators on one host share an IP, so the devnet p2p policy
allows duplicate IPs and private addresses. Every other network class keeps
the strict address book and one connection per IP.

## Documentation site

The project documentation is published at <https://coin.anorebel.net> from the
`AnoRebel/coin` repository. The maintainer deploys it on a Dokploy instance:
create or connect the repository (the GitHub CLI works:
`gh repo create AnoRebel/coin --source . --push`), point a Dokploy application
at it, set the domain `coin.anorebel.net`, and enable automatic deployment on
the default branch. Build only from committed sources and never put validator
keys or tokens in the Dokploy build environment.

The site lives in `apps/docs` and is a Docus (Nuxt 4, `compatibilityVersion: 5`)
app. It reads `docs/*.md` in place; there is no copied content directory. It
needs Node 26 and Bun:

```sh
cd apps/docs
bun install
bun run dev      # http://localhost:3000
bun run build
node .output/server/index.mjs
```

For Dokploy, use `apps/docs/Dockerfile` with the repository root as the build
context; the image serves on port 3000. `llms.txt`, `llms-full.txt`, and
per-page Markdown (`/user-guide.md`) are generated for agents.

Analytics is optional and off unless a site ID is set. Docus prerenders the
pages, so the IDs are baked in at build time: in Dokploy define
`NUXT_UMAMI_SITE_ID` and `NUXT_RYBBIT_SITE_ID` as **build-time arguments** (not
only as runtime environment variables), or pass them with `--build-arg`:

| Variable | Default host | Purpose |
| --- | --- | --- |
| `NUXT_UMAMI_SITE_ID` | `https://umami.anorebel.net` | Umami website ID |
| `NUXT_RYBBIT_SITE_ID` | `https://rybbit.anorebel.net` | Rybbit site ID |

Leave either ID empty to omit that integration. Umami events are proxied through
`/api/savory`; the Rybbit script loads from `rybbit.anorebel.net`.

## Validator keys

By default a validator's consensus key is
`<home>/config/priv_validator_key.json`, inside the node process. To keep it
out of the node, run it in `arned signer` instead.

```sh
# On the node host: no key file in the home.
arned start --home node-1 ... --priv-validator-laddr unix:///run/arne/signer.sock

# On the signer side, with the key moved out of the node home:
arned signer run --key /secure/key.json --state /secure/state.json \
  --node unix:///run/arne/signer.sock --chain-id arne-devnet-1 \
  --plan /secure/plan.json
```

- The node listens and the signer dials it, retrying until the node is up.
  The node refuses to start if a key file is still in its home, so a key
  cannot sit in both places.
- The state file is the signer's double-sign protection. Keep it next to the
  key and never run two signers for one key. A second signer on the same state
  file refuses to start, but copies of the files are not detected.
- The signer signs votes and proposals only. It refuses requests to sign raw
  bytes.
- The connection is encrypted but CometBFT does not authenticate it. Use a
  Unix socket, or TCP over a private link (WireGuard, a VLAN), never a public
  port.
- If the signer goes away, the validator stops signing. The node keeps
  following the chain, and when stopped it shuts down in a few seconds rather
  than waiting on the signer.
- The clock-skew gate (`--time-source`) applies to remote signers too, but
  not to a validator started with `--app-cmd`, which takes no time source.
- Hardware or cloud key stores need a signer that speaks the same protocol;
  `arned signer` uses a key file.

### Rotating a consensus key

Rotate a key that may be exposed, or on a schedule, without stopping the
validator:

```sh
arned signer keygen --dir /secure/next
arned signer rotate --key /secure/key.json \
  --new-key /secure/next/priv_validator_key.json \
  --new-state /secure/next/priv_validator_state.json \
  --plan /secure/plan.json --mnemonic "$FEE_PAYER_MNEMONIC"
# rotated in block 4; the signer switches to 409a… at height 6
```

`rotate` submits a `rotate_consensus_key` transaction signed by both keys,
which moves the validator's voting power to the new key. CometBFT applies the
change two blocks later. The running signer watches the plan file and switches
keys at exactly that height, so the validator misses no block.
`make test-key-rotation` checks this on a two-validator network, where any
missed block would stop the chain. Rules:

- Any account can pay the fee; the two key signatures are the authorization.
- A retired key can never be used again, so an old rotation cannot be
  replayed.
- A key cannot be rotated again in the block it became active.
- Only Ed25519 keys (CometBFT's default) can be rotated. The ledger learns the
  validator set at genesis, so a chain started before this feature has no
  record of it and refuses rotations.

After the switch, back up the new key and retire the old one. The signer
directory backs up like a node home:

```sh
ARNE_BACKUP_PASSPHRASE=... arned backup --home /secure --out signer.bak
ARNE_BACKUP_PASSPHRASE=... arned restore --home /restore-test --in signer.bak
```

Restore into a scratch directory to verify a backup, then delete the copy.

## Data and persistence

- Go: Pebble at `--data-dir`. Blocks are keyed `b<height>`, plus `meta/last`,
  `meta/schema`, and one `k/<key>` entry per state key. Each block commits with
  only the state keys it changed, in one atomic batch, so disk writes follow
  block size rather than state size. Block records are SHA-256 checksummed; a
  damaged state entry is caught as a state-root mismatch on start.
- Python file store: `blocks/<height>.json`, a checksummed `state.json`, and
  `state.log` (one checksummed line of changes per block, folded into
  `state.json` every 256 blocks) under `--data-dir`. The directory is locked, so
  a second process cannot open it.
- Python RocksDB: `--store rocksdb` uses the same keys as Go. A commit writes
  the block, height, and changed state keys in one synced batch, so a crash
  cannot expose a block without its state. RocksDB itself takes the directory
  lock.

A node reopens at the last committed height. A corrupt record is a hard error;
do not "fix" it by deleting a checksum. On startup both nodes compare the
loaded state height and root with the last stored block. A state-root mismatch,
a missing last block, or a storage error during the check starts the node
halted: `/v1/health` returns `503` with status `halted`, reads stay available,
and transactions and block production are refused. A corrupt line in the Python
`state.log` that stops replay below the last block halts the node the same way;
a torn final append is ignored.

Neither node creates genesis over an existing chain. If a stored block exists
but no state above height 0 loads, startup fails with an error naming the last
stored block and leaves the data directory unchanged. In both cases stop the
node, do not delete data or checksums, restore from the last known good backup
(see [Backup and restore](#backup-and-restore)), and report the block height and
state root.

## Schema migrations

Every store records an on-disk schema version. An unversioned store reports 0
and the current binary supports 2. Schema 2 stores state per key instead of
rewriting a whole-state record every block; upgrading a schema 1 store splits
that record once, on the first start of the new binary. `arned start` and the devnet command migrate
automatically after opening the store, and refuse to run if the store is newer
than the binary.

```sh
arned migrate --data-dir /var/lib/arne/app --status
arned migrate --data-dir /var/lib/arne/app           # to the current version
arned migrate --data-dir /var/lib/arne/app --to 0    # roll back
```

Each step commits its data change and the new version in one synced batch, so a
crash leaves the previous version intact; rerunning the same step is a no-op.
Stop the node before running the command by hand. Version 1 only records the
baseline marker and rewrites no data. For a destructively migrated store, take
an encrypted backup before `--to 0` and keep the previous binary until the
restored node serves blocks.

The Python node does the same on open and exposes `arne migrate --data-dir DIR
[--status] [--to N]`; its version lives in `schema.json`.

## API exposure

- Bind to `127.0.0.1` unless you need remote access. For remote clients either
  terminate TLS at a proxy or pass `--tls-cert` and `--tls-key`; add
  `--tls-client-ca` when administrators should authenticate with client
  certificates instead of an admin API key.
- Always set `--api-key` and `--allow-origin` for anything reachable. For
  identity-provider logins, set the three `--oidc-*` flags and leave the JWKS
  file readable only by the node.
- Scopes are `read`, `write`, and `admin`. Reads stay public; only wrapped
  operations check scopes. Use `admin` sparingly: it can produce blocks.
- `/rpc` reads stay public, but `arne_sendRawTransaction` needs the `write`
  scope and workspace `payment.write` with target `/rpc`; refusals return
  JSON-RPC `-32001` with the REST code in `data` and submit nothing. In a batch,
  authorization is decided per call and each call after the first spends an
  extra rate-limit token. A batch holds at most 50 calls.
- `POST /v1/transactions/simulate` needs the `write` scope once credentials are
  configured, because checking a shielded transaction costs the node seconds of
  work.
- Startup validation rejects insecure settings instead of serving them:
  wildcard or path-bearing CORS origins, plaintext HTTP origins other than
  loopback, API keys or workspace principals shorter than 8 bytes or matching
  common defaults (`admin`, `changeme`, `secret`, `password`, …), and unknown or
  duplicate scopes. Errors name the setting, never the secret.
- Outside devnet, admin routes refuse all requests with `401 AUTH_REQUIRED`
  until API keys, OIDC, or client certificates are configured.
- Profiling is off by default. `--pprof` exposes `/debug/pprof/*` behind the
  admin scope; outside devnet that also means authentication must be
  configured. Heap and goroutine dumps can contain secrets, so keep it off in
  production and enable it only while diagnosing.
- A verified client certificate grants admin only when `--tls-client-ca` is set.
  It never grants `write`, so integrations still need an API key or JWT.
- Reads are open by design. Plaintext memos are public; opt-in sealed memos hide
  text only, not sender, recipient, amount, or time.
- The faucet exists only on devnet and is disabled by `Devnet: false`.
- Request bodies stop being read past 2 MiB with `413 BODY_TOO_LARGE`,
  including chunked bodies and declared lengths over the cap. Keyed writes
  check the rate limit and credential before reading the body or reserving the
  key. Keep proxy limits aligned.
- Every response carries a Content-Security-Policy with a fresh nonce per
  request: the pages may run their own inline module and load only same-origin
  CSS and JavaScript, and cannot be framed or submit a form elsewhere. There is
  no inline event handler, no inline style, and no third-party origin in any
  node-served page, so a compromised dependency has little to reach.
- The node sets no cookies, so there is no session cookie for a cross-site
  request to ride. As defense in depth, a state-changing request that a browser
  sends with an `Origin` other than this host, or one listed in
  `--allow-origin`, is refused with `403 ORIGIN_REJECTED`. A client with no
  `Origin` header, such as the CLI or a server integration, is unaffected. An
  origin in `--allow-origin` may therefore write as well as read: add only
  origins you control.
- A website can point its own name at your computer, and a browser then treats a
  node there as part of that site. So an API without credentials, the CometBFT RPC
  and the connector's metrics port refuse names they do not know, with
  `403 HOST_REJECTED`. They accept IP addresses, `localhost`, `*.localhost` and the
  hosts in `--allow-origin`; the RPC also accepts the host in `--rpc`. If you reach a
  node without credentials by any other name, public or not, start it with
  `--allow-origin https://node.example.com`. Write `https` even if the node speaks
  plain HTTP: the name check looks only at the host. As above, a page served from a
  listed origin may also read and write, so never list a name that someone else could
  own or answer to.
- The Helm chart lists `<release>-arne.<namespace>.svc`, the same name with
  `.cluster.local`, and `ingress.host`, unless that is a wildcard: then list each name
  in `node.args`. Shorter Service names are refused. Between containers, either list the
  service name (`--allow-origin https://node`), or give the container a network alias
  that ends in `.localhost`, as `deploy/docker-compose.yml` does. The alias is safer:
  Chrome and Firefox never look such a name up on the network. Safari may, and curl
  always sends such a name to its own container, so give curl the IP address.
- `connector run` takes `--allow-origin` for its metrics port, if Prometheus scrapes it
  by name and not by IP address. In the chart, set `connector.allowOrigins`.
- The RPC and the metrics port also refuse browser requests from other websites, with
  `403 ORIGIN_REJECTED`, unless the RPC has their origin in `--allow-origin`. This
  covers WebSockets, which browsers do not restrict themselves. A website can still
  make a browser send a plain `GET` without seeing the answer; on the RPC, that can at
  most submit a transaction that is already signed.
- `docker run -p 8080:8080` publishes the port to your whole network, and no host name
  check helps there. Publish a node without credentials as `-p 127.0.0.1:8080:8080`,
  or set `--api-key`.
- The workspace page keeps its API key in `sessionStorage`, not a cookie, so a
  new tab starts signed out and closing the tab forgets the key.
- `--workspace <file>` enables workspace roles. Every request then needs an API
  key listed in the file's `principals` map; roles gate payments, payment reads,
  membership changes, and audit access. Keep the file at mode `0600` because it
  contains API keys. Audit records are appended to `<file>.audit.jsonl`.

Workspace file:

```json
{
  "members": {"alice": "owner", "bob": "admin", "carol": "member", "dave": "auditor"},
  "principals": {"key-alice": "alice", "key-bobby": "bob"}
}
```

Roles: `owner` (everything, including managing owners), `admin` (channels,
payments, members below owner, audit read), `member` (send and pay, read
payment records), `auditor` (read payments and audit only). Only an owner can
change or remove an owner, and the last owner cannot be demoted or removed.
Membership changes are written back atomically; audit entries include actor,
action, target, time, and result.

Auditors are scoped to explicit grants. Start with `--audit-grants <file>`
(requires `--workspace`) and create a grant per audit engagement:

```sh
curl -X POST -H "Authorization: Bearer key-alice" \
  -d '{"auditor":"dave","assets":["usd:devnet"],"from":1790000000,"until":1798000000,"purpose":"Q1 audit"}' \
  http://127.0.0.1:8080/v1/audit/grants
```

- The window is half-open (`from <= now < until`); after `until` reads fail
  automatically with `403 AUDIT_SCOPE`, so no cleanup job is needed.
- Grants are per asset. An auditor with no grant can read no payment records.
- Only an owner may create or revoke grants; only an owner can read the access
  log at `/v1/audit/grants/log`.
- Every allowed and denied check is appended to `<file>.log.jsonl`. Without
  `--audit-grants`, grants are in memory and disappear on restart.
- Grants are local to this node, not on-chain. Multi-node deployments need the
  same file (or a later on-chain grant feature) on each API node.

Example proxy contract: forward `Authorization` and do not cache `/v1/events`.
The node does not read `X-Forwarded-For` for rate limiting, so anonymous callers
behind one proxy share a bucket; enforce per-client limits there if needed.

Idempotency scopes use the full credential identity, not the short display
prefix. Finish keyed retries before upgrading a node so a retry that straddles
the upgrade does not run twice.

Transaction-submit and membership-write idempotency retains up to 10,000
entries for 24 hours. By default the cache lives in API-process memory: a
restart clears it, and separate API instances do not share it. Route a retry
sequence to one instance, or point every instance at one Valkey/Redis:

```sh
docker run --rm -p 6379:6379 valkey/valkey:8-alpine
arned start --valkey-url valkey://127.0.0.1:6379 ...
```

`--valkey-url` accepts `valkey://`, `redis://`, and `rediss://` (TLS);
userinfo supplies AUTH, and a numeric path selects the database
(`redis://user:pass@cache:6379/2`). The shared cache fails closed: while
Valkey is unreachable, requests that carry `Idempotency-Key` return
`503 IDEMPOTENCY_UNAVAILABLE` rather than risk repeating a write. Reads and
unkeyed writes are unaffected. A key whose first request is still running
returns `409 IDEMPOTENCY_CONFLICT`; retry shortly. `503 IDEMPOTENCY_FULL` means
the in-process cache has no free/expired slot, or the caller already holds a
tenth of it; it does not discard another live
request to make room. This is distinct from the persistent payable-once intent
guard.

## Read-only explorer

Every node serves a small explorer at `/explorer` (and redirects `/` to it).
It is one HTML document plus one same-origin stylesheet, with no build step and
no external requests, so it works on an air-gapped node:

- latest blocks, with transaction count and proposer
- a block, with each transaction's result, fee, and events
- a transaction receipt, including `transfer` and other receipt events, with
  each event's attributes shown as key/value rows; public amounts are formatted
  with the asset's decimals and addresses and hashes stay monospaced
- an account's nonce, auth, and balances
- the asset list and one asset's supply, burned amount, and issuer
- the consensus validator set, with voting power and proposer priority
- the shielded pool's public surface: reserves per asset, the committed proof
  circuit versions with their activation and deprecation heights, and the
  confidential-transfer policy with each version's activation height, default
  decision, and rule count
- one shielded note by commitment: its asset, owner key, value commitment,
  binding scalar, sealed payload, and whether it has been spent
- governance parameters, the proposal list, and one proposal with its actions
  and votes
- a search box that accepts a block height, 64-character transaction hash,
  96-character note commitment, 32-character proposal ID, account address, or
  asset id

Styling comes from the crystal-neuo v4 design system, vendored as
`internal/api/explorer/theme.css` and served at `/explorer/theme.css`, with the
shared page layer at `/explorer/app.css` (explorer, wallet, and workspace all
load both). The page sets `data-material`, `data-theme`, and `data-density` on
`<html>`; the `appearance` control in the header switches between the six
materials (refraction, tactile, signal, folio, bloom, hybrid), three themes
(light, dark, high contrast), and three densities. Choices persist in
`localStorage` under `arne-explorer-<axis>`. Defaults are folio, dark,
comfortable, web. Fonts are the system stack the tokens declare, so nothing is
fetched from a font CDN. `app.css` is served `no-cache` because its URL carries
no content hash; `theme.css` may be cached for five minutes.

The page calls the same public `/v1` endpoints as any other client, so it shows
exactly what an unauthenticated read can see: no keys, no writes. When the node
requires API keys, the page's own reads fail with `401` and it reports that in
the status line; open it through the same authenticated proxy you use for the
API, or leave reads public as designed. `/explorer` and `/explorer/theme.css`
are excluded from the OpenAPI document because they are HTML and CSS, not JSON
endpoints.

## Self-custody wallet

Every node also serves a wallet at `/wallet`, next to the explorer and with the
same shell and crystal-neuo appearance controls:

- create a wallet from browser randomness or restore one from a recovery
  phrase, with the BIP-39 checksum verified before use
- balances for every asset the account holds, the account nonce, and a devnet
  faucet button when the node reports `devnet: true`
- receive: the address and an `arce:` payment URI scoped to the node's network
- send: asset, recipient, amount, and an optional public memo, reviewed before
  signing, then signed and submitted as one canonical-CBOR envelope
- history: everything the account signed or received, in plain words
  ("Received 5 ARCE", "Moved 1 ARCE into the private pool", "Failed: …"),
  newest first with older pages on demand, from
  `/v1/accounts/{address}/transactions`
- staking: bonded stake, delegation, pending unbonds, and bond/unbond forms

Keys never leave the browser. The page generates the key with WebCrypto,
derives the account at `m/44'/9999'/0'/0/0`, and keeps the recovery phrase in
this origin's IndexedDB; the only request that carries anything derived from
the key is the signed transaction to `/v1/transactions`, and it holds the public
key and signature, never the seed. `internal/api/wallet/wallet.js` is the whole
client, and `node --test internal/api/wallet/wallet.test.js` replays the Go
vectors in `spec/vectors` so the browser and the node cannot drift.

Two consequences of a browser-held key are worth stating. Anyone who can run
script on the origin, or who has the browser profile, has the funds; use a
throwaway wallet on a devnet and a hardware signer for value. And the recovery
phrase is shown once, at creation, so write it down then; "Forget this wallet"
deletes the only copy the browser keeps.

`/wallet`, `/wallet/wallet.js`, and `/wallet/wordlist.txt` are HTML, JavaScript,
and text, so they are excluded from the OpenAPI document like the explorer.

## Team workspace

Every node serves a workspace at `/workspace`: channels, invoices, payroll,
members, and the audit trail in one page, next to the explorer and wallet and in
the same shell. It is the browser face of the JSON endpoints an integration
would call, so anything it does, an API client can do with the same key.

Connect with a workspace API key (the same bearer keys the node accepts). The
key is held in `sessionStorage`, never in the URL, and "Forget key" clears it.
With no `--workspace` file the node runs open: anonymous writes are accepted, a
display name is attached to channel messages, and roles and audit stay empty.

- channels: ordered, replayable messages with a cursor. Type a passphrase and
  the page seals each message in the tab before sending (PBKDF2-SHA-256, then
  AES-256-GCM with a fresh nonce, base64 in the node's `ciphertext` field). The
  passphrase is kept per channel in `sessionStorage`. This is interim group
  encryption, not MLS: every member holds the same key, the node still sees
  sender, order, and size, and removing a member does not rotate the key.
  Without a passphrase the node stores plaintext. The `arned channel group` CLI
  is the client-held alternative: members keep their own keys and epoch
  secrets, and the node only relays the public document and signed commits.
- invoices: an on-chain intent signed by the browser key, with a reference,
  amount, asset, memo, and optional expiry. The page shows the payment URI a
  payer's wallet can read, and looks up an intent by ID to show whether it is
  open or paid and by whom.
- payroll: paste `address amount` rows (space, tab, or comma separated) for a
  live preview, then sign one `batch` transaction, atomic or best effort. The
  receipt's per-row result is shown for each address, with the payment reference to
  use for a refund.
- members: roles per key (`owner`, `admin`, `member`, `auditor`). Only an owner
  manages owners, and the last owner cannot be demoted or removed.
- audit: every privileged attempt, allowed or refused, in node order.

Invoices and payroll need a wallet on the same origin (the `/wallet` page's
IndexedDB key), because the page signs in the browser like the wallet does.

`/workspace` and `/workspace/channel.js` are HTML and JavaScript, so they are
excluded from the OpenAPI document. The channel seal is covered by
`node --test internal/api/workspace/channel.test.js` (round trip, wrong
passphrase, and tamper cases), which also runs under `make test-js`.

## Live updates

The explorer and wallet follow the node instead of polling it for blocks:
`/explorer/live.js` opens one `EventSource` on `/v1/events` (blocks for the
explorer, transactions for the wallet) and the browser reconnects on its own,
resuming from `Last-Event-ID` so nothing is replayed twice. The module adds the
part the browser does not: a three-state signal in the header pill.

- `live`: an event arrived in the last 30 seconds.
- `reconnecting`: the stream dropped and the browser is retrying.
- `stale`: nothing arrived for 30 seconds. A halted chain and a broken proxy
  look the same, which is the honest reading.

A reconnect repaints the view once, because the node behind it may have
restarted on another chain. The explorer prepends new blocks to the open list
rather than re-rendering it, so scroll position and selection survive.

The workspace channel log cannot use `EventSource`: the browser cannot attach
the `Authorization` header, and the message stream is role-gated like the JSON
read. The page polls the authenticated read every five seconds instead, and the
count line says `live` or `stale · cannot reach the node`. A poll that finds
nothing new repaints the clock only, so the list does not flicker.

`/v1/events?stream=messages` requires the same `channel.read` permission as
`GET /v1/channels/{channel}/messages` whenever a workspace file is loaded; it is
not a second, unauthenticated door to the same log.

## Accessibility, formatting, and language

The explorer, wallet, and workspace aim at WCAG 2.2 AA. A skip link precedes
the header, the main region takes focus on navigation, every table header names
its column, and a wide table can be focused and scrolled without a mouse.
Focus is always visible, the member role select is labelled with the member it
changes, and the channel count is a live region, so a screen reader hears it
change rather than finding it later.

`web/a11y/check.mjs` runs axe-core over every view in all three themes at a
desktop and a phone width, and fails on a violation or on horizontal page
overflow. Run it against a devnet before changing a page; see
[`web/README.md`](https://github.com/AnoRebel/coin/blob/main/web/README.md).

Three themes (dark, light, high contrast), six materials, and three densities
are switchable in the appearance menu and remembered per browser. The default
is folio, dark, comfortable.

Amounts are shown in whole units using the asset's decimals, with trailing
zeros trimmed and no thousands separators, so a value copies into a CLI or a
payment URI unchanged. An asset whose decimals are unknown shows the raw
base-unit integer. Times in the workspace follow the browser's locale; the
explorer keeps ISO timestamps because they sort and compare.

The interface text is English only. Machine-readable error codes
(`INSUFFICIENT_FUNDS`, `LIMIT_EXCEEDED`, `UNAUTHORIZED`, …) are part of the API
contract and are shown verbatim next to the human sentence, so an operator can
act on them and a translation layer can key off them later. Nothing is
machine-translated at runtime.

## Page weight and performance

The node compresses every response over 1 KiB with gzip, except
`/v1/events`: an event stream must reach the client as it is written, so it is
skipped. A browser that does not ask for gzip gets the raw bytes.

The pages have no build step, so their weight is bounded by a test instead of a
bundler. `TestPageWeightBudget` fails a release that grows past these gzip
ceilings, and it adds up each page plus the assets it references:

| Asset | Budget |
| --- | --- |
| `theme.css` | 16 KiB |
| `app.css` | 8 KiB |
| `live.js` | 2 KiB |
| `wallet.js` | 10 KiB |
| `channel.js` | 3 KiB |
| explorer page | 16 KiB |
| wallet page | 16 KiB |
| workspace page | 24 KiB |
| explorer initial load | 36 KiB |
| wallet initial load | 40 KiB |
| workspace initial load | 48 KiB |

`theme.css` carries all six materials and three themes and is the largest file;
it is cached for five minutes. `app.css` and `live.js` change with a release and
have no content hash in their URL, so they revalidate (`no-cache`), and the HTML
pages are `no-store`.

Large tables stay bounded. The explorer asks for 20 blocks and 200 assets, and
the live block list keeps at most 50 rows, dropping the oldest, so a tab left
open for days does not grow without limit. A slow read paints skeleton rows
rather than a blank page.

## Docker Compose

```sh
docker compose -f deploy/docker-compose.yml up --build
docker compose -f deploy/docker-compose.yml --profile python up --build
VALIDATOR_MNEMONIC='...' docker compose -f deploy/docker-compose.yml --profile validator up --build
```

The stack is the Go node plus a `postgres:18-alpine` service. The node waits for
`pg_isready` before it starts and passes `--indexer-url`, so the optional
read-model indexer fills tables for blocks and transactions. Postgres is a
read model only: if it is stopped the node logs a warning, keeps serving, and
the indexer catches up when it returns. Override the dev password with
`POSTGRES_PASSWORD=... docker compose ... up`.

The API, gRPC, and metrics ports are published on `127.0.0.1` only, because the
stack sets no API key. Add `--api-key` to the commands before you change those
bindings; the validator's P2P port 26656 stays public.

Named volumes hold the ledger, chat state, and the database. The healthcheck
calls `arned status`, probing every 2 seconds while the node starts. Back up the
volumes while the stack is stopped. Both images run unprivileged (the Go image
as distroless `nonroot`, the Python image as uid 10001) and own their `/data`,
so a fresh named volume is writable.

The `validator` profile runs `arned start`: a single validator with CometBFT
consensus on API port 8082, P2P on 26656, and CometBFT RPC on 127.0.0.1:26657.
It indexes into its own `arne_validator` database and shares idempotency keys
through a `valkey/valkey:9.2-alpine` service, so several API replicas would
agree on retries. `VALIDATOR_MNEMONIC` funds the devnet genesis and keeps the
faucet working across restarts; without it the first start generates a
mnemonic and prints it in the logs. Postgres creates `arne_validator` from
`deploy/postgres/init` only when it initializes an empty volume; on an existing
volume run `CREATE DATABASE arne_validator OWNER arne;` once.

`make check-compose` builds the images and brings the node, the validator, and
the Python node up on fresh volumes, then checks that each one makes blocks.

The `connector` profile adds the ISO 20022 settlement connector, which polls
`deploy/connector/inbox` for `pacs.008` XML files and pays each creditor from
its own account:

```sh
chown -R 65532 deploy/connector/inbox
CONNECTOR_MNEMONIC='...' docker compose -f deploy/docker-compose.yml \
  --profile connector up --build
```

The mnemonic must belong to a funded devnet account; `arned devnet` prints one
on first start. The sample config maps TZS to the native asset, so
`spec/vectors/iso20022/pacs008.xml` works as a first payment. The connector runs as nonroot, hence the `chown`, and serves
`arne_connector_*` metrics on port 9464. Exposure reservations are saved in
`deploy/connector/inbox/limits.json`, so a restart keeps them; release one after
reconciliation with
`docker compose -f deploy/docker-compose.yml exec connector arned connector release --state /inbox/limits.json --id <reservation>`.
See `docs/connectors.md` for the config fields and the exposure limits.

## Helm

`deploy/helm/arne` is a single-writer node Deployment plus the optional
connector, its config, inbox volume, and metrics Service:

```sh
helm install arne deploy/helm/arne
kubectl create secret generic arne-connector --from-literal=mnemonic='...'
helm upgrade --install arne deploy/helm/arne \
  --set connector.enabled=true \
  --set connector.existingSecret=arne-connector
```

Set `node.command` and `node.args` to run `start` with a mounted genesis file
for a real network. The chart does not install Postgres, Valkey, or an ingress
controller. The defaults use a `10Gi` node volume, a `5Gi` inbox volume, and
CPU/memory requests and limits for both containers (node 500m/1Gi up to
2 CPU/4Gi; connector 50m/64Mi up to 500m/256Mi). Raise node CPU first if
shielded transfers are common.

- **Public HTTPS:** `ingress.enabled`, `ingress.host`, and `ingress.tlsSecretName`
  create an Ingress; add the controller's namespace to `networkPolicy.apiFrom`.
- **Network policy:** on by default. Only pods in the release's namespace reach
  the API and connector metrics, plus the peers you list. It needs a CNI that
  enforces policies.
- **Node TLS:** `node.tls.secretName` serves HTTPS from the node itself; give
  the connector a private CA with `connector.caSecret`.
- **Disruption budget:** `node.podDisruptionBudget.enabled` makes a drain wait
  instead of evicting the only writer.
- **Payments:** queue them with `kubectl exec -i deploy/arne-arne-connector --
  arned connector enqueue --inbox /inbox < pacs008.xml`.

The node runs with a `Recreate` strategy, so a restart takes the API down for a
few seconds. The chart was tested with Helm 4.3 on Kubernetes 1.35 (k3s):
install, rolling restart, settlement, policy enforcement, a drain blocked by
the budget, and node TLS with a private CA. Everything else is in
`deploy/helm/arne/README.md`.

## Infrastructure plan (OpenTofu)

`deploy/tofu` is a provider-agnostic plan for validators, addressing, and
firewall rules. It creates nothing and needs no credentials:

```sh
cd deploy/tofu
tofu init -backend=false
tofu validate
tofu test
tofu plan
```

The plan outputs `inventory` (nodes, services, network block) and
`firewall_rules`. Defaults keep the API private, publish only peer gossip
(26656), and restrict SSH, RPC, metrics, Postgres, and Valkey to private
sources. Set `expose_api = true` to publish REST/JSON-RPC and `node_count` for
more validators. A provider layer maps the inventory to real instances; see
`deploy/tofu/README.md` for the layout and an example.

## Time synchronization

BFT consensus depends on clocks that agree closely enough to order timeouts and
block times. Run chrony or ntpd on every validator and monitor the skew instead
of assuming it:

```sh
./bin/arned start --home /var/lib/arne-consensus \
  --time-source 127.0.0.1:123 \
  --clock-warn 500ms --clock-unsafe 2s --clock-interval 30s
```

- `--time-source` is the NTP server as `host:port`. Point it at the local
  chrony/ntpd daemon (`127.0.0.1:123`) or a nearby server; leave it empty to
  disable monitoring. Keep the daemon reachable and configured to step or slew
  the clock, not to rely on the node's own wall clock.
- The node performs a validated SNTP exchange and records the measured offset.
  It logs a warning above `--clock-warn` and stops signing votes, proposals,
  and arbitrary signer bytes above `--clock-unsafe`. Consensus stalls rather
  than signing with a clock that could break safety; it resumes automatically
  when a later sample is back under the threshold.
- An unreachable or unsynchronised source is reported as degraded and keeps
  signing on the last measured skew. If the last good reading was unsafe, the
  node stays stopped until a good sample arrives.
- Metrics: `arne_clock_skew_seconds` (signed), `arne_clock_sync_degraded`
  (1/0), `arne_clock_warn_seconds`, and `arne_clock_unsafe_seconds`. The
  shipped alerts fire above the configured warning and unsafe thresholds and
  on sustained degraded sync.
- Check the host directly with `chronyc tracking` (offset, stratum, leap
  status) and `timedatectl`. A node whose clock is wrong must be fixed at the
  host, not by restarting consensus in a loop.

## gRPC

`--grpc-listen` serves the whole `/v1` API over gRPC as `arne.v1.NodeService`
(see the API reference). It works on `arned devnet`, `arned start` (including
a Python validator started with `--app-cmd`, which passes it on), and the
Python `arne devnet`, `arne serve`, and `arne.abci`.

- Each RPC runs the REST handler, so API keys, OIDC, workspace roles, rate
  limits, and idempotency need no separate setup.
- With `--tls-cert`/`--tls-key` the gRPC listener uses TLS. With
  `--tls-client-ca` it requires client certificates, which grant admin as over
  REST. The Python node's gRPC listener is plaintext; put it behind a TLS
  proxy or keep it on loopback.
- Health checks use the standard `grpc.health.v1.Health` service, for example
  `grpc_health_probe -addr=127.0.0.1:9090`. Reflection is on, so `grpcurl`
  needs no proto file.
- Compose publishes gRPC on 9090 (devnet node), 9091 (Python), and 9092
  (validator). In Helm, set `node.grpc.enabled=true` (port `node.grpc.port`,
  default 9090). The Service then carries a `grpc` port with
  `appProtocol: grpc` and the NetworkPolicy admits it from the same sources as
  the API.

## Health and monitoring

- `GET /v1/health` → `200 ok` or `503 halted`.
- `GET /v1/status` → height, state root, mempool, halt reason.
- `GET /metrics` → Prometheus text exposition. It is enabled by the node
  process and disabled in tests or embedders that pass no registry. Metrics:
  - `arne_consensus_height`, `arne_consensus_last_block_time_seconds`,
    `arne_mempool_transactions`, `arne_storage_retained_blocks`,
    `arne_p2p_peers`;
  - `arne_mempool_rejected_total{reason}` for transactions refused before the
    mempool, labelled with the stable error code (`INVALID_SCHEMA`,
    `INSUFFICIENT_FUNDS`, `MEMPOOL_CONFLICT`, `MEMPOOL_FULL`, and so on);
  - `arne_storage_operation_duration_seconds{op}` for store latency by
    operation (`save_commit`, `block`, `load_state`, `prune`, and so on);
  - `arne_api_requests_total{method,route,status}` and
    `arne_api_request_duration_seconds{method,route}` using route templates
    (`/v1/accounts/:address`), never raw addresses;
  - `arne_clock_skew_seconds`, `arne_clock_sync_degraded`,
    `arne_clock_warn_seconds`, and `arne_clock_unsafe_seconds` when a time
    source is configured;
  - Go runtime and process collectors (`go_goroutines`, heap, GC, RSS, CPU).
  - The `cometbft_*` series, merged from CometBFT's own registry because the
    node refuses to open a second endpoint. They cover what the node cannot
    see from the application side: `cometbft_p2p_peers`,
    `cometbft_p2p_message_receive_bytes_total{message_type}` (block and
    transaction gossip by message class),
    `cometbft_consensus_block_gossip_parts_received`,
    `cometbft_consensus_duplicate_vote`, `cometbft_mempool_size`,
    `cometbft_consensus_validator_last_signed_height{validator_address}` and
    `cometbft_consensus_validator_missed_blocks{validator_address}` for
    participation, and `cometbft_consensus_missing_validators_power`. A vector
    appears only once it has a value, so peer series start with the first peer
    and validator series with the first vote.
- The connector is a separate process and serves its own `/metrics` from
  `connector run`: `arne_connector_settlements_total{result}`,
  `arne_connector_settlement_duration_seconds`, and
  `arne_connector_exposure_base_units{asset}`. Scrape it next to the node and
  label it with the connector's own instance name; see
  [connectors](connectors.md#running-as-a-service).
- Logs are JSON on stderr with `time`, `level`, `msg`, `component`,
  `request_id`, `trace_id`, `span_id`, `method`, `route`, `status`, and
  `duration_ms`. Requests accept a well-formed `X-Request-ID` or receive a
  generated one, and the response echoes it, so proxy and application logs
  share one correlation ID. Secret attributes (`authorization`, `api_key`,
  `secret`, `seed`, `mnemonic`, `password`, `token`, …) are replaced with
  `[REDACTED]`.
- An inbound W3C `traceparent` header starts or continues a trace: the node
  creates a server span in that trace, logs `trace_id` and `span_id`, and
  returns the server span in the response `traceparent`. A missing or invalid
  header starts a fresh trace; the rejected value is never logged. Only the
  `traceparent` field is propagated, not `tracestate`, and spans carry route
  templates rather than raw paths or query strings.
- `--otlp-endpoint http://collector:4318` exports those spans over OTLP/HTTP.
  Without the flag spans stay in-process: correlation still works and nothing
  leaves the node. Every root span is sampled and a caller's sampling decision
  is honoured. HTTP span attributes are the method, the route template, and the
  response status, plus the service name and version as resource attributes.
  Each ABCI call (`info`, `init_chain`, `query`, `check_tx`,
  `prepare_proposal`, `process_proposal`, `finalize_block`, `commit`) records
  an internal span with the height, transaction count, rejection flag, and
  error status where they apply, and each store operation records a
  `storage.<op>` span with its operation name and error status. Those spans are
  roots because CometBFT and the store interface do not carry `traceparent`.
- Each peer session records one `p2p.peer` span, from connect to disconnect,
  with the peer's node ID, direction, persistence, and version; a disconnect
  with a reason marks it as an error. The peer's IP address is never
  recorded.
- `arned connector run --otlp-endpoint …` records one `connector.settle` span
  per payment file, with the asset, the transaction hash, and the error if it
  failed, never amounts or account identifiers. Its calls to the node carry
  that span's `traceparent`, so the node's request spans appear inside the
  settlement's trace.
- Point the collector at an authenticated, TLS-terminated endpoint; neither
  process sends credentials of its own. `--otlp-endpoint` exports every span
  the process records: API, consensus, storage, and peers on the node, and
  settlements and node calls on the connector.
- `--log-level debug|info|warn|error` sets the startup level. Change it while
  running with `PUT /v1/admin/log-level` and `{"level":"debug"}` (admin scope,
  `401 AUTH_REQUIRED` outside devnet until authentication is configured).
  Records are JSON on stderr, and the handler redacts attributes whose names
  look like credentials (`seed`, `mnemonic`, `private_key`, `viewing_key`,
  `spending_key`, `nullifier_key`, `incoming_key`, `auditor_key`, `plaintext`,
  `note`, `rcm`, `blind`, and similar). A confidential transfer logs the asset
  and output counts, never the hidden amount or note plaintext. The redaction
  matches attribute names, not free text, so never build a log message by
  concatenating key material.
- `--telemetry auto|on|off` controls `/metrics`. `auto` serves it on public and
  devnet networks and disables it for `arne:consortium/*`; `on` opts a
  consortium deployment in. Metric labels are bounded to method, route
  template, and status: no addresses, query strings, memos, or participant
  identifiers, so aggregation thresholds are unnecessary until per-validator
  series exist.
- Retention belongs to the log collector: ship stderr to journald, Vector, or
  your platform's log service and set retention there.
- Ready-made Prometheus rules, a Grafana dashboard, and SLO definitions live
  in `deploy/monitoring/`. The rules cover scrape failure, stalled height,
  finality lag, peer loss, mempool backlog, API errors and latency, the health
  probe, TLS certificate expiry, and clock skew. Each alert has a severity and
  a runbook link; `tests/monitoring_test.go` keeps the metric names and links
  honest.
  Also alert on a state root change between restarts.
- Finality lag is `time() - arne_consensus_last_block_time_seconds`. A node
  with no blocks after genesis reports the genesis time, so alert after the
  first block in production.

## Snapshots

Snapshots move or archive the app store without the encryption of a home
backup. Stop the node first.

```sh
arned snapshot create --data-dir /var/lib/arne/app --out /backup/full.snap
arned snapshot verify --in /backup/full.snap
arned snapshot restore --in /backup/full.snap --data-dir /var/lib/arne-restored
```

A full snapshot contains every block and the state at the snapshot height. An
incremental snapshot contains only blocks above a full base, plus the current
state; create and restore it with the base file:

```sh
arned snapshot create --data-dir /var/lib/arne/app --out /backup/inc.snap --base /backup/full.snap
arned snapshot verify --in /backup/inc.snap --base /backup/full.snap
arned snapshot restore --in /backup/inc.snap --base /backup/full.snap --data-dir /var/lib/arne-restored
```

`--network` defaults to `arne:devnet`; `--chain` is derived from it unless set.
The file is gzipped JSON with a SHA-256 digest over every field. Verification
also recomputes the state root from the state map, checks block order, checks
each `tx_root`, and links each block to its predecessor's state root. A
tampered file is rejected before anything is written. Restore writes into a
sibling temporary directory, verifies the result, and renames it into place;
the destination must not exist.

Snapshots do not include CometBFT keys or blockstore. For a consensus node, use
the encrypted home backup instead (or keep both copies).

## Backup and restore

The node has no online snapshot command. Stop it first (SIGTERM; it shuts down
cleanly), then archive the whole home:

```sh
export ARNE_BACKUP_PASSPHRASE='...'
arned backup --home /var/lib/arne --out /backup/arne-$(date +%F).arn
arned restore --in /backup/arne-$(date +%F).arn --home /var/lib/arne-restored
```

For `arned start`, `--home` also contains the CometBFT keys and blockstore and
the channel log and group documents under `state/`, so one archive covers the
app, consensus, and chat data.

The archive is a tar of the home encrypted and authenticated with AES-256-GCM
under a scrypt-derived key. A wrong passphrase, a flipped byte, or a truncated
file fails before anything is written. Restore extracts into a sibling directory
and renames it into place only after the whole stream authenticates; it refuses
to overwrite an existing home. Start the restored node and verify
`/v1/status` height and state root.

Test a restore on a copy. Never copy a live Pebble directory with `cp`; you can
capture a torn write. Keep the passphrase out of shell history by exporting
`ARNE_BACKUP_PASSPHRASE` from a secret manager.

## Pruning and archive mode

`--keep-blocks N` keeps the newest N ledger blocks and deletes older ones from
the app store after each commit; the default `0` archives every block. State,
balances, and proofs are never pruned, so a proof for a current key always
works.

Pruned history is gone, not hidden:

- `GET /v1/blocks/<height>` returns `410 PRUNED` with the oldest available
  height; the JSON-RPC method returns `-32005` with the same message.
- `GET /v1/transactions/<hash>` returns `404 TX_NOT_FOUND` once its block falls
  outside the window; the receipt no longer records the pruned height.
- Recent proofs still verify against `/v1/status`; a proof is a state claim, not
  a block-history claim.

Pruning only touches the app's Pebble store. CometBFT's own blockstore under
`<home>/data/` still retains everything; there is no CometBFT pruning command
or snapshot sync yet. Back up before changing `--keep-blocks`, because lowering
the window is irreversible.

## Optional Postgres indexer

`--indexer-url postgres://…` (on `arned start` and `arned devnet`) mirrors
committed blocks and transaction hashes into Postgres for explorers and
reporting. The node creates these tables on first use:

- `indexer_schema` — read-model version (currently 1).
- `blocks(height primary key, hash, prev_root, state_root, tx_root, time, proposer)`.
- `transactions(hash primary key, height references blocks, position)`.

The indexer is never a consensus dependency:

- `Submit` only signals a worker; block production never waits for Postgres.
- Reapplying the same block is a no-op, so retries are safe.
- A block whose predecessor state root no longer matches, or a different block
  at the same height, deletes the orphaned suffix before writing the new chain.
- If the database is down at startup or during a run, the node logs a warning
  and keeps producing; the worker retries every 5 seconds.
- `--keep-blocks` can prune blocks the indexer has not copied yet. In that case
  the worker logs `indexer: source block is pruned` and the missing history
  cannot be recovered; catch it up before lowering the window.

Indexing is local to the node that runs it. Point one node per network at the
database, or give each node its own schema/database, and never feed the same
tables from two networks.

## Signed webhooks

Enable delivery per endpoint with a stable signing key:

```sh
arned webhook keygen                 # prints seed and public key; store the seed
arned devnet --webhook https://ops.example/arne \
  --webhook-key <64-hex-seed>
```

Every finalized transaction is delivered as a JSON `transaction` event. The
event body carries `delivery_id`, `type`, `created_at`, and `data` with the
block height/hash and full receipt. Retries reuse the same `delivery_id`, so a
receiver can deduplicate; each attempt is signed with a fresh timestamp.

Delivery is at-least-once. A 2xx response acknowledges; 429 and 5xx are retried
with exponential backoff up to 5 attempts. Other 4xx responses are not retried.
The in-memory queue holds 256 events and drops new events when full; receivers
should reconcile from the chain after downtime.

Verify deliveries with the published key:

- `GET /v1/webhooks/key` returns `{"algorithm":"ed25519","public_key":"<hex>"}`.
- Headers: `X-Arne-Delivery`, `X-Arne-Timestamp`, `X-Arne-Signature`.
- The signature is Ed25519 over `<timestamp>\n<body>`; reject timestamps more
  than 5 minutes from local time and deduplicate `X-Arne-Delivery`.

The key is printed at startup and served by the API, so receivers do not need
out-of-band distribution. Keep the seed secret: anyone holding it can forge
deliveries.

## Release artifacts and verification

### Cutting a release

1. On an up-to-date `main` with CI green: `scripts/bump_version.sh 1.2.3`. It
   sets the version in all seven places and adds a `spec/compatibility.json`
   entry from the binaries.
2. Write the entry's `notes`. To claim the release interoperates with an
   earlier one, run `scripts/compat_pair.sh OLD_BINARY NEW_BINARY` first, then
   list the earlier version in `interoperates_with`.
3. `make compat-matrix launch-check`. From `1.0.0` on, the launch checklist must
   be complete.
4. Commit, push, and wait for CI, which also syncs the `python` branch.
5. `git tag -s v1.2.3 && git push origin v1.2.3` (a signed tag needs the
   release owner's signing key; see below). The release and image workflows do
   the rest: binaries, checksums, SBOM, signatures, images, the chart, platform
   wheels, `python/v1.2.3`, the Go module on pkg.go.dev, and PyPI if enabled. The release refuses to publish
   if a version disagrees, the matrix lacks the tag, a claimed pair fails, or
   the python branch never receives the commit.

A release is built by the workflow file stored in the tag's commit, and a
re-run uses that same commit, so a broken release cannot be repaired by
re-running it. Fix the workflow on `main`, then release the next patch
version. Do not move a tag that has been pushed: the Go module proxy keeps
the version it first served, so the tag would no longer match the module.

### Signing: what holds a key

No signing key is stored in the repository, in CI secrets, or on a build
machine. Every artifact signature is keyless: at release time GitHub issues the
workflow a short-lived OIDC token, Sigstore's Fulcio exchanges it for a
certificate valid for about ten minutes that names the exact workflow and tag,
and the signature is recorded in the public Rekor transparency log. A verifier
checks that identity instead of a public key.

| What | Signed by | Verify with |
| --- | --- | --- |
| `checksums.txt` (covers binaries, pure wheel, sdist, SBOM) | cosign, identity `release.yml@refs/tags/v*` | `cosign verify-blob` (below) |
| Binaries, platform wheels, sdist | GitHub build attestation (SLSA provenance, Sigstore) | `gh attestation verify FILE --owner AnoRebel` |
| Container images | cosign, identity `images.yml@refs/tags/v*`, plus SBOM and provenance attestations | `cosign verify`, `gh attestation verify oci://...` |
| PyPI files | PEP 740 attestations from trusted publishing | PyPI shows each file's provenance on its page |
| Go module | the checksum database `sum.golang.org` records its hash on first fetch | automatic in `go get` |
| Git tag `vX.Y.Z` | the release owner's own key, if `git tag -s` | `git tag -v vX.Y.Z` |

The only key a person holds is the one for signing tags, and it is optional:
the artifacts' trust comes from the workflow identity, not the tag. To sign
tags with an SSH key that GitHub shows as verified:

```sh
git config --global gpg.format ssh
git config --global user.signingkey ~/.ssh/id_ed25519.pub
git config --global tag.gpgSign true
gh ssh-key add ~/.ssh/id_ed25519.pub --type signing
```

Without a signing key, use `git tag -a` instead of `git tag -s`.

### One-time publishing setup

PyPI uses trusted publishing, so there is no API token to store or rotate:

1. On [pypi.org](https://pypi.org/manage/account/publishing/), add a pending
   publisher: project `arne`, owner `AnoRebel`, repository `coin`, workflow
   `release.yml`, environment `pypi`. The first upload creates the project.
2. In the repository settings, create the `pypi` environment. Restrict it to
   tags `v*` and add a required reviewer if a person should approve each
   upload.
3. Set the repository variable `PYPI_PUBLISH` to `true`
   (`gh variable set PYPI_PUBLISH --body true`).
4. Optional dry run: repeat steps 1 and 2 on
   [test.pypi.org](https://test.pypi.org/manage/account/publishing/) with
   environment `testpypi`, and set `TESTPYPI_PUBLISH=true`. Every tag then
   also goes to TestPyPI. For a dry run before the first real upload, leave
   `PYPI_PUBLISH` unset and tag a pre-release such as `v0.2.0-rc.1`.

PyPI versions are permanent: a deleted version can never be uploaded again, so
publish pre-releases to TestPyPI first.

Go needs no setup. When the repository is public, the release workflow fetches
the new version through `proxy.golang.org`; pkg.go.dev indexes it within
minutes, rendering the package docs and the README. `go get` and `go install`
work for any tag even without that step. Module versions are permanent too:
once the proxy has served `v1.2.3`, moving the tag changes nothing for users;
release `v1.2.4` instead, and `retract` the bad version in `go.mod`.

GHCR packages are public for this repository. A new organization may default
them to private: after the first release, check `coin`, `coin-python`, and
`charts/arne` in the package settings and set them to public if needed.

### What a release builds

Tagged releases are built by `.github/workflows/release.yml`:

```sh
scripts/release.sh v1.2.3 dist          # local build of the same artifacts
scripts/release.sh v1.2.3 dist --check  # rebuild and compare checksums
```

Each release contains `arne-<version>-<os>-<arch>.tar.gz` for linux/darwin
amd64/arm64, the pure Python wheel and sdist, `checksums.txt`, and
`sbom.spdx.json` (SPDX 2.3, all Go modules). Platform wheels with the Rust
crypto core follow from a separate job: manylinux_2_28 x86_64 and aarch64, and
macOS 11+ arm64 and x86_64. Each is built from the sdist by
`scripts/python_wheel.sh` and installed in a clean environment where BLS and
ML-DSA must work before it is attached (`make python-wheel` runs the Linux
build locally). The release workflow first runs
`make compat` so the Go and Python protocol, transaction, and schema versions
match.

The tag, without its leading `v`, must equal the version in `pyproject.toml`,
`python/arne/__init__.py`, `cmd/arned/main.go`, the Helm chart (`version`,
`appVersion`, `image.tag`), and `docs/compatibility.md`.
`scripts/bump_version.sh 1.2.3` sets all of them, and `scripts/release.sh`
refuses a tag that disagrees with any.

A release also publishes:

| What | Where |
| --- | --- |
| Go node image (linux/amd64, linux/arm64) | `ghcr.io/anorebel/coin:<version>`, `:<major>.<minor>`, `:<major>` |
| Python node image | `ghcr.io/anorebel/coin-python:<version>` (same tags) |
| Helm chart | `oci://ghcr.io/anorebel/charts/arne`, version `<version>` |
| Python branch tag | `python/v<version>`, at the same source commit |
| Go module and docs | `go install github.com/anorebel/coin/cmd/arned@v<version>`; docs at [pkg.go.dev](https://pkg.go.dev/github.com/anorebel/coin) |
| Python package on PyPI | `arne`: platform wheels, the pure wheel, and the sdist, when `PYPI_PUBLISH` is `true` (setup above) |

Every push to `main` also publishes `:edge` and `:sha-<short>` images for
testing; pin a version for anything else. Images carry an SBOM and SLSA
provenance and are signed keylessly. The Python image includes the Rust crypto
core, so BLS and ML-DSA work inside it.

```sh
docker run --rm -p 127.0.0.1:8080:8080 -p 127.0.0.1:9090:9090 ghcr.io/anorebel/coin:<version> \
  devnet --listen 0.0.0.0:8080 --grpc-listen 0.0.0.0:9090 --data-dir /data
helm install arne oci://ghcr.io/anorebel/charts/arne --version <version>
cosign verify ghcr.io/anorebel/coin:<version> \
  --certificate-identity-regexp 'https://github.com/AnoRebel/coin/.github/workflows/images.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/anorebel/coin:<version> --owner AnoRebel
```

Builds use `-trimpath`, no VCS stamping, sorted archive entries, fixed
mtimes, and `SOURCE_DATE_EPOCH=0`, so the same toolchains reproduce the same
checksums. Building locally needs `uv`.

Verify a download:

```sh
cosign verify-blob \
  --bundle checksums.txt.bundle \
  --certificate-identity-regexp 'https://github.com/AnoRebel/coin/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum -c checksums.txt
gh attestation verify arne-*.whl --owner AnoRebel  # wheels and binaries
uv pip install "arne-${VERSION#v}-py3-none-any.whl"
scripts/release.sh "$VERSION" rebuild --check   # compare with your own build
jq -r '.packages[].name' sbom.spdx.json | sort > /tmp/sbom.txt
go list -m all | awk '{print $1}' | sort | diff /tmp/sbom.txt -   # SBOM completeness
```

`arned version` reports the release, protocol, transaction, and schema
versions; add `--json` for scripts, and `scripts/compat-smoke.sh` compares them
with the Python app. See [Compatibility](compatibility.md) for the matrix and
the upgrade order.

## Upgrades

- Code upgrades are stop, replace binary, start. Opening the store runs any
  pending schema migration automatically; a store written by a newer binary is
  refused. Use `arned migrate --status` to inspect and `--to 0` to roll back
  after taking an encrypted backup. Read release notes before jumping versions.
- A network profile (`arned start --profile <file>`) pins the network identity,
  genesis hash, seed peers, and release channel. A node whose genesis does not
  match the profile refuses to start, so a testnet config cannot silently join
  mainnet. Keep one profile file per network and pass it on every start.
- Consensus upgrades declare an activation height. Before that height, check
  that more than two thirds of voting power has installed the approved binary.
  `governance.Activate` makes that decision and returns the next height when
  adoption is short; it does not move the proposal or page anyone by itself, so
  the operator must publish a postponed height and alert the validator set.
- Genesis or consensus-parameter changes still mean a new network unless they
  ship as an upgrade with a declared activation height and approved binary.
- Keep the previous binary and a data backup until the new version has produced
  and served blocks.

### Rollback rehearsal

The documented rollback is: stop, back up the home, attempt the schema rollback,
and if that is refused or the node does not rejoin cleanly, restore the backup
into a fresh home and restart. Rehearse it before every mainnet activation:

```sh
make rehearse-rollback
```

The harness starts a real devnet, produces blocks, stops it, takes an encrypted
backup, advances the schema, runs the "new" binary, restores the backup into a
fresh home, and verifies the restored node resumes at the backed-up height and
keeps producing. CI runs it on every push.

For a production-like rehearsal, run the same sequence against a staging home:
`arned backup`, replace the binary, start, stop, `arned restore` into a new
home, start, and compare `/v1/status` height and `state_root` before and after.
Never delete the old home until the restored node has produced blocks.

### Irreversible migrations

A migration without a `Down` step makes `--to 0` fail with
`storage: migration has no rollback`. For those releases the rollback plan is a
verified restore, not a downgrade, and that must be stated in the release notes
before activation. The same is true when the new binary has already written
data the old binary cannot read. Take the encrypted backup while the node is
stopped, verify the restore on staging, and keep the previous binary until the
new one has produced and served blocks.

## Incident response

- **Halted node**: a conservation/invariant check failed, or the last persisted
  block's state root does not match the loaded state. Stop it, preserve the data
  directory and logs, do not restart in a loop. Restore from the last known
  good backup and report the block height and state root.
- **Divergence**: compare `state_root` at the same height with a peer. CometBFT
  decides the chain, but a divergent app hash is still a bug; preserve both
  data directories and report the height.
- **Key exposure**: rotate the API keys and any operator mnemonic; move funds
  from the exposed account. For an exposed validator consensus key, rotate it
  with `arned signer rotate` (see Validator keys); account keys have no
  on-chain rotation, so move funds to a new account.
- **Disk full**: the node halts on storage errors. Free space, restart, verify
  the last height.

## Compliance reference profiles

FATF, MiCA, and ISO 20022 reference profiles are available as a library
(`internal/compliance/profile`, `python/arne/profile.py`) for deployers who need
to collect or validate the fields those regimes expect:

| Profile | Use it for |
| --- | --- |
| `fatf` | Travel Rule originator/beneficiary data above a threshold |
| `mica` | Crypto-asset metadata: DTI, LEI, white paper |
| `iso20022` | UETR, end-to-end ID, and instruction ID on payments |

Two operator decisions matter:

- The FATF trigger defaults to `1000` base units. That default is a placeholder:
  set `JurisdictionThreshold` per jurisdiction in the asset's own units, because
  the real trigger is a fiat amount and differs by country.
- The profiles validate shape and presence only. They do not check the ISO 24165
  registry, screen sanctions, exchange Travel Rule data, or make a deployment
  compliant. Every profile carries a disclaimer; do not remove it from user-facing
  output or present a profile as legal advice.

Enable only the profiles your deployment actually follows. Selecting a profile
does not change consensus or the public ledger.

Transaction monitoring is available as a library with threshold and velocity
rules, deterministic alert IDs, and analyst dispositions (`no_action`,
`escalate`, `report`) that require a reason and reviewer. A rule that asks for a
freeze only gets one when its ID is in the freeze policy; every other request is
escalated for a human, never applied automatically. The node does not evaluate
transfers or freeze funds yet, so treat this as the decision layer, not case
management.

Grant-scoped disclosure is the supported path for opening a sealed memo on
someone else's behalf. A user grant names the transfers a viewer may open; an
exceptional grant needs two approvers and a legal-process reference. Every grant,
open, and denied open is logged with its scope and purpose. There is no operator
key: without a grant the attempt fails, and a grant never reaches transfers
outside its scope.

Shielded notes can carry an auditor ciphertext, and the same grants open it.
`AddNote` records a note envelope by commitment and `OpenNote` returns the asset
and amount to a granted subject holding the auditor key. The auditor key cannot
decrypt the note plaintext, detect notes, or move funds.

Proof circuits are committed on chain as versioned descriptors. A proof names
the circuit version it was made for; the node refuses one it has not committed
and keeps deprecated versions retrievable, so restored state can still verify
historical proofs. `GET /v1/shielded/circuits` shows what is committed and
`?height=N` shows the version a new proof should target.

New chains commit circuits 2 and 3. Wallets make version 3 range proofs, which
are about a third smaller. If `circuits` lists only version 2, the chain
started before version 3 and shielded transfers fail with `circuit 3 is not
committed` until governance installs it:

```sh
arned governance submit --mnemonic "$MNEMONIC" --kind suite_change \
  --title "smaller range proofs" --deposit 1 --activation-height 900 \
  --action '{"type":"install_shielded_circuit","params":{"version":3}}'
```

Vote, queue, and execute it like any other proposal (see the user guide's
governance section). Every validator must run a build that supports the version
before the proposal executes; a node restart never adds a circuit on its own.

A shielded-transfer policy is committed through governance, not a node flag. Use
a `compliance_policy` proposal with a `set_shielded_policy` action whose `policy`
parameter is the JSON document, in plain ASCII without backslash escapes. The node
refuses a document that names another network or a requirement it cannot verify, so a typo fails at commit time rather
than denying every transfer later. `GET /v1/shielded/policy` shows the committed
document and the version active at the current height; it is the quickest way to
confirm what a node is enforcing. Requirements are signed attestations from named
issuers, so keep the issuer list short and rotate keys by committing a new
version rather than editing the old one.

`shortcut:` the node does not call this layer yet. `arned` does not register note
envelopes with a disclosure manager and exposes no disclosure API or CLI, so a
holder must share note plaintext deliberately until that wiring lands.

Retention is available as a library that applies a per-class policy to off-chain
personal data. Expired records are deleted or anonymized. A deletion leaves a
tombstone holding the ledger reference and a content hash, so on-chain proofs
stay verifiable; keep those tombstones. A legal hold suspends deletion and
anonymization until it is released and the policy is applied again. On-chain
records are never touched.

`shortcut:` retention is not wired into this node's logs or caches yet. Do not
claim automated data expiry until your own storage calls it and the event log is
persisted.

Sanctions screening is available as a provider-agnostic library with a local,
versioned list provider. Its contract is fail-closed: a provider outage denies
settlement, and a potential match is a hold for human review, never an automatic
freeze. Screening is not wired into settlement yet, so do not describe a node as
sanctions-screened until that integration and its operational runbook exist.

## Hybrid account keys

A hybrid account signs with an Ed25519 key and an ML-DSA-65 key, and the node
requires both signatures. Both keys come from the same recovery phrase, so there
is one backup. The account has its own address, separate from the phrase's
Ed25519 account.

A network refuses hybrid signatures until it enables them. `signature_suites` in
`GET /v1/status` lists what is accepted now. On a running network, enable them
with a proposal:

```sh
arned governance submit --mnemonic "$MNEMONIC" --kind suite_change \
  --title "enable hybrid accounts" --deposit 1 --activation-height 900 \
  --action '{"type":"enable_signature_suite","params":{"suite":"hybrid-ed25519-mldsa65-v1"}}'
```

Vote, queue, and execute it like any other proposal. Every validator must run a
build that supports the suite before the proposal executes. There is no action
that disables it again, because that would lock the accounts using it.

A new network can start with it enabled by adding
`"signature_suites": ["hybrid-ed25519-mldsa65-v1"]` to the ledger genesis. For local
testing, use `arned devnet --hybrid-accounts` with a new data directory.

Each hybrid transaction is about 5 KB larger, so plan for more block storage and
bandwidth. The fee is the same.

## Missing before production

Do not describe this node as production-ready until these exist:

- a public multi-host testnet run with validator admission, staking and slashing;
- secrets management and automatic OIDC key rotation;
- dashboards and alert routing on a real deployment;
- online snapshots, CometBFT blockstore pruning, and migrations;
- HSM/KMS signers, authenticated signer connections, slashing and staking;
- audits and a bug-bounty program.
