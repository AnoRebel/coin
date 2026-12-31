"""HTTP parity tests: REST /v1, JSON-RPC, auth, and devnet flow."""

from __future__ import annotations

import asyncio
import base64
import json
import threading
import time

import pytest
from arne import api as api_module
from arne import cbor, ledger, types
from arne.api import ApiConfig, create_app
from arne.keys import keypair_from_mnemonic
from arne.node import Config, MemoryStore, Node, devnet_genesis
from arne.workspace import ADMIN, AUDITOR, OWNER, Workspace
from fastapi.testclient import TestClient

NETWORK = "arne:devnet"
MNEMONIC = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"


def make_node() -> tuple[Node, dict[str, object]]:
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    faucet = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 1, NETWORK)
    recipient = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 2, NETWORK)
    config = Config(
        network=NETWORK, chain=types.chain_id(NETWORK), params=ledger.default_params(),
        proposer=funder.address, faucet=faucet, devnet=True,
    )
    node = Node.open(
        config, devnet_genesis(NETWORK, 1_700_000_000, funder, faucet), MemoryStore()
    )
    return node, {"funder": funder, "faucet": faucet, "recipient": recipient}


@pytest.fixture()
def setup():
    node, keys = make_node()
    node.produce_block(int(time.time()))
    return node, keys


@pytest.fixture()
def client(setup) -> TestClient:
    node, _ = setup
    return TestClient(create_app(node, ApiConfig(devnet=True)))


def test_read_surface(client: TestClient, setup) -> None:
    node, keys = setup
    funder = keys["funder"]
    status = client.get("/v1/status").json()
    assert status["network"] == NETWORK and status["height"] == 1
    assert client.get("/v1/health").json()["status"] == "ok"
    assert client.get("/v1/version").json()["api"] == "v1"
    assets = client.get("/v1/assets").json()["items"]
    assert {a["id"] for a in assets} == {"arce:devnet", "usd:devnet"}
    assert client.get("/v1/assets/usd:devnet").json()["symbol"] == "USD"
    assert client.get("/v1/assets/nope:devnet").status_code == 404
    account = client.get(f"/v1/accounts/{funder.address}").json()
    assert account["exists"] and account["balances"]["arce:devnet"] > 0
    assert client.get(f"/v1/accounts/{funder.address}/proof?asset=arce:devnet").json()["included"]
    assert client.get("/v1/supply/arce:devnet").json()["supply"] > 0
    assert client.get("/v1/blocks").json()["items"][0]["height"] == 1
    assert client.get("/v1/blocks/1").json()["height"] == 1
    assert client.get("/v1/blocks/99").status_code == 404
    assert client.get("/v1/proofs/balance/anything/nothing").json()["included"] is False
    assert client.get(f"/v1/escrows/esc_{'0' * 32}").status_code == 404
    allowance = client.get(
        f"/v1/allowances/{funder.address}/{funder.address}/arce:devnet"
    ).json()
    assert allowance["remaining"] == 0


def test_faucet_and_payment_flow(client: TestClient, setup) -> None:
    node, keys = setup
    funder, recipient = keys["funder"], keys["recipient"]
    response = client.post("/v1/faucet", json={"address": recipient.address})
    assert response.status_code == 202
    faucet_hash = response.json()["hash"]
    now = int(time.time())
    node.produce_block(now + 1)
    assert node.receipt(faucet_hash).success

    account = client.get(f"/v1/accounts/{recipient.address}").json()
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK),
        tx_type=types.TX_TRANSFER, signer=recipient.address, nonce=account["nonce"],
        created_at=now, expires_at=now + 3600, fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 5_000_000},
    )
    tx.sign(recipient)
    response = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()))
    assert response.status_code == 202, response.text
    tx_hash = response.json()["hash"]
    assert client.get(f"/v1/transactions/{tx_hash}").status_code == 404
    node.produce_block(now + 2)
    receipt = client.get(f"/v1/transactions/{tx_hash}").json()
    assert receipt["success"] and receipt["fee"] == 1000

    alias = client.get(f"/v1/transactions/{tx_hash}/status")
    assert alias.status_code == 200 and alias.json() == receipt
    assert alias.headers["Deprecation"] == "true"
    assert alias.headers["Sunset"] == "Tue, 04 May 2027 00:00:00 GMT"
    assert alias.headers["Link"] == f'</v1/transactions/{tx_hash}>; rel="successor-version"'

    simulated = client.post(
        "/v1/transactions/simulate", content=cbor.encode(tx.to_cbor())
    ).json()
    assert simulated["success"] is False  # nonce already spent


