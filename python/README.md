# arne: the AnoRebelNetwork Python node

[![PyPI](https://img.shields.io/pypi/v/arne?label=PyPI)](https://pypi.org/project/arne/)
[![Python](https://img.shields.io/pypi/pyversions/arne)](https://pypi.org/project/arne/)
[![License](https://img.shields.io/pypi/l/arne)](https://github.com/AnoRebel/coin/blob/main/LICENSE)
[![Docs](https://img.shields.io/badge/docs-coin.anorebel.net-2f6f4f)](https://coin.anorebel.net)

The Python full node of AnoRebelNetwork (ARNE), a currency-agnostic settlement
and team-communication network whose native asset is AnoRebelCoin (ARCE). It
implements the same ledger, storage, REST, gRPC, and JSON-RPC APIs as the Go
node in [AnoRebel/coin](https://github.com/AnoRebel/coin). Both execute
the same blocks to the same state root and can validate on one network.

**Pre-release.** There has been no public testnet and no external audit. Do
not put real value on it.

## Install

```sh
uv tool install arne      # or: pipx install arne
arne version --json
```

Wheels for Linux (x86_64, aarch64, glibc 2.28 or newer) and macOS (Intel and
Apple silicon) include the Rust cryptography core, so BLS and ML-DSA work out
of the box. On other platforms pip installs the pure-Python wheel, and those
primitives raise `CoreUnavailable` until you build the core yourself:

```sh
ARNE_BUILD_NATIVE=1 pip install --no-binary arne arne   # needs a Rust toolchain
```

or point `ARNE_CRYPTO_LIB` at a `libarne_crypto` you built from `crypto/core`.

## Run

```sh
arne devnet --listen 127.0.0.1:8081            # single-node development network
arne serve --help                              # every option
arne wallet new                                # offline key generation
arne pay --help                                # sign and submit a transfer
```

To validate on a CometBFT network, `arned` from the Go release hosts
consensus and every block executes in this package:

```sh
arned start --app-cmd "python -m arne.abci" ...
```

## Learn more

- [User and operator guides](https://coin.anorebel.net)
- [API reference](https://coin.anorebel.net/api-reference) for REST, gRPC, and JSON-RPC
- [Compatibility matrix](https://coin.anorebel.net/compatibility): which releases share a network
- [Source and issues](https://github.com/AnoRebel/coin). The `python` branch holds only this node.

Releases are signed. PyPI shows each file's provenance through trusted
publishing, and the GitHub release carries the same wheels with build
attestations (`gh attestation verify <wheel> --owner AnoRebel`).

This project is made with AI assistance, under a human maintainer who reviews,
understands, and approves every change. See
[How this project is built](https://github.com/AnoRebel/coin#how-this-project-is-built)
and the [contributing guide](https://github.com/AnoRebel/coin/blob/main/CONTRIBUTING.md#ai-assisted-contributions).

Licensed under Apache-2.0.
