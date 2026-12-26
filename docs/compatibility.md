# Compatibility

A node, SDK, or tool is compatible when its protocol, transaction, and storage
schema versions match the network it talks to. The release version is
informational; these three identifiers decide whether components interoperate.

| Component | Current |
| --- | --- |
| Release | `0.2.0` |
| Protocol | `arne/1` |
| Transaction envelope | `1` |
| Storage schema | `2` |
| REST API | `v1` |
| gRPC API | `arne.v1` (`spec/proto/arne/v1/node.proto`) |

## Release matrix

Generated from `spec/compatibility.json`. "Interoperates with" lists earlier
releases that a validator of this release has run with on one network, each
pair tested by `scripts/compat_pair.sh`. An empty cell means only same-release
networks are supported.

<!-- matrix:begin -->
| Release | Protocol | Transaction | Storage schema | REST | gRPC | Interoperates with |
| --- | --- | --- | --- | --- | --- | --- |
| `0.2.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.2` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.1` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |
| `0.1.0` | `arne/1` | `1` | `2` | `v1` | `arne.v1` | — |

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
