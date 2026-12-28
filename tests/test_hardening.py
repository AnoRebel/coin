"""Malformed input the Go node refuses must be refused here in the same way."""

from __future__ import annotations

import hashlib
import os
from types import SimpleNamespace

import pytest
from arne import cbor, governance, ledger, node, shielded, smt, types
from arne.address import AddressError, decode_address
from arne.keys import new_keypair
from py_ecc.optimized_bls12_381 import FQ, G1, add, curve_order, is_inf, multiply
from test_ledger_shielded import NATIVE, NETWORK, NOW, Fixture, output, spend_key

# A point of order three: on the curve, outside the prime-order group.
TORSION = (FQ(0), FQ(2), FQ(1))


def _shield(f: Fixture, note: shielded.Note, **changes) -> object:
    out = output(note, spend_key(7).incoming_key().public(), b"seed")
    payload = {"asset": NATIVE, "amount": note.amount, "outputs": [out],
               "net_r": shielded.net_blinding([], [note])}
    out.update({k: v for k, v in changes.items() if k in out})
    payload.update({k: v for k, v in changes.items() if k in payload})
    return f.state.apply_tx(f.tx(f.alice, "shield", payload, 0), NOW, 1)


def _note(amount: int = 1000) -> shielded.Note:
    return shielded.Note(NATIVE, amount, spend_key(7).owner(), b"\x03" * 32)


def test_points_outside_the_group_are_refused() -> None:
    assert not is_inf(TORSION) and is_inf(multiply(TORSION, 3))
    for bad in (TORSION, add(G1, TORSION)):
        with pytest.raises(shielded.ShieldedError):
            shielded.parse_point(shielded._point_bytes(bad))
    shielded.parse_point(shielded._point_bytes(G1))


def test_a_note_is_spent_once_whatever_the_nullifier() -> None:
    f, note, key = Fixture(), _note(), spend_key(7)
    assert _shield(f, note).success
    cm, nk = note.commitment(), key.nullifier_key

    def spend(nonce: int, nf: bytes, proof: bytes):
        return f.state.apply_tx(f.tx(f.alice, "unshield", {
            "asset": NATIVE, "amount": note.amount, "to": f.bob.address,
            "inputs": [{"cm": cm, "nf": nf, "proof": proof}],
            "net_r": shielded.net_blinding([note], []),
        }, nonce), NOW, 1)

    # A second nullifier shifted by the order-three point, with the proof ground
    # until the shift cancels.
    base = shielded.hash_to_G1(shielded.nullifier_base(cm), shielded.DST, hashlib.sha256)
    forged = shielded._point_bytes(add(multiply(base, nk), TORSION))
    while True:
        k = int.from_bytes(os.urandom(32), "big") % curve_order
        e = shielded._dleq_challenge(
            shielded.VERSION, key.owner(), cm, forged, multiply(G1, k), multiply(base, k))
        if e % 3 == 0:
            break
    proof = cbor.encode({"v": shielded.VERSION, "e": shielded._scalar_bytes(e),
                         "s": shielded._scalar_bytes(k + e * nk)})
    assert not spend(1, forged, proof).success

    # Bad proof scalars fail the transaction, not the node.
    nf, honest = shielded.derive_nullifier(nk, cm), shielded.nullifier_proof(nk, cm)
    nonce = 2
    for bad in ("text", None, 2**40, b"\0" + cbor.decode_map(honest)["e"]):
        broken = cbor.encode({**cbor.decode_map(honest), "e": bad})
        assert spend(nonce, nf, broken).code == "INVALID_PAYLOAD"
        nonce += 1
    assert spend(nonce, nf, honest).success
    assert not spend(nonce + 1, nf, honest).success


def test_wire_scalars_are_32_bytes() -> None:
    note = _note()
    d = output(note, spend_key(7).incoming_key().public(), b"seed")["d"]
    assert not _shield(Fixture(), note, d=b"\0" + d).success
    assert not _shield(
        Fixture(), note, net_r=b"\0" + shielded.net_blinding([], [note])).success


def test_shield_needs_the_funds_before_proof_checks(monkeypatch) -> None:
    def unreachable(*_args):
        raise AssertionError("range proof checked for an unfunded transaction")

    monkeypatch.setattr(shielded, "verify_value_at", unreachable)
    assert _shield(Fixture(), _note(10**15)).code == "INSUFFICIENT_FUNDS"


def test_addresses_are_lowercase() -> None:
    address = new_keypair(NETWORK)[0].address
    decode_address(address)
    with pytest.raises(AddressError):
        decode_address(address.upper())


