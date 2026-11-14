"""Shared vectors for the shielded pool: commitments, range proofs, nullifiers,
viewing keys, and the pool tree. The Go side writes spec/vectors/shielded.json.
"""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

import pytest

from arne import shielded

ROOT = Path(__file__).resolve().parents[1]
VECTORS = ROOT / "spec" / "vectors" / "shielded.json"


class Stream:
    """SHA-256(prefix || counter), matching cmd/genvectors."""

    def __init__(self, prefix: str) -> None:
        self.prefix = prefix.encode()
        self.counter = 0
        self.buf = b""

    def read(self, n: int) -> bytes:
        while len(self.buf) < n:
            block = hashlib.sha256(self.prefix + self.counter.to_bytes(8, "big")).digest()
            self.buf += block
            self.counter += 1
        out, self.buf = self.buf[:n], self.buf[n:]
        return out


@pytest.fixture(scope="module")
def data():
    return json.loads(VECTORS.read_text(encoding="utf-8"))


def test_generators_and_tags(data):
    h, asset = shielded.generators()
    assert h.hex() == data["generators"]["h"]
    assert asset.hex() == data["generators"]["asset"]
    for case in data["asset_tags"]:
        assert shielded.asset_tag(case["asset"]).hex() == case["tag"]


def test_note_commitments(data):
    owner = bytes.fromhex(data["notes"][0]["owner"])
    for case in data["notes"]:
        note = shielded.Note(
            case["asset"], case["amount"], owner, bytes.fromhex(case["rcm"])
        )
        assert note.commitment().hex() == case["commitment"]


def test_range_proofs_regenerate_and_verify(data):
    for case in data["values"]:
        commitment, proof = shielded.commit_value(case["amount"], Stream(case["rng"]))
        assert commitment.hex() == case["commitment"]
        assert proof.hex() == case["proof"]
        shielded.verify_value(commitment, proof)
        tampered = bytearray(commitment)
        tampered[0] ^= 1
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_value(bytes(tampered), proof)
        broken = bytearray(proof)
        broken[len(broken) // 2] ^= 1
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_value(commitment, bytes(broken))


def test_nullifiers(data):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    for case in data["nullifiers"]:
        assert spend.nullifier(bytes.fromhex(case["commitment"])).hex() == case["nullifier"]


def test_view_keys_and_sealing(data):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    auditor = shielded.AuditorKey(bytes.fromhex(data["auditor_seed"]))
    assert spend.incoming_key().public().hex() == data["recipient"]
    assert auditor.public().hex() == data["auditor"]

    envelope = bytes.fromhex(data["sealed"]["envelope"])
    note = spend.incoming_key().open(envelope)
    expected = data["notes"][1]
    assert note.asset == expected["asset"]
    assert note.amount == expected["amount"]
    assert note.rcm.hex() == expected["rcm"]

    asset, amount = auditor.open(envelope)
    assert asset == expected["asset"]
    assert amount == expected["amount"]

    view = spend.full_view_key()
    cm = bytes.fromhex(expected["commitment"])
    assert view.nullifier(cm) == spend.nullifier(cm)

    stranger = shielded.SpendKey(bytes([9] * 32))
    with pytest.raises(shielded.ShieldedError):
        stranger.incoming_key().open(envelope)
    other_auditor = shielded.AuditorKey(bytes([10] * 32))
    with pytest.raises(shielded.ShieldedError):
        other_auditor.open(envelope)


def test_pool_root_and_spends(data):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    owner = spend.owner()
    pool = shielded.Pool()
    commitments = []
    for case in data["pool"]["insert"]:
        note = shielded.Note(
            case["asset"], case["amount"], owner, bytes.fromhex(case["rcm"])
        )
        commitments.append(pool.insert(note))
    assert pool.root().hex() == data["pool"]["root"]

    cases = data["pool"]["spends"]
    first = cases[0]
    assert first["case"] == "first"
    nf = spend.nullifier(commitments[0])
    pool.spend(commitments[0], nf, spend.sign_spend(nf, commitments[0]))
    assert pool.spent(nf)

    with pytest.raises(shielded.DoubleUse):
        pool.spend(commitments[0], nf, spend.sign_spend(nf, commitments[0]))

    assert cases[2]["error"] == "FORGED"
    other = shielded.SpendKey(bytes([11] * 32))
    nf2 = spend.nullifier(commitments[1])
    with pytest.raises(shielded.Forged):
        pool.spend(commitments[1], nf2, other.sign_spend(nf2, commitments[1]))
    with pytest.raises(shielded.UnknownNote):
        pool.spend(bytes([12] * 32), nf2, spend.sign_spend(nf2, bytes([12] * 32)))
