# Compatibility

A node, SDK, or tool is compatible when its protocol, transaction, and storage
schema versions match the network it talks to. The release version is
informational; these three identifiers decide whether components interoperate.

| Component | Current |
| --- | --- |
| Release | `0.4.4` |
| Protocol | `arne/1` |
| Transaction envelope | `1` |
| Storage schema | `2` |
| REST API | `v1` |
| gRPC API | `arne.v1` (`spec/proto/arne/v1/node.proto`) |

## Changes in 0.4.4

These do not change the network rules, so validators can upgrade one at a time.

- Nodes without credentials, the CometBFT RPC and the connector's metrics port no
  longer accept container and cluster names on their own: names without dots, and
  names ending in `.local`, `.internal` or `.svc`. Anyone on your network could answer
  to those. If other containers or Prometheus reach one by such a name, list it, as in
  `--allow-origin https://node`; `connector run` has this option now too. IP addresses,
  `localhost` and `*.localhost` still work.
- The Helm chart lists only `<release>-arne.<namespace>.svc`, with or without
  `.cluster.local`, and its connector now uses that name. If you call the node by a
  shorter Service name, switch to this one; with node TLS, the certificate has to cover
  it. The connector's metrics names go in `connector.allowOrigins`.
- The Compose file gives the node the name `node.localhost`, which needs no listing. If
  you set your own `ARNE_API` there, use `http://node.localhost:8080`.
- A validator that is stopping no longer crashes when CometBFT closes its stores while a
  peer's routine still uses them.

## Changes in 0.4.3

These do not change the network rules, so validators can upgrade one at a time.

- Every API without credentials now refuses names it does not know. `0.4.2` checked
  only devnets and nodes reached over loopback. If you serve such a node under a
  public name, start it with `--allow-origin https://<that name>`.
- The CometBFT RPC and the connector's metrics port check the name too. The RPC
  accepts the hosts in `--allow-origin` and the host in `--rpc`; scrape metrics by
  IP address or local name. If light clients, state sync or monitoring use a node's
  RPC by a public DNS name, list that name in `--allow-origin` on that node.
- The CometBFT RPC and the metrics port refuse browser requests from other websites,
  with `403 ORIGIN_REJECTED`. Before, any website could open the RPC's WebSocket,
  read chain data and submit transactions that were already signed. A web app that
  uses the RPC needs its origin in `--allow-origin`, which takes `https` origins and
  loopback `http` ones, so browser extensions cannot use the RPC directly.
- Over loopback, only IP addresses, `localhost` and `*.localhost` are accepted. If
  you reach a node by another name there, such as `host.docker.internal` or your
  computer's own name, use one of those or list the name in `--allow-origin`.

## Changes in 0.4.2

These do not change the network rules, so validators can upgrade one at a time.

- A node without credentials that is a devnet, or is reached over loopback, refuses
  requests that name a host it does not know, with `403 HOST_REJECTED`. IP addresses,
  `localhost`, names without dots and `<service>.<namespace>.svc` still work. If a
  proxy serves such a node under a public name, start it with
  `--allow-origin https://<that name>`. Nodes with an API key, OIDC or a client CA are
  unaffected.
- `arned start --app-cmd` passes `--allow-origin` on to the Python API instead of
  refusing it.

## Changes in 0.4.0

The first two are rules that every validator must share, so `0.4.0` nodes cannot run on
one network with `0.3.0` nodes: upgrade all validators together.

- A batch item may carry `memo` or `memo_enc`, with the same limits as a transfer. An
  item with an invalid memo fails.
- A paid batch item is recorded as a transfer under `<hash>:<index>`, its event
  carries that reference as `transfer`, and `refund_of` accepts it. Batches from
  before the upgrade are not recorded this way.
- An account can have one shielded transaction pending, which must use its next nonce,
  and a node keeps at most 64 of them in all. Send the next one after the last is
  confirmed.
