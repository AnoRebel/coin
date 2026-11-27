# AnoRebelNetwork Python node

This branch is the Python node of AnoRebelNetwork (ARNE): the parity
implementation of the ledger, storage, REST and gRPC APIs, CLI, and connectors
that run beside the canonical Go node. Both nodes execute the same blocks to
the same state root and can share one network.

**This branch is generated. Do not edit it.** Every commit is produced from a
commit on `main` by `scripts/python_branch.py` and names it in a
`Source-Commit:` trailer. Change `main`; the branch follows. CI on this branch
fails if its tree differs from what `main` generates.

## What is here

| Path | What it is |
| --- | --- |
| `python/arne/` | The Python node: ledger, stores, REST and gRPC servers, CLI (`arne`) |
| `tests/` | The Python test suite |
| `crypto/core/` | The Rust cryptography core the node loads through cffi |
| `spec/` | Shared wire formats, OpenAPI, protobuf, and conformance vectors |
| `Dockerfile.python` | The container image |

## Install it

```sh
uv tool install arne    # from PyPI; Linux and macOS wheels include the crypto core
```

## Run it from this branch

```sh
uv sync
(cd crypto/core && cargo build --release)   # optional: enables BLS and ML-DSA
uv run arne devnet --listen 127.0.0.1:8081
```

To run it as a validator next to Go validators, use `arned start --app-cmd
"uv run python -m arne.abci"` from `main`; CometBFT has no Python
implementation, so `arned` hosts consensus while every block executes here.

## Releases

A release tags the same source commit twice: `vX.Y.Z` on `main` and
`python/vX.Y.Z` on the matching commit of this branch. The compatibility
matrix in `docs/compatibility.md` lists which protocol, transaction, and
storage schema versions each release speaks.

Documentation: <https://coin.anorebel.net>. License: Apache-2.0.