def test_balance_read_during_simulation_sees_committed_value(setup, monkeypatch) -> None:
    node, keys = setup
    funder, recipient = keys["funder"], keys["recipient"]
    app = create_app(node, ApiConfig(devnet=True))
    read_account = next(
        route.endpoint for route in app.routes  # type: ignore[attr-defined]
        if route.path == "/v1/accounts/{address}"  # type: ignore[attr-defined]
    )
    before = read_account(recipient.address)["balances"].get("arce:devnet", 0)
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK),
        tx_type=types.TX_TRANSFER, signer=funder.address, nonce=0,
        created_at=now, expires_at=now + 3600, fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": recipient.address, "amount": 5_000_000},
    )
    tx.sign(funder)
    raw = cbor.encode(tx.to_cbor())
    started, release = threading.Event(), threading.Event()
    original = node.state._exec_transfer

    def paused(tx_arg, now_arg, receipt_arg):
        original(tx_arg, now_arg, receipt_arg)
        started.set()
        assert release.wait(5)

    monkeypatch.setattr(node.state, "_exec_transfer", paused)
    simulated = {}

    def simulate() -> None:
        simulated["receipt"] = node.simulate(raw)

    sim_thread = threading.Thread(target=simulate)
    sim_thread.start()
    assert started.wait(5)
    read_result = {}

    def read() -> None:
        read_result["account"] = read_account(recipient.address)

    reader = threading.Thread(target=read)
    reader.start()
    reader.join(0.5)
    release.set()
    sim_thread.join(5)
    reader.join(5)
    assert simulated["receipt"].success
    after = read_result["account"]["balances"].get("arce:devnet", 0)
    assert after == before


def test_submit_rejects_garbage(client: TestClient) -> None:
    assert client.post("/v1/transactions", content=b"\xa0").status_code == 400
    assert client.post("/v1/transactions", content=b"").status_code == 400
    assert client.post("/v1/transactions", json={"tx": "!!!"}).status_code == 400


def test_intent_query(client: TestClient, setup) -> None:
    node, keys = setup
    key = keys["funder"]
    missing = client.get("/v1/intents/" + "0" * 32)
    assert missing.status_code == 404
    assert missing.json()["error"]["code"] == "INTENT_NOT_FOUND"
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="create_intent",
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "amount": 42, "reference": "invoice_42"},
    )
    tx.sign(key)
    submitted = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()))
    assert submitted.status_code == 202, submitted.text
    node.produce_block(now + 1)
    intent_id = types.intent_id(NETWORK, key.address, "invoice_42")
    response = client.get("/v1/intents/" + intent_id)
    assert response.status_code == 200
    assert response.json() == {
        "id": intent_id, "payee": key.address, "reference": "invoice_42", "asset": "arce:devnet",
        "amount": 42, "expires_at": 0, "status": "open", "created_at": now + 1,
    }


def test_subscription_query(client: TestClient, setup) -> None:
    node, keys = setup
    payer, payee = keys["funder"], keys["recipient"]
    sub_id = types.subscription_id(NETWORK, payer.address, payee.address, "arce:devnet", 0)
    missing = client.get("/v1/subscriptions/" + "0" * 32)
    assert missing.status_code == 404
    assert missing.json()["error"]["code"] == "SUBSCRIPTION_NOT_FOUND"
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_CREATE_SUB,
        signer=payer.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"payee": payee.address, "asset": "arce:devnet", "amount_per_period": 500,
                 "period": 3600, "total_cap": 2000},
    )
    tx.sign(payer)
    submitted = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()))
    assert submitted.status_code == 202, submitted.text
    node.produce_block(now + 1)
    body = client.get(f"/v1/subscriptions/{sub_id}").json()
    assert body["id"] == sub_id and body["payer"] == payer.address and body["payee"] == payee.address
    assert (body["amount_per_period"], body["period"], body["total_cap"]) == (500, 3600, 2000)
    assert body["status"] == "active" and body["charged_total"] == 0


def test_transfer_query(client: TestClient, setup) -> None:
    node, keys = setup
    key = keys["funder"]
    missing = client.get("/v1/transfers/" + "0" * 64)
    assert missing.status_code == 404
    # The connector gives a payment up on this answer, so it says how recent it is.
    status = node.status()
    assert missing.json()["error"] == {
        "code": "TRANSFER_NOT_FOUND", "message": "transfer not found",
        "chain": status["chain"], "block_time": status["time"],
    } and status["time"] > 0
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": key.address, "amount": 42},
    )
    tx.sign(key)
    submitted = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()))
    assert submitted.status_code == 202, submitted.text
    node.produce_block(now + 1)
    assert client.get(f"/v1/transfers/{tx.hash()}").json() == {
        "hash": tx.hash(), "from": key.address, "to": key.address, "asset": "arce:devnet",
        "amount": 42, "refund_of": "", "refunded": 0, "refundable": 42,
    }


