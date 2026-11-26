"""Per-account history: what an account signed (failures included) and what
names it, newest first, paged, and rebuilt on restart."""

from __future__ import annotations

import time

from arne import cbor, types
from arne.api import ApiConfig, create_app
from arne.node import FileStore, Node
from fastapi.testclient import TestClient
from test_api import NETWORK, make_node


def _transfer(signer, nonce: int, to: str, amount: int, now: int) -> bytes:
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK),
        tx_type=types.TX_TRANSFER, signer=signer.address, nonce=nonce,
        created_at=now, expires_at=now + 3600, fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": to, "amount": amount},
    )
    tx.sign(signer)
    return cbor.encode(tx.to_cbor())


def test_account_history_lists_signed_and_received_newest_first() -> None:
    node, keys = make_node()
    funder, recipient = keys["funder"], keys["recipient"]
    now = int(time.time())
    for nonce in range(3):
        node.submit_tx(_transfer(funder, nonce, recipient.address, 1 + nonce, now))
        node.produce_block(now + nonce + 1)
    # Through the consensus path: a transfer that fails in execution (more
    # than the funder holds), then one that succeeds.
    height = node.status()["height"]
    _, receipts = node.finalize_txs(
        [_transfer(funder, 3, recipient.address, 1 << 62, now),
         _transfer(funder, 4, recipient.address, 5, now)],
        height + 1, now + 10, node.cfg.proposer,
    )
    node.commit_block()
    assert not receipts[0].success and receipts[1].success

    entries, following = node.account_txs(funder.address, 100)
    assert following is None and len(entries) == 5
    assert [e["hash"] for e in entries[:2]] == [receipts[1].hash, receipts[0].hash]
    assert not entries[1]["success"]
    assert entries[0]["signer"] == funder.address and entries[0]["index"] == 1
    assert entries[0]["time"] == now + 10

    # The recipient sees what reached it, not the failure.
    received, _ = node.account_txs(recipient.address, 100)
    assert len(received) == 4

    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    paged: list[str] = []
    cursor = ""
    while True:
        query = "?limit=2" + (f"&cursor={cursor}" if cursor else "")
        page = client.get(f"/v1/accounts/{funder.address}/transactions{query}").json()
        paged.extend(e["hash"] for e in page["items"])
        cursor = page.get("next_cursor", "")
        if not cursor:
            break
    assert paged == [e["hash"] for e in entries]
    for bad in ("not-an-address/transactions", f"{funder.address}/transactions?cursor=7",
                f"{funder.address}/transactions?cursor=07-1",
                f"{funder.address}/transactions?limit=201"):
        assert client.get(f"/v1/accounts/{bad}").status_code == 400, bad


def test_account_history_survives_restart(tmp_path) -> None:
    node, keys = make_node()
    funder, recipient = keys["funder"], keys["recipient"]
    store = FileStore(tmp_path / "data")
    node = Node.open(node.cfg, _genesis(keys), store)
    now = int(time.time())
    for nonce in range(2):
        node.submit_tx(_transfer(funder, nonce, recipient.address, 1, now))
        node.produce_block(now + nonce + 1)
    before, _ = node.account_txs(recipient.address, 100)
    store.close()
    reopened = Node.open(node.cfg, _genesis(keys), FileStore(tmp_path / "data"))
    after, _ = reopened.account_txs(recipient.address, 100)
    assert len(before) == 2 and after == before
    reopened.store.close()


def _genesis(keys):
    from arne.node import devnet_genesis

    return devnet_genesis(NETWORK, 1_700_000_000, keys["funder"], keys["faucet"])
