"""Validate encoded proofs, envelopes, and shielded payloads from the shared
vectors against spec/cbor/canonical.cddl, so the schema cannot drift from what
Go, Python, and the browser actually produce.

Run: uvx --python 3.13 --with pycddl==0.6.4 --with cbor2==6.3.0 python scripts/check_cddl.py
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

import cbor2
import pycddl

ROOT = Path(__file__).resolve().parent.parent
SCHEMA = (ROOT / "spec/cbor/canonical.cddl").read_text()
PAYLOAD_RULES = {
    "shield": "arne-shield-payload",
    "shielded_transfer": "arne-shielded-transfer-payload",
    "unshield": "arne-unshield-payload",
    "rotate_consensus_key": "arne-rotate-consensus-key-payload",
}


def check(rule: str, raw: bytes) -> None:
    pycddl.Schema(f"root = {rule}\n" + SCHEMA).validate_cbor(raw)


def load(name: str):
    return json.loads((ROOT / "spec/vectors" / name).read_text())


def encodings(shielded: dict, frozen: dict) -> list[tuple[str, str]]:
    cases = [("arne-range-proof-v3", v["proof"]) for v in shielded["values"]]
    cases += [("arne-threshold-proof-v1", t["proof"]) for t in shielded["thresholds"]]
    cases += [("arne-range-proof-v2", v["proof"]) for v in frozen["values"]]
    cases += [("arne-nullifier-proof", p["proof"]) for p in shielded["spend_proofs"]]
    cases.append(("arne-note-envelope", shielded["sealed"]["envelope"]))
    for output in shielded["outputs"]:
        cases += [("arne-note-envelope", output["enc"]), ("arne-range-proof-v3", output["proof"])]
    return cases


def payloads(node, found: dict[str, int]) -> None:
    if isinstance(node, list):
        for item in node:
            payloads(item, found)
        return
    if not isinstance(node, dict):
        return
    if isinstance(node.get("cbor"), str):
        try:
            tx = cbor2.loads(bytes.fromhex(node["cbor"]))
        except (ValueError, cbor2.CBORDecodeError):
            tx = None
        if isinstance(tx, dict) and tx.get("type") in PAYLOAD_RULES:
            check(PAYLOAD_RULES[tx["type"]], cbor2.dumps(tx["payload"], canonical=True))
            found[tx["type"]] = found.get(tx["type"], 0) + 1
    for value in node.values():
        payloads(value, found)


def main() -> None:
    shielded, frozen = load("shielded.json"), load("shielded_range_v2.json")
    cases = encodings(shielded, frozen)
    for rule, raw in cases:
        check(rule, bytes.fromhex(raw))
    # Each range-proof version must reject the other's encoding.
    for rule, raw in (
        ("arne-range-proof-v2", shielded["values"][0]["proof"]),
        ("arne-range-proof-v3", frozen["values"][0]["proof"]),
        ("arne-range-proof-v3", shielded["thresholds"][0]["proof"]),
        ("arne-threshold-proof-v1", shielded["values"][0]["proof"]),
    ):
        try:
            check(rule, bytes.fromhex(raw))
        except pycddl.ValidationError:
            continue
        sys.exit(f"{rule} accepted another proof format")

    found: dict[str, int] = {}
    payloads(load("ledger.json"), found)
    missing = sorted(set(PAYLOAD_RULES) - set(found))
    if missing:
        sys.exit(f"ledger vectors lack payloads: {missing}")
    print(f"cddl: {len(cases)} shielded encodings and {sum(found.values())} payloads match")


if __name__ == "__main__":
    main()
