"""The Python ABCI bridge: genesis validators at InitChain, consensus key
rotation as validator updates, and payments submitted through the API."""

from __future__ import annotations

import io
import json
import subprocess
import sys
import time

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