def test_submit_idempotency(client: TestClient, setup) -> None:
    node, keys = setup
    key = keys["funder"]
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="transfer",
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=1000,
        payload={"asset": "arce:devnet", "to": key.address, "amount": 42},
    )
    tx.sign(key)
    raw = cbor.encode(tx.to_cbor())
    headers = {"Idempotency-Key": "invoice-42"}
    first = client.post("/v1/transactions", content=raw, headers=headers)
    assert first.status_code == 202
    retry = client.post("/v1/transactions", json={"tx": base64.b64encode(raw).decode()}, headers=headers)
    assert retry.status_code == 202 and retry.json() == first.json()
    node.produce_block(now + 1)
    finalized = client.post("/v1/transactions", content=raw, headers=headers)
    assert finalized.status_code == 200, finalized.text
    assert finalized.json()["hash"] == tx.hash()
    assert finalized.json()["receipt"] == node.receipt(tx.hash()).to_dict()
    tx.nonce = 1
    tx.signatures.clear()
    tx.sign(key)
    conflict = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()), headers=headers)
    assert conflict.status_code == 409
    assert conflict.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"


@pytest.mark.parametrize("key", ["", "has space", "x" * 129, "bad,key"])
def test_invalid_idempotency_key(client: TestClient, key: str) -> None:
    result = client.post("/v1/transactions", content=b"\xa0", headers={"Idempotency-Key": key})
    assert result.status_code == 400
    assert result.json()["error"]["code"] == "INVALID_ARGUMENT"


def test_duplicate_idempotency_headers(client: TestClient) -> None:
    result = client.post("/v1/transactions", content=b"\xa0",
                         headers=[("Idempotency-Key", "one"), ("Idempotency-Key", "two")])
    assert result.status_code == 400
    assert result.json()["error"]["code"] == "INVALID_ARGUMENT"


def test_keyed_invalid_transaction_does_not_reserve_key(client: TestClient, setup) -> None:
    headers = {"Idempotency-Key": "recoverable"}
    result = client.post("/v1/transactions", content=b"\xa0", headers=headers)
    assert result.status_code == 400
    assert result.json()["error"]["code"] == "INVALID_SCHEMA"
    _, keys = setup
    key = keys["funder"]
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="transfer",
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=1000,
        payload={"asset": "arce:devnet", "to": key.address, "amount": 42},
    )
    tx.sign(key)
    assert client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()), headers=headers).status_code == 202


def test_idempotency_auth_scope(setup) -> None:
    node, keys = setup
    key = keys["funder"]
    client = TestClient(create_app(node, ApiConfig(api_keys={"one": ["write"], "two": ["write"]})))
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="transfer",
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=1000,
        payload={"asset": "arce:devnet", "to": key.address, "amount": 42},
    )
    tx.sign(key)
    raw = cbor.encode(tx.to_cbor())
    headers = {"Idempotency-Key": "shared", "Authorization": "Bearer one"}
    assert client.post("/v1/transactions", content=raw, headers=headers).status_code == 202
    node.produce_block(now + 1)
    assert client.post("/v1/transactions", content=raw, headers={"Idempotency-Key": "shared"}).status_code == 401
    headers["Authorization"] = "Bearer two"
    # Another principal must not retrieve the first principal's cached receipt.
    assert client.post("/v1/transactions", content=raw, headers=headers).status_code == 400
    headers["Authorization"] = "Bearer one"
    assert client.post("/v1/transactions", content=raw, headers=headers).status_code == 200


def test_mempool_conflict_does_not_reserve_key(client, setup) -> None:
    node, keys = setup
    key = keys["funder"]
    now = int(time.time())
    tx = types.Tx(version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="transfer",
                  signer=key.address, nonce=0, created_at=now, expires_at=now+3600,
                  fee_asset="arce:devnet", max_fee=1000,
                  payload={"asset": "arce:devnet", "to": key.address, "amount": 42})
    tx.sign(key)
    assert client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()), headers={"Idempotency-Key": "first"}).status_code == 202
    tx.payload["amount"] = 43
    tx.signatures.clear()
    tx.sign(key)
    rejected = client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()), headers={"Idempotency-Key": "second"})
    assert rejected.status_code == 409, rejected.text
    assert rejected.json()["error"]["code"] == "MEMPOOL_CONFLICT"
    node.produce_block(now+1)
    tx.nonce = 1
    tx.signatures.clear()
    tx.sign(key)
    assert client.post("/v1/transactions", content=cbor.encode(tx.to_cbor()), headers={"Idempotency-Key": "second"}).status_code == 202


