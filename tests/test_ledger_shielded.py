"""Ledger parity for the shielded pool: shield, private transfer, unshield.

Mirrors internal/ledger/shielded_test.go.
"""

from __future__ import annotations

import hashlib

import pytest
from arne import ledger, shielded, types
from arne.keys import keypair_from_mnemonic

NETWORK = "arne:devnet"
CHAIN = "arne-devnet-1"
NATIVE = "arce:devnet"
MNEMONIC = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
NOW = 1_700_000_100


class Stream:
    """Deterministic bytes for proofs, matching the Go test readers."""

    def __init__(self, seed: bytes) -> None:
        self.seed = seed
        self.counter = 0
        self.buf = b""

    def read(self, n: int) -> bytes:
        while len(self.buf) < n:
            self.buf += hashlib.sha256(self.seed + self.counter.to_bytes(8, "big")).digest()
            self.counter += 1
        out, self.buf = self.buf[:n], self.buf[n:]
        return out


class Fixture:
    def __init__(self) -> None:
        self.alice = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
        self.bob = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 1, NETWORK)
        self.carol = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 2, NETWORK)
        self.state = ledger.new_genesis(
            ledger.Genesis(
                network=NETWORK, chain=CHAIN, time=1_700_000_000,
                params=ledger.default_params(),
                allocations=[
                    ledger.Allocation(self.alice.address, NATIVE, 1_000_000_000),
                    ledger.Allocation(self.bob.address, NATIVE, 100_000_000),
                    ledger.Allocation(self.carol.address, NATIVE, 100_000_000),
                ],
                pools={
                    ledger.POOL_FEE_SWAP: {NATIVE: 1_000_000_000},
                    ledger.POOL_FAUCET: {NATIVE: 1_000_000_000},
                },
            )
        )

    def tx(self, kp, tx_type: str, payload: dict, nonce: int) -> types.Tx:
        tx = types.Tx(
            version=1, network=NETWORK, chain=CHAIN, tx_type=tx_type, signer=kp.address,
            nonce=nonce, created_at=1_700_000_000, expires_at=1_700_003_600,
            fee_asset=NATIVE, max_fee=10_000, payload=payload,
        )
        tx.sign(kp)
        return tx

    def apply(self, tx: types.Tx) -> ledger.Receipt:
        return self.state.apply_tx(tx, NOW, 1)


def spend_key(fill: int) -> shielded.SpendKey:
    return shielded.SpendKey(bytes([fill] * 32))


def output(note: shielded.Note, recipient: bytes, seed: bytes) -> dict:
    rnd = Stream(seed)
    cv, proof, blind = note.value_commitment(rnd)
    return {
        "cm": note.commitment(),
        "cv": cv,
        "owner": note.owner,
        "d": note.blinding_difference(blind),
        "proof": proof,
        "enc": shielded.seal_note(note, recipient, None, rnd),
    }


def spend_input(key: shielded.SpendKey, note: shielded.Note) -> dict:
    cm = note.commitment()
    return {
        "cm": cm,
        "nf": key.nullifier(cm),
        "proof": key.sign_spend(cm, Stream(b"spend")),
    }


@pytest.fixture()
def f() -> Fixture:
    return Fixture()


def test_shield_transfer_unshield(f: Fixture) -> None:
    alice, bob = spend_key(1), spend_key(2)

    note = shielded.Note(NATIVE, 1_000_000, alice.owner(), bytes([1] * 32))
    out = output(note, alice.incoming_key().public(), b"out-alice")
    before = f.state.balance(f.alice.address, NATIVE)

    receipt = f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 1_000_000,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0))
    assert receipt.success, receipt.error
    assert f.state.pool_balance(ledger.POOL_SHIELDED, NATIVE) == 1_000_000
    assert f.state.balance(f.alice.address, NATIVE) == before - 1_000_000 - receipt.fee
    assert f.state.shielded_pool().note(out["cm"]) is not None

    # Alice sends the whole note to Bob.
    bob_note = shielded.Note(NATIVE, 1_000_000, bob.owner(), bytes([2] * 32))
    bob_out = output(bob_note, bob.incoming_key().public(), b"out-bob")
    receipt = f.apply(f.tx(f.alice, types.TX_SHIELDED_TRANSFER, {
        "asset": NATIVE, "inputs": [spend_input(alice, note)],
        "outputs": [bob_out], "net_r": shielded.net_blinding([note], [bob_note]),
    }, 1))
    assert receipt.success, receipt.error

    # Bob withdraws 600_000 to Carol and keeps 400_000 as change.
    change = shielded.Note(NATIVE, 400_000, bob.owner(), bytes([3] * 32))
    change_out = output(change, bob.incoming_key().public(), b"out-change")
    carol_before = f.state.balance(f.carol.address, NATIVE)
    receipt = f.apply(f.tx(f.bob, types.TX_UNSHIELD, {
        "asset": NATIVE, "amount": 600_000, "to": f.carol.address,
        "inputs": [spend_input(bob, bob_note)],
        "outputs": [change_out],
        "net_r": shielded.net_blinding([bob_note], [change]),
    }, 0))
    assert receipt.success, receipt.error
    assert f.state.balance(f.carol.address, NATIVE) == carol_before + 600_000
    assert f.state.pool_balance(ledger.POOL_SHIELDED, NATIVE) == 400_000
    assert f.state.shielded_pool().spent_note(bob_out["cm"])
    f.state.check_all()