- `GET /v1/transfers/{hash}` accepts `hash:index` and returns the memo. If there is no
  such transfer, the error carries `chain` and `block_time`. The connector needs them to
  give up an expired payment, so connect it to a node that is at least as new.
- Checking a shielded output takes a Go node about two thirds of the processor time it
  took, now spread over several cores, and a Python node with the Rust core about a
  quarter. A signer whose shielded transactions are refused again and again waits longer each time.
- `connector run` and `connector settle` share a journal by default. A connector that
  already has `<inbox>/limits.payments` keeps using it. If you used both commands before,
  `run` stops until you name one with `--journal` or join them as `docs/connectors.md`
  describes.
- A bank payment that the node refuses stays open until it expires, about 10 minutes,
  before its file moves to `failed/`. Files behind it wait. A payment that gets no
  answer is signed again twice before its file moves there. Files stay in the inbox
  while the node cannot be reached; `0.3.0` moved them to `failed/`.
- The connector signs payments that expire after 10 minutes instead of an hour, and
  gives one up only when the ledger has no record of it. After an answer such as
  `BAD_NONCE` it keeps the payment open and looks it up, because a proxy may have sent
  the request twice. Earlier versions could pay such a message again if you resubmitted
  it. Go and Python now accept
  exactly the same bank files in our comparison tests: both refuse processing
  instructions, undeclared prefixes, names that are not ASCII, and a transaction count
  written as `01` or `+1`, and both read the first of several remittance lines.
- `arned version` and `arne version` name the source commit in every build, followed by
  `-dirty` if it had changes that were not committed.

## Changes in 0.3.0

`0.3.0` differs from `0.2.0` in rules that every node on a network must share:

- `memo_enc` accepts version 2 (hybrid) envelopes as well as version 1.
- A shielded output envelope may be up to 3,072 bytes instead of 512.
- Channel groups accept members with 1,216-byte memo keys.
- Governance or the genesis can enable the `hybrid-ed25519-mldsa65-v1` account
  suite. It is off by default, and Ed25519 accounts keep working either way.
- A transaction carries exactly one signature.
- The Python node refuses curve points outside the prime-order group, scalars that
  are not 32 bytes, uppercase addresses, and loosely typed asset fields. The Go
  node already did.
- Each shielded output adds 100 base fees (0.001 ARCE at the default fee), so
  `max_fee` must be higher than before for `shield`, `shielded_transfer`, and
  `unshield` with change.
- A shielded note is spent once, whatever nullifier is presented, and shielding
  takes the funds before it checks proofs.
- A proposal title is at most 256 bytes and its actions 16 KiB. The 100 most
  recent finished proposals are kept; older ones are pruned, except executed code
  upgrades.
- A delegator who already voted is left out of the delegate's ballot. Before, it
  blocked the delegate's vote.
- A failed proposal stores its error code in `execution_error`, not the message.
- Upgrade plan fields must be text and are no longer trimmed. A policy document
  set by governance must be plain ASCII JSON without escapes, repeated keys, or
  stray nulls.
- The minimum proposal deposit doubles for every 25 unfinished proposals, and
  governance, unbonding, and transaction-validity periods are at most ten years.
- A block holds at most 16 shielded outputs and 128 shielded inputs. A proposal that repeats an executed
  transaction, or uses an account's nonce twice, is rejected.
- State proofs of absence carry `leaf_path` and `leaf_value`. A verifier must
  check them, so older SDKs should not be used to verify absence.

These changes affect operators and clients, not the chain state:

- `POST /v1/transactions/simulate` needs the `write` scope when credentials are
  configured. `POST /v1/blocks/produce` answers `409 CONSENSUS` on a validator.
- A `/rpc` batch holds at most 50 calls, and each call after the first costs a
  rate-limit token.
- `arned start --app-cmd` refuses flags the Python API does not support, such as
  TLS and rate limits. It used to ignore them, `--api-key` included.