def test_idempotency_expiry_and_capacity(setup, monkeypatch) -> None:
    from arne import api

    node, keys = setup
    key = keys["funder"]
    client = TestClient(create_app(node))
    monkeypatch.setattr(api, "IDEMPOTENCY_LIMIT", 1)
    monkeypatch.setattr(api, "IDEMPOTENCY_TTL", -1)
    now = int(time.time())

    def raw(nonce: int) -> bytes:
        tx = types.Tx(
            version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type="transfer",
            signer=key.address, nonce=nonce, created_at=now, expires_at=now + 3600,
            fee_asset="arce:devnet", max_fee=1000,
            payload={"asset": "arce:devnet", "to": key.address, "amount": 42},
        )
        tx.sign(key)
        return cbor.encode(tx.to_cbor())

    headers = {"Idempotency-Key": "expiring"}
    assert client.post("/v1/transactions", content=raw(0), headers=headers).status_code == 202
    node.produce_block(now + 1)
    monkeypatch.setattr(api, "IDEMPOTENCY_TTL", 24 * 3600)
    assert client.post("/v1/transactions", content=raw(1), headers=headers).status_code == 202
    result = client.post("/v1/transactions", content=raw(2), headers={"Idempotency-Key": "new-key"})
    assert result.status_code == 503
    assert result.json()["error"]["code"] == "IDEMPOTENCY_FULL"
    # Existing retries must still work when full, without eviction.
    assert client.post("/v1/transactions", content=raw(1), headers=headers).status_code == 202


def test_json_rpc(client: TestClient, setup) -> None:
    node, keys = setup
    funder = keys["funder"]
    single = client.post("/rpc", json={
        "jsonrpc": "2.0", "id": "a", "method": "arne_status", "params": {},
    }).json()
    assert single["id"] == "a" and single["result"]["network"] == NETWORK

    balance = client.post("/rpc", json={
        "jsonrpc": "2.0", "id": 1, "method": "arne_getBalance",
        "params": {"address": funder.address, "asset": "arce:devnet"},
    }).json()
    assert balance["result"] > 0

    batch = client.post("/rpc", json=[
        {"jsonrpc": "2.0", "id": 1, "method": "arne_blockNumber"},
        {"jsonrpc": "2.0", "id": 2, "method": "arne_listAssets"},
        {"jsonrpc": "2.0", "method": "arne_blockNumber"},  # notification
    ]).json()
    assert [item["id"] for item in batch] == [1, 2]
    assert batch[0]["result"] == 1
    assert "arce:devnet" in batch[1]["result"]

    missing = client.post("/rpc", json={
        "jsonrpc": "2.0", "id": 3, "method": "arne_nope",
    }).json()
    assert missing["error"]["code"] == -32601
    bad = client.post("/rpc", content=b"not json").json()
    assert bad["error"]["code"] == -32700
    assert client.post("/rpc", json={"jsonrpc": "1.0", "id": 4, "method": "arne_status"}).json()["error"]["code"] == -32600
    assert client.post("/rpc", json={"jsonrpc": "2.0", "method": "arne_status"}).status_code == 204


def test_api_key_scopes(setup) -> None:
    node, keys = setup
    app = create_app(node, ApiConfig(
        devnet=False, api_keys={"read-key": ["read"], "write-key": ["write"]}
    ))
    client = TestClient(app)
    assert client.get("/v1/status").status_code == 200
    assert client.post("/v1/transactions", content=b"\xa0").status_code == 401
    response = client.post(
        "/v1/transactions", content=b"\xa0",
        headers={"Authorization": "Bearer read-key"},
    )
    assert response.status_code == 403
    assert client.post("/v1/faucet", json={"address": "x"}).status_code == 401


def test_faucet_disabled_outside_devnet(setup) -> None:
    node, _ = setup
    client = TestClient(create_app(node, ApiConfig(devnet=False)))
    assert client.post("/v1/faucet", json={"address": "x"}).status_code == 404


def test_event_stream_replay_and_validation(client: TestClient, setup) -> None:
    node, keys = setup
    with client.stream("GET", "/v1/events?from=1") as response:
        lines: list[str] = []
        for line in response.iter_lines():
            lines.append(line)
            if line == "" and "event: block" in lines:
                break
    body = "\n".join(lines)
    assert "id: 1" in body and "event: block" in body

    key = keys["funder"]
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
        signer=key.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": key.address, "amount": 5},
    )
    tx.sign(key)
    assert client.post("/v1/transactions", content=cbor.encode(tx.to_cbor())).status_code == 202
    node.produce_block(now + 1)

    with client.stream("GET", "/v1/events?stream=transactions&from=1") as response:
        lines = []
        for line in response.iter_lines():
            lines.append(line)
            if line == "" and "event: transaction" in lines:
                break
    body = "\n".join(lines)
    assert "id: 2-0" in body or "id: 1-0" in body
    assert tx.hash() in body

    assert client.get("/v1/events?stream=messages").status_code == 400
    assert client.get("/v1/events?from=abc").status_code == 400