def test_shielded_rejects_forged_output(f: Fixture) -> None:
    key = spend_key(1)
    note = shielded.Note(NATIVE, 500, key.owner(), bytes([1] * 32))
    out = output(note, key.incoming_key().public(), b"out")
    other = shielded.Note(NATIVE, 501, key.owner(), bytes([1] * 32))
    forged = output(other, key.incoming_key().public(), b"out")
    out["cv"], out["proof"] = forged["cv"], forged["proof"]

    before = f.state.balance(f.alice.address, NATIVE)
    receipt = f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 500,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0))
    assert not receipt.success
    assert receipt.code == ledger.INVALID_PAYLOAD
    assert f.state.balance(f.alice.address, NATIVE) == before
    assert f.state.pool_balance(ledger.POOL_SHIELDED, NATIVE) == 0


def test_shielded_double_spend(f: Fixture) -> None:
    key = spend_key(1)
    note = shielded.Note(NATIVE, 1_000, key.owner(), bytes([1] * 32))
    out = output(note, key.incoming_key().public(), b"out")
    assert f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 1_000,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0)).success

    dest = shielded.Note(NATIVE, 1_000, spend_key(2).owner(), bytes([2] * 32))
    dest_out = output(dest, spend_key(2).incoming_key().public(), b"dest")
    payload = {
        "asset": NATIVE, "inputs": [spend_input(key, note)],
        "outputs": [dest_out], "net_r": shielded.net_blinding([note], [dest]),
    }
    assert f.apply(f.tx(f.alice, types.TX_SHIELDED_TRANSFER, payload, 1)).success
    assert not f.apply(f.tx(f.alice, types.TX_SHIELDED_TRANSFER, payload, 2)).success


def test_shielded_rejects_wrong_asset_and_inflation(f: Fixture) -> None:
    key = spend_key(1)
    note = shielded.Note(NATIVE, 1_000, key.owner(), bytes([1] * 32))
    out = output(note, key.incoming_key().public(), b"out")
    assert f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 1_000,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0)).success

    # Wrong asset: the note is not in that asset's reserve.
    assert not f.apply(f.tx(f.alice, types.TX_SHIELDED_TRANSFER, {
        "asset": "usdc:devnet", "inputs": [spend_input(key, note)],
        "outputs": [out], "net_r": shielded.net_blinding([note], [note]),
    }, 1)).success

    # Inflation: outputs exceed inputs.
    big = shielded.Note(NATIVE, 2_000, key.owner(), bytes([1] * 32))
    big_out = output(big, key.incoming_key().public(), b"big")
    assert not f.apply(f.tx(f.alice, types.TX_SHIELDED_TRANSFER, {
        "asset": NATIVE, "inputs": [spend_input(key, note)],
        "outputs": [big_out], "net_r": shielded.net_blinding([note], [big]),
    }, 2)).success


def test_shielded_reserves_listing(f: Fixture) -> None:
    key = spend_key(1)
    note = shielded.Note(NATIVE, 10, key.owner(), bytes([1] * 32))
    out = output(note, key.incoming_key().public(), b"out")
    assert f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 10,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0)).success
    assert f.state.shielded_reserves() == [{"asset": NATIVE, "amount": 10}]


def test_shielded_notes_by_owner(f: Fixture) -> None:
    alice = spend_key(1)
    note = shielded.Note(NATIVE, 10, alice.owner(), bytes([1] * 32))
    out = output(note, alice.incoming_key().public(), b"out")
    assert f.apply(f.tx(f.alice, types.TX_SHIELD, {
        "asset": NATIVE, "amount": 10,
        "outputs": [out], "net_r": shielded.net_blinding([], [note]),
    }, 0)).success

    notes, cursor = f.state.shielded_notes(alice.owner())
    assert [n["commitment"] for n in notes] == [out["cm"].hex()]
    assert notes[0]["spent"] is False and cursor == ""
    assert f.state.shielded_notes(spend_key(2).owner()) == ([], "")

    page, cursor = f.state.shielded_notes(alice.owner(), limit=1)
    assert len(page) == 1 and cursor == out["cm"].hex()
    assert f.state.shielded_notes(alice.owner(), after=cursor, limit=1) == ([], "")
