# Compatibility

A node, SDK, or tool is compatible when its protocol, transaction, and storage
schema versions match the network it talks to. The release version is
informational; these three identifiers decide whether components interoperate.

| Component | Current |
| --- | --- |
| Release | `0.1.0` |
| Protocol | `arne/1` |
| Transaction envelope | `1` |
| Storage schema | `2` |
| REST API | `v1` |
| gRPC API | `arne.v1` (`spec/proto/arne/v1/node.proto`) |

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

The Python node tracks the same three identifiers and is checked against Go by
the differential test suite: canonical CBOR, transaction hashes, state roots,
receipts, and fees must agree. The Python app is not a consensus participant;
it does not ship CometBFT or P2P, so a protocol bump that changes peer
handshakes affects Go nodes only. Deployment-only features also differ: the Go
node's `--valkey-url` shared idempotency cache has no Python equivalent, so the
Python app keeps idempotency in process memory.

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
