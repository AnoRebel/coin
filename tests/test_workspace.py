"""Workspace roles, permissions, audit logging, and HTTP enforcement."""

from __future__ import annotations

import json
import time
from pathlib import Path

import pytest
from arne import cbor, types
from arne import channel as messaging
from arne import workspace as ws_module
from arne.api import ApiConfig, create_app
from arne.workspace import (
    AUDITOR,
    MEMBER,
    OWNER,
    PAYMENT_READ,
    PAYMENT_WRITE,
    Forbidden,
    LastOwner,
    Workspace,
)
from fastapi.testclient import TestClient
from test_api import NETWORK, make_node

KEYS = {"key-alice": "alice", "key-bob": "bob", "key-carol": "carol", "key-dave": "dave"}


def make_workspace(tmp_path: Path) -> Workspace:
    return Workspace(
        {"alice": OWNER, "bob": MEMBER, "carol": MEMBER, "dave": AUDITOR},
        KEYS,
        audit_path=str(tmp_path / "audit.jsonl"),
    )


def test_roles_and_enforcement(tmp_path: Path) -> None:
    ws = make_workspace(tmp_path)
    assert ws.authorize("dave", PAYMENT_READ)
    assert not ws.authorize("dave", PAYMENT_WRITE)
    with pytest.raises(Forbidden):
        ws.remove("carol", "bob")
    entries = ws.entries()
    assert entries[-1]["actor"] == "carol" and entries[-1]["result"] == "denied"

    ws.set_role("alice", "bob", "admin")
    with pytest.raises(Forbidden):
        ws.remove("bob", "alice")
    with pytest.raises(LastOwner):
        ws.remove("alice", "alice")
    ws.remove("bob", "carol")
    assert ws.role_of("carol") is None


def test_audit_persists(tmp_path: Path) -> None:
    path = tmp_path / "workspace.json"
    path.write_text(json.dumps({"members": {"alice": OWNER}, "principals": {"k": "alice"}}))
    ws = Workspace.load(str(path))
    ws.audit("alice", PAYMENT_WRITE, "abc", "accepted")
    ws.set_role("alice", "bob", MEMBER)

    again = Workspace.load(str(path))
    assert again.role_of("bob") == MEMBER
    assert [e["seq"] for e in again.entries()] == [1, 2]
    assert again.entries(after=1)[0]["target"] == "bob"


def test_http_enforcement(tmp_path: Path) -> None:
    node, keys = make_node()
    node.produce_block(int(time.time()))
    ws = make_workspace(tmp_path)
    client = TestClient(create_app(node, ApiConfig(devnet=True, workspace=ws)))
    owner = {"Authorization": "Bearer key-alice"}
    member = {"Authorization": "Bearer key-carol"}
    admin = {"Authorization": "Bearer key-bob"}
    auditor = {"Authorization": "Bearer key-dave"}

    assert client.get("/v1/workspace").status_code == 401
    me = client.get("/v1/workspace", headers=member).json()
    assert me["actor"] == "carol" and me["role"] == MEMBER
    assert client.get("/v1/transfers/missing", headers=auditor).status_code == 404
    assert client.get("/v1/workspace/audit", headers=auditor).status_code == 200
    assert client.post("/v1/transactions", headers=auditor, content=b"\xa0").status_code == 403
    assert client.put("/v1/workspace/members/bob", headers=member, json={"role": "admin"}).status_code == 403
    assert client.put("/v1/workspace/members/bob", headers=owner, json={"role": "admin"}).status_code == 200
    assert client.delete("/v1/workspace/members/bob", headers=member).status_code == 403
    assert client.delete("/v1/workspace/members/carol", headers=admin).status_code == 204

    funder = keys["funder"]
    now = int(time.time())
    tx = types.Tx(
        version=1, network=NETWORK, chain=types.chain_id(NETWORK),
        tx_type=types.TX_TRANSFER, signer=funder.address, nonce=0,
        created_at=now, expires_at=now + 3600, fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 42},
    )
    tx.sign(funder)
    accepted = client.post("/v1/transactions", headers=admin, content=cbor.encode(tx.to_cbor()))
    assert accepted.status_code == 202, accepted.text

    audit = client.get("/v1/workspace/audit", headers=owner).json()["items"]
    assert any(e["actor"] == "carol" and e["result"] == "denied" for e in audit)
    assert any(e["actor"] == "dave" and e["result"] == "denied" for e in audit)
    assert any(e["actor"] == "bob" and e["action"] == PAYMENT_WRITE for e in audit)
    assert all(not e["actor"].startswith("key-") for e in audit)


def test_message_stream_requires_channel_read(tmp_path: Path, monkeypatch) -> None:
    node, _ = make_node()
    node.produce_block(int(time.time()))
    ws = make_workspace(tmp_path)
    store = messaging.Store(retention=3600)
    store.publish(messaging.Message(
        channel="team", sender="alice", client_id="one", text="hi",
    ))
    client = TestClient(create_app(node, ApiConfig(
        devnet=True, workspace=ws, channels=store,
    )))
    url = "/v1/events?stream=messages&channel=team"

    anonymous = client.get(url)
    assert anonymous.status_code == 401
    assert "event: message" not in anonymous.text

    monkeypatch.setitem(
        ws_module.PERMISSIONS, ws_module.MEMBER, frozenset({ws_module.PAYMENT_READ}),
    )
    denied = client.get(url, headers={"Authorization": "Bearer key-carol"})
    assert denied.status_code == 403
    assert denied.json()["error"]["code"] == "FORBIDDEN"
    assert any(
        e["actor"] == "carol" and e["action"] == ws_module.CHANNEL_READ
        and e["target"] == "team" and e["result"] == "denied"
        for e in ws.entries()
    )

    with client.stream(
        "GET", url, headers={"Authorization": "Bearer key-alice"},
    ) as allowed:
        assert allowed.status_code == 200
        found = False
        for line in allowed.iter_lines():
            if line == "event: message":
                found = True
                break
        assert found

    open_node, _ = make_node()
    open_node.produce_block(int(time.time()))
    open_client = TestClient(create_app(open_node, ApiConfig(
        devnet=True, channels=store,
    )))
    with open_client.stream("GET", url) as streamed:
        assert streamed.status_code == 200
        found = False
        for line in streamed.iter_lines():
            if line == "event: message":
                found = True
                break
        assert found


def test_workspace_token_still_writes_when_api_keys_are_configured(tmp_path: Path) -> None:
    node, _ = make_node()
    node.produce_block(int(time.time()))
    ws = make_workspace(tmp_path)
    client = TestClient(create_app(node, ApiConfig(
        devnet=True, workspace=ws, api_keys={"service-key": ["read"]},
    )))
    # A read-only API key still cannot write, but a workspace principal can.
    assert client.post(
        "/v1/transactions",
        headers={"Authorization": "Bearer service-key"},
        content=b"\xa0",
    ).status_code == 403
    response = client.post(
        "/v1/transactions",
        headers={"Authorization": "Bearer key-alice"},
        content=b"\xa0",
    )
    assert response.status_code == 400, response.text
