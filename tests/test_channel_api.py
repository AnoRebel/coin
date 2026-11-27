"""Channel message REST surface and workspace sender binding."""

from __future__ import annotations

from arne import memo, mls
from arne.api import ApiConfig, create_app
from arne.workspace import MEMBER, OWNER, Workspace
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from fastapi.testclient import TestClient
from test_api import make_node


def test_publish_read_and_retry() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))

    body = {"sender": "alice", "client_id": "m1", "text": "hello"}
    first = client.post("/v1/channels/team/messages", json=body)
    assert first.status_code == 200
    published = first.json()
    assert published["duplicate"] is False
    assert published["message"]["seq"] == 1
    assert published["message"]["id"]

    retry = client.post("/v1/channels/team/messages", json=body)
    assert retry.status_code == 200
    assert retry.json()["duplicate"] is True

    page = client.get("/v1/channels/team/messages")
    assert page.status_code == 200
    assert [item["text"] for item in page.json()["items"]] == ["hello"]
    assert page.json()["next_cursor"] == 1


def test_conflict_and_invalid_cursor() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))

    assert client.post(
        "/v1/channels/team/messages",
        json={"sender": "alice", "client_id": "m1", "text": "hello"},
    ).status_code == 200
    conflict = client.post(
        "/v1/channels/team/messages",
        json={"sender": "alice", "client_id": "m1", "text": "different"},
    )
    assert conflict.status_code == 409
    assert client.get("/v1/channels/team/messages", params={"after": "oops"}).status_code == 422


def test_workspace_sender_cannot_be_spoofed() -> None:
    node, _ = make_node()
    workspace = Workspace(
        {"owner": OWNER, "alice": MEMBER},
        {"owner-key": "owner", "alice-key": "alice"},
    )
    client = TestClient(create_app(node, ApiConfig(devnet=True, workspace=workspace)))
    headers = {"Authorization": "Bearer alice-key"}

    spoof = client.post(
        "/v1/channels/team/messages",
        json={"sender": "bob", "client_id": "m1", "text": "hello"},
        headers=headers,
    )
    assert spoof.status_code == 403

    ok = client.post(
        "/v1/channels/team/messages",
        json={"client_id": "m1", "text": "hello"},
        headers=headers,
    )
    assert ok.status_code == 200
    assert ok.json()["message"]["sender"] == "alice"


def test_message_stream_replays_and_streams_live() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    first = client.post(
        "/v1/channels/team/messages",
        json={"sender": "alice", "client_id": "m1", "text": "one"},
    )
    assert first.status_code == 200

    with client.stream("GET", "/v1/events?stream=messages&channel=team&from=1") as response:
        lines: list[str] = []
        published = False
        for line in response.iter_lines():
            lines.append(line)
            if line == "" and "event: message" in lines and not published:
                retry = client.post(
                    "/v1/channels/team/messages",
                    json={"sender": "alice", "client_id": "m2", "text": "two"},
                )
                assert retry.status_code == 200
                published = True
            if line == "" and "id: 2" in lines:
                break
    body = "\n".join(lines)
    assert "id: 1" in body and "id: 2" in body
    assert '"text": "one"' in body and '"text": "two"' in body


def test_message_stream_validates_channel_and_cursor() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    assert client.get("/v1/events?stream=messages").status_code == 400
    assert client.get("/v1/events?stream=messages&channel=team&from=x").status_code == 400


def _group_actor(member_id: str, byte: int):
    private = Ed25519PrivateKey.from_private_bytes(bytes([byte]) * 32)
    memo_seed = bytes([byte + 1]) * 32
    member = mls.Member(
        member_id, private.public_key().public_bytes_raw(), memo.public_key(memo_seed)
    )
    return private, memo_seed, member


def test_channel_group_document_lifecycle() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))
    alice_private, alice_seed, alice = _group_actor("alice", 1)
    _, bob_seed, bob = _group_actor("bob", 2)
    _, carol_seed, carol = _group_actor("carol", 3)
    group = mls.new("team", [alice, bob])
    document = mls.document_json(group.document())

    created = client.post("/v1/channels/team/group", json=document)
    assert created.status_code == 200
    stored = mls.document_from_json(created.json())
    assert stored.epoch == 0
    assert len(stored.wrapped) == 2
    mls.validate_document(stored)

    assert client.post("/v1/channels/team/group", json=document).status_code == 409
    assert client.post("/v1/channels/other/group", json=document).status_code == 400
    broken = dict(document, wrapped={})
    assert client.post("/v1/channels/team/group", json=broken).status_code == 400

    # A member adds carol; the node verifies the signature and stores the result.
    signer = mls.Signer("alice", alice_private.private_bytes_raw())
    commit = group.commit(mls.ADD, carol, signer)
    outsider = group.commit(mls.ADD, carol, signer)
    outsider.signer = "mallory"
    added = client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(commit)}
    )
    assert added.status_code == 200
    assert added.json()["epoch"] == 1
    assert [item["id"] for item in added.json()["members"]] == ["alice", "bob", "carol"]

    # Replaying the same commit is stale.
    assert client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(commit)}
    ).status_code == 409

    # A signer outside the group is refused.
    assert client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(outsider)}
    ).status_code == 403

    group.apply(commit, "alice", alice_seed)

    # The public document is enough for a member to recover the current epoch.
    fetched = mls.document_from_json(client.get("/v1/channels/team/group").json())
    view = mls.restore(mls.State(fetched), "bob", bob_seed)
    sealed = group.seal(b"hello after add")
    assert view.open(sealed) == b"hello after add"


def test_channel_group_survives_restart(tmp_path) -> None:
    node, _ = make_node()
    config = ApiConfig(devnet=True, groups_dir=str(tmp_path / "groups"))
    client = TestClient(create_app(node, config))
    alice_private, alice_seed, alice = _group_actor("alice", 1)
    _, _, bob = _group_actor("bob", 2)
    group = mls.new("team", [alice, bob])
    assert client.post(
        "/v1/channels/team/group", json=mls.document_json(group.document())
    ).status_code == 200

    restarted = TestClient(create_app(node, config))
    fetched = restarted.get("/v1/channels/team/group")
    assert fetched.status_code == 200
    assert fetched.json()["epoch"] == 0
    assert len(fetched.json()["wrapped"]) == 2

    commit = group.commit(
        mls.ADD, _group_actor("carol", 3)[2], mls.Signer("alice", alice_private.private_bytes_raw())
    )
    assert restarted.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(commit)}
    ).status_code == 200

    again = TestClient(create_app(node, config))
    document = again.get("/v1/channels/team/group").json()
    assert document["epoch"] == 1
    assert [member["id"] for member in document["members"]] == ["alice", "bob", "carol"]
    assert again.get("/v1/channels/other/group").status_code == 404
    group.apply(commit, "alice", alice_seed)