- Consortium networks start and enforce `--p2p-allowlist`. Every member's node ID
  must be listed.
- A validator checks at most two shielded transactions from peers at a
  time and refuses more with a "busy" message. After a refusal an account waits a
  minute. Send the transaction again.
- Connector reservation IDs are random. A bank-message file with a second document,
  or with text outside the document, is refused.
- `arned signer` refuses to sign raw bytes and locks its state file.
- The connector journals payments in `<state>.payments`. Settling a message again
  returns the first payment. Empty the inbox before upgrading, because payments
  made by an older connector are not in the journal.
- ISO 20022 messages with another namespace, repeated payment elements, elements
  nested in a value, unexpected attributes, spaces around a value, a DTD, or an
  encoding other than UTF-8 are refused.
- A genesis with unknown, wrongly cased, repeated, null, or missing fields is
  refused. Check yours with `arned genesis review`.
- The Compose stack publishes its APIs on `127.0.0.1` only.

**Upgrade Python nodes that hold shielded funds now.** Python nodes up to `0.2.0`
can accept a second spend of a shielded note. After upgrading, compare state
roots with a Go node.

A `0.2.0` node and a `0.3.0` node can therefore disagree on the chain state.
Upgrade every validator together, before anyone shares a new memo or incoming
key. Existing memos, notes, groups, and 32-byte keys keep working, and there is
no storage migration.

## Release matrix

Generated from `spec/compatibility.json`. "Interoperates with" lists earlier
releases that a validator of this release has run with on one network, each
pair tested by `scripts/compat_pair.sh`. An empty cell means only same-release
networks are supported.

