"""Shared vectors for the shielded pool: algebraic commitments, range proofs,
binding, nullifiers with spend proofs, balance, viewing keys, and the pool.
The Go side writes spec/vectors/shielded.json.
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


def note_of(case) -> shielded.Note:
    return shielded.Note(
        case["asset"], case["amount"], bytes.fromhex(case["owner"]), bytes.fromhex(case["rcm"])
    )


def output_of(case) -> dict:
    return {
        "cm": bytes.fromhex(case["cm"]),
        "cv": bytes.fromhex(case["cv"]),
        "owner": bytes.fromhex(case["owner"]),
        "d": bytes.fromhex(case["d"]),
        "proof": bytes.fromhex(case["proof"]),
        "enc": bytes.fromhex(case["enc"]),
    }


def test_generators_and_notes(data):
    h, asset, owner = shielded.generators()
    assert h.hex() == data["generators"]["h"]
    assert asset.hex() == data["generators"]["asset"]
    assert owner.hex() == data["generators"]["owner"]
    for case in data["notes"]:
        assert note_of(case).commitment().hex() == case["commitment"]


def test_range_proofs_regenerate_and_verify(data):
    for case in data["values"]:
        commitment, proof, blinding = shielded.commit_value(
            case["amount"], Stream(case["rng"])
        )
        assert commitment.hex() == case["commitment"]
        assert proof.hex() == case["proof"]
        assert blinding.hex() == case["blinding"]
        shielded.verify_value(commitment, proof)
        tampered = bytearray(commitment)
        tampered[0] ^= 1
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_value(bytes(tampered), proof)
        broken = bytearray(proof)
        broken[len(broken) // 2] ^= 1
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_value(commitment, bytes(broken))


def test_bindings(data):
    notes = [note_of(case) for case in data["notes"]]
    for case in data["bindings"]:
        note = notes[case["index"]]
        cv, proof, blinding = note.value_commitment(Stream(case["rng"]))
        assert cv.hex() == case["cv"]
        assert proof.hex() == case["proof"]
        assert blinding.hex() == case["blinding"]
        assert note.blinding_difference(blinding).hex() == case["d"]
        shielded.verify_value(cv, proof)
        shielded.verify_binding(
            note.commitment(), cv, note.asset, note.owner, bytes.fromhex(case["d"])
        )
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_binding(
                note.commitment(), cv, "usdc:mainnet", note.owner, bytes.fromhex(case["d"])
            )
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_binding(
                note.commitment(), cv, note.asset, bytes([7] * 48), bytes.fromhex(case["d"])
            )
        broken = bytearray.fromhex(case["d"])
        broken[0] ^= 1
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_binding(
                note.commitment(), cv, note.asset, note.owner, bytes(broken)
            )


def test_nullifiers_and_spend_proofs(data):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    other = shielded.SpendKey(bytes.fromhex(data["other_seed"]))
    for case in data["nullifiers"]:
        assert spend.nullifier(bytes.fromhex(case["commitment"])).hex() == case["nullifier"]
    for case in data["spend_proofs"]:
        cm = bytes.fromhex(case["commitment"])
        nf = spend.nullifier(cm)
        proof = spend.sign_spend(cm, Stream(case["rng"]))
        assert proof.hex() == case["proof"]
        shielded.verify_nullifier_proof(spend.owner(), cm, nf, proof)
        with pytest.raises(shielded.Forged):
            shielded.verify_nullifier_proof(spend.owner(), cm, other.nullifier(cm), proof)
        forged = other.sign_spend(cm, Stream(case["rng"]))
        with pytest.raises(shielded.Forged):
            shielded.verify_nullifier_proof(spend.owner(), cm, nf, forged)


def test_balance(data):
    notes = [note_of(case) for case in data["notes"]]
    cvs = [bytes.fromhex(case["cv"]) for case in data["bindings"]]

    shield = data["balance"]["shield"]
    shielded.verify_balance(
        [],
        cvs,
        shield["public_in"],
        0,
        shielded.net_blinding([], notes[:2]),
    )
    with pytest.raises(shielded.ShieldedError):
        shielded.verify_balance(
            [], cvs, shield["public_in"] - 1, 0, shielded.net_blinding([], notes[:2])
        )

    unshield = data["balance"]["unshield"]
    shielded.verify_balance(
        [cvs[1]],
        [],
        0,
        unshield["public_out"],
        shielded.net_blinding([notes[1]], []),
    )
    with pytest.raises(shielded.ShieldedError):
        shielded.verify_balance(
            [cvs[1]], [], 0, unshield["public_out"] + 1, shielded.net_blinding([notes[1]], [])
        )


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


def test_pool_insert_and_spends(data):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    other = shielded.SpendKey(bytes.fromhex(data["other_seed"]))
    outputs = [output_of(case) for case in data["outputs"]]
    pool = shielded.Pool()
    for case in data["pool"]["inserts"]:
        pool.insert(case["asset"], outputs[case["index"]])

    commitments = [out["cm"] for out in outputs]
    assert pool.note(commitments[0]) is not None

    cases = data["pool"]["spends"]
    assert [case["case"] for case in cases] == ["first", "replay", "cross_asset", "forged"]

    nf0 = spend.nullifier(commitments[0])
    pool.spend(
        data["notes"][0]["asset"], commitments[0], nf0, spend.sign_spend(commitments[0], Stream("arne-shielded-spend-0"))
    )
    assert pool.spent(nf0)
    assert pool.spent_note(commitments[0])

    with pytest.raises(shielded.DoubleUse):
        pool.spend(
            data["notes"][0]["asset"], commitments[0], nf0,
            spend.sign_spend(commitments[0], Stream("arne-shielded-spend-0")),
        )

    nf1 = spend.nullifier(commitments[1])
    with pytest.raises(shielded.Forged):
        pool.spend("usdc:mainnet", commitments[1], nf1, spend.sign_spend(commitments[1]))
    with pytest.raises(shielded.Forged):
        pool.spend(
            data["notes"][1]["asset"], commitments[1], nf1,
            other.sign_spend(commitments[1], Stream("arne-shielded-spend-1")),
        )
    with pytest.raises(shielded.UnknownNote):
        pool.spend(
            data["notes"][1]["asset"], bytes([12] * 48), nf1,
            spend.sign_spend(bytes([12] * 48)),
        )
