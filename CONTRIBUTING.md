# Contributing

Thanks for helping build ARCE/ARNE. Keep changes small, tested, and honest about
what is implemented.

## Setup

```sh
go version        # 1.27+
uv sync --extra dev
pre-commit install
```

## Before you push

```sh
make lint
make test
```

`make test` runs Go race tests and the Python suite. Protocol or ledger changes
must also pass the cross-language vectors:

```sh
make generate     # only when you intentionally change the protocol
make conformance
```

Never hand-edit `spec/vectors/*.json`; regenerate them with `make generate` and
explain the change in the commit. `make check-generated` fails when the vectors
or the embedded/spec OpenAPI copies are stale; CI runs it on every push.

## Rules

- The Go node is canonical. Python must reproduce the same state roots and
  receipts; a parity break is a release blocker.
- Consensus-critical formats (CBOR, addresses, state keys, block hashing) need a
  vector and a test in both implementations.
- Transactions must stay deterministic: no wall-clock, randomness, or map-order
  dependence in state transitions.
- Do not commit secrets, mnemonics, or devnet key material.
- Do not edit the `python` branch. It is generated from `main` (see
  `docs/developer-guide.md`, "The python branch"); change `main` instead.
- New user-visible behaviour needs a doc update in `docs/`.

## Commits

Use conventional-style subjects: `feat:`, `fix:`, `docs:`, `test:`, `chore:`.
Keep the subject focused on what changed and why.

## License

Contributions are licensed under Apache-2.0. By opening a pull request you
confirm you have the right to submit the work under that license.
