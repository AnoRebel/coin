# AnoRebelCoin (ARCE) / AnoRebelNetwork (ARNE)
<!-- You read the source. ARCE: Ano Rebel Coin - Eve. ARNE: Ano Rebel Network - Eve. -->

[![CI](https://github.com/AnoRebel/coin/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AnoRebel/coin/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/AnoRebel/coin?include_prereleases&sort=semver)](https://github.com/AnoRebel/coin/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/anorebel/coin.svg)](https://pkg.go.dev/github.com/anorebel/coin)
[![PyPI](https://img.shields.io/pypi/v/arne?label=PyPI)](https://pypi.org/project/arne/)
[![Python](https://img.shields.io/badge/python-3.14-3776ab)](https://pypi.org/project/arne/)
[![Images](https://img.shields.io/badge/ghcr.io-anorebel%2Fcoin-2496ed?logo=docker&logoColor=white)](https://github.com/AnoRebel/coin/pkgs/container/coin)
[![Helm](https://img.shields.io/badge/helm-charts%2Farne-0f1689?logo=helm)](https://github.com/AnoRebel/coin/pkgs/container/charts%2Farne)
[![Docs](https://img.shields.io/badge/docs-coin.anorebel.net-10b981)](https://coin.anorebel.net)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

A production-oriented, currency-agnostic settlement and team-communication
network. ARCE is the native fee and staking asset; ARNE is the network and
protocol. Any team, business, or consortium can register and move its own
assets on the same chain.

Status: **pre-release reference implementation**. The ledger, protocol, REST,
gRPC, and JSON-RPC APIs, the Go node, the Python parity node, CometBFT
consensus, and the shielded pool are implemented and tested, including
multi-validator networks of Go and Python validators run locally. There has
been no public testnet and no external audit; do not put real value on it.

## What works today

| Area | Status |
| --- | --- |
| Canonical CBOR, hashing, domain separation | Implemented (Go + Python) |
| Bech32m network-scoped addresses | Implemented (Go + Python) |
| BIP-39 / SLIP-0010 Ed25519 HD keys | Implemented (Go + Python) |
| Sparse Merkle state tree + proofs | Implemented (Go + Python) |
| Multi-asset ledger, transfers, batches | Implemented (Go + Python) |
| Fees, split, foreign-asset fee conversion; failed transactions pay their fee | Implemented (Go + Python) |
| Escrow, allowances, mint/burn, supply caps | Implemented (Go + Python) |
| Encrypted memos (opt-in) | Implemented (Go + Python) |
| `arce:`/`arne:` payment URIs, payable-once intents, refunds, subscriptions | Implemented (Go + Python) |
| Pre-signing preview + lookalike/unknown-asset warnings | Implemented (Go + Python) |
| Signed webhooks with retries + replay protection | Implemented (Go + Python) |
| Blocks, deterministic ordering, receipts, per-account history | Implemented (Go + Python) |
| REST `/v1`, gRPC, JSON-RPC 2.0, SSE, API keys, OIDC, idempotency | Implemented (Go + Python; the Python node lacks the shielded, validator, staking, and log-level routes) |
| CometBFT BFT consensus | Implemented; Go and Python validators run as separate processes on one local network (`make test-mixed`) |
| Validator key separation and consensus key rotation | Implemented (`arned signer`); no HSM/KMS signer |
| On-chain governance (proposals, voting, timelock, parameter and circuit changes), bonding and delegation | Implemented (Go + Python) |
| Shielded transfers and threshold disclosure proofs | Implemented (Go + Python); not audited |
| Team channels with MLS-style server-side groups | Implemented (Go + Python); not RFC 9420, not end-to-end in the browser |
| ISO 20022 settlement connector | Implemented as a service (`arned connector run`) |
| ILP / Open Payments, EVM bridge guard, reconciliation, compliance providers | Libraries with tests; not connected to live networks |
| WASM contracts and declarative templates | Libraries with Go/Python parity; no on-chain contract transactions yet |
| Explorer, wallet, team workspace pages; Go and Python SDKs | Implemented |
| Docker images, Compose, Helm, OpenTofu skeleton | Implemented; Helm runs a single node per release |

The Go node in `cmd/arned` is canonical. The Python node in `python/arne` must
produce byte-identical state roots, transaction roots, and block hashes; that is
enforced by `tests/`.

## Install

The current release is **0.4.4**, a preview: everything below works on a
devnet, and nothing is ready to hold real value
([launch checklist](docs/launch-checklist.md)).

Go node and CLI (`arned`). Pick one:

```sh
go install github.com/anorebel/coin/cmd/arned@v0.4.4           # needs Go 1.27+ and a C compiler
docker pull ghcr.io/anorebel/coin:0.4.4                          # linux/amd64, linux/arm64
# or download arne-v0.4.4-<os>-<arch>.tar.gz from the releases page
```

Python node and CLI (`arne`), Python 3.14+:

```sh
uv tool install arne==0.4.4      # or: pipx install arne==0.4.4
docker pull ghcr.io/anorebel/coin-python:0.4.4
```

Kubernetes:

```sh
helm install arne oci://ghcr.io/anorebel/charts/arne --version 0.4.4
```

Binaries for Linux and macOS (amd64, arm64) and the Python wheels are on the
[releases page](https://github.com/AnoRebel/coin/releases). The PyPI wheels for
Linux and macOS include the Rust crypto core. The Go SDK and package docs are
on [pkg.go.dev](https://pkg.go.dev/github.com/anorebel/coin/sdk/go/arne). The
Python node alone is published on the generated
[`python` branch](https://github.com/AnoRebel/coin/tree/python).

Nothing is signed with a stored key. Binaries, wheels, and images carry keyless
Sigstore signatures and GitHub build attestations tied to the release workflow,
and PyPI files carry trusted-publishing attestations. The
[operator guide](docs/operator-guide.md#release-artifacts-and-verification)
shows how to verify them.

## Quickstart

Start a single-node devnet with the Go node:

```sh
arned devnet --ephemeral
# or: docker run --rm -p 127.0.0.1:8080:8080 ghcr.io/anorebel/coin:0.4.4
```

In another shell, make a wallet, fund it, and pay:

```sh
arned wallet new --network arne:devnet --json
arned faucet --address arce-devnet1...      # prints a tx hash
arned balance --address arce-devnet1... --asset arce:devnet
arned pay --mnemonic "..." --to arce-devnet1... \
  --asset arce:devnet --amount 12.5 --memo "invoice 42"
arned status --json
```

The Python node takes the same commands as `arne`, on the same port:

```sh
arne devnet --ephemeral
arne faucet --address arce-devnet1... --wait
# in Docker its image listens on 8081:
# docker run --rm -p 127.0.0.1:8081:8081 ghcr.io/anorebel/coin-python:0.4.4, then ARNE_API=http://127.0.0.1:8081
```

To see a whole business process, run the seven simulations, from a payroll to a
cooperative's vote, each on its own real local node. From a checkout, after
`make install`:

```sh
go run ./examples/usecases    # then open http://127.0.0.1:8090
```

The [use-case guide](docs/use-cases.md) explains them and other scenarios.

`devnet` produces blocks in-process. To run the same ledger under CometBFT
consensus, with Go and Python validators side by side, use `arned start`; see
the [operator guide](docs/operator-guide.md). The API listens on
`http://127.0.0.1:8080`, with the OpenAPI schema at `/openapi.json` and
interactive docs at `/docs` on the Python node. The
[user guide](docs/user-guide.md) walks through everything else.

## Architecture

```
                REST /v1 · gRPC · JSON-RPC · SSE · CLI
                                 |
                    +------------+------------+
                    |                         |
              cmd/arned (Go)           python/arne (parity)
                    |                         |
              internal/api              arne/api.py
                    |                         |
              internal/node             arne/node.py
                    |                         |
              internal/ledger  <-- vectors -->  arne/ledger.py
                    |                         |
        internal/protocol + internal/smt   arne/{types,smt,cbor}.py
                    |                         |
              internal/storage          FileStore / MemoryStore
                  (Pebble)
```

Every consensus-critical byte is defined once and checked by both languages
against `spec/vectors/`:

- deterministic CBOR (canonical map ordering, no floats/tags)
- Ed25519 signatures over a canonical transaction body with network/chain binding
- SHA-256 hashed sparse Merkle tree with namespaced string keys
- account-based multi-asset state, plus a separate shielded note pool

## Layout

```
cmd/arned/        canonical Go node + CLI
cmd/genvectors/   vector generator (Go is the source of truth)
internal/         protocol, crypto, smt, ledger, storage, node, api, consensus
python/arne/      full Python parity node (CLI, API, ledger, node)
sdk/go/arne/      Go client SDK
crypto/core/      Rust crypto core (BLS, ML-DSA) shared by both nodes
spec/vectors/     cross-language conformance vectors
spec/cbor/        CDDL schemas for the wire formats
spec/openapi/     the OpenAPI document (REST source of truth)
spec/proto/       gRPC contract generated from the OpenAPI document
tests/            cross-language + HTTP + ledger tests
deploy/           Docker Compose, Helm chart, monitoring, OpenTofu skeleton
apps/docs/        the documentation site
docs/             user, developer, integration, operator, API, security docs
```

## Key concepts

- **Network IDs** are `arne:mainnet`, `arne:testnet`, `arne:devnet`, or
  `arne:consortium/<name>`. Chain IDs are derived from them.
- **Asset IDs** are `<symbol>:<network-short-name>`, e.g. `arce:devnet`,
  `usd:devnet`, `eur:acme` for `arne:consortium/acme`. Addresses are Bech32m
  with an `arce*` HRP so a mainnet address cannot be spent on devnet.
- **Fees** are paid in ARCE by default, or in any registered asset that has a
  `route/<asset>` rate and a funded `fee_swap` pool. The fee is split 50% burn,
  30% validators, 20% treasury.
- **Failed transactions pay their fee.** A transaction that passes admission
  but fails during execution has its state changes rolled back and still pays
  the fee, so spam is never free.
- **State proofs**: any namespaced key (`balance/<addr>/<asset>`,
  `account/<addr>/nonce`, `escrow/<id>`, ...) can be proven against the state
  root via `/v1/proofs/*`.

## Development

Working from a checkout, run `go run ./cmd/arned` and `uv run arne` in place
of the installed commands (`uv sync --extra dev` first).

```sh
make lint       # go vet + ruff
make test       # go test -race + pytest
make conformance
make generate   # regenerate vectors after an intentional protocol change
make dev        # air live reload
```

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), and
[docs/](docs/README.md).

## Documentation

The same guides are published at <https://coin.anorebel.net>; the site sources
live in `apps/docs` and read `docs/` directly.

- [User guide](docs/user-guide.md) — wallets, payments, escrow, assets
- [Developer guide](docs/developer-guide.md) — architecture, ledger, tests
- [Embedding guide](docs/embedding.md) — run or embed a node in a service
- [Integration guide](docs/integration-guide.md) — REST, gRPC, JSON-RPC, SSE, CBOR
- [API reference](docs/api-reference.md) — endpoints, methods, error codes
- [Operator guide](docs/operator-guide.md) — deployment, storage, hardening
- [Security, privacy, compliance](docs/security.md)
- [Tokenomics](docs/tokenomics.md)
- [Launch checklist](docs/launch-checklist.md) — what stands between this code and a network with real value

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Please read the section on AI-assisted
contributions before opening a pull request. Report vulnerabilities privately
as described in [SECURITY.md](SECURITY.md).

## How this project is built

AnoRebelCoin is made with AI assistance. It is not an AI-generated project: a
human maintainer owns the product direction, the architecture, and the
specifications, and writes and reviews the code. AI coding assistants help with
parts of the work, and those parts are done under heavy human supervision and
control: every AI-assisted change is reviewed, understood, and approved by the
maintainer before it lands, and anything that can't be explained is not
merged. Nothing here has had an external audit yet; see the
[launch checklist](docs/launch-checklist.md).

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