@pytest.mark.parametrize("change", [
    {"name": "\U0001f600" * 30}, {"symbol": "TOK\n"}, {"meta": None}, {"meta": {"x": 1}},
    {"meta": {"iso4217": "USD\n"}}, {"registered": None}, {"registered": {}}, {"issuer": 1},
])
def test_asset_fields_match_go(change: dict) -> None:
    asset = types.Asset("tok:devnet", "fiat", "TOK", "Token", 2, "mintable", 0).to_cbor()
    types.Asset.from_cbor(asset).validate(NETWORK)
    with pytest.raises(types.ValidationError):
        types.Asset.from_cbor({**asset, **change}).validate(NETWORK)


def test_transactions_carry_one_signature_and_strict_containers() -> None:
    f = Fixture()
    tx = f.tx(f.alice, "transfer", {"asset": NATIVE, "to": f.bob.address, "amount": 1}, 0)
    tx.verify()
    tx.signatures *= 2
    with pytest.raises(types.SignatureError):
        tx.verify()
    for change in ({"payload": None}, {"signatures": None}, {"signatures": ["x"]}):
        with pytest.raises(types.ValidationError):
            types.Tx.from_cbor({**tx.to_cbor(), **change})


def test_present_key_cannot_be_proven_absent() -> None:
    tree = smt.Tree()
    for i in range(50):
        tree.set(f"k{i}", b"v")
    root = tree.state_root()
    proof = tree.prove("k7")
    proof.value = None
    with pytest.raises(smt.ProofError):
        proof.verify(root)
    proof.leaf_path, proof.leaf_value = smt.key_path("k7"), smt.hash_value(b"v")
    with pytest.raises(smt.ProofError):
        proof.verify(root)
    for i in range(20):
        tree.prove(f"absent{i}").verify(root)


def test_finished_proposals_are_pruned_oldest_first() -> None:
    state = governance.new(NETWORK, governance.default_params())
    for i in range(governance.MAX_FINISHED + 5):
        proposal = governance.Proposal(
            kind=governance.PARAMETER, proposer="p", nonce=i, activation_height=1,
            actions=[governance.Action("set_parameter", {"name": "x", "value": 1})],
            deposit=state.params.min_deposit)
        governance.submit(state, proposal, 10, 100 + i)
        governance.cancel(state, proposal.id, "p", 100 + i)
    assert len(state.proposals) == governance.MAX_FINISHED + 1
    assert governance.proposal_id(NETWORK, "p", 0) not in state.proposals


def test_shielded_outputs_add_base_fees() -> None:
    two = {"outputs": [1, 2]}
    units = types.base_fee_units
    assert units("transfer", two) == 1
    assert units("shield", two) == units("shielded_transfer", two) == 201
    assert units("unshield", {}) == units("shield", {"outputs": "x"}) == 1

    f, note = Fixture(), _note()
    receipt = _shield(f, note)
    assert receipt.success and receipt.fee == 101_000


def test_consortium_assets_are_held_under_their_full_id() -> None:
    held = ledger._held_asset
    assert held("balance/a/arce:devnet") == "arce:devnet"
    assert held("pool/treasury/arce:consortium/acme") == "arce:consortium/acme"
    assert held("nonce/a") is None


def test_proof_results_are_remembered(monkeypatch) -> None:
    f, note = Fixture(), _note()
    calls = []
    real = shielded.verify_value_at
    monkeypatch.setattr(shielded, "_verified", {})
    monkeypatch.setattr(
        shielded, "verify_value_at", lambda *a: (calls.append(1), real(*a))[1])
    out = output(note, spend_key(7).incoming_key().public(), b"seed")
    shielded.warm_range(out["cv"], out["proof"])
    assert _shield(f, note).success and len(calls) == 1
    bad = cbor.encode({**cbor.decode_map(out["proof"]), "e": b"\0" * 32})
    for _ in range(2):
        with pytest.raises(shielded.ShieldedError):
            shielded.warm_range(out["cv"], bad)
    assert len(calls) == 2


def test_api_limits_on_a_consensus_node() -> None:
    from arne.api import MAX_RPC_BATCH, ApiConfig, create_app
    from fastapi.testclient import TestClient
    from test_api import make_node

    node, _ = make_node()
    node.consensus = True
    open_api = TestClient(create_app(node, ApiConfig(devnet=True)))
    assert open_api.post("/v1/blocks/produce").status_code == 409
    assert not node.halted
    call = {"jsonrpc": "2.0", "id": 1, "method": "arne_blockNumber"}
    assert len(open_api.post("/rpc", json=[call] * MAX_RPC_BATCH).json()) == MAX_RPC_BATCH
    assert "error" in open_api.post("/rpc", json=[call] * (MAX_RPC_BATCH + 1)).json()
    keyed = TestClient(create_app(node, ApiConfig(api_keys={"reader-key-0001": ["read"]})))
    assert keyed.post("/v1/transactions/simulate", content=b"\xa0").status_code == 401


