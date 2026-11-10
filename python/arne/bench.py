"""Python node performance floors.

Measures block application, API request handling, and block import (sync) on
this machine and fails when any result is below its floor. Run it on the same
class of hardware you deploy on; the floors are deliberately conservative.
"""

from __future__ import annotations

import argparse
import time

from . import cbor, ledger, types
from .api import ApiConfig, create_app
from .keys import keypair_from_private
from .node import Config, MemoryStore, Node

NETWORK = "arne:devnet"
FLOORS = {"block": 200.0, "api": 50.0, "sync": 200.0}
ARCE = 100_000_000
SIGNERS = 10


def _key(index: int):
    return keypair_from_private(bytes([index + 1]) * 32, NETWORK)


def _genesis(recipient) -> ledger.Genesis:
    native = types.native_asset(NETWORK)
    allocations = [
        ledger.Allocation(_key(index).address, native, 1_000 * ARCE)
        for index in range(SIGNERS)
    ]
    allocations.append(ledger.Allocation(recipient.address, native, 10_000 * ARCE))
    return ledger.Genesis(
        network=NETWORK, chain=types.chain_id(NETWORK), time=1_700_000_000,
        params=ledger.default_params(), allocations=allocations,
    )


def _node(max_txs: int) -> Node:
    config = Config(
        network=NETWORK, chain=types.chain_id(NETWORK),
        params=ledger.default_params(), proposer=_key(0).address,
        max_block_txs=max_txs, devnet=True,
    )
    return Node.open(config, _genesis(_key(SIGNERS)), MemoryStore())


def _signed(count: int) -> list[types.Tx]:
    native = types.native_asset(NETWORK)
    now = int(time.time())
    recipient = _key(SIGNERS).address
    per_signer = (count + SIGNERS - 1) // SIGNERS
    if per_signer > 64:
        raise SystemExit("bench: keep at most 64 transactions per signer")
    txs = []
    for index in range(SIGNERS):
        signer = _key(index)
        for nonce in range(per_signer):
            if len(txs) == count:
                break
            tx = types.Tx(
                version=types.CURRENT_TX_VERSION, network=NETWORK,
                chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
                signer=signer.address, nonce=nonce, created_at=now,
                expires_at=now + 3600, fee_asset=native, max_fee=10_000,
                payload={"asset": native, "to": recipient, "amount": 1},
            )
            tx.sign(signer)
            txs.append(tx)
    return txs


def block_throughput(txs: list[types.Tx]) -> float:
    node = _node(len(txs))
    for tx in txs:
        node.submit_tx(cbor.encode(tx.to_cbor()))
    start = time.perf_counter()
    node.produce_block(int(time.time()))
    return len(txs) / (time.perf_counter() - start)


def api_throughput(requests: int) -> float:
    from fastapi.testclient import TestClient

    app = create_app(_node(1), ApiConfig(devnet=True))
    client = TestClient(app)
    start = time.perf_counter()
    for _ in range(requests):
        if client.get("/v1/status").status_code != 200:
            raise SystemExit("bench: /v1/status failed")
    return requests / (time.perf_counter() - start)


def sync_throughput(txs: list[types.Tx]) -> float:
    state = ledger.new_genesis(_genesis(_key(SIGNERS)))
    start = time.perf_counter()
    ledger.apply_block(state, txs, int(time.time()), 1, _key(0).address)
    return len(txs) / (time.perf_counter() - start)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="arne.bench")
    parser.add_argument("--txs", type=int, default=200, help="transactions per block benchmark")
    parser.add_argument("--requests", type=int, default=200, help="API requests")
    args = parser.parse_args(argv)
    if args.txs <= 0 or args.requests <= 0:
        raise SystemExit("bench: counts must be positive")

    if args.txs > 64 * SIGNERS:
        raise SystemExit(f"bench: --txs above {64 * SIGNERS} needs more signers")
    txs = _signed(args.txs)
    results = {
        "block": block_throughput(txs),
        "api": api_throughput(args.requests),
        "sync": sync_throughput(txs),
    }
    failed = False
    for name in ("block", "api", "sync"):
        floor = FLOORS[name]
        unit = "req/s" if name == "api" else "tx/s"
        status = "ok" if results[name] >= floor else "BELOW FLOOR"
        print(f"{name:5s} {results[name]:9.1f} {unit}  floor {floor:.0f}  {status}")
        failed = failed or results[name] < floor
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
