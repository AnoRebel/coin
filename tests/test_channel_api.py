"""Channel message REST surface and workspace sender binding."""

from __future__ import annotations

from arne.api import ApiConfig, create_app
from arne.workspace import MEMBER, OWNER, Workspace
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
