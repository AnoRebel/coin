# Canonical CBOR

[`canonical.cddl`](canonical.cddl) defines the canonical maps used across Go and
Python: transaction envelopes, signatures, assets, accounts, fees, escrow,
allowances, governance proposals and votes, and channel messages.

## Encoding rules

- RFC 8949 deterministic encoding: shortest integer and length forms, definite
  lengths only.
- Map keys are sorted by encoded length, then bytewise. This is the length-first
  Core deterministic encoding, not plain lexicographic order.
- No floats, tags, indefinite lengths, duplicate keys, or non-text map keys.
- Text is valid UTF-8. Keys, signatures, and ciphertext are byte strings.
- Nesting is limited to 64 levels; oversized or malformed input is rejected.
- Envelope and signature maps are closed in `v: 1`. Unknown fields are
  `INVALID_SCHEMA`; the transaction payload map stays open because each
  transaction type owns it.

## What is encoded today

Transactions, assets, escrow, subscriptions, intents, and transfer index
entries are encoded with these rules and stored or transmitted as bytes.
Account, fee, allowance, proposal, vote, and message maps are also used by the
API and libraries; their CBOR forms are reserved but some transports use JSON
today (for example channel messages over REST). A future transport must encode
the same field names and value types.

## Verification

`spec/vectors/cbor.json` holds byte-level fixtures, and `spec/vectors/core.json`,
`keys.json`, `bls.json`, and `hybrid.json` cover hashing, key derivation,
signatures, and domain separation. `tests/vectors_go_test.go` and
`tests/test_vectors.py` decode and re-encode every fixture and fail on any byte
difference. `tests/differential_test.go` adds randomized envelopes and a shared
state-transition replay against the Python implementation.
