"""Bidirectional MLS interop check used by the Go test suite.

The Go side creates a group, adds a member, and seals messages. This module
joins from the Go welcome, opens those messages, seals one of its own, removes
a member, and returns the artifacts. The Go test then opens the Python
ciphertext, applies the Python commit, and joins from the Python welcome.

Reads one JSON object on argv[1] and writes one JSON object to stdout.
"""

from __future__ import annotations

import json
import sys
from typing import Any

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from . import memo
from . import mls


def _member(spec: dict[str, str]) -> tuple[mls.Member, bytes, mls.Signer]:
    signing_seed = bytes.fromhex(spec["signing_seed"])
    memo_seed = bytes.fromhex(spec["memo_seed"])
    private = Ed25519PrivateKey.from_private_bytes(signing_seed)
    identity = private.public_key().public_bytes_raw()
    member = mls.Member(spec["id"], identity, memo.public_key(memo_seed))
    return member, memo_seed, mls.Signer(spec["id"], signing_seed)


def _commit(data: dict[str, Any]) -> mls.Commit:
    return mls.Commit(
        v=data["v"],
        group=data["group"],
        base_epoch=data["base_epoch"],
        epoch=data["epoch"],
        action=data["action"],
        members=[
            mls.Member(item["id"], bytes.fromhex(item["identity"]), bytes.fromhex(item["key"]))
            for item in data["members"]
        ],
        wrapped={key: bytes.fromhex(value) for key, value in data["wrapped"].items()},
        signer=data["signer"],
        identity=bytes.fromhex(data["identity"]),
        sig=bytes.fromhex(data["sig"]),
    )


def _commit_json(commit: mls.Commit) -> dict[str, Any]:
    return {
        "v": commit.v,
        "group": commit.group,
        "base_epoch": commit.base_epoch,
        "epoch": commit.epoch,
        "action": commit.action,
        "members": [
            {"id": m.id, "identity": m.identity.hex(), "key": m.key.hex()}
            for m in commit.members
        ],
        "wrapped": {key: value.hex() for key, value in commit.wrapped.items()},
        "signer": commit.signer,
        "identity": commit.identity.hex(),
        "sig": commit.sig.hex(),
    }


def _members_json(members: list[mls.Member]) -> list[dict[str, str]]:
    return [{"id": m.id, "identity": m.identity.hex(), "key": m.key.hex()} for m in members]


def run(scenario: dict[str, Any]) -> dict[str, Any]:
    built = {spec["id"]: _member(spec) for spec in scenario["members"]}
    members = [built[member_id][0] for member_id in scenario["welcome_members"]]

    welcome = mls.Welcome(
        scenario["group"],
        scenario["epoch"],
        members,
        bytes.fromhex(scenario["welcome"]),
    )
    joiner = scenario["join_as"]
    group = mls.join(welcome, joiner, built[joiner][1])

    plaintexts = [group.open(bytes.fromhex(ct)).hex() for ct in scenario["ciphertexts_before"]]

    applier = scenario["apply_as"]
    group.apply(_commit(scenario["commit"]), applier, built[applier][1])
    epoch = group.epoch
    member_ids = [m.id for m in group.members]

    plaintexts += [group.open(bytes.fromhex(ct)).hex() for ct in scenario["ciphertexts_after"]]

    ciphertext = group.seal(bytes.fromhex(scenario["seal"]))

    signer = scenario["signer"]
    removed = scenario["remove"]
    commit = group.commit(mls.REMOVE, mls.Member(removed, b"", b""), built[signer][2])
    group.apply(commit, applier, built[applier][1])

    welcome = group.welcome(scenario["welcome_to"])

    return {
        "plaintexts": plaintexts,
        "epoch": epoch,
        "members": member_ids,
        "ciphertext": ciphertext.hex(),
        "commit": _commit_json(commit),
        "welcome": {
            "group": welcome.group,
            "epoch": welcome.epoch,
            "members": _members_json(welcome.members),
            "sealed": welcome.sealed.hex(),
        },
    }


def main(argv: list[str] | None = None) -> int:
    args = sys.argv[1:] if argv is None else argv
    with open(args[0], encoding="utf-8") as handle:
        scenario = json.load(handle)
    json.dump(run(scenario), sys.stdout, separators=(",", ":"))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
