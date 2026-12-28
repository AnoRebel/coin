"""Shared vectors for the shielded pool: algebraic commitments, range proofs,
binding, nullifiers with spend proofs, balance, viewing keys, and the pool.
The Go side writes spec/vectors/shielded.json.
"""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

import pytest
from arne import cbor, shielded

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
    assert spend.incoming_key().legacy_public().hex() == data["recipient"]
    assert auditor.legacy_public().hex() == data["auditor"]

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
    for circuit in shielded.genesis_circuits():
        pool.install_circuit(circuit)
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


def rewrite_version(proof: bytes, version: int) -> bytes:
    m = cbor.decode_map(proof)
    m["v"] = version
    return cbor.encode(m)


def test_circuit_commitment(data):
    assert data["version"] == shielded.VERSION
    pool = shielded.Pool()
    genesis = shielded.genesis_circuits()
    assert [c.version for c in genesis] == [shielded.VERSION, shielded.RANGE_VERSION]
    for circuit in genesis:
        assert circuit.digest == shielded.circuit_digest(circuit.version).hex()
    # The version 2 digest is pinned: changing it would orphan every chain.
    assert shielded.circuit_digest(shielded.VERSION).hex() == (
        "f38b81fe32284da3873a238242e45accf74cf0be50b92a0c3ba2662fd326292e"
    )
    for circuit in genesis:
        pool.install_circuit(circuit)
        # Installing the same descriptor twice is harmless.
        pool.install_circuit(circuit)
    assert pool.circuit(shielded.VERSION) == genesis[0]
    assert pool.circuit_at(0) == genesis[1]
    assert pool.circuit_at(-1) is None

    bad = shielded.Circuit(
        shielded.VERSION, shielded.circuit_digest(shielded.RANGE_VERSION + 1).hex(), 0
    )
    with pytest.raises(shielded.ShieldedError):
        pool.install_circuit(bad)
    assert pool.circuit(shielded.RANGE_VERSION + 1) is None


def test_circuit_at_height_and_deprecation():
    pool = shielded.Pool()
    v2 = shielded.Circuit(
        shielded.VERSION, shielded.circuit_digest(shielded.VERSION).hex(), 0, 100
    )
    pool.install_circuit(v2)
    v3 = shielded.Circuit(
        shielded.VERSION + 1, shielded.circuit_digest(shielded.VERSION + 1).hex(), 100
    )
    pool.install_circuit(v3)

    assert pool.circuit_at(99).version == shielded.VERSION
    assert pool.circuit_at(100).version == shielded.VERSION + 1
    # Deprecation does not delete the historical commitment.
    assert pool.circuit(shielded.VERSION) is not None
    assert [c.version for c in pool.circuits()] == [shielded.VERSION, shielded.VERSION + 1]


def test_proof_version_is_bound(data):
    case = data["values"][0]
    commitment, proof, _ = shielded.commit_value(case["amount"], Stream(case["rng"]))
    shielded.verify_value_at(commitment, proof, shielded.RANGE_VERSION)
    with pytest.raises(shielded.ShieldedError):
        shielded.verify_value_at(commitment, proof, shielded.VERSION)
    # Rewriting the claimed version is not enough: the shape and the
    # challenges bind it.
    rewritten = rewrite_version(proof, shielded.VERSION)
    with pytest.raises(shielded.ShieldedError):
        shielded.verify_value_at(commitment, rewritten, shielded.VERSION)

    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    cm = bytes.fromhex(data["nullifiers"][0]["commitment"])
    nf = spend.nullifier(cm)
    spend_proof = spend.sign_spend(cm, Stream("arne-shielded-version"))
    shielded.verify_nullifier_proof_at(spend.owner(), cm, nf, spend_proof, shielded.VERSION)
    with pytest.raises(shielded.ShieldedError):
        shielded.verify_nullifier_proof_at(
            spend.owner(), cm, nf, spend_proof, shielded.VERSION + 1
        )
    rewritten_nf = rewrite_version(spend_proof, shielded.VERSION + 1)
    with pytest.raises(shielded.Forged):
        shielded.verify_nullifier_proof_at(
            spend.owner(), cm, nf, rewritten_nf, shielded.VERSION + 1
        )


def test_pool_rejects_uncommitted_circuit(data):
    pool = shielded.Pool()
    for circuit in shielded.genesis_circuits():
        pool.install_circuit(circuit)
    out = output_of(data["outputs"][0])
    out["proof"] = rewrite_version(out["proof"], shielded.RANGE_VERSION + 1)
    with pytest.raises(shielded.ShieldedError, match="not committed"):
        pool.insert(data["pool"]["inserts"][0]["asset"], out)

    # A chain with only the base circuit refuses version 3 proofs until
    # governance installs it.
    base = shielded.Pool()
    for circuit in shielded.base_circuits():
        base.install_circuit(circuit)
    fresh = output_of(data["outputs"][0])
    with pytest.raises(shielded.ShieldedError, match="not committed"):
        base.insert(data["pool"]["inserts"][0]["asset"], fresh)
    base.install_circuit(shielded.new_circuit(shielded.RANGE_VERSION))
    base.insert(data["pool"]["inserts"][0]["asset"], fresh)


V2_VECTORS = ROOT / "spec" / "vectors" / "shielded_range_v2.json"