def test_event_stream_delivers_live_blocks(client: TestClient, setup) -> None:
    node, _ = setup
    with client.stream("GET", "/v1/events?from=1") as response:
        lines: list[str] = []
        produced = False
        for line in response.iter_lines():
            lines.append(line)
            if line == "" and "event: block" in lines and not produced:
                node.produce_block(int(time.time()) + 1)
                produced = True
            if line == "" and "id: 2" in lines:
                break
    assert "id: 2" in "\n".join(lines)


def test_quiet_transaction_stream_heartbeats(client: TestClient, setup, monkeypatch) -> None:
    node, _ = setup
    monkeypatch.setattr(api_module, "HEARTBEAT_EVERY", 0.0)
    seen = threading.Event()

    # Blocks keep coming until the stream has seen one: on a busy computer it can
    # connect late, and would wait forever for a block made before that.
    def produce() -> None:
        at = int(time.time())
        while not seen.wait(0.1):
            at += 1
            node.produce_block(at)

    producer = threading.Thread(target=produce, daemon=True)
    producer.start()
    try:
        with client.stream("GET", "/v1/events?stream=transactions") as response:
            assert response.headers["x-accel-buffering"] == "no"
            frames: list[list[str]] = [[]]
            for line in response.iter_lines():
                if line:
                    frames[-1].append(line)
                elif frames[-1]:
                    if len(frames) == 2:
                        break
                    frames.append([])
    finally:
        seen.set()
        producer.join()
    # The stream opens with a retry frame so browsers report it open at once.
    assert frames[0] == ["retry: 3000"]
    lines = frames[1]
    assert lines[0] == "event: heartbeat"
    assert lines[1].startswith('data: {"height": ')
    # No id: a heartbeat must never move the client's cursor.
    assert not any(line.startswith("id:") for line in lines)


def test_idempotent_writes(setup) -> None:
    node, _ = setup
    app = create_app(node, ApiConfig(api_keys={"operator-key": ["admin"]}, devnet=True))
    client = TestClient(app)
    headers = {
        "Authorization": "Bearer operator-key", "Idempotency-Key": "produce-once",
    }
    first = client.post("/v1/blocks/produce", headers=headers)
    assert first.status_code == 200
    height = node.status()["height"]

    retry = client.post("/v1/blocks/produce", headers=headers)
    assert retry.status_code == first.status_code
    assert retry.json() == first.json()
    assert retry.headers["Idempotent-Replay"] == "true"
    assert node.status()["height"] == height  # no second block

    conflict = client.post(
        "/v1/faucet", headers=headers, json={"address": "arce-devnet1someone"}
    )
    assert conflict.status_code == 409
    assert conflict.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"

    invalid = client.post(
        "/v1/blocks/produce",
        headers={"Authorization": "Bearer operator-key", "Idempotency-Key": "has space"},
    )
    assert invalid.status_code == 400
    assert invalid.json()["error"]["code"] == "INVALID_ARGUMENT"


def test_block_plan_builds_on_earlier_transactions() -> None:
    node, keys = make_node()
    funder, faucet = keys["funder"], keys["faucet"]
    balance = node.state.balance(funder.address, "arce:devnet")
    now = int(time.time())

    def send(nonce: int, amount: int) -> str:
        tx = types.Tx(
            version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
            signer=funder.address, nonce=nonce, created_at=now, expires_at=now + 600,
            fee_asset="arce:devnet", max_fee=10_000,
            payload={"asset": "arce:devnet", "to": faucet.address, "amount": amount},
        )
        tx.sign(funder)
        return node.submit_tx(cbor.encode(tx.to_cbor()))

    first, second = send(0, 10), send(1, 10)
    # Admitted against current state, but the first two leave too little.
    send(2, balance - 3000)
    block = node.produce_block(now)
    assert block.tx_hashes == [first, second]
    # The third may still succeed after a top-up, so it waits until it expires.
    assert node.status()["mempool"] == 1
    node.produce_block(now + 601)
    assert node.status()["mempool"] == 0


def _rpc_transfer(funder, nonce: int = 0):
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
        signer=funder.address, nonce=nonce, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 1},
    )
    tx.sign(funder)
    return tx, base64.b64encode(cbor.encode(tx.to_cbor())).decode()


def _rpc_call(client: TestClient, tx_text: str, token: str = ""):
    headers = {"Authorization": "Bearer " + token} if token else {}
    request = {
        "jsonrpc": "2.0", "id": 1, "method": "arne_sendRawTransaction",
        "params": {"tx": tx_text},
    }
    response = client.post("/rpc", json=request, headers=headers)
    if response.status_code == 204:
        return response, None
    return response, response.json().get("error")


