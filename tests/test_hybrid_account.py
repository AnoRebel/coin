"""Hybrid accounts: Go/Python parity, the governance gate, and half-signatures."""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from arne import cbor, ledger, types
from arne import governance as gov
from arne.keys import keypair_from_mnemonic

DOC = json.loads(
    (Path(__file__).resolve().parent.parent / "spec" / "vectors" / "hybrid_account.json").read_text()
)
NETWORK = "arne:devnet"
CHAIN = types.chain_id(NETWORK)
NATIVE = types.native_asset(NETWORK)


def _state(suites: list[str]) -> ledger.State:
    return ledger.new_genesis(ledger.Genesis(
        network=NETWORK, chain=CHAIN, time=1_700_000_000, params=ledger.default_params(),
        allocations=[ledger.Allocation(DOC["address"], NATIVE, DOC["genesis_amount"])],
        signature_suites=suites,
    ))


def _tx() -> types.Tx:
    return types.Tx.from_cbor(cbor.decode(bytes.fromhex(DOC["tx_cbor"])))


def _enable(state: ledger.State, kind: str = gov.SUITE_CHANGE):
    return state._action_enable_suite(
        gov.Action("enable_signature_suite", {"suite": types.SUITE_HYBRID}),
        gov.Proposal(kind=kind, proposer="", nonce=0, actions=[], deposit=0, activation_height=0),
    )


def test_matches_the_go_node() -> None:
    base = keypair_from_mnemonic(DOC["mnemonic"], "", 0, 0, 0, NETWORK)
    key = base.hybrid()
    assert (base.address, key.address, key.suite) == (
        DOC["ed25519_address"], DOC["address"], DOC["suite"],
    )
    tx = _tx()
    assert tx.hash() == DOC["tx_hash"]
    assert tx.signatures[0].pubkey == key.account_key()

    state = _state([types.SUITE_HYBRID])
    assert state.root().hex() == DOC["genesis_root"]
    _, receipts = ledger.apply_block(state, [tx], DOC["block_time"], 1, DOC["address"])
    assert receipts[0].success, receipts[0].error
    assert state.root().hex() == DOC["state_root"]
    assert state.account(DOC["address"])[0].auth == types.SUITE_HYBRID


def test_refused_until_governance_enables_it() -> None:
    state = _state([])
    now = DOC["block_time"]
    refused = state.apply_tx(_tx(), now, 1)
    assert refused.code == ledger.BAD_SIGNATURE and "not enabled" in refused.error
    before = state.root()
    with pytest.raises(ledger.LedgerError):
        _enable(state, gov.PARAMETER)
    undo = _enable(state)
    with pytest.raises(ledger.LedgerError):
        _enable(state)
    undo()
    assert state.root() == before
    _enable(state)
    restored = ledger.State.from_snapshot(NETWORK, CHAIN, state.params, state.snapshot())
    assert restored.root() == state.root()
    assert restored.signature_suites() == [types.SUITE_ED25519, types.SUITE_HYBRID]
    assert restored.apply_tx(_tx(), now, 1).success


def test_both_halves_are_required() -> None:
    base = keypair_from_mnemonic(DOC["mnemonic"], "", 0, 0, 0, NETWORK)
    signed = _tx()
    signed.signatures = []
    signed.sign(base.hybrid())
    signed.verify()  # a randomized Python signature is valid too
    good = signed.signatures[0]
    for at in (0, 64):
        broken = bytearray(good.sig)
        broken[at] ^= 1
        signed.signatures = [types.Signature(good.suite, good.pubkey, bytes(broken))]
        with pytest.raises(types.SignatureError):
            signed.verify()
    for suite in (types.SUITE_ED25519, types.SUITE_HYBRID):
        half = base.sign(signed.signing_payload(suite, "tx"))
        signed.signatures = [types.Signature(suite, base.public, half)]
        with pytest.raises(types.SignatureError):
            signed.verify()
