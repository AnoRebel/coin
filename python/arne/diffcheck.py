"""Differential CBOR checker used by the Go test suite.

Reads JSON lines with a hex-encoded frame and an optional kind, decodes the
frame with the Python implementation, and writes the re-encoded hex (plus the
transaction hash for transaction frames). The Go side compares those results
with its own encoder, so any divergence fails the build.
"""

from __future__ import annotations

import argparse
import json
import sys
from typing import Any

from . import cbor, ledger, types


def _check(record: dict[str, Any]) -> dict[str, Any]:
    if record.get("kind") == "state":
        return _check_state(record)
    data = bytes.fromhex(record["hex"])
    value = cbor.decode(data)
    if record.get("kind") == "tx":
        tx = types.Tx.from_cbor(value)
        return {"hex": cbor.encode(tx.to_cbor()).hex(), "hash": tx.hash()}
    return {"hex": cbor.encode(value).hex()}


def _check_state(record: dict[str, Any]) -> dict[str, Any]:
    state = ledger.State.from_snapshot(
        record["network"], record["chain"], ledger.default_params(),
        {key: bytes.fromhex(value) for key, value in record["snapshot"].items()},
    )
    roots: list[str] = []
    receipts: list[dict[str, Any]] = []
    for raw in record["txs"]:
        tx = types.Tx.from_cbor(cbor.decode(bytes.fromhex(raw)))
        receipt = state.apply_tx(tx, record["now"], record["height"])
        roots.append(state.root().hex())
        item: dict[str, Any] = {"success": receipt.success, "fee": receipt.fee}
        if not receipt.success:
            item["code"] = receipt.code
        receipts.append(item)
    return {"roots": roots, "receipts": receipts}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="arne.diffcheck")
    parser.add_argument("corpus", help="JSON-lines corpus written by the Go test")
    args = parser.parse_args(argv)
    with open(args.corpus, encoding="utf-8") as corpus:
        for line in corpus:
            record = json.loads(line)
            try:
                result = _check(record)
            except Exception as exc:  # noqa: BLE001 - the Go side wants a verdict
                result = {"reject": str(exc)}
            sys.stdout.write(json.dumps(result, separators=(",", ":")) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