def test_range_v2_vectors_still_verify():
    doc = json.loads(V2_VECTORS.read_text(encoding="utf-8"))
    assert doc["values"]
    for case in doc["values"]:
        commitment = bytes.fromhex(case["commitment"])
        proof = bytes.fromhex(case["proof"])
        shielded.verify_value_at(commitment, proof, shielded.VERSION)
        with pytest.raises(shielded.ShieldedError):
            shielded.verify_value_at(commitment, proof, shielded.RANGE_VERSION)


def test_range_v3_rejects_non_canonical_scalar(data):
    case = data["values"][1]
    commitment, proof = bytes.fromhex(case["commitment"]), bytes.fromhex(case["proof"])
    m = cbor.decode_map(proof)
    value = int.from_bytes(m["e"], "big") + shielded.curve_order
    m["e"] = value.to_bytes(32, "big")
    with pytest.raises(shielded.ShieldedError, match="non-canonical"):
        shielded.verify_value_at(commitment, cbor.encode(m), shielded.RANGE_VERSION)
    assert len(proof) < 7700


def _threshold_inputs(data, case):
    spend = shielded.SpendKey(bytes.fromhex(data["owner_seed"]))
    notes = [
        shielded.Note(n["asset"], n["amount"], bytes.fromhex(n["owner"]), bytes.fromhex(n["rcm"]))
        for n in (data["notes"][i] for i in case["notes"])
    ]
    return spend, notes, [bytes.fromhex(c) for c in case["cvs"]]


def test_threshold_proofs_match_go(data):
    for case in data["thresholds"]:
        spend, notes, cvs = _threshold_inputs(data, case)
        context = case["context"].encode()
        claim = (case["network"], case["direction"], case["bound"], context)
        proof = shielded.prove_threshold(spend, notes, *claim, Stream(case["rng"]))
        assert proof.hex() == case["proof"]
        shielded.verify_threshold(cvs, spend.owner(), *claim, proof)
        other = "at_most" if case["direction"] == "at_least" else "at_least"
        stranger = shielded.SpendKey(bytes.fromhex(data["other_seed"])).owner()
        for cvs_, owner, args in (
            (cvs, spend.owner(), (case["network"], case["direction"], case["bound"] + 1, context)),
            (cvs, spend.owner(), (case["network"], case["direction"], case["bound"], context + b"!")),
            (cvs, spend.owner(), (case["network"], other, case["bound"], context)),
            (cvs, spend.owner(), ("arne:testnet", case["direction"], case["bound"], context)),
            (cvs[1:], spend.owner(), claim),
            (cvs, stranger, claim),
        ):
            with pytest.raises(shielded.ShieldedError):
                shielded.verify_threshold(cvs_, owner, *args, proof)


def test_threshold_refuses_false_claims_and_other_keys(data):
    case = data["thresholds"][0]
    spend, notes, _ = _threshold_inputs(data, case)
    total = sum(n.amount for n in notes)
    for direction, bound in (("at_least", total + 1), ("at_most", total - 1)):
        with pytest.raises(shielded.ShieldedError):
            shielded.prove_threshold(spend, notes, "arne:mainnet", direction, bound, b"c", Stream("x"))
    stranger = shielded.SpendKey(bytes.fromhex(data["other_seed"]))
    with pytest.raises(shielded.ShieldedError):
        shielded.prove_threshold(stranger, notes, "arne:mainnet", "at_least", 1, b"c", Stream("x"))
    with pytest.raises(shielded.ShieldedError):
        shielded.prove_threshold(spend, [notes[1], notes[1]], "arne:mainnet", "at_least", 1, b"c", Stream("x"))


def test_core_curve_arithmetic_matches_python() -> None:
    """The Rust core must agree with Python, or the two kinds of node would split."""
    if not shielded._CORE_G1:
        pytest.skip("crypto core not built")
    order = shielded.curve_order
    point = shielded.G1
    for scalar in (0, 1, 2, order - 1, order, order + 1, 2**256 - 1, 0x1234567 << 200):
        point = shielded.add(point, shielded.H_GENERATOR)
        fast, slow = shielded.multiply(point, scalar), shielded._py_multiply(point, scalar)
        assert shielded._point_bytes(fast) == shielded._point_bytes(slow)
    # Points on the curve but outside the group, which a node must refuse.
    outside = 0
    for x in range(1, 40):
        try:
            candidate = shielded.decompress_G1((1 << 383) | x)
        except ValueError:
            continue
        slow = shielded.eq(shielded._py_multiply(candidate, order), shielded.Z1)
        assert shielded._in_subgroup(candidate) == slow
        outside += not slow
    assert outside
    assert not shielded.core.g1_in_group(bytes(96))


def test_batched_core_matches_the_plain_method(monkeypatch) -> None:
    """Nodes with and without the core must agree about every proof."""
    points = [shielded.G1, shielded.H_GENERATOR, *shielded.BIT_GENERATORS[5:8]]
    order = shielded.curve_order
    a, b = [0, 1, order - 1, 7, 12345], [3, 1, 2, 0, order - 5]  # the second is infinity
    batched = shielded._sub_muls(points, a, b)
    monkeypatch.setattr(shielded, "_CORE_BATCH", False)
    assert shielded._sub_muls(points, a, b) == batched