def test_rpc_submit_authorization(tmp_path) -> None:
    # Anonymous and read-only keys are refused by the API key check.
    for token, code in (("", "UNAUTHORIZED"), ("read-key", "FORBIDDEN")):
        node, keys = make_node()
        app = create_app(node, ApiConfig(
            devnet=True, api_keys={"read-key": ["read"], "write-key": ["write"]},
        ))
        client = TestClient(app)
        _, tx_text = _rpc_transfer(keys["funder"])
        response, error = _rpc_call(client, tx_text, token)
        assert response.status_code == 200
        assert error is not None and error["code"] == -32001
        assert error["data"] == code
        assert node.status()["mempool"] == 0

    node, keys = make_node()
    client = TestClient(create_app(node, ApiConfig(
        devnet=True, api_keys={"read-key": ["read"], "write-key": ["write"]},
    )))
    tx, tx_text = _rpc_transfer(keys["funder"])
    response, error = _rpc_call(client, tx_text, "write-key")
    assert error is None and response.json()["result"] == tx.hash()
    assert node.status()["mempool"] == 1

    # Workspace roles: a denial is audited with target /rpc, an acceptance with the hash.
    ws = Workspace(
        {"alice": OWNER, "bob": ADMIN, "dave": AUDITOR},
        {"key-alice": "alice", "key-bob": "bob", "key-dave": "dave"},
        audit_path=str(tmp_path / "audit.jsonl"),
    )
    node, keys = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True, workspace=ws)))
    _, tx_text = _rpc_transfer(keys["funder"])
    _, error = _rpc_call(client, tx_text, "key-dave")
    assert error is not None and error["code"] == -32001 and error["data"] == "FORBIDDEN"
    assert node.status()["mempool"] == 0
    assert any(
        e["actor"] == "dave" and e["action"] == "payment.write"
        and e["target"] == "/rpc" and e["result"] == "denied"
        for e in ws.entries()
    )
    tx, tx_text = _rpc_transfer(keys["funder"])
    response, error = _rpc_call(client, tx_text, "key-bob")
    assert error is None and response.json()["result"] == tx.hash()
    assert node.status()["mempool"] == 1
    assert any(
        e["actor"] == "bob" and e["action"] == "payment.write"
        and e["target"] == tx.hash() and e["result"] == "accepted"
        for e in ws.entries()
    )

    # A mixed anonymous batch decides authorization per call.
    node, keys = make_node()
    client = TestClient(create_app(node, ApiConfig(
        devnet=True, api_keys={"write-key": ["write"]},
    )))
    _, tx_text = _rpc_transfer(keys["funder"])
    response = client.post("/rpc", json=[
        {"jsonrpc": "2.0", "id": 1, "method": "arne_blockNumber", "params": {}},
        {"jsonrpc": "2.0", "id": 2, "method": "arne_sendRawTransaction",
         "params": {"tx": tx_text}},
    ])
    items = response.json()
    assert "result" in items[0]
    assert items[1]["error"]["code"] == -32001
    assert items[1]["error"]["data"] == "UNAUTHORIZED"
    assert node.status()["mempool"] == 0

    # A notification returns 204 and submits nothing when unauthorized.
    response = client.post("/rpc", json={
        "jsonrpc": "2.0", "method": "arne_sendRawTransaction",
        "params": {"tx": tx_text},
    })
    assert response.status_code == 204
    assert node.status()["mempool"] == 0

    # Open devnet accepts the submission without a credential.
    node, keys = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    tx, tx_text = _rpc_transfer(keys["funder"])
    response, error = _rpc_call(client, tx_text)
    assert error is None and response.json()["result"] == tx.hash()
    assert node.status()["mempool"] == 1


def test_rpc_batch_rate_limit(monkeypatch) -> None:
    frozen = 1000.0

    class FrozenLimiter(api_module.RateLimiter):
        def __init__(self, rate: int) -> None:
            super().__init__(rate, burst=3, now=lambda: frozen)

    monkeypatch.setattr(api_module, "RateLimiter", FrozenLimiter)
    node, keys = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True, rate_limit=1)))
    funder = keys["funder"]
    batch = []
    for nonce in range(5):
        _, tx_text = _rpc_transfer(funder, nonce)
        batch.append({
            "jsonrpc": "2.0", "id": nonce + 1, "method": "arne_sendRawTransaction",
            "params": {"tx": tx_text},
        })
    response = client.post("/rpc", json=batch)
    assert response.status_code == 200
    items = response.json()
    assert len(items) == 5
    for item in items[:3]:
        assert item["error"] is None if "error" in item else True
    for item in items[3:]:
        assert item["error"]["code"] == -32001
        assert item["error"]["data"] == "RATE_LIMITED"
    assert node.status()["mempool"] == 3


