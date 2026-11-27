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

## AI-assisted contributions

Using AI tools is fine. This project is made with AI assistance too. Two rules
apply:

1. **Say so.** If AI tools wrote or substantially shaped any part of your PR,
   state it in the PR description: which tool, and which parts.
2. **Understand your PR.** You must be able to explain every change in it, how
   it works, and why it's needed, without going back to the AI. Reviewers will
   ask. A PR whose author can't explain it will be closed, however good it
   looks.

This matters more here than in most projects: a subtle mistake in consensus,
ledger, or cryptography code can split a network or lose funds. Changes to
those areas get the closest review, whoever or whatever wrote them.

Low-effort, unreviewed AI output (bulk refactors, speculative features,
generated docs nobody read) wastes maintainer time and will be closed.

## Pull requests

- Keep PRs focused: one change per PR.
- Make sure `make lint` and `make test` pass, plus `make conformance` for
  protocol or ledger changes.
- Add or update tests for behaviour changes, and docs for user-facing changes.
- Fill in the PR template, including the AI disclosure.

## Commits

Use conventional-style subjects: `feat:`, `fix:`, `docs:`, `test:`, `chore:`.
Keep the subject focused on what changed and why.

## License

Contributions are licensed under Apache-2.0. By opening a pull request you
confirm you have the right to submit the work under that license.