<!-- matrix:begin -->
| Release | Protocol | Transaction | Storage schema | REST | gRPC | Interoperates with |
| --- | --- | --- | --- | --- | --- | --- |
| `0.4.4` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | `0.4.0`, `0.4.1`, `0.4.2`, `0.4.3` |
| `0.4.3` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | `0.4.0`, `0.4.1`, `0.4.2` |
| `0.4.2` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | `0.4.0`, `0.4.1` |
| `0.4.1` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | `0.4.0` |
| `0.4.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.3.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.2.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.2` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.1` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |

- **0.4.4**: Two fixes, with no change to consensus rules, storage, or formats, so validators can upgrade one at a time from 0.4.0 or later. Nodes without credentials, the CometBFT RPC, and the connector's metrics port no longer accept container and cluster names on their own (names without dots, and names ending in `.local`, `.internal`, or `.svc`), because anyone on the same network can answer to those. A validator that is stopping no longer crashes when CometBFT closes a store that a peer's routine still reads. Before upgrading: if other containers, a cluster, or Prometheus reach one of these by such a name, list it, as in `--allow-origin https://node`; `connector run` has this option now too. The Helm chart lists only `<release>-arne.<namespace>.svc`, and the chart's connector now calls the node by this name. Use it instead of a shorter Service name, and with node TLS make sure the certificate covers it before you upgrade. IP addresses, `localhost`, and `*.localhost` still work.
- **0.4.3**: Completes the host name check of 0.4.2, with no change to consensus rules, storage, or formats, so validators can upgrade one at a time from 0.4.0 or later. Every API without credentials, the CometBFT RPC, and the connector's metrics port now refuse host names they do not know, and the RPC refuses browser requests, WebSockets included, from other websites. Before upgrading: if you serve such an API or the RPC under a public name, start the node with `--allow-origin https://<that name>`. This includes an RPC that light clients, state sync, or monitoring use by a public name. Over loopback only IP addresses, `localhost`, `*.localhost`, and the hosts in `--allow-origin` are accepted, so `host.docker.internal` has to be listed there. Scrape connector metrics by IP address or a local name.
- **0.4.2**: A security fix for nodes without credentials, with no change to consensus rules, storage, or formats, so validators can upgrade one at a time from 0.4.0 or 0.4.1. A website could point its own name at such a node on a visitor's computer and use it. A devnet, or a node reached over loopback, now refuses host names it does not know with 403 HOST_REJECTED. If a proxy serves such a node under a public name, start it with `--allow-origin https://<that name>`; the Helm chart does this for its ingress host, unless that is a wildcard. Python validators started with `--app-cmd` accept `--allow-origin` as well.
- **0.4.1**: Bug fixes and examples, with no change to consensus rules, storage, or formats, so validators can upgrade one at a time from 0.4.0. Publishing a channel message with the Go or Python SDK now works against Go nodes; before, it always failed. Programs whose first wallet operations run at the same moment no longer risk having a valid recovery phrase refused, or in Go a crash. New: `go run ./examples/usecases` plays every documented use case on a local node.
- **0.4.0**: Breaking consensus rules: upgrade all validators together. Batch items can carry a memo and are recorded and refunded one by one, and an account can have one shielded transaction pending, with its next nonce. The full list is under "Changes in 0.4.0" above. It also closes ways in which the bank connector could pay a message twice, so upgrade connectors of 0.3.0 and earlier. No storage migration is needed. Before upgrading: take a backup and empty the connector inbox. Connect the connector to an upgraded node. If you used both `connector run` and `connector settle`, choose one payment journal or join the two as docs/connectors.md describes.
- **0.3.0**: Security release with breaking consensus rules: upgrade all validators together, and upgrade Python nodes that hold shielded funds first, because Python nodes up to 0.2.0 can accept a second spend of a shielded note. Afterwards compare state roots between nodes. The full list of changed rules is under "Changes in 0.3.0" above. No storage migration is needed, and existing accounts, memos, notes, and 32-byte keys keep working. New: hybrid post-quantum memo encryption, opt-in hybrid accounts (off until governance or the genesis enables them), a fee per shielded output, and a connector payment journal. Before upgrading: run `arned genesis review`, take a backup, empty the connector inbox, list every member's node ID in `--p2p-allowlist` on consortium networks, and give callers of the simulate endpoint a `write` key.
- **0.2.0**: Breaking consensus arithmetic: governance tallies, voter caps, upgrade adoption, staking, rewards, slashing, fee splits, genesis supply checks, and mint caps are exact for all 64-bit amounts; Go nodes that wrapped previously can disagree on proposals above 9.2e15 total power, so validators must upgrade together. No storage schema, transaction format, or protocol identifier changed. Pre-upgrade checks: run `arned genesis review`; list past decided proposals whose total power exceeded 9.2e15 and coordinate an export and restart if any outcome changes; give `/rpc` submitters a `write` key (and workspace `payment.write` where configured); configure an EVM bridge limit for every asset; finish keyed retries before upgrading (idempotency scopes now use the full credential identity); and take a backup. Also breaking: `/rpc` `arne_sendRawTransaction` now requires the same authorization and is audited; over-cap genesis files are refused; Python rejects unaccepted origins and keyless admin routes outside devnet; a Python node with a mismatched store halts and must be restored from backup; the EVM bridge refuses assets with no configured limit. Upgrade all validators together and confirm state roots match afterwards.
- **0.1.2**: First release with Python packages on PyPI, including platform wheels that bundle the Rust crypto core. Same protocol identifiers as 0.1.0 and 0.1.1.
- **0.1.1**: Published binaries, container images, Helm chart and the Go module, but the macOS wheel build failed (BSD realpath) so no Python package reached PyPI. Superseded by 0.1.2.
- **0.1.0**: Tagged but never published: the release workflow failed before packaging, so only the Go module reached the proxy. Superseded by 0.1.2. Pre-release consensus changes (fees on failed transactions, consensus key records at InitChain) kept protocol arne/1, so builds from before it do not share a network with it.
<!-- matrix:end -->

To check the matrix against the binaries, add a release, or test a pair:

