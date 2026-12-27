"""The Python ABCI bridge: genesis validators at InitChain, consensus key
rotation as validator updates, and payments submitted through the API."""

from __future__ import annotations

import io
import json
import subprocess
import sys
import threading
import time

import pytest
from arne import abci, cbor, ledger, node, types
from arne.keys import keypair_from_mnemonic
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat
from test_api import MNEMONIC, NETWORK

CHAIN = types.chain_id(NETWORK)


def _genesis() -> ledger.Genesis:
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    faucet = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 1, NETWORK)
    return node.devnet_genesis(NETWORK, 1_700_000_000, funder, faucet)


def _key() -> tuple[Ed25519PrivateKey, bytes]:
    priv = Ed25519PrivateKey.generate()
    return priv, priv.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)


def _rotation(old: Ed25519PrivateKey, old_pub: bytes, new: Ed25519PrivateKey, new_pub: bytes) -> bytes:
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    message = ledger.rotation_message(CHAIN, old_pub, new_pub)
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=CHAIN, tx_type=types.TX_ROTATE_CONSENSUS_KEY,
        signer=funder.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"old": old_pub, "new": new_pub,
                 "old_sig": old.sign(message), "new_sig": new.sign(message)},
    )
    tx.sign(funder)
    return cbor.encode(tx.to_cbor())


def _call(app: abci.App, request: dict) -> dict:
    out = io.BytesIO()
    abci.serve(app, io.BytesIO((json.dumps(request) + "\n").encode()), out)
    return json.loads(out.getvalue())


def test_genesis_document_keeps_governance_parameters() -> None:
    from arne import governance as gov

    app_state = json.loads(_genesis_json())
    plain = abci.genesis_from_document({"chain_id": CHAIN, "app_state": app_state})
    app_state = dict(app_state)
    app_state["governance"] = {**gov.default_params().__dict__, "quorum_bps": 4000}
    with_governance = abci.genesis_from_document(
        {"chain_id": CHAIN, "app_state": app_state}
    )
    assert plain.governance is None
    assert with_governance.governance is not None
    assert with_governance.governance.quorum_bps == 4000
    assert ledger.new_genesis(plain).root() != ledger.new_genesis(with_governance).root()

    partial = dict(app_state, governance={"min_deposit": 7})
    parsed = abci.genesis_from_document({"chain_id": CHAIN, "app_state": partial})
    assert parsed.governance is not None
    assert parsed.governance.min_deposit == 7
    assert parsed.governance.timelock == 0
    assert parsed.governance.deposit_period == 0

    with pytest.raises(ValueError, match="must be an object"):
        abci.genesis_from_document(
            {"chain_id": CHAIN, "app_state": dict(app_state, governance=[])}
        )
    with pytest.raises(ValueError, match="non-negative integer"):
        abci.genesis_from_document(
            {"chain_id": CHAIN, "app_state": dict(app_state, governance={"timelock": -1})}
        )


def test_genesis_refuses_what_parsers_read_differently() -> None:
    state = json.loads(_genesis_json())
    params = state["params"]
    for bad in (
        {**state, "params": {**params, "max_priority_fee": None}},
        {**state, "assets": None},
        {**state, "params": {**params, "max_memo_bytes": -1}},
        {**state, "params": {**params, "fee_burn_bps": "5000"}},
        {**state, "params": {**params, "min_fee": 2**64}},
        {**state, "allocations": [{"address": "x", "asset": "y", "amount": True}]},
        {k: v for k, v in state.items() if k != "time"},
        {**state, "allocations": [{"address": "x", "asset": "y"}]},
    ):
        with pytest.raises(ValueError):
            abci.genesis_from_document({"chain_id": CHAIN, "app_state": bad})
    with pytest.raises(ValueError, match="twice"):
        json.loads('{"a": 1, "a": 1}', object_pairs_hook=abci.unique_object)


def test_rotation_becomes_a_validator_update_and_survives_restart(tmp_path) -> None:
    old, old_pub = _key()
    new, new_pub = _key()
    store = node.FileStore(tmp_path / "data")
    app = abci.App(_genesis(), store)
    root_before = app.node.state.root().hex()
    reply = _call(app, {"method": "init_chain", "chain_id": CHAIN,
                        "validators": [{"pub_key": old_pub.hex(), "power": 4}]})
    assert reply["app_hash"] != root_before  # the set is part of state
    tx = _rotation(old, old_pub, new, new_pub)
    reply = _call(app, {"method": "finalize_block", "txs": [tx.hex()], "height": 1,
                        "time": int(time.time()), "proposer": ""})
    assert "code" not in reply["tx_results"][0], reply
    assert reply["validator_updates"] == [
        {"pub_key": old_pub.hex(), "power": 0}, {"pub_key": new_pub.hex(), "power": 4},
    ]
    _call(app, {"method": "commit"})
    store.close()

    reopened = abci.App(_genesis(), node.FileStore(tmp_path / "data"))
    assert reopened.node.state.consensus_power(new_pub) == (4, True)
    assert reopened.node.state.consensus_power(old_pub) == (0, True)
    # The same rotation again is refused and changes nothing.
    reply = _call(reopened, {"method": "finalize_block", "txs": [tx.hex()], "height": 2,
                             "time": int(time.time()), "proposer": ""})
    assert reply["tx_results"][0]["code"] == 1 and reply["validator_updates"] == []