def test_host_check() -> None:
    """Mirrors TestAllowed and TestHostCheck in Go."""
    node, _ = make_node()

    def allowed(host: str, server: str, **cfg) -> bool:
        client = TestClient(create_app(node, ApiConfig(**cfg)), base_url=f"http://{server}")
        response = client.get("/v1/status", headers={"Host": host})
        if response.status_code == 403:
            assert response.json()["error"]["code"] == "HOST_REJECTED"
        return response.status_code == 200

    origins = ["https://node.example", "https://arne.default.svc"]
    cases = {
        True: [
            "127.0.0.1:8080", "[::1]:8080", "[::1]", "localhost:8080", "localhost.",
            "app.localhost", "node.localhost:8080", "Node.Example", "node.example:8443",
            "arne.default.svc:8080", "",
        ],
        False: [
            "node:8080", "evil.local", "other.default.svc",
            "arne.default.svc.cluster.local.:8080", "host.docker.internal:8080",
            "evil.example:8080", "127.0.0.1.evil.example", "localhost.evil.example",
            "evil.example.", "evil.svc.example", "node.example.evil.test", "arne.default",
            "evil@localhost", "localhost/evil.example", "localhost#.evil.example",
        ],
    }
    for want, hosts in cases.items():
        for host in hosts:
            for server in ("127.0.0.1", "10.0.0.5"):
                assert allowed(host, server, allowed_origins=origins) == want, (host, server)
    assert not allowed("evil.example", "10.0.0.5", devnet=True)
    assert allowed("evil.example", "10.0.0.5", api_keys={"operator-key": ["admin"]})


def test_origin_check() -> None:
    def new_client():
        node, keys = make_node()
        app = create_app(node, ApiConfig(
            devnet=True, allowed_origins=["https://allowed.example"],
        ))
        return TestClient(app), node, keys

    client, node, keys = new_client()
    body = json.dumps({"address": keys["recipient"].address})
    response = client.post(
        "/v1/faucet", content=body,
        headers={"Origin": "https://evil.example", "Content-Type": "text/plain"},
    )
    assert response.status_code == 403
    assert response.json()["error"]["code"] == "ORIGIN_REJECTED"
    assert node.status()["mempool"] == 0

    response = client.post("/rpc", json={"jsonrpc": "2.0", "id": 1, "method": "arne_blockNumber"},
                           headers={"Origin": "null"})
    assert response.status_code == 403
    assert response.json()["error"]["code"] == "ORIGIN_REJECTED"

    for headers in (
        {"Origin": "http://testserver"},
        {"Origin": "https://allowed.example"},
        {"Origin": "https://testserver", "X-Forwarded-Proto": "https"},
        {},
    ):
        client, node, keys = new_client()
        response = client.post(
            "/v1/faucet", json={"address": keys["recipient"].address}, headers=headers,
        )
        assert response.status_code == 202, (headers, response.text)

    # A refused keyed write reserves nothing.
    client, node, keys = new_client()
    body = json.dumps({"address": keys["recipient"].address})
    headers = {"Origin": "https://evil.example", "Idempotency-Key": "origin-key"}
    response = client.post("/v1/faucet", content=body, headers=headers)
    assert response.status_code == 403
    assert node.status()["mempool"] == 0
    retry = client.post("/v1/faucet", content=body, headers={"Idempotency-Key": "origin-key"})
    assert retry.status_code == 202
    assert retry.headers.get("Idempotent-Replay") != "true"

    response = client.get("/v1/status", headers={"Origin": "https://evil.example"})
    assert response.status_code == 200


def test_admin_requires_credentials_outside_devnet() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=False)))
    response = client.post("/v1/blocks/produce")
    assert response.status_code == 401
    assert response.json()["error"]["code"] == "AUTH_REQUIRED"
    assert node.status()["height"] == 0

    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    response = client.post("/v1/blocks/produce")
    assert response.status_code == 200
    assert node.status()["height"] == 1


async def _asgi_call(app, method, path, chunks, headers=None):
    raw_headers = {"host": "testserver"}
    if headers:
        raw_headers.update({key.lower(): value for key, value in headers.items()})
    scope = {
        "type": "http", "asgi": {"version": "3.0"}, "http_version": "1.1",
        "method": method, "scheme": "http", "path": path, "raw_path": path.encode(),
        "query_string": b"", "root_path": "",
        "headers": [(k.encode(), str(v).encode()) for k, v in raw_headers.items()],
        "client": ("127.0.0.1", 12345), "server": ("testserver", 80),
    }
    queue = list(chunks)
    received = 0

    async def receive():
        nonlocal received
        if not queue:
            return {"type": "http.disconnect"}
        body = queue.pop(0)
        received += 1
        return {"type": "http.request", "body": body, "more_body": bool(queue)}

    sent = []

    async def send(message):
        sent.append(message)

    await app(scope, receive, send)
    status = 0
    response_headers = {}
    body = b""
    for message in sent:
        if message["type"] == "http.response.start":
            status = message["status"]
            response_headers = {
                k.decode().lower(): v.decode() for k, v in message.get("headers", [])
            }
        elif message["type"] == "http.response.body":
            body += message.get("body", b"")
    return status, response_headers, body, received