```sh
make compat-matrix                                  # newest entry matches both nodes; docs current
python3 scripts/compat_matrix.py add-release 0.2.0  # after scripts/bump_version.sh
scripts/compat_pair.sh OLD_BINARY NEW_BINARY          # one validator from each binary
```

Only after the pair test passes, add the earlier version to the new entry's
`interoperates_with`. The release workflow requires the tag's entry, then runs
the pair test against every release it lists, using the binaries from those
releases.

Check any installation:

```sh
arned version --json
uv run arne version --json
```

Both print `version`, `commit`, `protocol`, `tx_version`, and
`schema_version`. `scripts/compat-smoke.sh` runs both and exits non-zero when
the protocol, transaction, or schema versions disagree; CI runs it on every
push.

## What each identifier covers

- **Protocol** (`protocol`) is the wire and consensus generation: transaction
  encoding, ABCI messages, peer handshakes, and the REST `/v1` surface. Peers
  with a different protocol version must not be connected.
- **Transaction envelope** (`tx_version`) is the `v` field of a signed
  transaction. A node accepts only its current version and rejects others with
  `INVALID_SCHEMA`. Wallets must be upgraded with the node.
- **Storage schema** (`schema_version`) is the on-disk layout of blocks and
  state. It is local to a node: an older binary refuses a newer store, and a
  newer binary runs `arned migrate` under a backup.
- **gRPC API** (`arne.v1`) is generated from the REST `v1` document and
  changes with it. Field numbers are never reused, so a client built against
  an older `arne.v1` keeps decoding newer replies; new fields are skipped.

## Upgrades

Upgrade order for a mixed deployment:

1. Back up every node (`arned backup`) and rehearse the rollback.
2. Upgrade validators together, or one at a time when the change is
   backwards-compatible at the protocol level. A protocol bump requires a
   coordinated halt; there is no automatic mixed-version consensus.
3. Run `arned migrate --data-dir <home>` after replacing a binary whose storage
   schema changed. Rollback restores the backup; schema changes are not
   reversible.
4. Upgrade clients after the nodes report the new identifiers.

`scripts/rehearse-rollback.sh` (and `make rehearse-rollback`) exercises the
stop, restore, and restart path in CI.

## Python parity app

The Python node tracks the same identifiers, and the differential test suite
checks it against Go: canonical CBOR, transaction hashes, state roots,
receipts, and fees must agree. It joins consensus through `arned start
--app-cmd`, which hosts CometBFT while the Python ledger executes every block,
so a Python validator and a Go validator of the same release share a network
(`make test-mixed`). A protocol bump that changes peer handshakes is handled by
`arned` for both. Deployment-only features differ. The Go node's `--valkey-url`
shared idempotency cache has no Python equivalent, and the Python app keeps
idempotency in process memory. The Python node does not serve the
shielded-pool, validator, staking, or log-level routes.

The shielded pool is mirrored in `python/arne/shielded.py`. Both sides replay
`spec/vectors/shielded.json`, including byte-identical range proofs and spend
proofs generated from the same randomness stream, note commitments, binding
differences, nullifiers, sealed envelopes, balance cases, and pool spend cases.
Circuit commitments are mirrored too: the descriptor, digest, genesis set,
install, lookup, and at-height rule are the same, and both pools refuse a proof
whose circuit version is not committed. Shielded policy predicates are mirrored
as well: both sides store the governance document byte-for-byte, verify
`attestation:` requirements over the same CBOR message, and return the same
`POLICY_DENIED`, `POLICY_HOLD`, `COMPLIANCE_REQUIRED`, and `INVALID_ATTESTATION`
codes. Both ledgers also emit the same minimized `shielded_transfer` event
(`asset`, `inputs`, `outputs`) with no amount, and their test suites assert it.

Python requires 3.14. Release wheels and sdists are built with
`SOURCE_DATE_EPOCH=0`, and a release tag must equal the `pyproject.toml`
version. The release workflow refuses to publish when the Go and Python
protocol, transaction, or schema identifiers disagree.
