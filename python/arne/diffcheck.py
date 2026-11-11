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
from . import governance as gov


def _check(record: dict[str, Any]) -> dict[str, Any]:
    if record.get("kind") == "state":
        return _check_state(record)
    if record.get("kind") == "governance":
        return _check_governance(record)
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


def _check_governance(record: dict[str, Any]) -> dict[str, Any]:
    spec = record["governance"]
    state = gov.new(spec["network"], gov.Params(**spec["params"]))
    applied: dict[str, Any] = {}
    registry = gov.Registry()

    def set_action(action: gov.Action, _proposal_: gov.Proposal) -> Any:
        name = action.params.get("name", "")
        value = action.params.get("value", 0)
        applied[name] = value
        return lambda: applied.pop(name, None)

    def fail_action(_action: gov.Action, _proposal_: gov.Proposal) -> Any:
        raise RuntimeError("boom")

    registry.register("set", set_action)
    registry.register("fail", fail_action)
    errors: list[str] = []
    changed: list[list[str]] = []
    for op in spec["ops"]:
        kind = op["op"]
        try:
            if kind == "submit":
                gov.submit(
                    state,
                    _proposal_input(op["proposal"]),
                    op["total_power"],
                    op["now"],
                )
            elif kind == "advance":
                changed.append(gov.advance(state, op["now"]))
            elif kind == "vote":
                gov.vote(
                    state, op["id"], op["voter"], op["option"],
                    op["weight"], op["now"],
                )
            elif kind == "queue":
                gov.queue(state, op["id"], op["now"])
            elif kind == "execute":
                gov.execute(state, op["id"], op["now"], registry)
            elif kind == "cancel":
                gov.cancel(state, op["id"], op["actor"], op["now"])
            else:
                raise ValueError(f"unknown governance op {kind}")
            errors.append("")
        except gov.GovernanceError as exc:
            errors.append(exc.code)
        except Exception:  # noqa: BLE001 - handler failures are a verdict
            errors.append("failed")
    proposals = []
    for pid in sorted(state.proposals):
        proposal = state.proposals[pid]
        proposals.append(
            {
                "id": proposal.id,
                "status": proposal.status,
                "yes": proposal.yes,
                "no": proposal.no,
                "abstain": proposal.abstain,
                "timelock_end": proposal.timelock_end,
                "refunded": proposal.refunded,
                "execution_error": proposal.execution_error,
            }
        )
    return {
        "proposals": proposals,
        "errors": errors,
        "changed": changed,
        "applied": [f"{key}={value}" for key, value in sorted(applied.items())],
    }


def _proposal_input(data: dict[str, Any]) -> gov.Proposal:
    return gov.Proposal(
        kind=data["kind"],
        proposer=data["proposer"],
        nonce=data["nonce"],
        actions=[
            gov.Action(type=action["type"], params=dict(action.get("params") or {}))
            for action in data["actions"]
        ],
        deposit=data["deposit"],
        activation_height=data["activation_height"],
        title=data.get("title", ""),
    )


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