def test_proposal_proof_limit() -> None:
    from arne import abci
    from test_api import make_node

    node, keys = make_node()
    app = abci.App.__new__(abci.App)
    app.node, app.lock = node, __import__("threading").RLock()

    def encoded(outputs: int, nonce: int) -> bytes:
        tx = types.Tx(
            version=1, network=node.cfg.network, chain=node.cfg.chain, tx_type=types.TX_SHIELD,
            signer=keys["funder"].address, nonce=nonce, created_at=1, expires_at=0,
            fee_asset=types.native_asset(node.cfg.network), max_fee=0,
            payload={"outputs": [{}] * outputs},
        )
        tx.sign(keys["funder"])
        return cbor.encode(tx.to_cbor())

    def status(half: int) -> str:
        return app.process_proposal([encoded(half, 0), encoded(half, 1)])["status"]

    assert status(types.MAX_BLOCK_SHIELDED_OUTPUTS // 2) == abci.ACCEPT
    assert status(types.MAX_BLOCK_SHIELDED_OUTPUTS // 2 + 1) == abci.REJECT
    # No honest proposer repeats a transaction, in one block or a later one.
    assert app.process_proposal([encoded(1, 0)])["status"] == abci.ACCEPT
    assert app.process_proposal([encoded(1, 0)] * 2)["status"] == abci.REJECT
    node.finalize_txs([encoded(1, 0)], 1, NOW, "")
    assert app.process_proposal([encoded(1, 0)])["status"] == (
        abci.REJECT if node.state.nonce(keys["funder"].address) else abci.ACCEPT
    )


def test_replay_does_not_hide_a_payment() -> None:
    index = SimpleNamespace(receipts={})
    paid = SimpleNamespace(success=True, fee=1000)
    replayed = SimpleNamespace(success=False, fee=0)
    for receipt in (replayed, paid, replayed):
        node.Node._keep_receipt(index, "h", receipt)
    assert index.receipts["h"] is paid
    charged = SimpleNamespace(success=False, fee=1000)
    for receipt in (charged, replayed):
        node.Node._keep_receipt(index, "f", receipt)
    assert index.receipts["f"] is charged


def test_recheck_verifies_no_proofs(monkeypatch) -> None:
    from test_api import make_node

    served, keys = make_node()
    monkeypatch.setattr(ledger, "warm_proofs", lambda tx: pytest.fail("verified a proof"))
    native = types.native_asset(served.cfg.network)

    def recheck(**changed) -> None:
        fields = {
            "tx_type": types.TX_SHIELD, "nonce": served.state.nonce(keys["funder"].address), "expires_at": 0, "max_fee": 1_000_000,
            "payload": {"asset": native, "amount": 1, "outputs": [{"cm": b"\x02" * 48}]}, **changed,
        }
        tx = types.Tx(
            version=1, network=served.cfg.network, chain=served.cfg.chain,
            signer=keys["funder"].address, created_at=1, fee_asset=native, **fields,
        )
        tx.sign(keys["funder"])
        served.check_raw(cbor.encode(tx.to_cbor()), recheck=True)

    recheck()
    point = b"\x01" * 48
    for code, changed in (
        (ledger.EXPIRED, {"expires_at": 1}),
        (ledger.BAD_NONCE, {"nonce": served.state.nonce(keys["funder"].address) + 1}),
        (ledger.FEE_TOO_LOW, {"max_fee": 1}),
        (ledger.INSUFFICIENT_FUNDS, {
            "payload": {"asset": native, "amount": 2**62, "outputs": [{"cm": b"\x02" * 48}]}}),
        (ledger.INVALID_PAYLOAD, {
            "tx_type": types.TX_UNSHIELD, "payload": {"inputs": [{"cm": point, "nf": point}]}}),
    ):
        with pytest.raises(ledger.LedgerError) as refused:
            recheck(**changed)
        assert refused.value.code == code
    monkeypatch.setattr(shielded.Pool, "note", lambda self, cm: {"asset": native})
    with pytest.raises(ledger.LedgerError, match="already exists"):
        recheck()