@pytest.mark.parametrize(
    "path,headers",
    [
        ("/rpc", {}),
        ("/v1/transactions", {}),
        ("/v1/faucet", {"idempotency-key": "body-limit"}),
    ],
)
def test_body_limit(path, headers, setup) -> None:
    node, _ = setup
    app = create_app(node, ApiConfig(devnet=True))
    chunk = b"x" * (api_module.MAX_BODY // 2)
    status, _, body, received = asyncio.run(
        _asgi_call(app, "POST", path, [chunk, chunk, chunk], headers)
    )
    assert status == 413 and b"BODY_TOO_LARGE" in body
    assert received <= 3

    status, _, body, received = asyncio.run(_asgi_call(
        app, "POST", path, [b"x"],
        {**headers, "content-length": str(api_module.MAX_BODY + 1)},
    ))
    assert status == 413 and b"BODY_TOO_LARGE" in body
    assert received == 0

    status, _, _, received = asyncio.run(_asgi_call(
        app, "POST", path, [b"x" * api_module.MAX_BODY], headers,
    ))
    assert status != 413 and received >= 1


def test_keyed_write_screens_before_body(monkeypatch) -> None:
    node, keys = make_node()
    app = create_app(node, ApiConfig(
        devnet=True, api_keys={"key-one": ["write"]},
    ))
    body = json.dumps({"address": keys["recipient"].address}).encode()
    status, _, response, received = asyncio.run(_asgi_call(
        app, "POST", "/v1/faucet", [body], {"idempotency-key": "screen-1"},
    ))
    assert status == 401 and b"UNAUTHORIZED" in response
    assert received == 0
    status, headers, response, _ = asyncio.run(_asgi_call(
        app, "POST", "/v1/faucet", [body],
        {"idempotency-key": "screen-1", "authorization": "Bearer key-one"},
    ))
    assert status == 202, response
    assert headers.get("idempotent-replay") != "true"
    status, _, response, received = asyncio.run(_asgi_call(
        app, "POST", "/v1/faucet", [body],
        {"idempotency-key": "raw-key", "authorization": "key-one"},
    ))
    assert status == 401 and b"UNAUTHORIZED" in response
    assert received == 0

    frozen = 1000.0
    instances: list[api_module.RateLimiter] = []

    class FrozenLimiter(api_module.RateLimiter):
        def __init__(self, rate: int) -> None:
            super().__init__(rate, burst=2, now=lambda: frozen)
            instances.append(self)

    monkeypatch.setattr(api_module, "RateLimiter", FrozenLimiter)
    node2, _ = make_node()
    app2 = create_app(node2, ApiConfig(devnet=True, rate_limit=1))
    for key in ("budget-1", "budget-2"):
        status, _, response, _ = asyncio.run(_asgi_call(
            app2, "POST", "/v1/blocks/produce", [b""], {"idempotency-key": key},
        ))
        assert status == 200, response
    status, _, response, received = asyncio.run(_asgi_call(
        app2, "POST", "/v1/blocks/produce", [b""], {"idempotency-key": "budget-3"},
    ))
    assert status == 429 and b"RATE_LIMITED" in response
    assert received == 0
    instances[0]._buckets.clear()
    status, _, response, _ = asyncio.run(_asgi_call(
        app2, "POST", "/v1/blocks/produce", [b""], {"idempotency-key": "budget-3"},
    ))
    assert status == 200, response


def test_rate_limiter_evicts_idle() -> None:
    now = 1000.0
    limiter = api_module.RateLimiter(10, burst=10, now=lambda: now)
    for i in range(1000):
        assert limiter.allow(f"ip-{i}")
    now += 2.0
    assert limiter.allow("ip-500")
    assert len(limiter._buckets) == 1


def test_rate_limiter_cap() -> None:
    limiter = api_module.RateLimiter(1, burst=2, now=lambda: 1000.0)
    for i in range(70000):
        assert limiter.allow(f"ip-{i}")
    assert len(limiter._buckets) <= 65536
    assert limiter.allow("late")


def test_rate_limiter_keeps_active_client_limited() -> None:
    limiter = api_module.RateLimiter(1, burst=2, now=lambda: 1000.0)
    assert limiter.allow("attacker")
    assert limiter.allow("attacker")
    assert not limiter.allow("attacker")
    for i in range(100):
        assert limiter.allow(f"client-{i}")
    assert not limiter.allow("attacker")
