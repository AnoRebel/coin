# Developer guide

## Prerequisites

- Go 1.27+ (`go.mod`)
- Python 3.14+ and [uv](https://docs.astral.sh/uv/)
- Node 26 and [Bun](https://bun.sh/) for `apps/docs` (only to build the docs site)
- `pre-commit` (optional but recommended)

```sh
uv sync --extra dev
pre-commit install
make lint
make test
```

## Local setup

```sh
git clone https://github.com/AnoRebel/coin.git
cd coin
go build ./...                 # every binary and library
uv sync --extra dev            # Python node, CLI, and test extras
make devnet                    # single node and faucet on 127.0.0.1:8080
make test                      # Go with -race, then pytest
```

`make devnet` runs `arned devnet --ephemeral`, which writes no state after it
exits. `curl 127.0.0.1:8080/v1/status` reports the chain, height, and network.
Point the SDKs and CLI at that address for local work.

## Repository map

| Path | Purpose |
| --- | --- |
| `cmd/arned` | Canonical node, devnet runner, wallet/payment CLI |
| `cmd/genvectors` | Regenerates `spec/vectors/*.json` from Go |
| `cmd/genproto` | Generates `spec/proto/arne/v1/node.proto` and the gRPC route tables from the OpenAPI document |
| `internal/grpcapi` | gRPC `NodeService`: each RPC runs its REST handler in-process |
| `internal/protocol` | CBOR, types, addresses, keys, signing |
| `internal/smt` | 256-bit sparse Merkle tree and proofs |
| `internal/ledger` | Params, state, execution, fees, blocks, genesis |
| `internal/governance` | Proposals, voting, timelock, code upgrades, treasury, atomic execution |
| `internal/economics` | ARCE cap, tail emission, allocations, vesting, fee market, sponsorship, conversion reserves |
| `internal/memo` | Opt-in sealed memos (HPKE with the X25519 + ML-KEM-768 hybrid KEM) |
| `internal/shielded` | Confidential pool: algebraic note commitments, range proofs, nullifiers with spend proofs, viewing keys |
| `internal/mls` | Group epochs: member add/remove/update, signed commits, epoch rotation |
| `internal/paymenturi` | Strict `arce:`/`arne:` payment URI parsing |
| `internal/preview` | Pre-signing preview and safety warnings |
| `internal/webhook` | Signed webhook delivery, retries, replay checks |
| `internal/compliance/policy` | Deterministic versioned jurisdiction policy engine |
| `internal/compliance/profile` | FATF, MiCA, and ISO 20022 reference profiles |
| `internal/compliance/access` | Scoped, time-bounded auditor grants and access log |
| `internal/compliance/sanctions` | Provider-agnostic sanctions screening, fail-closed |
| `internal/compliance/travelrule` | IVMS101 Travel Rule collection and signed exchange |
| `internal/compliance/vc` | W3C VC 2.0/SD-JWT selective disclosure and revocation |
| `internal/connector` | Connector handshake: versions, assets, health |
| `internal/connector/iso20022` | pacs.008, pain.001, camt.053 mapping and validation |
| `internal/connector/settle` | pacs.008 to signed ledger transfer: asset map, limits, submit |
| `internal/connector/ilp` | ILPv4 prepare/fulfill, Open Payments quotes and grants, HTLC, STREAM |
| `internal/connector/evm` | EVM bridge guard: finality, replay, limits, pause |
| `internal/connector/assetmap` | Versioned external-to-canonical asset mapping |
| `internal/connector/reconcile` | Idempotent cross-rail matching and exception reports |
| `internal/connector/security` | Endpoint allowlists, mTLS credential rotation, and log redaction |
| `internal/connector/limits` | Exposure caps, rate windows, and governed limit changes |
| `internal/compliance/retention` | Per-class retention, legal holds, deletion/anonymization tombstones |
| `internal/compliance/disclosure` | Grant-scoped memo and shielded-note disclosure with an audit log |
| `internal/compliance/monitoring` | Threshold/velocity alerts, freeze policy, analyst dispositions |
| `internal/crypto/bls` | BLS12-381 signatures with proof-of-possession registry |
| `internal/crypto/suites` | Signature-suite lifecycle: active, deprecated, disabled |
| `internal/crypto/redact` | Secret wrapper that redacts formatting, logs, and JSON |
| `internal/crypto/hybrid` | Hybrid Ed25519 + ML-DSA-65 registration and signatures |
| `internal/crypto/core` | cgo bindings to the shared Rust crypto core |
| `crypto/core` | Rust crypto core and its C ABI |
| `internal/snapshot` | Full/incremental app-store snapshots with digests and restore |
| `internal/indexer` | Optional Postgres read model with reorg-safe, idempotent writes |
| `internal/hostcheck` | Refuses unknown host names on the API, CometBFT RPC, and connector metrics |
| `internal/idem` | Optional Valkey/Redis idempotency store shared by API instances |
| `internal/staking` | Validator lifecycle, stake, delegation, and epoch-boundary set changes |
| `internal/slashing` | Equivocation verification, downtime penalties, reporter/burn/treasury splits |
| `internal/lightclient` | Commit certificates, validator-set proofs, and state inclusion |
| `internal/admission` | Public join and threshold-based consortium validator approval |
| `internal/audit` | Append-only hash-chained audit records with verified export |
| `internal/workspace` | Roles, permissions, and the audit log |
| `internal/passkey` | WebAuthn assertion verification with scope-bound challenges |
| `internal/signer` | Common software/hardware signer interface with human-readable confirmation |
| `internal/session` | Scoped, expiring session keys and watch-only accounts |
| `internal/recovery` | Guardian threshold recovery with a timelock and owner cancellation |
| `internal/channel` | Idempotent team channel messages, catch-up cursors, and retention |
| `internal/storage` | Pebble and in-memory stores |
| `internal/node` | Mempool, block production, events, faucet |
| `internal/p2p` | Peer policy: network identity, discovery mode, allowlists, handshake versions |
| `internal/profile` | Network profiles: identity, genesis pin, seed peers, release channel |
| `internal/timesync` | SNTP clock-skew measurement and the validator signing gate |
| `internal/statesync` | Snapshot trust: digest, chained blocks, commit certificate, quorum |
| `internal/api` | Echo REST `/v1`, JSON-RPC, SSE, read-only explorer, browser wallet, auth, rate limit |
| `python/arne` | Full parity node (same module split) |
| `python/arne/rocksstore.py` | RocksDB store with the Go key schema and atomic commits |
| `apps/docs` | Docus documentation site for `coin.anorebel.net` |
| `spec/vectors` | Cross-language conformance anchors |
| `tests` | Go vector tests, Python vector/ledger/API tests |

## Canonical encoding

Everything consensus-critical uses deterministic CBOR:

- shortest integer/length forms only;
- map keys sorted by encoded length then bytewise;
- no floats, tags, indefinite lengths, or duplicate keys;
- depth limit 64.

`protocol.Encode`/`protocol.Decode` reject non-canonical input. Version-1
envelope and signature maps reject unknown fields; payload maps are open and
each transaction handler validates its own fields. A new envelope field needs
a transaction-version change rather than relying on compatibility.

Go is the source of truth. If Go and Python disagree, fix Python and add a
vector.

Payment intents live at `intent/<id>` in the state tree. Their canonical CBOR
stores the request and, after payment, the payer, transaction hash, and block
time. `create_intent` and intent-linked transfers run within the existing
transaction journal, including simulation rollback. Shared ledger vectors
exercise creation, payment, and a rejected duplicate with identical Go/Python
roots and block hashes. Upgrade every validator before admitting the new
transaction type; older binaries reject `create_intent`.

REST idempotency is an API concern, separate from consensus. Only accepted
transaction submissions are cached, using unwrapped signed bytes and a scope
derived from credential/network/signer/key. A lock serializes cache lookup
and admission. Entries expire after 24 hours; capacity is bounded and never
silently evicts a live key. The cache is process-local by default; with
`--valkey-url`, `internal/idem` keeps claims and outcomes in Valkey so
instances share one view, and an unreachable cache fails closed. On-chain
intent state remains the permanent payable-once guard.

Refunds add two state-key families: `transfer/<tx-hash>` indexes every direct
`transfer` and `transfer_from`, and `refunded/<original-hash>` accumulates
successful refund amounts. `refund_of` reads the index inside the transaction
journal, so a failed refund leaves both the original entry and the total
unchanged. Because nonce ordering matters, a refund and its original cannot
share a block unless the original appears earlier in the same block. These keys
are consensus state: enabling them changes state roots, so regenerate shared
vectors and upgrade validators together. Batch items and escrow releases are
not indexed.

Subscriptions live at `subscription/<id>`, keyed by
`SubscriptionID(network, payer, payee, asset, payer nonce)`. The record holds
the caps, the current period start, the per-period and cumulative counters, and
the status. `charge_subscription` advances `period_start` by whole periods and
resets `charged_period` before checking limits, so retries land on the same
decision for the same block time. State writes and transfers share the
transaction journal: a rejected charge moves no value and leaves the counters
untouched. They are consensus state and change state roots, so regenerate
vectors and upgrade validators together. There is no scheduler in the node;
the payee submits every charge.

## Identity and addresses

- Key derivation: BIP-39 mnemonic → SLIP-0010 Ed25519 at
  `m/44'/9999'/account'/change/index`.
- Public key: 32-byte Ed25519.
- Address: Bech32m over `0x01 || SHA-256(pubkey)[:20]`, HRP by network:
  `arce`, `arce-testnet`, `arce-devnet`, `arce-consortium`.
- Signature suite: `ed25519-v1`. Networks that enable it also accept
  `hybrid-ed25519-mldsa65-v1`; see [hybrid signatures](#hybrid-signatures).
- Signing payload: canonical CBOR of
  `{dom:"arne-sig-v1", network, chain, suite, purpose, expires_at, body}`.
  `body` contains the transaction fields but not signatures. This binds a
  signature to one network, one chain, and one purpose, so a mainnet signature
  cannot replay on devnet.

Transaction hashes are SHA-256 of the canonical transaction CBOR including
signatures. The hash is stable across languages and is the receipt key.

## State

State is a sparse Merkle tree keyed by strings:

```text
account/<address>/nonce       uint64, big-endian 8 bytes
account/<address>/auth        auth suite string
balance/<address>/<asset>     uint64, big-endian 8 bytes
asset/<asset-id>              canonical CBOR asset
supply/<asset-id>             uint64
burned/<asset-id>             uint64
escrow/<escrow-id>            canonical CBOR escrow
escrow_held/<asset-id>        uint64 held in escrow
allowance/<owner>/<spender>/<asset>       uint64
allowance_expiry/<owner>/<spender>/<asset> uint64
pool/<pool>/<asset>           uint64 (fee_swap, validators, treasury, faucet, community)
route/<asset>                 uint64 ARCE base units per 1e8 asset units
meta/height, meta/time        uint64
```

The state root is the SHA-256 tree root. Any key can be proven; exclusion proofs
use `depth` + `terminal` to handle a different leaf occupying the path, and
`leaf_path` + `leaf_value` to show that the leaf belongs to another key.

The trie is kept between writes and each node caches its hash. A write
rehashes only the path to its leaf, and a delete restores the shape a fresh
build would have (an empty branch disappears; a branch left with one leaf is
replaced by it), so roots and proofs equal a full rebuild. Computing the root
after one write takes about 40 µs in Go whether the state holds 1,000 or
100,000 keys; it used to rebuild the whole tree (3.8 s at 100,000 keys).
`TestIncrementalMatchesRebuild` and `tests/test_smt.py` compare roots and proofs
with a fresh build after random writes and deletes.

## Transaction lifecycle

`State.ApplyTx`:

1. Validate schema and version.
2. Check network and chain.
3. Check `expires_at` (past → `EXPIRED`, too far future → `INVALID_SCHEMA`).
4. Verify the signature.
5. Check the exact nonce.
6. Charge the fee and split it.
7. Execute the type-specific payload.
8. Check conservation for the fee asset and the native asset.

Steps 1–6 are admission. A transaction that fails admission rolls back
entirely and pays nothing. Steps 7–8 run in a nested journal section: if they
fail, only that section rolls back, so the fee stays charged and the nonce stays
used, and the receipt has `success: false`, a stable code, the fee, and no
events. That makes failing transactions pay for their block space and stops the
same failing transaction from being included again. A conservation or
invariant failure is the ledger's fault, so it rolls back everything and
charges nothing. `SimulateTx` runs the same path and always rolls back, so a
preview shows the fee a failing transaction would cost; `CheckTx` still
refuses transactions that would fail against current state, so only a state
change between submission and inclusion makes a sender pay for a failure.

Journal sections nest: committing an inner section hands its undo records to
the enclosing one, so rolling the outer section back still undoes them.

Conservation checks run on every transaction, so they must not scan the
state. `State` keeps, per asset, a running total of every `balance/` and
`pool/` entry outside the tree; the one write path (`set`, `del`, rollback, and
snapshot load) adjusts it by each value's change, so `CheckConservation` is
O(1). `CheckAll`, which runs once per block, recounts those totals from the
tree and fails with `ErrInvariant` if they ever drift, so a bookkeeping bug
cannot hide a supply bug past the end of a block. A transfer costs about
0.13–0.26 ms whether the state holds 1,000 or 50,000 accounts (it was 1.7 ms and
88 ms). `Account` looks balances up per known asset rather than scanning.

Fee:

```text
fee = base_fee * units + priority_fee         // must be <= max_fee
units = 1 + 100 * outputs                     // shielded types; otherwise 1
burn       = fee * burn_bps      / 10000
validators = fee * validator_bps / 10000
treasury   = fee - burn - validators
```

For a non-native fee asset, the whole fee moves to the treasury in that asset
and the `fee_swap` pool pays `fee * route / 1e8` ARCE, which is split normally.
No route or an underfunded pool → `NO_FEE_ROUTE`. An optional payload field
`max_arce_fee` caps the ARCE amount (converted fee, or the native fee itself);
exceeding it fails with `LIMIT_EXCEEDED` before any balance changes.

## Blocks and consensus

There are two block sources:

- `arned devnet` (and the Python node) call `ApplyBlock`, which orders the
  mempool itself.
- `arned start` runs `internal/consensus` as a CometBFT ABCI 2.0 app. CometBFT
  owns the mempool and the order; the app validates, decides, and executes.

Standalone ordering (`ApplyBlock`):

1. Order mempool transactions by `(signer priority_fee desc, signer address)`,
   then by `(nonce, tx hash)` within a signer.
2. Plan the block: apply each candidate on top of the ones already chosen, in
   a journal section that is rolled back at the end. Keep a transaction only if
   its nonce is exactly next for that signer and it succeeds there, so a
   signer's consecutive transactions share a block and one that would fail
   because of an earlier one is left out rather than charged.
3. Apply in order, collecting receipts.
4. Commit state and write the block + state snapshot atomically.
5. Broadcast a block event.

ABCI path:

1. `CheckTx` calls `node.CheckRaw`: decode, network/chain match, signature,
   expiration, fee, nonce window, simulation. Rejections return code 1. A
   shielded transaction first gets `PrecheckShielded` (expiry, nonce, funds,
   unspent notes, new outputs), then its proofs are checked outside the node lock, for at most
   two transactions at a time; more are refused as busy. The recheck after each
   block runs only `PrecheckShielded` for these. With `--app-cmd` the Go bridge
   limits them before it calls the app.
2. `PrepareProposal` decodes and filters, orders by the same fee/nonce rule,
   keeps only the next nonce per signer, plans the block cumulatively as above,
   and respects both the app transaction cap and `MaxTxBytes`.
3. `ProcessProposal` rejects undecodable data, more than 16 shielded outputs
   or 128 shielded inputs, and a nonce that was already used or appears twice for one signer. Any other
   transaction that fails execution is allowed in the block; it pays its fee, uses its nonce, and
   rolls back everything else, so a proposer cannot fill blocks with failing
   transactions for free.
4. `FinalizeBlock` calls `ApplyOrderedBlock` with the decided order, returns one
   `ExecTxResult` per transaction, and reports the post-block state root as the
   app hash. The height must be exactly `state height + 1`.
5. `Commit` writes the staged block and the state keys it changed, indexes
   receipts and account history, and broadcasts the block event.

The node keeps three in-memory indexes over retained blocks, all rebuilt from
the store on start and trimmed when blocks are pruned: blocks by height,
receipts by hash, and per-account history. An account's history holds every
transaction it signed (read from the raw transaction in the block, so failed
ones appear) and every transaction with an event attribute that decodes as an
address. `Node.AccountTxs` pages it newest first for
`/v1/accounts/{address}/transactions`.

`Query` serves `/status` and `/balance` (JSON `{address,asset}`) for
`/abci_query`; the REST API remains the primary read surface. Note that the
CometBFT block header `app_hash` at height H is the app hash returned by
`FinalizeBlock` at H-1, so compare the header against the previous height's root.

The block hash covers height, time, proposer, previous state root, new state
root, transaction root, and transaction hashes. Any divergence in execution
changes the root.

## Multi-node and mixed-language devnet

`internal/multinode` builds N CometBFT homes that share one genesis and peer
with each other. `Cluster.Start` takes a factory so the caller decides which
application each node runs:

```go
cluster, err := multinode.Init(root, "arne:devnet", 2, 300*time.Millisecond, 0, 0)
nodes, err := cluster.Start(func(i int) (abci.Application, func() error, error) {
    if i == 0 {
        app, err := consensus.NewPythonApp("uv run python -m arne.abci", "arne:devnet", chain)
        return app, app.Close, err
    }
    n, err := node.New(nodeConfig, cluster.Genesis, store)
    if err != nil {
        return nil, nil, err
    }
    return consensus.NewApp(n, "arne:devnet", chain, 500), nil, nil
}, logger)
defer multinode.Stop(nodes)
```

Ports are free when both bases are 0; otherwise node `i` listens on
`base+i`. Each node gets `node-<i>/config`, `data`, and its own validator and
node keys. `AllowDuplicateIP`, `AddrBookStrict=false`, and `PexReactor=false`
make a loopback cluster work without discovery.

`internal/consensus.PythonApp` implements `abci.Application` by piping
line-delimited JSON to a child process. The command must implement
`Info`, `InitChain`, `CheckTx`, `PrepareProposal`, `ProcessProposal`,
`FinalizeBlock`, `Commit`, and `Query`; `python -m arne.abci` does. Every
request includes the network and chain ID. The bridge compares the Python app
hash with what CometBFT expects, so a divergence halts rather than forks.

The Python app accepts `--genesis <file>` and `--data-dir <dir>`; without
`--data-dir` it keeps the ledger in memory. Run the command from the repository
root (or give an absolute project path) so `uv` resolves the environment.

Wire interoperability is covered by
`TestMixedGoPythonDevnetFinalizesSameChain`: one Go app and one Python app,
each behind its own CometBFT node, must finalize the same chain and the test
compares every block hash. Because both nodes use CometBFT's authenticated
peer transport, the network wire is byte-identical; the language boundary is
the ABCI app bridge, where the Python app hash must match what CometBFT expects
or the node halts.

`shortcut:` Python does not ship a standalone P2P or consensus stack. It runs
`python -m arne.abci` behind CometBFT, so "Python node" means a Python
application on the shared transport, not a second implementation of the
transport. A standalone Python node that joins without CometBFT is not
implemented.

## Peer transport and network identity

`internal/p2p` owns the node-side policy around CometBFT's peer transport.
CometBFT already encrypts and authenticates every connection with the node's
ed25519 key and carries the chain ID and protocol version in its handshake;
this package decides which networks and peers that handshake may admit:

```go
policy, err := p2p.Default(network) // chain ID, class, peer limits
policy.ListenAddress = "tcp://0.0.0.0:26656"
policy.Allowlist = []string{memberNodeID} // consortium only
if err := policy.Apply(cfg); err != nil { ... }

session, err := policy.Handshake(p2p.Offer{
    Network: "arne:consortium/acme", Chain: "arne-consortium-acme-1",
    NodeID: peerNodeID, Versions: []uint16{1},
})
```

- `Default` derives the class and chain ID from the network ID, so
  `arne:testnet` is `arne-testnet-1` and `arne:consortium/acme` is
  `arne-consortium-acme-1`. A config whose chain disagrees with its network is
  refused rather than allowed to peer with the wrong chain.
- Public networks discover peers: peer exchange stays on, the address book is
  strict, and an allowlist is a configuration error because it would silently
  disable discovery. Consortium networks need an allowlist, disable peer
  exchange, and mark every member private so members are not gossiped.
  `Config.FilterPeers` wraps the ABCI app so CometBFT drops any peer whose
  authenticated node ID is not listed or configured as a relay, anchor,
  persistent peer, or seed.
- `Handshake` checks the claimed network, chain, node ID, and version range
  before any application message is accepted. Each mismatch has its own error:
  `ErrNetwork`, `ErrChain`, `ErrIdentity`, `ErrVersion`, and `ErrNotAllowed` for
  a peer that speaks the protocol but is not a consortium member. The highest
  version both sides support wins.
- `NodeID` derives the same identity CometBFT's secret connection
  authenticates: the first 20 bytes of `SHA-256` over the encoded public key, in
  lowercase hex. An allowlist therefore holds real peer identities, not names a
  peer can claim.
- `arned start` applies the policy and takes `--p2p-allowlist` for consortium
  members. `Apply` sets addresses, limits, and discovery but leaves peers from
  an existing `config.toml` in place when the policy lists none.

### NAT, relays, and anchor peers

A node behind NAT cannot accept inbound connections. Set `OutboundOnly` (or
`--p2p-outbound-only`) and give it a seed, persistent peer, or relay to dial:

```go
policy.OutboundOnly = true
policy.RelayPeers = []string{relayNodeID + "@relay.example.com:26656"}
policy.AnchorPeers = []string{anchorNodeID + "@anchor.example.com:26656"}
report := policy.Report()
if report.Mismatch {
    fmt.Printf("p2p: %s; continuing with outbound connectivity\n", report.Reason)
}
```

- `Report` says whether the node advertises an address, whether that address
  looks publicly reachable, and why not. A public network with no advertised
  address, or with a loopback, private, unspecified, or link-local host, is
  reported as a mismatch. The node keeps running and stays usable outbound;
  `Apply` still writes the advertised address unchanged, because this package
  cannot prove reachability without an external dialer.
- Outbound-only nodes must not advertise an address, because advertising one
  that peers cannot dial wastes their retries. They must also have at least one
  seed, persistent, relay, or anchor peer to dial.
- Relay peers are added to the persistent set, so the node keeps an outbound
  connection to them even when peer exchange is off. Anchor peers are added the
  same way and also become CometBFT `unconditional_peer_ids`, so they are
  redialled even when the connection limits are full. Listing a peer twice, or
  as both a relay and an anchor, does not duplicate it.
- `arned start` exposes `--p2p-advertise`, `--p2p-outbound-only`,
  `--p2p-relay`, and `--p2p-anchor`; a reachability mismatch is printed and
  startup continues.

`shortcut:` this configures outbound-only operation, relay connectivity through
persistent peers, and anchor reconnects. CometBFT has no hole punching, UPnP, or
relay circuits, so a true relayed transport needs a layer that does not exist
here. Reachability is a heuristic, not a live inbound probe.

### Discovery and backoff

`p2p.NewDiscovery` tracks bootstrap connectivity without doing I/O. The caller
reports which bootstrap peers answered, and the returned status says whether the
node has joined gossip, how many peers it holds, and when to retry:

```go
discovery, err := p2p.NewDiscovery(policy, 2, 5, 60) // min peers, backoff, cap
status, err := discovery.Observe(now, reachableNodeIDs)
switch status.State {
case p2p.StateJoined:   // at or above the minimum, retry reset
case p2p.StateDegraded: // status.RetryAt is the next attempt
}
```

- Public discovery accepts any validated node ID; a consortium node counts only
  allowlisted peers, so a stranger that speaks the protocol never enters the set.
- Below the minimum the node reports `degraded` and schedules a retry with
  exponential backoff capped at the configured maximum. Attempts before
  `RetryAt` are ignored rather than hammering an unreachable bootstrap, and
  reaching the minimum resets the delay.
- `Admit` applies the same handshake checks plus the connection cap and returns
  `ErrFull` once inbound plus outbound peers are exhausted. `Disconnect` drops a
  peer, so the next observation reports degraded again.

`shortcut:` this decides policy, not transport: nothing here dials peers or
traverses NAT. Scoring and bans live in `Guard`, snapshot trust in `statesync`,
and relay connectivity works by keeping outbound connections to configured
relay peers; CometBFT has no hole punching or relay circuits. The devnet in
`internal/multinode` still relaxes the address book for loopback peers. Pick a
chain ID matching `protocol.ChainID` when hand-writing genesis.

### Gossip relay queue

`p2p.NewGossip` is the relay decision in front of the network: it remembers
message IDs so a duplicate is not re-relayed, enforces per-class size limits,
and serves blocks before transactions:

```go
gossip, err := p2p.NewGossip(4<<20, 1<<20, 4096, 100_000)
if gossip.Offer(p2p.Message{Kind: p2p.Block, ID: blockHash, Size: 812_000}) == p2p.Queued {
    // relay Next() in order; blocks always come first
}
```

- Deduplication is per class: the same hash as a transaction and as a block are
  different messages, which prevents a crafted hash from masking a block.
- A message is marked seen only when it is queued, so a full queue refuses for
  now (`Full`) without suppressing the message forever. Re-offering after space
  frees works.
- Oversized messages are refused against the block or transaction limit and are
  counted; malformed IDs, unknown classes, and non-positive sizes are `Invalid`.
- The seen set is bounded and evicts the oldest ID, so a flood cannot grow it
  without limit. Eviction trades perfect suppression for bounded memory.
- `Stats` counts queued, duplicate, oversized, full, invalid, and evicted
  messages so operators can see suppression working.

### Peer scoring and bans

`p2p.NewGuard` tracks each peer's message rate, score, and ban state. Compose it
in front of the relay queue and the handshake:

```go
guard, err := p2p.NewGuard(p2p.AbusePolicy{
    RateCount: 100, RateWindow: 10, InitialScore: 50,
    InvalidPenalty: 5, OversizedPenalty: 10, ThrottlePenalty: 1,
    BanDuration: 3600,
})
if err := guard.Allow(peerID, now); err != nil {
    // ErrThrottled or ErrBanned: drop the message, keep the connection
}
view, err := guard.Record(peerID, p2p.OutcomeInvalid, now)
if view.Banned {
    // disconnect; Admit refuses this peer until view.BannedUntil
}
```

- `Allow` counts one message in a half-open window `(now-window, now]`. At the
  limit the message is refused with `ErrThrottled` and costs score; the refused
  message is not counted, so backing off is enough to recover.
- `Record` rewards valid traffic one point up to the initial score and
  subtracts the configured penalty for invalid, oversized, or throttled traffic.
  A score at or below zero bans the peer for `BanDuration`, and every call while
  banned returns `ErrBanned` with the expiry time.
- Bans expire by time, not by a cleanup job: `Admit` and `View` clear an expired
  ban, restore the initial score, and empty the rate window, so the peer
  reconnects subject to the normal handshake and connection caps.
- `Peers` returns known peers in stable order; `View` reports score, window
  occupancy, and ban deadline for metrics and operator tooling.
- Connection limits live in `Discovery`, message-size limits in `Gossip`, and
  the score/rate/ban decision here. An operator gets all three by wiring the
  same peer ID through each layer.

`shortcut:` scores and bans are in memory only and are not shared between nodes
or persisted across restarts. A restarted node forgets a ban, though the peer
still has to pass the handshake and the caps. A coordinated attacker can also
spread traffic across many node IDs; reputation sharing is not implemented.

### Eclipse and partition detection

Two checks keep a node from being quietly cut off:

```go
diversity, err := p2p.NewDiversity(5000) // no group above 50% of peers
err = diversity.Check([]p2p.PeerGroup{
    {NodeID: peerID, Group: operatorOrNetworkRange},
})

partition, err := p2p.NewPartition(6667, 60) // >2/3 power, 60s threshold
status, err := partition.Observe(now, signedPower, totalPower)
if !status.CanFinalize {
    // refuse new blocks before the threshold too
}
if status.Partitioned {
    // page an operator: no quorum for the whole threshold
}
```

- `Diversity.Check` groups peers by operator or network range and rejects a set
  where one group holds more than `MaxShareBPS`. Duplicate node IDs, empty
  groups, and an empty set are configuration errors, not silent passes.
- `Partition.Observe` computes reachable power and flips `CanFinalize` off the
  moment quorum is lost, regardless of what local peers claim. It reports
  `Partitioned` only after `Threshold` seconds without quorum, so a short blip
  does not raise an alarm.
- `CheckFinality` is the hard gate for a block: below quorum it returns
  `ErrNoQuorum` even when every connected peer presents a chain. Regaining
  quorum, for example through a configured anchor, clears `Since` and
  `Partitioned` and re-enables finality.
- Quorum math is integer-safe: signed power times 10000 is compared against
  total power times the configured basis points without overflowing `uint64`.

`shortcut:` both checks are decisions, not wiring. CometBFT's own consensus
still produces blocks; a deployment must call `CheckFinality` before accepting
a commit and feed `Observe` from its peer set. Anchor reconnects come from the
persistent and unconditional peer lists, not from a discovery crawler.

### State sync verification

`internal/statesync` decides whether a peer's snapshot can be trusted. It does
not download or store anything; it verifies an offer against a validator set the
node already trusts and returns the accepted height and root:

```go
result, err := statesync.Verify(statesync.Offer{
    Snapshot:    offered,
    Base:        base, // required when offered is incremental
    Certificate: cert,
}, statesync.Trusted{Network: network, Set: genesisValidators})
if err != nil {
    // discard the snapshot and fall back to block sync
}
```

- The snapshot must pass `snapshot.Verify` first: its digest covers every
  field, its blocks are ordered and chained, and its state root recomputes from
  the state it carries.
- The snapshot's network and chain must match the trusted network. A snapshot
  for another chain is discarded even if it is internally valid.
- The certificate height must equal the snapshot height and its state root must
  equal the snapshot's. A mismatched height is `ErrHeight`; a mismatched root is
  `ErrRoot`.
- `lightclient.Verify` then requires signatures from more than two thirds of
  the trusted voting power over the certificate message. Insufficient, forged,
  duplicate, or unknown-validator signatures reject the offer as
  `ErrCertificate`.
- An incremental snapshot needs its full base; without it verification fails
  rather than assuming the missing history. The caller gets `Kind` and
  `SignedPower` back for logging.

`shortcut:` this is the trust decision only. Nothing here downloads snapshot
chunks, persists the accepted snapshot, or applies it to a store; wiring the
verified offer into `snapshot.Restore` and block sync is left to the node. The
trusted set must come from genesis or a previously verified certificate, never
from the peer offering the snapshot.

## Network profiles and coordinated activation

A network profile is operator-supplied JSON. It is not a second source of
truth: `internal/profile` checks every identity field against `protocol`, then
ties the running genesis file to the profile before the node starts.

```json
{
  "name": "testnet",
  "network": "arne:testnet",
  "class": "testnet",
  "chain": "arne-testnet-1",
  "genesis_hash": "…64 lowercase hex…",
  "params": {"max_memo_bytes": "4096"},
  "seeds": ["bbbb…@seed.testnet.arne:26656"],
  "release": "rc"
}
```

```go
p, err := profile.Load("testnet.json")
if err != nil {
    return err // ErrInvalid: bad identity, release, hash, or seed
}
if err := p.Check(genesisHash, appGenesis.Network, appGenesis.Chain); err != nil {
    return err // ErrMismatch: wrong network, chain, or genesis
}
```

- `name` is the short network (`testnet`, `consortium/acme`), `class` is the
  network class, and `chain` is the CometBFT chain ID. All three must agree with
  `network`, so a profile cannot point one network at another's chain.
- `genesis_hash` pins the genesis file. Leave it empty for an unpinned profile,
  such as a devnet whose genesis is generated on first start; identity is still
  checked.
- `seeds` are `<node-id>@<host>:<port>`. Each profile carries only its own
  network's seeds; `arned start --profile` installs them into the peer policy.
  A malformed or duplicate seed is rejected before startup.
- `release` is `stable`, `rc`, or `dev`. It names the release channel the
  network follows; it does not change the binary.
- `params` documents the network's parameter set. It is informational today:
  the ledger's genesis parameters remain authoritative.

`arned start --profile <file>` loads the profile, rejects a conflicting
`--network`, verifies the genesis file, and uses the profile's seeds. The same
checks are available to tooling without starting a node.

### Coordinated upgrade activation

`governance.Activate` answers one question at a declared activation height: has
enough voting power installed the approved artifact?

```go
a := governance.Adoption{
    Power:   map[string]uint64{"val-a": 300, "val-b": 200, "val-c": 100},
    Running: map[string]bool{"val-a": true, "val-b": true},
}
result := governance.Activate(proposal.ActivationHeight, a, 0, 0)
if result.Due {
    // apply the new rules from this height
} else if result.Postponed {
    // move the proposal to result.Height and alert operators
}
```

- The default threshold is `SuperMajorityBps = 6667`, strictly more than two
  thirds of voting power. Two of three equal validators is 6666 bps and is not
  enough; the extra basis point matters at the boundary.
- When adoption is short, `Postponed` is set, `Height` moves to
  `declared + DefaultActivationRetry`, and `AdoptionBps` reports what the
  network actually has. Calling `Activate` again at the next declared height
  decides again.
- Validators that are not listed in `Running` count as unready; IDs in
  `Running` that are not in `Power` are ignored.

`shortcut:` activation is a decision helper, not a scheduler. The node does not
poll governance proposals or move their activation height on its own, and there
is no automatic operator alert yet; the caller must persist the new height and
publish it. Non-consensus services can still roll or canary independently.

## Adding a transaction type

1. Add the type string and payload schema in `internal/protocol`.
2. Add the handler and conservation implications in `internal/ledger/apply.go`.
3. Mirror it byte-for-byte in `python/arne/{types,ledger}.py`.
4. Add Go and Python tests for success and every failure path.
5. Add a vector in `cmd/genvectors`, run `make generate`, then `make conformance`.
6. Document the payload and error codes in `docs/api-reference.md`.
7. Run `make check` and the Python suite before committing the change.

## SDKs

Both SDKs are thin clients over the REST surface: they build, sign, and submit
the same canonical transactions the node accepts. Wallets derive from a BIP-39
mnemonic at `m/44'/9999'/0'/0/index` and are bound to one network.

Go, from `sdk/go/arne` (reference on
[pkg.go.dev](https://pkg.go.dev/github.com/anorebel/coin/sdk/go/arne)):

```sh
go get github.com/anorebel/coin/sdk/go/arne@latest
```

```go
ctx := context.Background()
client := arne.New("http://127.0.0.1:8080")

payer, mnemonic, err := arne.NewWallet("arne:devnet")
if err != nil {
    panic(err)
}

native := arne.NativeAsset("arne:devnet")
hash, err := payer.Send(ctx, client, arne.TxTransfer, arne.Payment{
    To: "arce1...", Asset: native, Amount: 1_250_000_000,
}.Payload())
receipt, err := client.WaitReceipt(ctx, hash)
```

Python, from `arne.sdk` in the `arne` package on
[PyPI](https://pypi.org/project/arne/):

```sh
uv add arne        # or: pip install arne
```

```python
from arne import types
from arne.sdk import Client, Payment, Wallet

client = Client("http://127.0.0.1:8080")
payer = Wallet.new("arne:devnet")[0]
native = types.native_asset("arne:devnet")

hash = payer.send(client, types.TX_TRANSFER, Payment(
    to="arce1...", asset=native, amount=1_250_000_000,
).to_payload())
receipt = client.wait_receipt(hash)
```

`Send`/`send` reads the signer's nonce, sets a one-hour expiry and the native
fee asset, and signs; `WaitReceipt`/`wait_receipt` polls until the transaction
is included. Errors are typed: `arne.IsCode(err, "ESCROW_NOT_FOUND")` in Go,
`is_code(exc, "ESCROW_NOT_FOUND")` in Python, with the HTTP status on the error.
`TestQuickstart` and `tests/test_sdk.py` exercise these flows against a devnet
on every run; `example_test.go` is compiled with the package.

## Testing

```sh
go test ./...                      # all Go packages
go test -race ./...                # CI runs this
uv run pytest tests -q             # Python suite
uv run pytest tests/test_vectors.py -q
go test ./tests -run TestVectors -v
make security                      # govulncheck and pip-audit
```

The conformance runner loads `spec/vectors/{cbor,keys,smt,ledger,tx,memo,uri}.json` and
requires both languages to reproduce every byte:

- CBOR encode/decode and non-canonical rejection
- mnemonic → key → per-network address
- tree roots and inclusion/exclusion proofs
- genesis, block state roots, tx roots, block hashes, receipts
- transaction envelope bytes, hashes, signatures, and closed-schema rejection
- memo key derivation, version 1 ciphertext bytes, and opening a pinned hybrid
  envelope (hybrid sealing always uses fresh randomness, so its bytes cannot be
  reproduced)
- payment URI parsing, warnings, canonical form, and rejection cases

To prove a runner is real, temporarily corrupt one vector value; both suites
must fail. Do not commit the corruption.

`tests/differential_test.go` adds randomized differential coverage: it builds
valid and malformed-free transaction envelopes plus nested canonical CBOR
values, writes them to a temporary corpus, and asks `python -m arne.diffcheck`
to decode and re-encode each one. Both encoders must produce identical bytes
and the same transaction hash.

The same check also replays a shared state snapshot through both ledgers: a
sequence of signed transfers, approvals, `transfer_from`, batches, intents,
and subscriptions, including underfunded, stale-nonce, unknown-asset, and
expired transactions. After every transaction it compares the state root and
the success flag, error code, and fee. A divergence fails the build. The test
skips when `uv` is absent; CI's conformance job runs it after `uv sync`.

## gRPC

The gRPC API is generated, not written by hand, so it cannot drift from REST:

```sh
make proto    # OpenAPI -> node.proto + route tables -> buf lint -> Go and Python code
```

1. `cmd/genproto` reads `spec/openapi/openapi.json`. Each operation becomes an
   RPC named after its `operationId`. Path and query parameters become request
   fields, header parameters become metadata, a JSON body becomes `body`, and a
   CBOR body becomes `bytes tx`. Component schemas become messages, with
   `allOf` and `oneOf` merged, `additionalProperties` as maps, and scalars as
   proto3 `optional` so presence matches the JSON. A component with no
   properties is an error: describe its fields instead.
2. Field numbers live in `spec/proto/arne/v1/field_numbers.json`. A new field
   takes the next free number in name order; a field that leaves the schema is
   `reserved`. Never edit the file by hand.
3. It also writes the method-to-route tables, `internal/grpcapi/routes_gen.go`
   and `python/arne/grpcapi/routes.py`.
4. `buf lint` checks the proto (`buf.yaml`). Pinned `protoc-gen-go` and
   `protoc-gen-go-grpc` write `internal/grpcapi/arnev1`, and `grpcio-tools`
   writes `python/arne/v1`.

At runtime, `grpcapi.Register` builds the service from the route table. Each
call turns the request message into an `http.Request` and runs the Echo
handler in-process. Integers are sent as JSON numbers, since protojson would
quote 64-bit values. The caller's address and TLS state are kept, so rate
limits and admin mTLS behave as over REST. The reply is decoded with
`protojson` strictly: a field the handler returns that the schema lacks is an
`INTERNAL` error, not a silent drop. The Python server (`arne.grpcapi.server`)
does the same over its own REST listener on loopback. A per-process secret
lets it name the real caller for rate limiting (`ApiConfig.peer_secret`).

`TestGRPCParityWithREST` calls all 52 RPCs and the event stream on a node with
every feature on, both ways. Reads must match field for field. Writes are
compared by sending the REST call with an `Idempotency-Key` and the gRPC call
with the same key, which must replay the stored reply. Every REST reply must
also decode strictly and re-encode to the same JSON. The test fails if a route
has no case. `tests/test_grpc_parity.py` does the same against the Python
node. Writing these tests found and fixed several OpenAPI gaps: untyped
schemas for escrows, intents, subscriptions, transfers, workspace, and audit
grants; a free-form `Status`; three missing `Proof` fields; wrong `204`/`201`
codes; and undocumented `after`/`limit` on the grant log.

`make check-generated` regenerates everything and fails on any diff.

## The python branch

All development happens on `main`, which holds both nodes. The `python` branch
publishes the Python node on its own: `python/`, the Python tests, the Rust
crypto core it loads, `spec/`, the packaging files, and a README and CI
workflow from `scripts/python-branch/`. No Go code is on it.

`scripts/python_branch.py` builds the branch tree from a `main` commit object
with git plumbing, never from the working tree, so one source commit always
gives the same tree. Each branch commit carries a `Source-Commit:` trailer,
and its author and dates are copied from the source, so syncing twice adds
nothing.

```sh
make python-branch          # sync: commit main's tree onto python
make check-python-branch    # fail on a hand edit, or if main has moved on
python3 -I scripts/python_branch.py export /tmp/py   # write the tree to a directory
```

- CI's `python-branch` job syncs and pushes the branch after every push to
  `main`. The branch's own CI builds the crypto core and runs ruff and the
  Python suite on the branch tree alone, then checks that the tree is exactly
  what its source commit generates and that the source is on `main`.
- A change to `main` that touches only Go files leaves the branch tree as it
  is; no commit is made.
- Releases tag the same source twice. The release workflow waits until the
  branch carries the commit tagged `vX.Y.Z`, then tags it `python/vX.Y.Z`
  (`scripts/python_branch.py tag vX.Y.Z`). It refuses if the branch commit
  differs from what that tag generates.

## Python performance floors

`make bench-python` (or `uv run python -m arne.bench`) measures block
application, in-process API requests, and block import on the current machine:

```text
block    3113.9 tx/s  floor 200  ok
api        88.5 req/s  floor 50  ok
sync      740.0 tx/s  floor 200  ok
```

It exits non-zero when a result is below its conservative floor: 200 tx/s for
block application and import, 50 req/s for the in-process API client. Run it on
deployment-class hardware; shared CI runners are too noisy for a meaningful
floor and do not run it. Pass `--txs` and `--requests` to change the sample
size (at most 64 transactions per signer).

## Canonical CBOR

`spec/cbor/canonical.cddl` defines every wire and state map, and
`spec/cbor/README.md` states the deterministic rules: shortest forms, definite
lengths, length-first key ordering, and no floats, tags, or duplicate keys.
Transaction envelopes and signatures are closed maps in `v: 1`; unknown fields
are `INVALID_SCHEMA`. The payload map stays open because each transaction type
owns it.

## Storage

Pebble keys: `b<height>` for blocks, `meta/last`, `meta/schema`, and since
schema 2 one `k/<state key>` entry per state key with `meta/state_height`.
Block records are `SHA-256(payload) || JSON payload`; a checksum mismatch is
`ErrCorrupt` and the node refuses to load. State entries carry no checksum of
their own: a damaged one changes the state root, and the node compares the
loaded root with the last block's on start and halts on divergence.

`State` records every key written since the last commit. `SaveCommit` writes
the block, `meta/last`, and only those keys (a missing key is deleted) in one
synced batch, so a crash leaves the last fully committed height and the write
cost follows the block, not the state. `SaveState` replaces the whole range for
genesis and restore. Schema 1 stored the entire state as one `state/current`
record rewritten every block; migration 2 splits it into per-key entries (and
its `Down` folds them back). Producing a one-transfer block on Pebble takes
about 16 ms at 50,000 accounts, down from 262 ms.

`internal/storage.SchemaVersion` is the newest schema this binary understands;
an unversioned store reports 0. Add a step to `schemaMigrations` with a unique
`Version`, `Name`, and replay-safe `Up` (plus `Down` when rollback is
meaningful). Each step runs in a batch that also writes `meta/schema`, so an
interrupted migration leaves the previous version. Startup calls
`Store.Migrate(SchemaVersion)`; `arned migrate` does the same on demand. Never
delete `meta/schema` to "reset" a store — it hides a half-applied migration.

`Store.Prune(before)` deletes blocks below a height in one synced batch; the
state snapshot and last-height marker are untouched. The node calls it after
each commit when `Config.KeepBlocks` is non-zero, and evicts the matching
in-memory blocks and receipts. Archive mode is `KeepBlocks == 0`.

The Python node uses `FileStore`: one JSON file per block, a checksummed
`state.json` snapshot, and `state.log`, one checksummed line of changed keys
per block. The block file is the commit point: on load, log lines newer than
the last block are skipped and a torn final line is ignored, so a crash cannot
leave state ahead of the chain. Every 256 blocks the log is folded into a new
snapshot. `RocksStore` uses the Go key layout above. Its schema version lives in `schema.json`, with
`SCHEMA_VERSION` and `_MIGRATIONS` mirroring the Go registry; opening a store
auto-migrates. Each write goes to a temporary file, is fsynced, renamed, and the
directory is fsynced, so a crash leaves either the old or the new file. The data
directory is locked with `flock` for the life of the store: a second process
that opens it gets `storage: ... is in use by another process` instead of
corrupting the chain. `shortcut:` a file store is not RocksDB; upgrade when
block volume or concurrent writers matter.

`internal/snapshot` exports the app store as gzipped JSON. `Create` reads the
last block and state, optionally from a full base, and stamps a SHA-256 digest
over the whole document. `Verify` recomputes the digest and state root, checks
block heights, `tx_root` values, and predecessor links. `Restore` requires a
nonexistent destination, writes into a temporary sibling store, migrates it to
the current schema, and renames it into place. Incrementals require the full
base for both verification and restore. `shortcut:` snapshots are built in
memory; stream the state map if production block volume makes that costly.

`internal/indexer` is an optional Postgres read model. `CatchUp` finds the
indexed height, walks back over any stored block that no longer matches the
node, applies blocks in order, and stops with `ErrPruned` when the node no
longer has a needed block. `Postgres.Apply` deletes the orphaned suffix and
upserts in one transaction, so retries are idempotent. `Async` serializes
catch-up on a worker: `Submit` only signals it, a 5-second ticker retries after
an outage, and schema creation is lazy, so a database that is down at startup
does not stop the node. The indexer is not consensus state; a lost or stale
index is rebuilt from the node. `shortcut:` the read model stores block headers
and transaction positions only; add receipts and balances when an explorer
needs them.

## Validator staking

`internal/staking` (mirrored by `python/arne/staking.py`) is the deterministic
staking state machine. A validator registers with an address, a BLS consensus
key, a matching proof of possession, a commission, and at least the minimum
self-bond. Registration verifies the PoP against the network and validator
address, so the same rogue-key rule as `internal/crypto/bls` applies.

`AdvanceEpoch` is the only place voting power changes. It requires the exact
first height of the next epoch, releases completed unbonding entries, moves
eligible pending validators to `active`, moves ineligible ones back to
`pending`, and drops jailed, unbonding, and unbonded validators from the set.
Voting power is the validator's bonded stake, capped at `max_power_bps` of the
active set's total stake; the cap never increases anyone's power. Mid-epoch
delegations and undelegations are visible immediately in `Stake` but not in
`VotingPower` until the next epoch.

`spec/vectors/staking.json` drives both implementations through activation,
mid-epoch delegation, the voting-power cap, self-bond removal, jail/unjail,
unbonding, and rejection cases. Keys and PoPs come from `spec/vectors/bls.json`.

### Epoch rewards

`DistributeRewards(budget, treasuryBps)` settles one epoch. `treasuryBps` of the
budget goes to the treasury; the rest is shared by bonded stake across
validators whose status is `active`. Jailed, pending, unbonding, and unbonded
validators are excluded, so a validator jailed for part of an epoch and its
delegators earn nothing for that epoch.

Each validator keeps its commission from its gross share. The remainder is
split across its delegations by stake, including the validator's own
delegation. Rounding dust goes to the treasury, and the function refuses to
return a distribution whose parts do not sum to the budget. If no validator is
eligible, the treasury takes the whole budget.

`spec/vectors/rewards.json` covers proportional splits, commission, jailed
exclusion, rounding dust, and the empty active set.

`shortcut:` the package tracks stake accounting, not ledger balances, and the
node still gives CometBFT a static validator set. Wire `AdvanceEpoch` and
`DistributeRewards` into `FinalizeBlock` before treating on-chain staking or
rewards as live.

### Ledger bonded stake

`internal/ledger` also carries the ARCE bonded by ordinary holders for
governance voting power. This is separate from validator staking: it is a
ledger balance lock, not a consensus registration. Four transaction types
exist:

| Type | Payload | Effect |
|------|---------|--------|
| `bond` | `amount` | Moves native ARCE from the signer into the `staked` pool |
| `unbond` | `amount` | Moves ARCE from `staked` into `unbonding` with a release time |
| `delegate` | `delegate` | Points the signer's bonded ARCE at another account; `""` clears it |
| `withdraw_unbonded` | none | Credits every matured unbonding claim back to the signer |

Bonding is native-only. `unbond` never releases funds immediately: the claim
matures after `unbonding_seconds` (21 days by default) and pays out on
`withdraw_unbonded`. A withdrawal before maturity is a successful no-op, so a
client can retry it. Self-delegation and delegation cycles are rejected with
`DELEGATION_INVALID`; unbonding more than the bonded amount is
`INSUFFICIENT_STAKE`.

The `staked` and `unbonding` pools make the lock visible to
`CheckConservation`, and `CheckStake` additionally requires the pools to equal
the sum of per-account claims. `BondedStake()` and `Delegations()` are the read
models `governance.VotingPower` consumes; a voter with delegated stake casts
the delegate's ballot while the delegator stays attributed.

`python/arne/ledger.py` mirrors the same keys, payloads, errors, and pool
accounting, and `spec/vectors/ledger.json` drives both implementations through
bonding, unbonding, failed withdrawals, delegation, cycles, and withdrawal
after maturity.

### Consensus keys

The ledger tracks CometBFT's validator keys so it can change them. At
`InitChain` the app records every Ed25519 genesis validator:

```text
consensus_key/<hex pubkey>/power   voting power, 0 once retired
consensus_key/<hex pubkey>/since   height it became active (0 at genesis)
```

`rotate_consensus_key` takes `{old, new, old_sig, new_sig}`. Both keys sign
`cbor({domain: "arne-rotate-consensus-key-v1", chain, old, new})`. The old key
must be active, the new key must never have existed, and the old key must not
have become active in the current block. On success the old key's power drops
to 0, the new key takes it, and the receipt carries a `rotate_consensus_key`
event with `old`, `new`, and `power`. `ledger.ValidatorUpdates(receipts)`
turns those events into `FinalizeBlock` validator updates, `(old, 0)` then
`(new, power)`, in transaction order. Failed transactions keep no events, and
the rules above keep every key unique within a block, so CometBFT never
receives a conflicting update.

The Python bridge passes the genesis validators in `init_chain` and returns
`validator_updates` from `finalize_block`, so a mixed network agrees on the
validator set. `TestDifferentialConsensusKeyRotation` replays valid and
refused rotations through both ledgers.

## Slashing

`internal/slashing` (mirrored by `python/arne/slashing.py`) accepts evidence,
applies the penalty through `staking.Penalize`, and jails the validator. Every
penalty is split into reporter, treasury, and burn shares by `SplitPenalty`:

```go
split := slashing.SplitPenalty(slashed, slashing.Params{
    ReporterBps: 1000, ReporterCap: 500, BurnBps: 2000,
})
```

- The reporter gets `ReporterBps` of the slashed amount, capped at
  `ReporterCap` when it is non-zero.
- The burn gets `BurnBps` of the slashed amount. If the reporter and burn would
  exceed the slash, the burn is reduced.
- The treasury takes the rest, including the reporter-cap excess, so the parts
  always sum to the slashed amount.

Double-sign evidence contains two signed votes at the same height and round
with different block hashes. Both signatures are checked against the
validator's registered BLS key over `VoteMessage`, so changing a hash, height,
round, or signer invalidates the evidence. Evidence must arrive within
`window_blocks` of the equivocation height; stale, duplicated, malformed, and
forged evidence is rejected before any stake changes.

Downtime evidence is structural: a complete window with `total` equal to its
span, a missed share at or above `downtime_threshold_bps`, and a window of at
least `downtime_min_blocks`. The consensus adapter must derive `missed` from
finalized commit data; the library cannot prove an absence from signatures, so
do not accept downtime evidence from an untrusted caller.

`spec/vectors/slashing.json` covers valid, stale, duplicate, forged, and
below-threshold cases in both implementations, and `spec/vectors/slashsplit.json`
covers the reporter cap, burn share, treasury remainder, and zero slash.
`shortcut:` penalties are computed but not moved in the ledger, and the engine
is not yet fed by CometBFT evidence.

## Light client

`internal/lightclient` (mirrored by `python/arne/lightclient.py`) verifies a
commit certificate against a trusted validator set. Every signature is checked
over `Message` (network, height, round, block hash, state root, next validator
root). Unknown and duplicate signers are rejected, and the signed power must
exceed two-thirds of the trusted total. A certificate at or below the trusted
height is rejected as outdated.

Validator-set roots are sparse Merkle roots over `validator/<id>` entries whose
values bind the BLS public key and power. `Prove` and `VerifyMember` give an
inclusion proof for one validator; `Advance` accepts a next set only when its
root matches the certificate and its height is exactly one greater. State
inclusion reuses `internal/smt` against the certificate's state root.

`spec/vectors/lightclient.json` covers a valid certificate, insufficient
quorum, an outdated set, a forged signature, an unknown signer, and a duplicate
signer. `shortcut:` the node does not yet produce these certificates; CometBFT
finality is still the live source of truth.

## Validator admission

`internal/admission` (mirrored by `python/arne/admission.py`) implements the two
network admission modes. Public mode admits any validator that passes staking
registration; consortium mode requires distinct approvals from the policy's
authorized approvers.

`Approve` records the approver and stamps the height when the threshold is
reached. Unknown approvers, duplicate approvals, and changes after approval are
rejected. `Approved()` returns the map consumed by `staking.SetAdmission`; a
nil map means public admission, and a non-nil map restricts activation to the
listed addresses at the next epoch. That is how an unapproved consortium
validator stays pending while an approved one enters the active set.

`spec/vectors/admission.json` covers public join, a threshold-two consortium,
duplicate and unauthorized approvals, and unapproved rejection. The Go and
Python tests also drive the staking epoch to prove admission gates activation.

`shortcut:` approval records live in this library, not in ledger state; submit
them through a governance transaction before calling admission authoritative.

## Workspace roles and audit

`internal/workspace` (mirrored by `python/arne/workspace.py`) owns roles,
permissions, and the audit log. `Load(path)` reads `members` and `principals`
maps from JSON, loads `<path>.audit.jsonl`, and saves membership changes
atomically with mode `0600`. The file contains API keys; treat it as a secret.

The permission matrix is data, not scattered checks: `Authorize(member,
action)` is the single source of truth. `Require` audits denials, while mutating
methods audit successes with the previous and new role. `SetRole`/`Remove`
reject non-managers, block admins from touching owners, and keep at least one
owner. The API wraps payment submit/read and workspace routes with
`workspaceAction`, so a missing or unmapped key is `401` and a denied role is
`403`. Payment submission also appends an `accepted` entry with the tx hash.

`shortcut:` the audit log is held in memory as well as appended to disk; stream
it when audit volume makes that costly. Membership storage is a JSON file, not
an external IAM system.

## Team channels and messages

`internal/channel` (mirrored by `python/arne/channel.py`) is the channel message
log. The node exposes it as `GET`/`POST /v1/channels/{channel}/messages`, the
`arned channel publish|read` commands, and `PublishMessage`/`Messages` in the Go
SDK and `publish_message`/`messages` in the Python SDK. The store is created by
`arned start`; `--channel-retention` controls the default window.

```go
store, err := channel.New(channel.Config{Retention: 30 * 24 * time.Hour})
stored, duplicate, err := store.Publish(channel.Message{
    Channel: "team", Sender: "alice", ClientID: "invoice-42", Text: "sent",
})
page, err := store.Read("team", 0, 100) // after=0 starts at the oldest
```

- A message ID is the first 16 bytes of `SHA-256("arne-message-v1\0" || ...)`
  over the length-prefixed channel, sender, and client ID. Retrying with the
  same client ID returns the stored message (`duplicate` is true) instead of
  appending. Reusing a client ID with different content is
  `ErrConflict` / `conflict`.
- Plaintext messages carry text, a payment reference, a system notice, or a
  file pointer. Payment references and file hashes are 64 lowercase hex
  characters. The file pointer carries only a hash and retrieval pointer; the
  store never holds file bytes. A notice is marked `system` and a message may
  carry a payment or a file, not both.
- Encrypted channels set `Ciphertext` (up to 64 KiB) and leave the plaintext
  fields empty. The store does not encrypt; MLS (10.6) supplies the ciphertext.
- Ordering is a per-channel sequence. `Read(channel, after, limit)` returns
  messages after the cursor. Delivery is at-least-once because the log is
  append-only until retention and a reader can fetch the same page again.
  `Subscribe` returns best-effort sequence hints, not a durable queue; a reader
  that misses a hint catches up with `Read`.
- Retention is per channel (`SetRetention`) with a store default. Expired
  messages are never returned, `Prune` drops them, and a cursor that missed
  them returns `ErrExpired` / `cursor_expired`. Restart from the oldest
  available sequence.
- `spec/vectors/messaging.json` holds ID, payload, and rejection cases used by
  both implementations.

### Group epochs

`internal/mls` (mirrored by `python/arne/mls.py`) supplies the ciphertext for
encrypted channels. It implements
the MLS group-key model — one secret per epoch, rotated on every add, remove,
or update — not RFC 9420 on the wire. There is no TreeKEM, KeyPackage,
Welcome framing, or proposal system; commits are Ed25519-signed canonical CBOR
and the epoch secret is sealed to each member with the memo primitive.

```go
group, err := mls.New("team", members, rand.Reader)
welcome, err := group.Welcome("bob", rand.Reader) // deliver out of band
bob, err := mls.Join(welcome, "bob", bobSeed)
commit, err := group.Commit(mls.Remove, mls.Member{ID: "bob"}, aliceSigner, rand.Reader)
err = group.Apply(commit, "alice", aliceSeed) // bob gets ErrNotMember
```

The node never runs the lines above. It stores `group.Document()` (public
member keys plus the sealed epoch secret) and calls `mls.VerifyCommit(doc,
commit)` on a member's signed transition. A member persists `group.State()`
(document plus the epoch secrets it recovered) and rebuilds it with
`mls.Restore(state, memberID, seed)`, which recovers the current epoch from the
document for a fresh joiner.

- A commit carries the next member list and the new epoch secret sealed to each
  member of that epoch. `Apply` verifies the signer's identity against the
  *current* member list, checks the signature over the whole commit, then
  enforces that the member-list diff matches the action, so a commit cannot
  smuggle in an extra member or key change.
- A removed member keeps the epochs it already had, so old messages stay
  readable; removal protects later epochs only. `Update` replaces a member's
  identity and key and rotates the epoch, so old key material cannot read the
  new epoch.
- `Seal`/`Open` use ChaCha20-Poly1305 under a per-group HKDF key and tag the
  epoch, so a member decrypts history it witnessed without needing the current
  secret.
- The HTTP API keeps one public document per channel:
  `POST /v1/channels/{channel}/group` stores the document a client built,
  `GET` returns it, and `POST .../commits` applies a signed `add`, `remove`, or
  `update`. The node calls `mls.VerifyCommit`, which checks the signer against
  the current member list, the signature over the whole commit, and the
  member-list diff; it never unwraps the sealed epoch secret. There are no
  `seal`/`open` routes, because only a member's client holds a key that can open
  an epoch.
- Client-side, `Group.Document()` returns the public document, `Group.State()`
  returns the member's private view (document plus epoch secrets), and
  `mls.Restore(state, memberID, seed)` rebuilds it, recovering the current
  epoch from the document when the member has not seen it yet. Persist `State`
  only on the member's machine; the node only ever sees `Document`.
- Member IDs are labels, not workspace members, so a caller can model an
  external counterparty. When a workspace identity is present, the commit
  signer must match it.
- `shortcut:` the wire format is ARNE-specific; adopting RFC 9420 would replace
  it. `arned start` stores documents under `<home>/state/groups` and `arned devnet`
  under `<data-dir>/state/groups`; `--ephemeral` keeps them in memory.
- Python exposes the same group core in `python/arne/mls.py` (`new`, `join`,
  `commit`, `apply`, `seal`, `open`, plus `document`, `state`, `restore`,
  `verify_commit`, and the base64 JSON converters), the same three HTTP routes,
  and the same `arne channel group keygen|create|join|show|commit|seal|open`
  commands. Commits and
  epoch envelopes are byte-compatible: the Go and Python implementations
  exchange welcomes, sealed messages, and signed commits unchanged.
  `TestMLSInteropGoPython` keeps that honest. Go creates a group, adds a member,
  and seals at two epochs; `python/arne/mlscheck.py` joins from the Go welcome,
  opens both messages, seals its own, removes a member, and returns a commit and
  a welcome; Go then opens the Python ciphertext, applies the Python commit, and
  joins from the Python welcome. Key derivation, the epoch AEAD, the signed
  commit body, and both envelope formats are checked in one round trip.

`shortcut:` the log is one local file per channel under
`<home>/state/channels` and is not replicated; subscriptions are hints. Do not
describe channels as end-to-end encrypted or as surviving the loss of the
node's home.

## Shielded pool

`internal/shielded` (mirrored by `python/arne/shielded.py`) is the confidential
pool. Amounts and assets are hidden; the note owner is public because the pool
must check that a spender owns the note. Three transaction types move value:

| Type | Moves | Public amounts |
| --- | --- | --- |
| `shield` | public balance → notes | `amount` in |
| `shielded_transfer` | notes → notes | none |
| `unshield` | notes → public balance | `amount` out |

A note commits to `(asset, amount, owner, rcm)` with a Pedersen commitment over
BLS12-381 G1:

```text
cm = amount*G + rcm*H + asset*Ha + owner*Ho
asset = SHA-256("arne-asset-scalar-v1" || asset_id)
owner = SHA-256("arne-owner-scalar-v1" || owner_key)
```

`H`, `Ha`, and `Ho` are independent `hash_to_curve` points. The commitment hides
the amount and `rcm`, and binds the asset id and the 48-byte owner key, so a
note cannot be relabelled into another asset. `cm` is the key inserted into the
commitment tree.

The value commitment and its published binding difference are:

```text
cv = amount*G + r*H,  r = SHA-256("arne-cv-blind-v1" || rcm)
d  = rcm - r
```

Anyone checks `cm - asset*Ha - owner*Ho - cv == d*H` without learning the
amount. That ties the range-proved value to the note, so a wallet cannot prove
a range for an amount the note does not hold.

The range proof commits to each bit as `C_i = b_i*(2^i*G) + r_i*H` and proves
that every `C_i` opens to 0 or 1. Because the generator of bit `i` is `2^i*G`,
`sum(C_i)` is exactly `amount*G + (sum r_i)*H`; the output picks bit blindings
that add up to `r`, so the value commitment is the real sum.

New proofs use circuit version 3, a Borromean ring signature. Each bit is a
two-member ring over `C_i` and `C_i - 2^i*G` with base `H`, and all 64 rings
share one challenge:

```text
r0_i = s0_i*H - e*C_i
e1_i = SHA-256("arne-range-v3-ring" || 3 || cv || i || C_i || r0_i)
r1_i = s1_i*H - e1_i*(C_i - 2^i*G)
e    = SHA-256("arne-range-v3" || 3 || cv || 64 || C_0..C_63 || r1_0..r1_63)
```

The verifier recomputes every ring from `e`, checks that they close on `e`, and
checks `sum(C_i) == cv`. A proof is `{v, bits, cs, e, s0, s1}`: 7614 bytes,
against 11940 for version 2's per-bit OR proofs, with the same verification
time (about 71 ms per output on one core). Scalars must be canonical (below the
group order), so a proof has one encoding. Provers draw randomness in a fixed
order: 63 bit blindings, then a nonce and a simulated response per bit, so Go,
Python, and the browser produce identical bytes from the same stream.

Version 2 range proofs stay verifiable (`spec/vectors/shielded_range_v2.json`
is frozen for that), so notes created before the switch remain spendable.
Notes, envelopes, and nullifier proofs are unchanged and still use version 2.
`shortcut:` the proof is still linear in the bit width; Bulletproofs (about
1.2 KiB) need an audit first. Amounts are `uint64` base units, so 64 bits is
the full range.

### Threshold proofs

`shielded.ProveThreshold` and `VerifyThreshold` (Python: `prove_threshold`,
`verify_threshold`) reuse the ring prover to show that the total `V` of one to
16 notes with one owner and one asset is at least or at most a bound `t`,
without revealing it. The owner knows each `v_i` and value blinding `r_i`, so
with `cv = sum(cv_i)` and `R = sum(r_i)`:

```text
at_least:  D = cv - t*G = (V - t)*G + R*H
at_most:   D = t*G - cv = (t - V)*G - R*H
```

A 64-bit range proof over `D` exists only when the gap is non-negative. Each
on-chain `cv_i` carries its own 64-bit proof and at most 16 are summed, so `V`
stays far below the group order and the subtraction cannot wrap.

Knowing a note's opening is not ownership: the sender knows it too. The proof
therefore adds a Schnorr signature by the spend key `nk` over the statement,
checked against the owner key the chain stores with the notes:

```text
statement = SHA-256("arne-threshold-v1-statement" ||
                    cbor({network, direction, bound, context, owner, cvs}))
ring:   domains "arne-threshold-v1" / "-ring", version 1, statement after the version
owner:  c = SHA-256("arne-threshold-v1-owner" || statement || owner || R)
        s = k + c*nk;  verify s*G == R + c*owner
```

The signature reveals no nullifier, so the verifier cannot tell later when the
notes are spent. A proof is the ring proof's `{v, bits, cs, e, s0, s1}` plus
`owner_r` and `owner_s` (about 7.5 KiB). The ring is checked first, so any
mismatch in the claim, notes, or network fails with one reason. The value
range proof passes an empty statement, which keeps its bytes unchanged.
Verifiers must take `cv_i` and the owner from the chain, as
`POST /v1/shielded/threshold/verify` does, and that endpoint also refuses
spent notes. `spec/vectors/shielded.json` has deterministic `thresholds`
cases that Go and Python reproduce byte for byte.

Nullifiers are group elements:

```text
pk = nk*G
nf = nk * hash_to_G1("arne-nullifier-v2" || cm)
```

A spend carries a 64-byte Chaum-Pedersen DLEQ proof that
`log_G(pk) == log_{hash_to_G1(cm)}(nf)`, so only the key holder can produce a
valid `(cm, nf)` pair and the nullifier is deterministic. The pool records
`shielded/nullifier/<nf>` and `shielded/spent/<cm>`, and keeps the note record at
`shielded/note/<cm>`; a second spend returns `ErrDoubleUse`, which the ledger
maps to `INVALID_PAYLOAD`.

Value is conserved per transaction:

```text
sum(cv_in) + public_in*G == sum(cv_out) + public_out*G + net_r*H
```

`net_r` is the published difference of the note blindings, so the verifier can
check the equation without learning any amount. Each asset has its own reserve
at `pool/shielded/<asset>`, which `CheckConservation` already counts, so the
pool can never hold less than the notes it issued.

A transaction carries at most 8 inputs and 8 outputs, every point must be a
valid compressed G1 element, and every output proof must verify and bind to its
commitment. `GET /v1/shielded/reserves` lists the reserves and
`GET /v1/shielded/notes/{commitment}` returns one stored record with its spend
status.

### Circuit versions

The proof system has a transparent setup, so there is no proving key to
distribute. What the chain commits to instead is a circuit descriptor:

```go
type Circuit struct {
    Version      uint64
    Digest       string // SHA-256 of the circuit definition, hex
    ActivatedAt  int64
    DeprecatedAt int64  // 0 while current
}
```

`CircuitDigest(version)` hashes the curve, range width, destination tag,
generator labels, scalar and nullifier domains, and the proof kinds, each
prefixed with a zero byte. Any change to those inputs changes the digest, so a
proof made for one definition cannot be passed off as another. Descriptors live
at `shielded/circuit/<version>` in the same journaled store as notes, so a
failed transaction rolls a commitment back with everything else.

`GenesisCircuits()` commits versions 2 and 3 at height 0 on a new chain.
`StateFromSnapshot` re-installs only `BaseCircuits()` (version 2), which every
chain already has, because adding a circuit on restart would change the state
root and halt the node. A chain that started before version 3 adds it with a
`suite_change` proposal carrying an `install_shielded_circuit` action
(`{"version": 3}`); the circuit is active from the executing block, and the
action is refused for a version this build cannot verify or one already
committed. `CircuitAt(height)` returns the highest version active at that
height, which is the version a new proof should target. Deprecation sets
`DeprecatedAt`; it never deletes the descriptor, because historical proofs must
keep verifying.

Range and nullifier challenges include the circuit version:

```text
e = SHA-256(range domain || version || cv || ...)      (see above)
e = SHA-256(nullifier domain || version || pk || cm || nf || R1 || R2)
```

`VerifyValueAt` and `VerifyNullifierProofAt` take the version explicitly, while
`VerifyValue` and `VerifyNullifierProof` use the version the proof claims.
`Pool.Insert` and `Pool.Spend` read that claim and reject a proof whose version
has no committed circuit (`ErrProof`), so a prover cannot skip version
agreement by inventing a number.

Every shielded wire parser is fuzzed nightly: `FuzzParsePoint`, `FuzzEnvelope`,
`FuzzNullifierProof`, and `FuzzValueProof` in `internal/shielded` feed random
points, sealed notes, spend proofs, and range proofs and require a clean error
instead of a panic. A valid seed for each target keeps the corpus from drifting
into only malformed input.

`GET /v1/shielded/circuits` lists every commitment,
`GET /v1/shielded/circuits/{version}` returns one, and
`GET /v1/shielded/circuits?height=N` returns the one active at a height. The
Python mirror in `python/arne/shielded.py` exposes the same `Circuit`,
`circuit_digest`, `base_circuits`, `genesis_circuits`, `new_circuit`,
`supported_circuit`, `install_circuit`, `circuit`, `circuits`, and
`circuit_at`, and its `Pool` enforces the same commitment rule.

### Confidential policy predicates

A network can attach a versioned policy to its shielded pool without exposing
amounts. The engine is the same one used elsewhere
(`internal/compliance/policy`): rules match on asset, jurisdiction, transfer
type, and amount, activate at a height, and produce an allow, deny, or hold
decision. The policy document is committed by governance as the
`set_shielded_policy` action under a `compliance_policy` proposal and stored
byte-for-byte at `shielded/compliance/policy`, so every node hashes the same
state.

Requirements name an issuer key the ledger can check:

```text
attestation:<64 lowercase hex characters of an Ed25519 public key>
```

Any other requirement is refused at commit time, because the ledger could not
verify it. An issuer signs

```text
SHA-256(CBOR{
  domain: "arne-shielded-attestation-v1",
  network, asset, requirement, policy_version, signer,
})
```

Binding network, asset, requirement, policy version, and signer means an
attestation cannot be replayed on another network, asset, policy, or account. A
transaction carries its signatures in an optional `compliance` array:

```json
"compliance": [
  {"requirement": "attestation:…", "signature": "<64-byte Ed25519 signature, hex on the wire>"}
]
```

The ledger evaluates the policy active at the block height. No policy, or none
active yet, allows the transfer. A `deny` rule fails with `POLICY_DENIED` and a
`hold` rule with `POLICY_HOLD`, before any balance moves. An allow rule whose
requirements are not satisfied fails with `COMPLIANCE_REQUIRED` when a signature
is absent and `INVALID_ATTESTATION` when it is present but wrong.

`shield` and `unshield` are evaluated with their public amount and transfer type.
`shielded_transfer` is evaluated with amount 0 because the amount is
confidential, so amount-based rules only bind the public legs. Optional
`originator_jurisdiction` and `beneficiary_jurisdiction` payload fields feed
jurisdiction matching. `GET /v1/shielded/policy` returns the committed document
and the version in force at the current height.

These predicates are signed attestations, not zero-knowledge membership proofs:
an issuer learns which account it is attesting for. Treat that as the current
boundary and keep the issuer off the critical path where you can.

### Metadata and logs

A `shielded_transfer` declares its asset, because the pool needs it to pick the
reserve, and its input and output counts, because admission and ordering need
them. It never declares an amount. `shield` and `unshield` are the public
boundary: their amount and destination are visible by design, so treat the size
of a deposit or withdrawal as public.

The stored note record is `asset`, `owner`, `cv`, `d`, and `enc`; `enc` is an
AEAD ciphertext and the rest are points or a binding scalar. No plaintext amount
is stored, and `GET /v1/shielded/notes` returns the same fields plus three the
node derives on read: `commitment`, `spent`, and `nullifier_base`. A receipt for
a private transfer carries only `asset`, `inputs`, and `outputs`, so the API
response and the block explorer cannot reconstruct the hidden value.

`nullifier_base` is `H(cm)`, the hash-to-curve base a spender needs to compute
`nf = nk * H(cm)` and prove the nullifier. It is public and deterministic, so a
client that cannot compute hash-to-curve can fetch it with the note; a wrong
value can only produce a proof the ledger rejects.

Node logs are JSON on stderr and pass through a redacting handler. Attribute
names that look like credentials are replaced with `[REDACTED]`, including
`seed`, `mnemonic`, `private_key`, `viewing_key`, `spending_key`,
`nullifier_key`, `incoming_key`, `auditor_key`, `plaintext`, `note`, `rcm`, and
`blind`. The handler matches attribute names, not message text: never build a
record by concatenating key material into the message. `internal/logging` and
`internal/ledger` tests assert that a confidential transfer at debug level leaks
neither the hidden amount nor a note plaintext or key.

Keys:

| Key | Can do | Cannot do |
| --- | --- | --- |
| `SpendKey` | Sign spends, derive the owner key, nullifier key, and incoming key | — |
| `IncomingKey` | Decrypt notes addressed to it | Derive nullifiers or sign |
| `ViewKey` | Decrypt notes and derive nullifiers | Sign spends |
| `AuditorKey` | Decrypt asset and amount from the audit ciphertext | Detect notes or spend |

Notes are sealed with the existing memo primitive under a distinct key
derivation, so a memo ciphertext and a note ciphertext never decrypt to each
other. `SealNote` attaches the audit ciphertext only when an auditor key is
given. `spec/vectors/shielded.json` pins the generators, note commitments,
range proofs, binding differences, nullifiers, spend proofs, sealed envelopes,
balance cases, and pool spend cases; both suites replay it, including
byte-identical proof regeneration from the same randomness stream. Its envelopes
use the older X25519-only keys (`LegacyPublic`), which is what makes them
reproducible. A pool envelope may be up to 3,072 bytes, enough for a hybrid note
and a hybrid audit copy.

The CLI keeps notes locally, never on the node:

```sh
arned shielded keys     --mnemonic "$MNEMONIC"
arned shielded deposit  --mnemonic "$MNEMONIC" --asset arce:devnet --amount 10
arned shielded notes  --mnemonic "$MNEMONIC"
arned shielded scan   --mnemonic "$MNEMONIC"
arned shielded send     --mnemonic "$MNEMONIC" --asset arce:devnet --amount 4 \
  --to <owner key> --to-incoming <incoming key>
arned shielded withdraw --mnemonic "$MNEMONIC" --asset arce:devnet --amount 3 \
  --to arce-devnet1...
arned shielded consolidate --mnemonic "$MNEMONIC" --asset arce:devnet
```

`send` and `withdraw` pick the largest unspent notes first and stop at
`ledger.MaxShieldedItems` (8). When the eight largest notes cannot cover an
amount the balance covers, they fail before building a proof and name
`consolidate`, which repeatedly spends up to eight of the smallest notes into
one self-addressed note, waiting for each receipt and saving the note file
before the next round. The browser wallet does the same behind **Merge notes**
and limits inputs and outputs separately, as the ledger does.

`--to` is the recipient's 48-byte owner key and `--to-incoming` its hybrid
incoming key (an older 32-byte key also works), both printed by `shielded keys`. `scan` pages
`GET /v1/shielded/notes?owner=…` and decrypts each envelope with the incoming
key. Notes live in `shielded-notes-<owner prefix>.json` (mode `0600`), one file
per shielded key; it holds the note randomness, so losing it loses the funds.
The seed is derived from the wallet mnemonic as
`SHA-256("arne-shielded-wallet-v1:" || mnemonic)`.

The pool keeps a derived owner index at `shielded/owner/<owner>/<cm>` so a wallet
finds its notes without scanning the whole pool. The index is written on insert
and is not consensus-critical: the note record at `shielded/note/<cm>` is
authoritative, and a missing index entry only hides a note from `scan`.

### The browser client

The node-served wallet does the same work without a terminal. `internal/api/wallet/shielded.js`
is a second implementation of the pool client: commitments, range proofs,
binding differences, nullifiers, spend proofs, and sealed envelopes, built on
`bls.js` (BLS12-381 G1 arithmetic and compression) and `memo.js` (X25519, HPKE,
ChaCha20-Poly1305, and canonical CBOR). ML-KEM and SHA-3 come from the noble
libraries, bundled into `mlkem.js` by `scripts/vendor_mlkem.sh`, which pins their
versions. `internal/api/wallet/shielded.test.js`
replays `spec/vectors/shielded.json` byte for byte, so a change to either
implementation fails before a wallet can sign.

Two things the browser client does differently, both on purpose:

- It never computes hash-to-curve. The three Pedersen generators are pinned
  constants and the per-note nullifier base arrives in the notes response.
- The modules are served as separate files and imported only when a
  wallet opens the private pool, so a visitor who never opens it never
  downloads the curve arithmetic.

The wallet derives the same shielded seed as the CLI,
`SHA-256("arne-shielded-wallet-v1:" || mnemonic)`, so a note created in one is
readable in the other.

## Hash-chained audit logs

`internal/audit` (mirrored by `python/arne/audit.py`) is an append-only log
where each record commits to the previous hash:

```go
log := audit.New(nil)
record, err := log.Append(audit.Entry{
    Actor: "alice", Action: "payment.write", Target: "tx-42", Result: "allow",
})
err = log.Export(w)            // one JSON record per line
reopened, err := audit.Open(r, nil) // verifies the whole chain first
```

- A record hash is `SHA-256("arne-audit-v1\0" || prev || seq || time ||
  actor || action || target || result || detail)`. The link is the 32 raw bytes
  of the previous hash; the first record links to 64 zeros (`Genesis`). Every
  string is length-prefixed in UTF-8 bytes.
- The log assigns the sequence and time. Actor, action, and result are
  required display-safe labels; target and detail are optional.
- `Verify` checks sequence, link, and hash in that order, so a changed field is
  `hash`, a changed link is `chain`, and a removed or reordered record is
  `sequence`. A changed `prev` can also leave the sequence intact; the link
  check catches it before the hash is recomputed.
- `Export` writes newline-delimited JSON and `Open` refuses a chain that does
  not verify. Reopened logs continue after the imported head.
- `spec/vectors/audit.json` fixes three records, the head hash, and nine
  tampering cases for both implementations.

`shortcut:` the workspace audit JSONL is not migrated to this chain, and the
chain is unsigned. Publish or sign `Head` if you need to detect truncation of
the newest records; verification alone cannot see a shorter valid prefix.

## Sanctions screening

`internal/compliance/sanctions` (mirrored by `python/arne/sanctions.py`) wraps a
provider and turns its answer into a settlement decision:

```go
provider, _ := sanctions.NewListProvider(sanctions.List{
    Name: "ofac-demo", Version: "2026-10-01", UpdatedAt: now,
    Entries: []sanctions.Entry{{ID: "e1", Address: "arce-devnet1…"}},
})
screener, _ := sanctions.New(provider)
d := screener.Screen(ctx, sanctions.Subject{Address: "arce-devnet1…"})
// d.Outcome: allow | hold | deny; d.Provider, d.ListVersion, d.Matches, d.Score
```

- `clear` -> `allow`; `potential_match` -> `hold` with `RequiresReview: true`;
  any provider error or unknown result -> `deny` with result `unavailable`.
  Screening never returns an error, so a caller cannot settle by ignoring one.
- A potential match is a review hold, never an automatic freeze. Do not turn
  `hold` into a balance lock without a policy that authorizes it.
- The decision records the provider, list version, matched entry IDs, and score.
  Persist the decision with the transfer; the list itself can change later.
- `ListProvider` matches addresses case-insensitively and names/aliases after
  lowercasing and collapsing whitespace. Exact normalized match only; near
  names are `clear`, so pair this with a fuzzy provider if you need one.
- Entry IDs are derived from the normalized address and name when omitted:
  first 8 bytes of `SHA-256("arne-sanctions-entry-v1" || 0 || address || 0 || name)`.
  Keep explicit IDs for list entries that must stay stable across edits.
- `UnavailableProvider` is an explicit fail-closed provider for tests or a
  disabled deployment. Both suites read `spec/vectors/sanctions.json`.

`shortcut:` screening is a library only; settlement does not call it yet. Wire
it into regulated asset transfers together with the policy engine before
claiming screening coverage.

## Travel Rule exchange

`internal/compliance/travelrule` (mirrored by `python/arne/travelrule.py`)
collects IVMS101-shaped originator and beneficiary data and exchanges it above a
threshold. The data never enters the ledger or consensus state; the package
validates it, signs an envelope, and hands that envelope to a transport you
supply:

```go
policy := travelrule.Policy{Threshold: 1000} // base units, strict >
decision, err := travelrule.Exchange(ctx, policy, transfer, key, transport, now)
// decision.Required, decision.Status: exchanged | below_threshold | unavailable
```

- `Policy.Requires` is strict: exactly at the threshold is below it. A threshold
  of 0 means every positive amount qualifies.
- `Validate` requires network, asset, reference, positive amount, originator and
  beneficiary name and account, and both VASP IDs. Country, when present, is
  ISO 3166-1 alpha-2 uppercase. Optional names and addresses are bounded.
- `Seal` signs `SHA-256("arne-travelrule-v1" || 0 || canonical-CBOR(transfer))`
  with the sender's Ed25519 key. `Open` checks the version, signature, and
  payload, so a receiver attributes the data to `Sender` regardless of how the
  transport authenticated the connection.
- A transport error produces `unavailable` with the cause in `detail`; the
  caller holds or rejects the transfer according to its policy and records the
  exception. Below-threshold decisions are still returned so they can be logged.
- `Transport` is the authenticated channel: mTLS, an authenticated HTTPS
  endpoint, or an internal queue. Authentication is not implied by the envelope
  signature; the signature proves who authored the data, not who received it.

`spec/vectors/travelrule.json` covers a qualifying exchange, exactly-at and
below-threshold amounts, an unavailable counterparty, and invalid country, VASP,
and amount cases. Both suites verify the same sender key and signature, so the
canonical message and signature are cross-language anchors.

`shortcut:` this is a library only; transfers do not call it yet, and there is
no HTTP endpoint for counterparty lookup. Wire it into regulated asset transfers
with the policy engine and FATF profile before claiming Travel Rule coverage.

## Verifiable credentials

`internal/compliance/vc` (mirrored by `python/arne/vc.py`) verifies W3C
Verifiable Credentials 2.0 using the SD-JWT compact form. The issuer signs a
payload whose claims are salted and committed into `_sd`; the holder presents
only the disclosures a verifier needs:

```go
credential, err := vc.Issue(
    map[string]any{"country": "TZ", "accredited": true},
    vc.IssueOptions{Issuer: "did:example:issuer-1", ID: "cred-1",
        Type: "https://coin.anorebel.net/credentials/kyc",
        IssuedAt: now, ExpiresAt: now + 365*24*3600},
    issuerKey,
)
presented := vc.Present(credential, "country")
result, err := vc.Verify(presented, issuerKey.Public, vc.VerifyOptions{
    Now: now, Require: map[string]any{"country": "TZ"}, Disclose: []string{"country"},
})
// result.Claims == {"country": "TZ"}; accredited stays hidden
```

- The header is fixed (`alg: EdDSA`, `typ: vc+sd-jwt`). Payload, disclosures, and
  salts are canonical JSON, so Go and Python produce identical signatures.
- `_sd` holds base64url SHA-256 commitments to `[salt, name, value]`. Every
  presented disclosure must match a commitment; unreferenced disclosures,
  duplicate claims, and malformed salts are rejected.
- `Verify` checks the issuer signature, `now >= exp`, the revocation list, and
  every required claim before returning anything. `Disclose` narrows the result
  to the claims the verifier asked for, so a jurisdiction check does not yield
  the accreditation flag.
- Revocation is a list of credential IDs (`jti`) from the issuer's status list.
  `exp` is required; there is no indefinite credential.
- Credentials are off-chain. Store only a credential reference and hash in
  application records, and nothing but references on-chain.

`spec/vectors/vc.json` pins one issuer key and credential; Go and Python both
reproduce the exact credential and the same disclosed results. Cases cover
jurisdiction-only, accreditation-only, no claims, an undisclosed required claim,
a value mismatch, expiry at the boundary, revocation, and a tampered signature.

`shortcut:` presentations are not holder-bound: there is no KB-JWT, so a
presented credential proves the issuer's claims but not who is presenting it.
Add key binding before using a credential for authorization. Issuer DID
resolution and status-list bitstrings are also out of scope; pass the issuer's
public key and revoked IDs from your resolver.

## Connector handshake

`internal/connector` (mirrored by `python/arne/connector.py`) is the contract
every external rail implements before any quote or settlement:

```go
type Adapter interface {
    Name() string
    Versions() []uint32          // protocol versions this rail speaks
    Assets() []string            // canonical asset IDs it supports
    Health(context.Context) Health
}

session, err := connector.Negotiate(ctx, adapter, connector.Request{
    Versions: []uint32{2, 3}, Assets: []string{"arce:testnet/usdc"}, Network: "arne:testnet",
})
// session.Version is the highest common version; session.Assets is the
// intersection, sorted. A degraded adapter still negotiates.
```

- Capabilities are static and validated every call: empty names, version 0,
  duplicate versions or assets, and empty asset lists are rejected, so a
  misconfigured adapter cannot claim support it cannot honour.
- The request must name at least one version and one asset. No shared version is
  `unsupported protocol version`; no shared asset is `unsupported asset`.
- Health status is `healthy`, `degraded`, or `unhealthy`. Only `unhealthy`
  blocks negotiation; an unknown status is invalid. A health check error is the
  adapter's responsibility and must surface as `unhealthy`.
- Asset IDs are canonical ledger IDs, matched exactly and case-sensitively.
  External symbol mapping is a separate, versioned concern; do not treat a
  rail's ticker as a canonical ID.
- The session names the connector, version, assets, and network. Concrete
  adapters take their operations from the session rather than re-reading
  configuration, so a negotiated capability set cannot drift mid-flow.

`spec/vectors/connector.json` covers highest-common version, degraded health,
missing version and asset, unhealthy and unknown health, duplicate capabilities,
and empty requests. Both suites read it.

Operators can check an onboarding handshake without writing code:

```sh
arned connector negotiate --file handshake.json
uv run arne connector negotiate --file handshake.json
```

```json
{
  "adapter": {"name": "evm", "versions": [1, 2], "assets": ["arce:devnet", "usd:devnet"], "health": "degraded"},
  "request": {"versions": [1, 2], "assets": ["usd:devnet"], "network": "arne:devnet"}
}
```

The command prints the negotiated session as JSON and exits non-zero on a
rejected handshake. `health` defaults to `healthy` when omitted.

`shortcut:` this package negotiates only; there is no quote, transfer, or retry
loop yet. Those arrive with the ISO 20022, ILP, and EVM adapters.

## ISO 20022 mapping

`internal/connector/iso20022` (mirrored by `python/arne/iso20022.py`) maps ARNE
transfers to and from three ISO 20022 messages:

| Message | Direction | Use |
| --- | --- | --- |
| `pacs.008.001.13` | build and parse | Customer credit transfer to or from a bank |
| `pain.001.001.12` | build and parse | Payment initiation from a corporate account |
| `camt.053.001.13` | build and parse | Account statement with balances and entries |

```go
raw, err := iso20022.BuildPacs008(iso20022.Transfer{
    MessageID: "ARNE-MSG-0001", EndToEndID: "ARNE-E2E-0001",
    CreatedAt: "2026-11-03T10:00:00Z",
    Amount:    iso20022.Amount{Currency: "TZS", Value: "1500.50"},
    Debtor:    iso20022.Party{Name: "Amina Hassan", Account: "DE89370400440532013000",
        Agent: "DEUTDEFF", Country: "TZ"},
    Creditor:  iso20022.Party{Name: "John Mwangi", Account: "DE89370400440532013001",
        Agent: "DEUTDEFF500", Country: "KE"},
    Remittance: "invoice 42",
})
parsed, err := iso20022.ParsePacs008(raw) // identical model
```

- Amounts are decimal **strings** with an ISO 4217 currency; nothing is parsed
  into a float. At most 13 integer and 5 fraction digits, and the value must be
  positive.
- Text limits are rune counts, not bytes: 35 for message/end-to-end IDs, 140 for
  names and remittance, 4..34 uppercase alphanumerics for accounts, 8 or 11
  characters for a BIC, ISO 3166-1 alpha-2 for country, RFC 3339 for
  `created_at`, and a real calendar date for a booking date.
- Each message carries exactly one transfer or statement. A batch is refused
  rather than partially settled, and `CountTransactions` reports what an inbound
  message claims so a caller can reject it before parsing.
- The parsers require the message's own namespace family, allow each payment
  element once, and refuse elements nested inside a value, so two parsers cannot
  read different payees from one file.
- `pain.001` cross-checks `CtrlSum` against the instructed amount; a mismatch is
  an error, because a reconciliation break must not be silently accepted.
- Optional blocks are omitted entirely when empty. Emitting `<Nm></Nm>` or an
  empty `<Ustrd>` would be invalid ISO 20022, so the builder drops the parent
  element instead.
- `ParsePacs008` and friends validate the parsed model, so a syntactically valid
  but semantically wrong message (lowercase country, mismatched currency) is
  rejected with the offending field named.

`spec/vectors/iso20022/` holds the three canonical messages, and Go and Python
both build those exact bytes and parse them back to the same model.
`spec/vectors/iso20022.json` also lists 19 malformed mutations (batch counts,
bad currency, lowercase country or account, short BIC, bad timestamp, zero
amount, over-long ID, control-sum mismatch, bad balance type, direction, status,
date, currency mismatch, both parties on one entry, empty statement, wrong
message type); both suites apply the same edit and expect the same error text.

## Inputs every node must read the same way

If the Go and Python nodes disagree about one input, the chain splits.
`spec/vectors/strictness.json` lists inputs where parsers tend to differ: policy
documents, upgrade plans, transaction versions, and time limits. Both suites
check it. Three rules follow from it:

- State never stores error text. A failed proposal records its stable error code
  in `execution_error`; the `proposal_failed` event has the full message.
- A governance policy document goes through `policy.ParseStrict`: printable ASCII
  without backslashes, exact keys at most once, plain unsigned integers, and
  `null` only for an empty list or match.
- A genesis with an unknown, wrongly cased, repeated, null, or missing field is
  refused.

Add a case to that file whenever you accept a new free-form input.

## ISO 20022 settlement

`internal/connector/settle` closes the gap between parsing and moving money. It
is the only connector package that submits a ledger transaction:

1. `ParsePacs008` validates the message.
2. `assetmap.Registry.Resolve` maps the ISO currency to a registered asset, and
   the mapping's `decimals` convert the decimal string to base units.
3. `Resolver` maps the creditor's ISO account to a ledger address.
4. `limits.Book.Submit` reserves the amount, so concurrent messages cannot
   overshoot a cap while transactions are in flight.
5. The connector's wallet signs a `transfer` with the `end_to_end_id` as its
   memo, and `Node.SubmitTx` submits it.

```go
cfg, err := settle.LoadConfig(rawConfig)       // unknown fields rejected
pipeline, err := cfg.Pipeline(wallet, client)  // *arne.Client implements Node
result, err := pipeline.Settle(ctx, pacs008XML)
```

- `Node` is an interface (`Account`, `SubmitTx`), so the pipeline can be driven
  by `*arne.Client`, an in-process ledger, or a test double.
- `BaseUnits` refuses more fraction digits than the asset supports instead of
  rounding; trailing zeros beyond the precision are accepted.
- A rejected message holds no exposure. A signing or submit failure releases
  the reservation and returns the original error, so a retry is safe.
- The reservation is held after a successful submit; release it when the
  external leg reconciles.
- With `Pipeline.Save` set, the book is saved after `Submit` and before
  signing; a failed save releases the reservation and refuses the payment, so
  a crash can over-count exposure but never under-count it.
- `shortcut:` the pipeline is one message per call and the inbox is a polled
  directory. Add a durable queue for a transport other than file drops.

```sh
arned connector settle --file pacs008.xml --config connector.json \
  --mnemonic "$CONNECTOR_MNEMONIC" --network arne:devnet --max-fee 10000 --wait
```

`shortcut:` the mapping is a pure translation layer: it does not choose which
canonical asset backs a fiat currency, does not persist messages, and each
message is single-transaction. Wire it to `internal/connector` asset mapping and
a durable message log before claiming a live bank rail.

## ILPv4 and Open Payments

`internal/connector/ilp` (mirrored by `python/arne/ilp.py`) covers the settlement
primitives for an ILP rail:

```go
condition, _ := ilp.Condition(fulfillment)   // SHA-256 of a 32-byte preimage
prepare := ilp.Prepare{
    Amount: 1500, ExpiresAt: now + 60, Condition: condition,
    Destination: "g.arne.testnet.amina",
}
if err := prepare.Validate(now); err != nil { /* expired, bad address */ }
revealed, err := prepare.Fulfill(now, fulfillment) // fails on a wrong preimage
```

- `ValidateAddress` enforces the ILP shape: at most 1023 bytes, at least two
  segments, each 1..64 characters of `[A-Za-z0-9_~-]`, with one trailing dot
  allowed for a prefix.
- The execution condition is `SHA-256(fulfillment)` over exactly 32 bytes.
  `Fulfill` re-checks the condition, so a relayer cannot substitute a preimage.
- `Quote.Validate(now)` requires a positive debit and receive amount, an
  optional positive fee, and `now < ExpiresAt`. `Grant.Check(now, kind, action)`
  validates the token, access types (`incoming-payment`, `quote`,
  `outgoing-payment`), actions, and expiry before answering.
- `Escrow` is the HTLC. `Claim(now, fulfillment)` works only strictly before
  expiry and only with the right preimage; `Refund(now)` works only at or after
  expiry and only while held. A claim that lands before expiry always wins, and
  a second claim or a refund after a claim is a state error.
- `Stream.Apply(receipt)` accepts a STREAM receipt only when it advances the
  sequence and does not reduce the cumulative total, so replayed or reordered
  receipts are refused.

Times are unix seconds in the model; an ILP adapter converts to and from ISO
8601 at the wire boundary.

`spec/vectors/ilp.json` pins one preimage and condition and drives 26 cases:
quote valid and at expiry, prepare valid, expired, wrong preimage, bad
destination, grant allowed and denied by action and type, grant expiry, claim
success and at expiry, claim twice, wrong preimage, refund before/at expiry and
after a claim, stream success, replay, regression and foreign stream, reject
code validation, and address shapes.

`shortcut:` this is a library, not a running connector: there is no transport,
no peer routing, no liquidity account, and no persistence. Go's escrow is a
mutable pointer; Python's is a frozen dataclass whose `claim`/`refund` return
the new escrow. Wire it to a transport and a durable escrow table before moving
real value.

## EVM bridge

`internal/connector/evm` (mirrored by `python/arne/evm_bridge.py`) is the guard
in front of a lock/mint or burn/release relayer. It never holds keys and never
talks to a chain; it decides whether an observed event may execute, then records
that decision so the relayer acts exactly once:

```go
bridge, err := evm.New(evm.Config{
    ChainID: 1, Finality: 12,
    Limits: []evm.Limit{{Asset: "arce:testnet/arce", Max: 2000, Window: 60}},
})
err = bridge.Submit(evm.Message{
    Direction: evm.Inbound, ChainID: 1, TxHash: "0x…", LogIndex: 0,
    Asset: "arce:testnet/arce", Amount: 1500,
    Sender: "0x…", Recipient: "amina", Confirmations: 12,
}, now)
```

- The message ID is deterministic: the first 16 bytes of
  `SHA-256("arne-bridge-v1" || 0 || chainID || 0 || txHash || 0 || logIndex)`.
  Two logs in one transaction are different messages, and an ID that does not
  match the event is rejected rather than trusted.
- `Confirmations` must reach `Finality` (inclusive). A reorg below the
  threshold cannot execute, and a later retry of the same event is a replay.
- The replay set is permanent for the process and survives pause/resume. Submit
  is not safe for concurrent use: serialize it, because replay and limit
  decisions are stateful.
- Limits are per asset over a rolling unix-second window. A failed submission
  charges nothing, so a rejected message does not consume capacity.
- `Pause` blocks every submission with the reason in the error; `Resume` clears
  it. Pausing is the emergency stop for a suspected bridge fault; it does not
  reverse an executed message.
- Input shape is checked: direction, chain, `0x` + 64 lowercase hex transaction
  hash, non-empty accounts, positive amount.

`spec/vectors/evm_bridge.json` pins one message ID and drives 16 ordered cases
against one bridge: accepted message, replay, same transaction with another log
index, below finality, wrong chain, bad hash, zero amount, unknown direction,
tampered ID, rate limit, pause, submission while paused, double pause, resume,
double resume, and window rollover.

`shortcut:` confirmed events are held in memory only; restarting the process
forgets replays and windows. Persist the seen set and windows (or the messages
themselves) before running a relayer in production, and wire pause to an
operator key.

## External asset mapping

`internal/connector/assetmap` (mirrored by `python/arne/assetmap.py`) maps a
rail-specific identifier to a canonical ARNE asset, and back again for audit:

```go
registry, err := assetmap.New(1, []assetmap.Mapping{
    {
        External: assetmap.External{Rail: assetmap.EVM, ChainID: 1,
            Address: "0xA0b8…eB48"},
        Canonical: "arce:testnet/usdc", Decimals: 6,
    },
    {
        External: assetmap.External{Rail: assetmap.Fiat, Scheme: "iso4217", Code: "usd"},
        Canonical: "arce:testnet/usdc", Decimals: 2,
        MergePolicy: "usd-fiat-rail",
    },
})

got, err := registry.Resolve(assetmap.External{Rail: assetmap.EVM, ChainID: 1,
    Address: "0xa0b8…eB48"})          // EVM and fiat casing both normalize
list := registry.Reverse("arce:testnet/usdc") // both rails
```

- Two rails: `evm` (`chain_id` plus `0x` and 40 lowercase hex) and `fiat`
  (`scheme: "iso4217"` plus a three-letter uppercase code). Anything else is
  invalid, and a fiat mapping carrying a chain or address is refused.
- Normalization happens before duplicate detection: EVM addresses are
  lowercased and fiat codes uppercased, so casing cannot smuggle in a second
  mapping for the same reference.
- Two external references may share one canonical asset only with an explicit
  `MergePolicy` on every mapping after the first. Without it the set is
  ambiguous and is rejected, because a caller must not get a different answer
  depending on table order.
- Every version is a **full snapshot**, and versions apply strictly in sequence
  (`1`, then `2`, …). Resolving against an old version is supported, so a past
  settlement can be audited against the table that was current then. Re-applying
  a version and skipping a version are both errors.
- `Reverse` returns a list, because one canonical asset can legitimately have a
  mapping per rail or chain.

`spec/vectors/assetmap.json` drives 24 cases against one registry: EVM and fiat
lookups, mixed-case input, unknown reference and rail, reverse before and after
an apply, a full-snapshot v2 that adds Polygon without dropping Ethereum,
historical v1 vs v2 resolution, a version gap, duplicate external references,
missing and over-long merge policies, zero version, empty set, over-long
canonical, excessive decimals, bad fiat code, bad EVM address, an EVM mapping
with a fiat field, and a fiat mapping with a chain. Both implementations must
agree on every result and error.

`shortcut:` this is a lookup table, not an issuer. It does not prove that a
canonical asset exists, does not check decimals against an on-chain contract,
and keeps versions in memory only. Persist the registry and verify decimals
against the source chain before moving value.

## Cross-rail reconciliation

`internal/connector/reconcile` (mirrored by `python/arne/reconcile.py`) matches
submitted connector operations against external confirmations and reports what
did not line up:

```go
ledger := reconcile.New(reconcile.Policy{FailOnTimeout: true})
state, outcome := ledger.Submit(reconcile.Operation{
    Key: "retry-1", Correlation: "swap-42",
    Asset: "arce:testnet/usdc", Amount: 1000,
    CreatedAt: now, Timeout: 60,
})
state, outcome = ledger.Confirm(reconcile.Confirmation{
    Correlation: "swap-42", Asset: "arce:testnet/usdc", Amount: 1000,
    Reference: "0xaa…", At: now + 10,
}, now+10)
report := ledger.Reconcile(now + 120)
```

- Two identities: `Key` is the caller's retry identity and `Correlation` is the
  cross-rail identity. Re-submitting the same key returns the first operation
  unchanged and never double-books. Reusing a correlation under a different key
  is a conflict, because it would settle one thing twice.
- Confirmation outcomes are explicit: `accepted` settles once, `duplicate`
  ignores an identical repeat, `conflict` freezes the operation for a human,
  `unknown` names a correlation the ledger never saw, and `invalid` rejects a
  malformed message. Once an operation is in conflict, later confirmations
  cannot silently settle it.
- A mismatch is either a different amount or a different asset. A settled
  operation that receives a different reference is also a conflict: two rails
  must not claim the same transfer.
- `Reconcile(now)` ages pending operations at `CreatedAt + Timeout`: with
  `FailOnTimeout` they become `failed`, otherwise they stay `pending`, and both
  are reported once as `missing_confirmation`. Running it twice does not
  duplicate the exception.
- The report gives `matched`, `unmatched`, and `conflicting` counts plus
  per-asset totals split into `settled`, `failed`, `pending`, and `conflicting`
  amounts, so the buckets add up to every stored operation. Exceptions keep
  their order: `correlation_reused`, `conflicting_confirmation`,
  `unknown_confirmation`, `missing_confirmation`, `late_confirmation`.

A confirmation that arrives after the deadline under a fail-on-timeout policy is
a late confirmation: the operation is failed, and the value needs a manual
reconciliation rather than an automatic settle.

`spec/vectors/reconcile.json` drives 21 ordered cases against one ledger:
accepted, duplicate, and reused-correlation submissions; invalid and zero-amount
operations; a settling confirmation and its duplicate; amount mismatch and
repeat-after-conflict; unknown and invalid confirmations; a run inside and after
the timeout; an idempotent second run; a late confirmation; state lookups; and a
settled operation frozen by a conflicting reference, followed by the final
totals.

`shortcut:` operations live in memory only and there is no durable exception
queue or operator workflow. Persist operations, confirmations, and exceptions
before using this to move value, and wire exceptions into the monitoring and
disclosure paths.

## Connector transport security

`internal/connector/security` (mirrored by `python/arne/connector_security.py`)
protects a connector's outbound transport:

```go
allow, err := security.NewAllowlist([]string{"api.bank.example", "*.rails.example"})
endpoint, err := security.ParseEndpoint("https://api.bank.example/v1/pay", allow)

registry := security.NewRegistry()
registry.Register(security.Credential{ID: "2026-10", Fingerprint: sha256Hex})
registry.Rotate("2026-10", security.Credential{ID: "2027-01", Fingerprint: next}, now, 86_400)
credential, err := registry.Authorize(peerFingerprint, now)
```

- `NewAllowlist` takes bare hostnames (`example.com`) and wildcard suffixes
  (`*.example.com`). The wildcard does not match the apex, and a scheme, port,
  path, or duplicate is refused instead of being normalized away.
- `ParseEndpoint` requires `https`, rejects embedded userinfo and fragments,
  validates the port range, and checks the host against the allowlist. A
  plaintext or credential-bearing URL is a configuration error, not a warning.
- `Authorize` is the post-handshake decision. An empty fingerprint means the
  peer presented no client certificate and is refused. Unknown, not-yet-valid,
  expired, and retired credentials each get a distinct error so an operator can
  tell a rotation mistake from an attack.
- `Rotate` makes the new credential valid from `now` and keeps the old one
  working until `now + overlap` (exclusive). Reusing an ID or fingerprint,
  rotating an already-retired credential, and a negative overlap are refused.
  `Revoke` is the irreversible emergency path when a key may be compromised.
- Redaction is built for logs: `RedactURL` drops userinfo and the fragment,
  redacts known secret query keys (`token`, `api_key`, `secret`, `password`,
  `signature`, …), sorts the query for stable output, and returns
  `[invalid-url]` rather than echoing a URL that failed to parse.
  `RedactHeaders` hides `Authorization`, `Cookie`, `X-Api-Key`, and the
  signature headers; `RedactAccount` keeps at most the last four characters and
  hides accounts shorter than eight entirely. Raw key material still goes in
  `redact.Secret`, which refuses to print or JSON-encode.

`spec/vectors/connector_security.json` drives 47 ordered cases: allowlist
construction and duplicate/scheme/empty/wildcard failures, endpoint acceptance
with and without a port, wildcard and apex hosts, plaintext, userinfo, fragment,
and bad-port rejection, credential registration and duplicate/bad-fingerprint
failures, authorization including no certificate, unknown, future, and expired
credentials, rotation with an overlap boundary, re-rotation, revocation before
and at its effective time, retirement lookups, and URL, header, and account
redaction.

`shortcut:` this package does not perform the TLS handshake, does not resolve
or pin DNS, and does not persist credentials. The transport must verify the
chain and present the client certificate; an allowlisted hostname can still
resolve to a private address, so add resolution checks before calling this
SSRF-safe. Store credentials in a secret manager, not in the node config.

## Connector exposure and rate limits

`internal/connector/limits` (mirrored by `python/arne/connector_limits.py`)
caps what a connector may move and how often, and records every change to those
caps:

```go
book := limits.New()
book.Govern(limits.Policy{
    Asset: "arce:testnet/usdc",
    MaxExposure: 3000, MaxCounterpartyExposure: 2000, MaxTransfer: 1000,
    RateCount: 3, RateWindow: 60,
}, "ops", "initial limits", now)

reservation, err := book.Submit("arce:testnet/usdc", "bank-a", 500, now)
book.Release(reservation.ID)
```

- A `Policy` must be internally ordered: `MaxTransfer <=
  MaxCounterpartyExposure <= MaxExposure`, with positive caps and a positive
  rate count and window. An unconfigured asset is refused rather than treated
  as unlimited.
- `Submit` checks, in order: the single-transfer size, the counterparty's rate
  window, the asset-wide exposure, and the counterparty exposure. The first
  failure is returned, so an operator sees one reason instead of a pile. A
  rejected submission consumes no exposure and no rate budget.
- Rate windows are half-open `(now-window, now]` and keyed by asset and
  counterparty, so one peer's burst does not spend another asset's budget.
  A request exactly one window later is admitted.
- A reservation holds exposure until `Release`. Releasing twice is a state
  error, not a silent no-op, and releasing an unknown ID is an unknown
  reservation. Reservation IDs are deterministic: the first 16 bytes of
  `SHA-256("arne-reservation-v1" || 0 || asset || 0 || counterparty || 0 ||
  seq)`.
- `Govern` validates the policy, requires an actor and a reason, and records the
  prior policy, the next policy, who changed it, why, and when. Lowering a cap
  below current exposure is allowed: it stops new reservations without
  invalidating ones already made, so `Release` still restores exposure
  correctly.

`spec/vectors/connector_limits.json` drives 26 cases across both
implementations: initial governance and invalid orderings, zero caps and rate,
missing actor, unknown asset, zero and over-size transfers, accepted
reservations that move the asset and counterparty counters, a counterparty cap
rejection, a rate rejection, an asset cap rejection, a window that prunes, a
release and its double-release error, exposure after release, a lowered cap that
stops new reservations, and the governed change history with prior values.

`MarshalState` encodes outstanding reservations, rate windows, and the ID
sequence as `{"v":1,"seq":…,"reservations":[…],"rates":{…}}`; `LoadState`
restores them into a book that already has its policies and rejects unknown
fields, other versions, and duplicate IDs. Reservations for an asset no longer
in the config still count, so a config change cannot erase exposure. Go and
Python read each other's files.

`shortcut:` the change history is not stored (policies come from config each
start), and the book is not wired into the EVM bridge.

## Data retention and legal holds

`internal/compliance/retention` (mirrored by `python/arne/retention.py`) applies
one policy per off-chain data class:

```go
m, _ := retention.NewManager([]retention.Policy{
    {Class: "kyc", Days: 365, Action: retention.Delete},
    {Class: "support", Days: 30, Action: retention.Anonymize, AnonymizeFields: []string{"email", "name"}},
})
_ = m.Add(retention.Record{ID: "r1", Class: "kyc", CreatedAt: now, LedgerRef: "tx-hash"})
res := m.Apply(now + 366*86400) // Deleted / Anonymized / Retained / Held / Tombstones
```

- `Apply` is idempotent per record: a deleted record is gone, an anonymized one
  stays with the configured fields cleared, and both are logged.
- Deletion writes a `Tombstone` with the record's `LedgerRef` and a content hash
  over the deleted fields. Keep the tombstone: it is what keeps an on-chain hash
  or proof verifiable after the personal data is gone.
- Content hash: `SHA-256("arne-retention-record-v1" || 0 || id || 0 || class ||
  0 || created_at || 0 || ledger_ref || sorted fields)`.
- On-chain records are rejected (`ErrOnChain`); retention never rewrites the
  ledger. A record with no policy is retained and logged as such.
- A legal hold suspends both deletion and anonymization for its record. Hold IDs
  derive from `SHA-256("arne-hold-v1" || 0 || record || 0 || reason || 0 ||
  placed_by || 0 || placed_at)` (first 16 bytes) when omitted. Release, then run
  `Apply` again to expire the record.
- Every apply, hold, and release appends a sequenced event; read them with
  `Events(after, limit)`.
- Both suites read `spec/vectors/retention.json`, which pins the tombstone hash
  and hold ID across languages.

`shortcut:` retention is a library only and in memory; it is not wired to
workspace audit logs, grant logs, webhooks, or idempotency caches. Persist
records and the event log in your own store before relying on expiry.

## Grant-scoped disclosure

`internal/compliance/disclosure` (mirrored by `python/arne/disclosure.py`) is the
only supported way to open sealed memos on someone else's behalf. There is no
operator or manager key, and no method that turns a transfer hash into plaintext
without a grant:

```go
m := disclosure.NewManager()
_ = m.AddMemo("tx-hash", sealedMemo) // ciphertext only; never decrypted here

g, _ := m.Grant(disclosure.Grant{
    Kind: disclosure.User, Subject: "alice", Scope: []string{"tx-hash"},
    From: 1790000000, Until: 1798000000, Purpose: "invoice review",
    GrantedBy: "alice", GrantedAt: 1790000000,
})
plain, err := m.Open("alice", g.ID, "tx-hash", aliceSeed, 1790000100)
```

- `Open` checks, in order: the grant exists, the actor is its subject, the time
  is inside `[From, Until)`, the transfer is in scope, the memo exists, and the
  seed decrypts it. Any failure returns an error and a `denied` event; a grant
  never substitutes for the recipient's key.
- A grant is not a master key: it reaches only the transfers it names. There is
  no bulk or wildcard open, and no API that lists plaintext.
- `Kind: User` is a disclosure grant from the data owner: no approvers, no legal
  process. `Kind: Exceptional` requires at least two distinct approvers and a
  legal-process reference, and its grant event records scope, approvers, purpose,
  and who granted it. Every open event repeats that context.
- Grant IDs derive from `SHA-256("arne-disclosure-grant-v1" || 0 || kind || 0 ||
  subject || 0 || purpose || 0 || from || 0 || until || 0 || sorted scope || 0 ||
  sorted approvers)` (first 16 bytes). Both suites share
  `spec/vectors/disclosure.json`.
- The manager stores sealed memos only; it never stores seeds. Keep seeds in the
  wallet or HSM and pass one per open.

Shielded notes use the same grants and the same checks. `AddNote` stores a sealed
note envelope under its commitment, and `OpenNote` decrypts only the auditor
ciphertext inside it:

```go
_ = m.AddNote(commitmentHex, sealedNoteEnvelope) // ciphertext only
asset, amount, err := m.OpenNote("alice", g.ID, commitmentHex, auditorSeed, 1790000100)
```

- The scope lists commitment hex strings instead of transfer hashes. Commitments
  are normalized to lower case, so either case matches.
- `OpenNote` returns the asset and amount the sender sealed for the auditor. It
  cannot decrypt the note plaintext, detect notes, or move funds: the auditor key
  is separate from the spend and view keys.
- A note sealed without an auditor ciphertext cannot be opened and fails as
  `ErrDecrypt`. An unknown commitment inside scope fails as `ErrNoNote`; every
  other deny reason matches the memo path, and events carry `note` instead of
  `transfer`.

`shortcut:` this remains a library. `arned` does not register note envelopes with
a disclosure manager, and there is no HTTP or CLI path, so a holder must still
share note plaintext deliberately until that wiring lands.

## Validator BLS keys

`internal/crypto/bls` (mirrored by `python/arne/bls.py`) implements BLS12-381
signatures with the proof-of-possession ciphersuite and a registry that refuses
keys which have not proved possession:

```go
secret, _ := bls.SecretFromSeed(walletSeed)
pub, _ := bls.PublicKeyOf(secret)
pop, _ := bls.SignPoP(secret, "arce:devnet", "validator-1")

reg, _ := bls.NewRegistry("arce:devnet")
_ = reg.Register("validator-1", pub, pop)
_ = reg.VerifyAggregate([]string{"validator-1", "validator-2"}, blockHash, aggregateSig)
```

- `SecretFromSeed` hashes the seed under `arne-bls-key-v1` and rehashes until the
  digest is a valid scalar; both languages produce the same key.
- A PoP signs `SHA-256("arne-bls-pop-v1" || 0 || network || 0 || validator || 0 ||
  public_key)`, binding the key to one network and validator ID.
- `Register` rejects a missing or invalid PoP (`ErrRogueKey`), a duplicate ID, and
  an empty network. `VerifyAggregate` fails with `ErrNoPoP` if any ID is not
  registered, so a rogue key cannot be slipped into an aggregate. The raw
  `VerifyAggregate(pubs, …)` helper is curve math only; do not feed it keys from
  untrusted parties.
- `spec/vectors/bls.json` contains the rogue-key construction: the forged
  aggregate passes raw math and is rejected by the registry. Both suites consume
  it.

`shortcut:` this is the signature layer only; the node still uses CometBFT's
validator keys. Wire it into the validator lifecycle before claiming BLS
consensus.

## Secret redaction

`internal/crypto/redact` (mirrored by `python/arne/redact.py`) wraps key material
so it cannot leak through formatting or logs:

```go
key := redact.New(secretBytes)
fmt.Println(key)                 // [REDACTED]
slog.Info("sign", "key", key)    // "key":"[REDACTED]"
json.Marshal(key)                // error: redact: refusing to serialize secret material
_ = key.EqualBytes(candidate)    // crypto/subtle constant-time compare
key.Zero()                       // overwrite in place
```

- `String`, `GoString`, `LogValue`, and the Python `__repr__`/`__str__`/
  `__format__` all return `[REDACTED]`; `Bytes()` returns a copy.
- JSON encoding fails instead of writing a placeholder, so a secret cannot be
  persisted by accident.
- `Equal` and `EqualBytes` use constant-time comparison; length differences
  return false.
- Tests in `internal/crypto/redact`, `internal/crypto/bls`, `internal/memo`, and
  the Python equivalents assert that errors and logs do not contain seeds,
  secrets, or memo plaintext.

`shortcut:` the wrapper is opt-in; not every key path uses it yet. Prefer it for
any new code that logs or serializes key material.

## Signature suites

`internal/crypto/suites` (mirrored by `python/arne/suites.py`) gates account
registration and verification by suite lifecycle:

```go
r, _ := suites.New([]suites.Suite{
    {ID: "ed25519", Algorithm: "ed25519", Status: suites.Active, Verify: ed25519Verify},
    {ID: "ed25519-v1", Algorithm: "ed25519", Status: suites.Deprecated, Verify: ed25519Verify},
    {ID: "rsa-legacy", Algorithm: "rsa", Status: suites.Disabled},
})
_ = r.CanRegister("ed25519")      // ok
_ = r.Verify("ed25519-v1", …)     // ok: history still verifies
_ = r.CanRegister("ed25519-v1")   // ErrDeprecated
_ = r.Verify("rsa-legacy", …)     // ErrDisabled
```

- An `active` suite can register and verify. A `deprecated` suite verifies
  existing signatures but refuses new accounts. A `disabled` suite never
  verifies, even for history.
- Unknown IDs fail with `ErrUnknown`; a missing verifier on a non-disabled suite
  is rejected at construction.
- `spec/vectors/suites.json` pins the register/verify matrix and both suites
  consume it.

`shortcut:` the ledger does not use this registry. It accepts Ed25519 always and
the hybrid suite once enabled, and it cannot deprecate or disable a suite.

## Hybrid signatures

`internal/crypto/hybrid` (mirrored by `python/arne/hybrid.py`) pairs Ed25519 with
ML-DSA-65 so an account survives the day a large quantum computer can break
Ed25519:

```go
err := hybrid.Register(hybrid.Key{Ed25519: edPub, MLDSA: mlPub})
sig, err := hybrid.Sign(edPriv, mlPriv, message)
err = hybrid.Verify(key, message, sig)
```

- Registration needs both public keys; a key with one algorithm is rejected with
  `ErrInvalid`.
- `Sign` (`hybrid.sign` in Python) is deterministic in both languages: Ed25519 is deterministic and ML-DSA
  runs in its deterministic mode, so the same seed and message reproduce the
  same envelope. `spec/vectors/hybrid.json` is consumed by both test suites.
- `Verify` requires both components. A signature with one component stripped is
  `ErrPartial`; a corrupted or mismatched component is `ErrVerify`. There is no
  code path that falls back to Ed25519 alone.
- ML-DSA signs under the `arne-hybrid-v1` context, which keeps these signatures
  from being replayed in another protocol.

### Hybrid accounts

An account can use the pair for its transactions:

```go
key, err := arne.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, "arne:devnet")
wallet := &arne.Wallet{KeyPair: key.Hybrid()}
```

```python
key = keypair_from_mnemonic(mnemonic, "", 0, 0, 0, "arne:devnet")
wallet = Wallet(key.hybrid())
```

- The suite is `hybrid-ed25519-mldsa65-v1`. `pubkey` is the Ed25519 key followed by
  the ML-DSA-65 key (1,984 bytes) and `sig` is the two signatures in the same
  order (3,373 bytes). Both sign the same payload, which names the suite.
- The ML-DSA seed is `SHA-256("hybrid-ed25519-mldsa65-v1" || ed25519_seed)`, so the
  recovery phrase covers both keys.
- The address is derived from the packed key in the usual way, so it differs from
  the Ed25519 address. Neither half can spend from it alone.
- The ledger refuses the suite until an `enable_signature_suite` action in a
  `suite_change` proposal, or `signature_suites` in the genesis, enables it. The
  setting is stored at `suite/<id>` and survives a restart.
- An account's `auth` reads `ed25519-v1` until its first hybrid transaction,
  because receiving funds reveals only the address.
- Go signs deterministically. Python account signatures use randomized ML-DSA, so
  their bytes and the transaction hash change each time you sign. Both verify in
  either node.
- `spec/vectors/hybrid_account.json` pins the addresses, a signed transfer, and
  the state roots for both nodes.

The browser wallet and the remote signer support Ed25519 accounts only.

## Shared Rust crypto core

`crypto/core` is the single implementation of SHA-256, BLAKE3, Ed25519,
BLS12-381, and ML-DSA-65 behind a C ABI (`crypto/core/arne_crypto.h`). Go reaches
it through `internal/crypto/core`; Python through `python/arne/core.py` (cffi).

```sh
make test-crypto   # cargo test, C smoke test, Go bindings, Python bindings
```

```go
sum, _ := core.SHA256([]byte("abc"))
seed := make([]byte, core.Ed25519SeedLen)
sig, _ := core.Ed25519Sign(seed, message)
ok, _ := core.Ed25519Verify(publicKey, message, sig)
```

- The Go bindings live behind the `cryptocore` build tag, so `go build ./...`
  works on a machine without Rust. `make crypto` builds the static library first.
- `spec/vectors/core.json` holds known SHA-256/BLAKE3/Ed25519 vectors; the BLS and
  ML-DSA vectors are the existing `bls.json` and `hybrid.json`. Rust, Go, and
  Python all assert the same bytes, including the deterministic ML-DSA signature.
- The C smoke test compiles `c_smoke.c` against the static library and exercises
  every primitive, so a broken ABI fails before the language bindings do.
- Python raises `CoreUnavailable` when the library is absent; its tests skip
  instead of silently passing.

`shortcut:` the node still uses the pure-Go and pure-Python crypto packages for
transactions. The core is ready to replace them but is not wired into the ledger
or consensus paths.

## Transaction monitoring

`internal/compliance/monitoring` (mirrored by `python/arne/monitoring.py`) turns
rules into alerts and records what an analyst decided:

```go
m, _ := monitoring.NewMonitor([]monitoring.Rule{
    {ID: "large", Type: monitoring.Threshold, Amount: 10_000, Severity: monitoring.High, Enabled: true},
    {ID: "burst", Type: monitoring.Velocity, Count: 3, Window: 3600, Severity: monitoring.High,
        Freeze: true, Enabled: true},
}, []string{"burst"}) // only "burst" may freeze

alerts, _ := m.Evaluate(monitoring.Transaction{
    ID: "tx-hash", From: "arce1…", Asset: "usd:devnet", Amount: 12_000, At: now,
})
_, _ = m.Dispose(alerts[0].ID, monitoring.Report, "SAR filed", "ana", now)
```

- Threshold rules fire at or above `Amount`; velocity rules fire when a sender
  reaches `Count` transfers inside `Window` seconds (half-open window, current
  transfer included). `Asset` empty means any asset.
- `Evaluate` is idempotent per transaction ID and keeps per-sender history in
  memory. Alerts carry a deterministic ID:
  `SHA-256("arne-alert-v1" || 0 || rule || 0 || tx)` first 16 bytes.
- A rule with `Freeze: true` applies a freeze only if its ID is listed in the
  freeze policy passed to `NewMonitor`. Otherwise the alert is escalated with
  `Escalated: true` and `FreezeApplied: false`. No rule freezes funds by itself.
- `Dispose` closes an open alert with `no_action`, `escalate`, or `report`, and
  requires both a reason and a reviewer. A closed alert cannot be reopened, so
  the disposition trail stays append-only.
- Both suites read `spec/vectors/monitoring.json`, which pins alert IDs and the
  freeze/escalate split.

`shortcut:` monitoring is a library only; the node does not evaluate transfers
or apply freezes. Wire it in with the policy engine and persist alerts before
treating it as case management.

## Auditor access grants

`internal/compliance/access` (mirrored by `python/arne/access.py`) restricts
auditors to named assets and a half-open window:

```go
r, _ := access.Load("grants.json")   // empty path keeps grants in memory
g, err := r.Grant(access.Grant{
    Auditor: "dave", Assets: []string{"usd:devnet"},
    From: 1790000000, Until: 1798000000, Purpose: "Q1 audit",
})
_, err = r.Check("dave", "usd:devnet", now) // ErrExpired / ErrOutOfScope / ErrNoGrant
```

- `Grant` normalizes assets (trim, dedupe, sort) and derives the ID from
  `SHA-256("arne-grant-v1" || 0 || auditor || 0 || purpose || 0 || from || 0 || until || 0 || assets)`,
  truncated to 16 bytes. Identical grants collide by design (`ErrExists`).
- `Check` picks the first covering grant by ID, treats `at < From` as
  `not-yet-active` and `at >= Until` as `expired`, and logs every outcome with
  the grant ID and asset. There is no sweeper: expiry is evaluated at check time.
- Grants persist to the given file atomically with mode `0600`; the log appends
  to `<path>.log.jsonl`. `Load` tolerates a missing file and replays the log.
- The API auto-creates an in-memory registry whenever a workspace is configured,
  so an auditor with no grant is denied. Owners and admins are not scoped.
- Both suites read `spec/vectors/audit-grants.json`; add a case for any change
  to matching or expiry.

`shortcut:` grants are local to one node and not on-chain yet; replicate the
grants file across API nodes until governance-signed grants land.

## Jurisdiction policy engine

`internal/compliance/policy` implements the deterministic engine behind
compliance hooks. A policy set is a network-wide document with one or more
versions; each version activates at a block height and remains effective until
the next one:

```json
{
  "network": "arne:devnet",
  "versions": [{
    "version": 1,
    "activation_height": 0,
    "default": {"decision": "allow", "reason": "no restrictions"},
    "rules": [{
      "id": "high-value-hold",
      "priority": 100,
      "decision": "hold",
      "reason": "travel rule review",
      "requirements": ["travel_rule"],
      "match": {"assets": ["arce:devnet"], "min_amount": 1000000000, "max_amount": 0}
    }]
  }]
}
```

- Decisions are `allow`, `deny`, or `hold`; the result also carries the rule ID,
  policy version, activation height, reasons, and requirements.
- A rule matches on asset, originator/beneficiary jurisdiction, transfer type,
  and an inclusive base-unit amount range (`max_amount: 0` is unbounded). Empty
  lists match anything.
- The highest-priority matching rule wins; ties break by ascending rule ID. If no
  rule matches, the version's explicit `default` applies. Before the first
  activation the engine returns `deny` with rule `no-active-policy`.
- `Parse` rejects unknown fields, duplicate versions or activation heights,
  duplicate rule IDs, invalid decisions, and inverted amount ranges.
- `Evaluate(height, ctx)` selects the version active at that height, so a
  historical decision can be reproduced with its original policy version.
  `History()` returns every retained version.

The Python parity implementation is `python/arne/policy.py`. Both suites read
`spec/vectors/policy.json`; keep Go and Python behavior aligned when changing
the matcher.

## Compliance reference profiles

`internal/compliance/profile` (mirrored by `python/arne/profile.py`) provides
selectable FATF, MiCA, and ISO 20022 field sets. A profile is required fields
plus a disclaimer, never a compliance certification:

| Profile | Required fields | Optional |
| --- | --- | --- |
| `fatf` | `originator_name`, `originator_account`, `beneficiary_name`, `beneficiary_account` | addresses, `counterparty_vasp`, `purpose` |
| `mica` | `iso24165`, `iso17442`, `white_paper` | `white_paper_hash`, `casp_lei`, `order_book_venue` |
| `iso20022` | `uetr`, `end_to_end_id`, `instruction_id` | `purpose_code`, `remittance_information` |

```go
cfg, err := profile.New("arne:devnet", profile.FATF, profile.MiCA)
err = cfg.ValidateAsset(metadata)              // MiCA fields and formats
err = cfg.ValidateTransfer(profile.Transfer{   // FATF above threshold only
    Jurisdiction: "us", Amount: 1500, Fields: travelRule,
})
err = cfg.ValidatePayment(isoFields)           // ISO 20022 identifiers
```

- FATF applies only when `amount > threshold`. `DefaultFATFThreshold` is `1000`
  base units; override per jurisdiction with `JurisdictionThreshold`, because
  the trigger is a fiat value and therefore asset- and jurisdiction-specific.
  The comparison is strict, so an amount equal to the threshold is exempt.
- `iso24165` is checked syntactically (9–32 uppercase alphanumerics), not against
  the DTI registry. `iso17442` is 20 uppercase alphanumerics. `uetr` must be a
  lowercase UUIDv4; `end_to_end_id` and `instruction_id` are 1–35 characters.
- Validation returns a `ValidationError` naming the profile and the first failing
  field, so callers can report it directly instead of guessing.
- `Config.Validate` rejects unknown or duplicate profiles, an empty profile list,
  a zero threshold, and bad jurisdiction overrides. `Config.Disclaimers()`
  returns the disclaimer text for every enabled profile.
- Both suites read `spec/vectors/profiles.json`; add a vector for every new
  rule. Disclaimers must contain the word "deployer" so no profile can be
  presented as legal advice.

`shortcut:` the profiles are validation libraries only; asset registration and
payment submission do not call them yet.

## Governance

`internal/governance` (mirrored by `python/arne/governance.py`) is the proposal
engine. It owns lifecycle and tallying; the node owns balances and the
consensus engine owns block production.

```go
state, err := governance.New("arne:devnet", governance.Params{
    MinDeposit: 10_000, VotingPeriod: 100_000, Timelock: 50_000,
    QuorumBps: 3333, ThresholdBps: 5000,
    ConstitutionalThresholdBps: 6667, ConstitutionalTimelock: 500_000,
    MaxActions: 8,
})
state.Submit(proposal, totalPower, now)
state.Vote(id, voter, governance.Yes, weight, now)
state.Advance(now)
state.Queue(id, now)      // starts the timelock
state.Execute(id, now, registry)
```

- The proposal ID is the first 16 bytes of
  `SHA-256("arne-proposal-v1" || 0 || network || 0 || proposer || 0 || nonce)`.
- Quorum counts every cast vote, including abstentions, against the snapshot
  power. Threshold counts yes against yes plus no, so abstain helps quorum but
  cannot pass a proposal.
- Constitutional proposals compare against `constitutional_threshold_bps` and
  wait out `constitutional_timelock`. With the defaults above, 60% yes is
  rejected and 70% yes passes.
- `supply_cap`, `value_conservation`, `crypto_suite_floor`, and
  `shielded_pool_solvency` are invariants: a `set_parameter` action that names
  one is rejected with `constitutional` unless the proposal kind is
  `constitutional`. A deployment can add or remove names through
  `State.Invariants`; an empty map turns the check off and is not recommended.
- Execution is atomic through a `Registry` of action handlers. A missing
  handler is rejected before anything runs; a failing handler undoes its own
  partial work and every earlier action, and the proposal is marked `failed`
  with `execution_error`.
- Every 25 unfinished proposals double the minimum deposit, so flooding
  governance ties up ever more funds, while an ordinary number needs the usual
  deposit. Deposits are refundable, so this is a lock-up and not a cost.
- Periods are at most ten years, so adding one to a block time cannot overflow.
- Only the proposer may cancel. The deposit is refunded only when nobody voted.

### On-chain proposals

`internal/ledger` wires the engine into consensus state, so proposals are
transactions rather than library calls:

| Transaction | Payload | Effect |
| --- | --- | --- |
| `submit_proposal` | `kind`, `title?`, `deposit`, `activation_height`, `actions[]` | Moves `deposit` native ARCE from the proposer into the `governance` pool and records the proposal under `gov/state`. `title` is at most 256 bytes and `actions` 16 KiB |
| `vote_proposal` | `id`, `option` | Derives weight from `BondedStake` and `Delegations`, then records the ballot |
| `queue_proposal` | `id` | Starts the timelock once the proposal has passed |
| `execute_proposal` | `id` | Runs the stored actions through the ledger registry after the timelock |
| `cancel_proposal` | `id` | Proposer only; refunds the deposit when nobody voted |

- The governance state lives at the `gov/state` key and is decoded fresh for
  every operation, so a rolled-back transaction cannot leave a half-mutated
  proposal behind. Deposits are recorded per proposal at `gov/deposit/<id>`.
- Vote weight is never taken from the transaction. `BondedStake()` supplies the
  stake, `Delegations()` points it, and `MaxVoterBps` caps one ballot, so a
  client cannot vote with more power than it holds.
- `AdvanceGovernance` runs at each block boundary and closes deposit and voting
  periods. A rejected proposal refunds its deposit to the proposer.
- `execute_proposal` supports `set_parameter` (a whitelisted ledger parameter;
  `native_max_supply` may not drop below the current supply),
  `set_treasury_budget` (`category`, `asset`, `limit`), and `treasury_spend`
  (`asset`, `to`, `amount`, `category`, journaled at `gov/treasury/<hash>`).
  A failed action undoes every earlier action, commits the proposal as
  `failed`, and emits `proposal_failed`; the transaction still succeeds so the
  outcome is observable on chain.
- Both treasury actions require a `treasury` proposal. The cumulative limit is
  stored at `gov/treasury_limit/<category>/<asset>`; a spend sums the journal
  for that category and asset and is refused with `LIMIT_EXCEEDED` when the
  category has no budget or the spend would cross it, and with
  `INSUFFICIENT_FUNDS` when the pool cannot cover it. Budgets are set on chain
  for the same reason spends are: a category limit must be a timelocked
  decision, not a node setting.
- Genesis may pin governance parameters through `Genesis.Governance`;
  otherwise the node persists `governance.DefaultParams()`.
- Error codes: `PROPOSAL_NOT_FOUND`, `PROPOSAL_EXISTS`, `PROPOSAL_STATE`,
  `PROPOSAL_VOTED`, and `PROPOSAL_POWER`.

Read proposals with `GET /v1/governance/{params,proposals,proposals/:id}` or
drive the full lifecycle from the CLI:

```sh
arned governance params
arned governance proposals --status voting
arned governance show --id <proposal-id>
arned governance submit --mnemonic "$MNEMONIC" --kind parameter \
  --title "lower the base fee" --deposit 1 --activation-height 900 \
  --action '{"type":"set_parameter","params":{"name":"base_fee","value":1000}}'
arned governance vote --mnemonic "$MNEMONIC" --id <proposal-id> --option yes
arned governance queue --mnemonic "$MNEMONIC" --id <proposal-id>
arned governance execute --mnemonic "$MNEMONIC" --id <proposal-id>
arned governance cancel --mnemonic "$MNEMONIC" --id <proposal-id>
```

The Go SDK exposes `GovernanceParams`, `Proposals`, and `Proposal` reads plus
`ProposalSubmit`, `ProposalVote`, and `ProposalRef` payload helpers. The Python
SDK mirrors them as `governance_params`, `proposals`, `proposal`, and the
`ProposalSubmit`, `ProposalVote`, and `ProposalRef` dataclasses. `arned
governance submit` prints the proposal ID before submitting, because the ID is
derived from the signer and transaction nonce.

### Voting power

`governance.VotingPower` turns bonded stake or consortium roles into ballots:

```go
power := governance.NewVotingPower()
power.SetStake("member-a", 300)
power.SetStake("member-b", 200)
power.SetDelegation("member-a", "member-b")   // a's stake joins b's ballot
state.CastVote(id, "member-b", governance.Yes, power, now)
```

- Delegation moves the stake, not the identity: the delegate votes with the
  delegated amount and `Vote.Delegators` records who it came from. A delegator
  with active delegation has no own weight.
- Delegation rejects self-delegation, unknown members, and cycles.
- `MaxVoterBps` caps one ballot at that share of total power. It applies after
  delegation, so a delegate cannot accumulate an unbounded block.
- Role voting is for consortium networks: `SetRole(member, role, weight)` gives
  every member with that role the charter weight. Role weight replaces stake
  weight for that member. An unknown role has no weight.
- A proposal records who voted through whom. Redelegating after a vote does not
  free the stake: a second delegate is rejected with `voted`, and the original
  delegator is rejected with `power` because its own ballot is empty.

### Code upgrades

A `code_upgrade` proposal must carry a `code_upgrade` action with a complete
plan. Validation happens at submission, so an incomplete plan cannot reach a
vote:

```go
governance.Action{Type: "code_upgrade", Params: map[string]any{
    "target":        "binary",          // or "wasm"
    "hash":          runningHash,       // SHA-256 of the approved artifact
    "previous_hash": previousHash,      // the artifact to roll back to
    "migration":     "export state and replay from height 900",
    "rollback":      "run the previous release against the snapshot",
    "version":       "v2.0.0",
}}
```

- `hash` and `previous_hash` are 64 lowercase hex characters. Anything else,
  including an uppercase or `0x`-prefixed digest, is refused with `invalid`.
- The migration and rollback plans are mandatory non-blank strings. Every field
  must be text and is used exactly as sent, without trimming.
- `code_upgrade` actions are only accepted on a proposal whose kind is
  `code_upgrade`, and such a proposal needs at least one.
- At execution, `Upgrader` hashes the artifact the node would run
  (`SelfHash` for the running binary) and compares it with the approved hash.
  A mismatch returns `hash`, marks the proposal `failed`, and records the
  mismatch in `execution_error`; nothing is activated.
- `Upgrader.Applied` holds the approved plan with the proposal ID and
  activation height, plus the previous hash and rollback plan an operator
  needs if the new release fails its health checks.
- The timelock is the ordinary or constitutional one depending on the proposal
  kind. An upgrade can still be cancelled by its proposer before execution.

### Treasury

`TreasuryBook` keeps asset balances, cumulative category limits, and a flow
journal. Inflows and outflows name a purpose, and outflows name a recipient,
category, and the proposal that approved them:

```go
book := governance.NewTreasuryBook()
book.SetBudget("grants", "arce", 500_000)         // category, asset, cumulative cap
book.Deposit("arce", 2_000_000, "fees", "fee income", now)
book.Spend(proposalID, "arce", 250_000, "arce1grant", "grant", "grants", now)
```

- `treasury_spend` is registered like any other action and refuses a proposal
  whose kind is not `treasury`.
- A spend needs a configured category limit. An unknown category is rejected
  with `budget`; so is a spend that would exceed the category's cumulative
  limit. A spend above the balance is rejected with `overspend`. Nothing is
  recorded when either check fails, so a failed proposal leaves the balance
  untouched.
- `Report(from, to)` reconciles the half-open window `[from, to)`: opening
  balance, inflows, outflows, per-category outflow, and closing balance. A
  window that does not add up is rejected with `reconcile` instead of being
  reported.
- The entry ID is the first 16 bytes of
  `SHA-256("arne-treasury-v1" || 0 || proposal || 0 || direction || 0 || asset ||
  0 || amount || 0 || at || 0 || sequence)`.

### Emergency committee

`Emergency` is the bounded intervention path for a multi-party committee:

```go
committee, err := governance.NewEmergency(
    []string{"alice", "bob", "carol"}, 2, 24*60*60, // members, threshold, seconds
)
action, err := committee.Pause(
    []string{"carol", "alice"}, []string{"transfers"}, "bridge incident", now,
)
committee.Paused("transfers", now)     // true until now+period
committee.Vetoed(proposalID, now)      // vetoes are checked the same way
committee.Advance(now)                // expires elapsed actions
committee.Ratify(action.ID, proposalID, now)
```

- A committee needs at least two members; the threshold is at least two and no
  more than the member count. Members are distinct and non-blank.
- Every action needs the threshold of distinct members, a public reason, and
  lands in the journal with the signers sorted, the duration, and an
  `expires_at` timestamp. An unknown, blank, or repeated signer is rejected
  with `signer`; too few signers with `threshold`.
- `Pause` takes one or more operations. The operation `all` is a wildcard, so a
  pause can stop settlement without listing every operation.
- `Veto` names one proposal. The caller checks `Vetoed` before executing it;
  a veto is not a proposal state change.
- Expiry is automatic once `now >= expires_at`: `Advance` marks records
  `expired` and emits an event, and `Paused`/`Vetoed` treat an elapsed action as
  inactive even before `Advance` runs.
- `Revoke` ends an active action early with the threshold of signers.
  `Ratify` records the governance proposal that confirmed an active or expired
  action; a ratified action no longer pauses or vetoes anything.
- `Audit` receives one event for each pause, veto, expiry, revocation, and
  ratification. The same information is kept in `Actions`.
- The action ID is the first 16 bytes of
  `SHA-256("arne-emergency-v1" || 0 || kind || 0 || proposal || 0 ||
  operations || 0 || signers || 0 || reason || 0 || at)`, with both lists
  sorted first.

`shortcut:` the committee is a library. The node does not consult `Paused` or
`Vetoed` yet, and the journal is in memory.

`spec/vectors/governance.json`, `spec/vectors/governance-voting.json`,
`spec/vectors/upgrade.json`, `spec/vectors/treasury.json` and
`spec/vectors/emergency.json` are read by both implementations. Cases cover
quorum and threshold failure, the constitutional supermajority and timelock,
cancellation and refund, atomic undo, the stake cap, delegation, redelegation
double voting, role weights, cycles, abstention, upgrade plans including hash
mismatch, treasury overspend, budget, report reconciliation, and emergency
thresholds, expiry, revocation, ratification and audit.

`shortcut:` governance runs on chain, but no API or CLI exposes it yet:
proposals are submitted with `submit_proposal` transactions directly.

## External signers

`internal/signer` (mirrored by `python/arne/signer.py`) is the common signing
interface:

```go
signature, err := hardware.Sign(signer.Details{
    Network: "arce:mainnet", Account: account, To: recipient,
    Asset: "arce", Amount: 1_000_000, Fee: 1_000, FeeAsset: "arce",
    Nonce: 7, ExpiresAt: height,
})
```

- `Details` carries only display-safe fields. `Human` renders the lines a
  device shows, and `Payload` signs exactly `"arne-sign-v1\n" + Human`, so the
  device signs what the user reviewed.
- `Software` holds an in-process seed. `Hardware` wraps a `Device` transport:
  it checks the suite, displays the details, requests a signature over the
  payload, and verifies the result against the device public key. The device
  receives no account seed.
- An unsupported suite or oversized payload returns `unsupported`; a rejected
  display returns `display`; a signature that does not verify returns
  `signature`.
- `spec/vectors/signer.json` fixes the canonical payload and rejection cases
  for both implementations.

`shortcut:` no hardware transport or WebAuthn bridge is included. `Hardware`
is the adapter contract a device integration fills in.

## Passkey authorization

`internal/passkey` (mirrored by `python/arne/passkey.py`) verifies WebAuthn
assertions for a scoped session or a specific transaction:

```go
scope := passkey.Scope{Purpose: passkey.PurposeTransaction, Payload: txHash,
    ExpiresAt: now + 300, Nonce: "checkout-7"}
challenge, err := passkey.Challenge(scope) // put this in the WebAuthn request
credential, err := manager.Authorize(credentialID, scope, assertion, now)
```

- The challenge is `base64url(SHA-256("arne-passkey-v1\0" || purpose || "\0" ||
  payload || "\0" || expires_at || "\0" || nonce))`. `Authorize` recomputes it
  from the scope it is asked to approve, so an approval for one session or
  transaction cannot authorize another. A transaction scope requires a
  64-lowercase-hex payload hash; a session scope must not carry one.
- Enrollment records the credential ID, relying party ID, exact origin,
  algorithm, and public key. Ed25519 (32-byte raw key) and ES256 (65-byte
  uncompressed P-256 point) are supported; anything else is `invalid`.
- Verification requires `type == "webauthn.get"`, the derived challenge, the
  enrolled origin, the relying-party hash, the user-present flag, and the
  user-verified flag when the credential requires it. An expired scope is
  `expired`; a counter that does not advance is `counter` (with `0` meaning the
  authenticator does not support one); a bad signature is `signature`.
- The counter advances only after a successful verification, so a failed
  assertion cannot lock out later attempts.
- A successful assertion is single-use: the credential ID and challenge are
  remembered until the scope expires, and any repeat is `replay` even when the
  authenticator reports counter 0. A rejected assertion consumes nothing, and
  expired records are dropped on the next authorization. Re-enrolling a revoked
  credential does not reopen a used challenge. The record is in memory and per
  process: an embedder that restarts or runs several verifiers must keep scopes
  short or issue nonces from shared storage and check them there.
- `spec/vectors/passkey.json` holds the challenge derivations, credential and
  scope rejections, signed Ed25519 and ES256 assertions, and replay sequences
  used by both implementations.

`shortcut:` the package verifies assertions only. It does not parse attestation
objects or COSE keys, and it does not generate WebAuthn options; the wallet
layer extracts the credential fields at enrollment and serves the challenge.
No CLI or REST route is wired yet.

## Session keys and watch-only accounts

`internal/session` (mirrored by `python/arne/session.py`) enforces delegated
wallet authority:

```go
session, err := session.New(session.Grant{
    Account: account, PublicKey: sessionKeyHex,
    Scopes: []session.Scope{session.ScopeTransfer},
    Assets: []string{"arce"}, Limit: 100_000, ExpiresAt: height,
})
signature, err := session.Sign(seed, payload, session.Request{
    Account: account, Scope: session.ScopeTransfer,
    Asset: "arce", Amount: 1000, At: height,
})
```

- A grant names one account, one session public key, explicit scopes, allowed
  assets, a cumulative limit, and an expiry. Spending scopes require assets and
  a positive limit.
- `Authorize` rejects a request for another account, an ungranted scope, an
  ungranted asset, a zero amount, an amount above the remaining limit, or a
  request at or after the expiry. A successful spending request consumes the
  limit.
- `Sign` first checks that the seed derives the granted session key, then
  authorizes, then signs. A wrong key does not consume the limit.
- `Account` is a watch-only view by default choice: `WatchOnly` accounts always
  return `watch_only` from `Sign`; a normal account checks that the seed matches
  its public key.
- `spec/vectors/session.json` covers scope escalation, expiry, wrong account,
  asset scope, zero amount, cumulative limits, and invalid grants.

`shortcut:` grants and spent limits are in memory and are not stored in the
ledger. A restart forgets a session, and enforcement happens only where the
library is called.

## Social recovery

`internal/recovery` (mirrored by `python/arne/recovery.py`) is a signed state
machine for guardian recovery:

```go
manager, err := recovery.New(recovery.Policy{
    Account: "arce:mainnet:team", OwnerPublicKey: ownerHex,
    Guardians: guardians, Threshold: 2, Delay: 3600,
})
request, err := manager.Start(newKeyHex, "case-42", now)
```

- A policy requires at least two guardians, a threshold of at least two, a
  positive delay, unique guardian IDs and keys, and an owner who is not a
  guardian. A single guardian can never execute.
- The request ID is derived from the account, new key, and nonce, so a retry
  returns the existing request. Guardians sign
  `"arne-recovery-approval-v1\n" + id + "\n" + account + "\n" + newKey`;
  the owner signs `"arne-recovery-cancel-v1\n" + id + "\n" + account`.
- Approvals are deduplicated and sorted. Reaching the threshold moves the
  request to `ready`; before that `Execute` returns `threshold`.
- `Execute` waits until `created_at + delay`; early calls return `timelock`.
- The owner can cancel a `pending` or `ready` request at any time before it
  executes. Executed and cancelled requests reject further operations.
- `spec/vectors/recovery.json` drives both implementations through threshold,
  timelock, cancellation, duplicate, non-guardian, bad-signature, and invalid
  policy cases.

`shortcut:` this does not change an account key in the ledger. The executed new
key must be applied by wallet and account code, and there is no CLI or REST
route yet.

## WebAssembly runtime

`internal/wasm` and `python/arne/wasm.py` are the deterministic execution
layer that contracts will sit on. Both pin Wasmtime 50 and agree on fuel for the
same module and input, which is the property consensus depends on.

The runtime is optional. The default build contains a stub that returns
`ErrUnavailable`; contract code is not part of the base node yet.

```sh
make test-wasm                    # Go with -tags wasmtime and the Python suite
scripts/test_wasm_go.sh           # the Go half alone
uv run pytest tests/test_wasm.py -q
```

A plain `go test -tags wasmtime ./internal/wasm` fails on Go 1.27 with
`disallowed LTO section ".llvmbc"`: the go command refuses cgo archives that
carry LLVM bitcode, and wasmtime-go's prebuilt `libwasmtime.a` has it.
`scripts/test_wasm_go.sh` tests against a copy of the module in `.cache/` with
the bitcode sections removed by `objcopy`; the machine code is unchanged.

Both implementations configure Wasmtime the same way: fuel metering on;
parallel compilation, debug info, epoch interruption, threads, the component
model, GC, and exceptions off; NaN canonicalisation and deterministic relaxed
SIMD on; a 1 MiB wasm stack. Each call gets a fresh store limited to 16 MiB of
memory, 10,000 table elements, one instance, ten tables, and one memory. The
store is discarded afterwards, so a module cannot carry state between calls.

Fuel and limits are per call:

```go
engine, err := wasm.New()
mod, err := engine.Compile(binary)
res, err := mod.Call("sum", wasm.Limits{Fuel: 1_000_000}, 10)
// res.Value, res.FuelUsed
```

```python
engine = wasm.Engine()
module = engine.compile(binary)
result = module.call("sum", 10, limits=wasm.Limits(fuel=1_000_000))
# result.value, result.fuel_used
```

Out-of-fuel calls return `ErrOutOfFuel` / `OutOfFuel`, a missing export returns
`ErrExport` / `ExportNotFound`, and any other trap returns `ErrTrap` / `Trap`.
Those are distinct so a caller can charge for work without hiding a bug.

`spec/wasm/vectors.json` pins the value and fuel used by `spec/wasm/sum.wasm`
for four inputs. The Go (tagged) and Python suites read the same file, so a
runtime drift fails one of them. `spec/wasm/trap.wasm` covers the trap path.

`shortcut:` the runtime is not wired to the node. `internal/contracts` manages
the lifecycle and delegates execution to an `Executor`; a production adapter
and ledger transactions arrive with the API work.

## Contract lifecycle

`internal/contracts` (mirrored by `python/arne/contracts.py`) manages deploy,
instantiate, execute, query, migrate, and freeze. It does not run wasm itself:
execution goes through an `Executor` interface, so the runtime stays optional.

- `Deploy(owner, wasm, abi, authority)` records code under the SHA-256 hash of
  the wasm. Deploying the same code twice returns `duplicate_code`. An empty
  authority makes the code immutable.
- `Instantiate(creator, codeHash, salt, abiVersion, initial)` derives
  `contract:` plus the first 40 hex characters of
  `SHA-256("arne-contract-v1\0" + network + "\0" + codeHash + "\0" + creator + "\0" + salt)`.
  The caller's ABI version must equal the code's version.
- `Execute` rejects a frozen contract (`frozen`), a stale ABI
  (`abi_incompatible`), an unknown entrypoint, and zero gas. The executor's new
  state is committed only when the call returns without error.
- `Query` requires a non-mutating entrypoint and never commits state.
- `Migrate` requires the declared upgrade authority, a strictly higher ABI
  version, and, when the storage version changes, a non-empty migration note.
- `Freeze` is available to the owner or the declared authority; queries still
  work.

`spec/vectors/contracts.json` drives both implementations through the happy
path, frozen contracts, ABI mismatches, authority and immutability failures,
storage migrations, duplicate deploys, unknown identifiers, and zero gas.

Calls run in a sandbox. The executor receives only the callee's state, and any
state it returns stays in the sandbox until the whole call tree succeeds, so a
failed nested call reverts the outer frame too. Nested calls are declared in
`Outcome.Calls` and executed by the manager, which caps depth at 8, hands each
nested frame the remaining gas, rejects a mutating entrypoint that reenters an
active contract (`reentrant`), and caps state at 1 MiB (`state_limit`).

The lifecycle is also covered by randomized differential execution.
`tests/differential_contracts_test.go` generates deploy, instantiate, execute
(including nested forwarding calls), query, migrate, and freeze sequences and
replays them against `python/arne/diffcheck.py` (kind `contracts`) with the same
deterministic script executor, requiring identical per-op errors, outputs, gas,
and final state. `FuzzLifecycle` in `internal/contracts` runs the Go manager
against random op sequences and asserts that a failed call leaves both states
untouched, addresses stay well formed, state never exceeds the cap, and frozen
contracts reject execution while remaining queryable; it runs nightly through
`.github/workflows/fuzz.yml`.

### Events and receipts

An `Outcome` may carry `Events`. Each event has a `contract`, a `name`, and
`i64` arguments. The name must appear in the executing contract's
`ABI.Events`; an undeclared event rejects the whole call with `unknown_event`
and commits nothing. Nested calls contribute their events to the outer outcome,
and every event records the contract that emitted it, so one receipt can name
several emitters.

A successful top-level `Execute` appends a `Receipt`:

```json
{
  "seq": 7,
  "contract": "contract:efee...",
  "entrypoint": "emit",
  "actor": "bob",
  "output": 0,
  "gas_used": 7,
  "events": [{"contract": "contract:efee...", "name": "changed", "args": [2]}]
}
```

`Manager.Receipts(contract, event)` returns receipts in execution order. An
empty contract or event matches anything; both filters intersect, and an event
name indexes a receipt once even when it emits that event several times. Queries
reject undeclared events and never record a receipt.

`tests/differential_contracts_test.go` now includes an event-emitting program
and compares emitted events, receipts, and their indexes with the Python
implementation.

`shortcut:` the lifecycle is a library. Receipts and their indexes live in
memory, and there are no ledger transactions, REST routes, or CLI commands yet.
The executor protocol models state and nested calls; wasm modules still cannot
import host functions or address another contract directly, and state is one
blob per contract rather than keyed storage. The ABI bridge follows with the API
and runtime wiring.

## Declarative templates

`internal/templates` (mirrored by `python/arne/templates.py`) implements the six
workflows the spec calls out: `escrow`, `subscription`, `payroll`, `multisig`,
`invoice`, and `conditional`. A template is created once from typed parameters;
the parameters and the derived identifier never change afterwards.

The identifier is `template:` plus the first 40 hex characters of
`SHA-256("arne-template-v1\0" + canonical CBOR({v,network,kind,params}))`. Each
kind accepts only a fixed parameter subset; a field from another kind is
rejected with `invalid_params` rather than ignored. `Update` rejects every
non-empty change with `immutable`.

Locked kinds (`escrow`, `multisig`, `conditional`) move the principal from the
payer to the template identifier at creation and release it on settlement. The
other kinds move funds per action.

| Kind | Action | Who | Effects |
|------|--------|-----|---------|
| escrow | `release` | payer or arbiter any time; payee at or after `timeout` | pays payee |
| escrow | `refund` | arbiter any time; payer at or after `timeout` | returns to payer |
| subscription | `charge` | payee, once per `period` up to `periods` | payer → payee |
| subscription | `cancel` | payer | stops future charges |
| payroll | `run` | payer, once per `period` up to `periods` | one transfer per recipient |
| payroll | `cancel` | payer | stops future rounds |
| multisig | `approve` / `revoke` | owner | releases to payee at `threshold` |
| invoice | `pay` | payer at or before `due` | payer → payee |
| invoice | `cancel` | payee | closes unpaid |
| invoice | `expire` | anyone after `due` | closes unpaid |
| conditional | `release` | attestor | pays payee |
| conditional | `refund` | payer at or after `due` | returns to payer |

Errors are stable strings: `missing_network`, `unknown_template`,
`invalid_params`, `immutable`, `finished`, `unauthorized`, `limit_exceeded`,
`duplicate_action`, `not_approved`, `unknown_action`, `expired`. A failed action
leaves the template unchanged.

`internal/templates/reference.go` is an independent, hand-written lifecycle for
the same six kinds. The tests replay fixed scenarios against both and require
identical creation effects, transfers, events, errors, and final state, so a
rule change cannot silently alter an audited workflow. `templates_test.go` also
checks parameter validation, identifier scoping by network, fund locking, and
immutability.

`tests/differential_templates_test.go` generates six lifecycles per seed
(random actor/action/height sequences plus invalid configurations) and replays
them through `python/arne/diffcheck.py` (kind `templates`). Both sides must
return the same identifiers, effects, error codes, and final status. Corrupting
a Python effect makes the test fail.

`shortcut:` templates are a library. There is no ledger transaction, REST route,
CLI command, or event index yet. The identifier is derived from the parameters,
so any caller can reproduce it; wiring the lifecycle into settlement is API and
ledger work.

## Contract build attestations

`internal/attest` (mirrored by `python/arne/attest.py`) verifies that a
deployed contract's code hash matches a rebuild of published source. A builder
signs a manifest:

```json
{
  "source": "<sha256 of the source archive>",
  "compiler": "rustc",
  "version": "1.99.1",
  "flags": ["--target", "wasm32-unknown-unknown"],
  "code_hash": "<sha256 of the deployed wasm>"
}
```

The signed message is fixed so both implementations agree:

```text
arne-attest-v1
<source>
<compiler>
<version>
<flags joined by commas>
<code_hash>
```

`Sign(seed, build)` returns the Ed25519 public key and signature as hex.
`Verify(attestation, sourceDigest, rebuilt)` checks the signature, compares the
source digest it fetched with the signed one, and hashes the rebuilt wasm. It
returns a report with `verified`, `deployed_hash`, `rebuilt_hash`, and stable
reasons: `invalid_manifest`, `invalid_signature`, `source_mismatch`, and
`hash_mismatch`. A verified report has no reasons.

`spec/vectors/attest.json` pins a signature and five verification cases
(matching build, wrong source, wrong artifact, both, tampered signature); Go and
Python read the same file.

`shortcut:` the verifier does not run the build or enforce a toolchain. It
compares an artifact the operator produced; reproducible toolchains, sandboxed
builders, and a transparency log are deployment work, not library code.

## Known shortcuts

Search the tree for `shortcut:`:

- Python persistence is file-based unless RocksDB is selected;
- the consensus app has no validator set, staking, or slashing logic (CometBFT
  holds a static validator set from genesis).

Each is a documented limit, not an accident. Upgrade it deliberately with tests.