def test_api_submissions_go_to_consensus() -> None:
    app = abci.App(_genesis(), node.MemoryStore())
    forwarded: list[bytes] = []
    app.node.submit = forwarded.append
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=CHAIN, tx_type=types.TX_TRANSFER,
        signer=funder.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 1},
    )
    tx.sign(funder)
    raw = cbor.encode(tx.to_cbor())
    assert app.node.submit_tx(raw) == tx.hash()
    assert forwarded == [raw] and app.node.mempool == {}


def test_bridge_writes_only_protocol_lines(tmp_path) -> None:
    # Library output must not reach the bridge stream: main points fd 1 at
    # stderr and keeps a duplicate for the protocol.
    genesis = tmp_path / "genesis.json"
    doc = {"chain_id": CHAIN, "app_state": json.loads(_genesis_json())}
    genesis.write_text(json.dumps(doc))
    script = (
        "import sys\n"
        "from arne import abci\n"
        "original = abci.genesis_from_document\n"
        "def noisy(document):\n"
        "    print('stray output')\n"
        "    return original(document)\n"
        "abci.genesis_from_document = noisy\n"
        "abci.main(sys.argv[1:])\n"
    )
    result = subprocess.run(
        [sys.executable, "-c", script, "--genesis", str(genesis)],
        input=b'{"method":"info"}\n', capture_output=True, timeout=60, check=True,
    )
    lines = result.stdout.decode().splitlines()
    assert len(lines) == 1, lines
    assert json.loads(lines[0])["height"] == 0
    assert b"stray output" in result.stderr


def _transfer_tx(funder) -> bytes:
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=CHAIN, tx_type=types.TX_TRANSFER,
        signer=funder.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 5_000_000},
    )
    tx.sign(funder)
    return cbor.encode(tx.to_cbor())


def _pause_simulation(app: abci.App, raw: bytes, monkeypatch):
    started, release = threading.Event(), threading.Event()
    original = app.node.state._exec_transfer

    def paused(tx_arg, now_arg, receipt_arg):
        original(tx_arg, now_arg, receipt_arg)
        started.set()
        assert release.wait(5)

    monkeypatch.setattr(app.node.state, "_exec_transfer", paused)
    result = {}

    def simulate() -> None:
        result["receipt"] = app.node.simulate(raw)

    thread = threading.Thread(target=simulate)
    thread.start()
    assert started.wait(5)
    return release, thread, result


def test_info_and_finalize_return_committed_root_during_simulation(
    monkeypatch,
) -> None:
    app = abci.App(_genesis(), node.MemoryStore())
    app.init_chain(CHAIN, [])
    reply = app.finalize_block([], 1, int(time.time()), "")
    app.commit()
    committed = reply["app_hash"]
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    raw = _transfer_tx(funder)

    # app.info() must wait for the paused simulation and report the committed root.
    release, sim_thread, simulated = _pause_simulation(app, raw, monkeypatch)
    info_reply = {}

    def read_info() -> None:
        info_reply["result"] = app.info()

    reader = threading.Thread(target=read_info)
    reader.start()
    reader.join(0.5)
    release.set()
    sim_thread.join(5)
    reader.join(5)
    assert simulated["receipt"].success
    assert info_reply["result"] == {"height": 1, "app_hash": committed}

    # finalize_block must return the finalized block's own state root, not a
    # root mutated by a simulation that starts after it finishes.
    original_finalize = app.node.finalize_txs
    finalized = threading.Event()
    proceed = threading.Event()
    captured = {}

    def paused_finalize(raws, height, now, proposer):
        block, receipts = original_finalize(raws, height, now, proposer)
        captured["block"] = block
        finalized.set()
        assert proceed.wait(5)
        return block, receipts

    monkeypatch.setattr(app.node, "finalize_txs", paused_finalize)
    final_reply = {}

    def finalize() -> None:
        final_reply["result"] = app.finalize_block([], 2, int(time.time()), "")

    final_thread = threading.Thread(target=finalize)
    final_thread.start()
    assert finalized.wait(5)
    release2, sim_thread2, simulated2 = _pause_simulation(app, raw, monkeypatch)
    proceed.set()
    final_thread.join(5)
    release2.set()
    sim_thread2.join(5)
    assert simulated2["receipt"].success
    assert final_reply["result"]["app_hash"] == captured["block"].state_root


def _genesis_json() -> str:
    g = _genesis()
    return json.dumps({
        "network": g.network, "chain": g.chain, "time": g.time,
        "params": g.params.__dict__,
        "assets": [{"id": a.id, "class": a.asset_class, "symbol": a.symbol, "name": a.name,
                    "decimals": a.decimals, "policy": a.policy, "max_supply": a.max_supply,
                    "issuer": a.issuer, "metadata": a.metadata, "registered": a.registered}
                   for a in g.assets],
        "allocations": [{"address": a.address, "asset": a.asset, "amount": a.amount}
                        for a in g.allocations],
        "pools": g.pools,
    })
