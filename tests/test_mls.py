"""Epoch-rotation group messaging: library and HTTP surface."""

from __future__ import annotations

import base64

import pytest
from arne import mls
from arne.api import ApiConfig, create_app
from arne.workspace import MEMBER, OWNER, Workspace
from fastapi.testclient import TestClient
from test_api import make_node


def _group() -> tuple[mls.Group, bytes, bytes, bytes]:
    """A two-member group plus the seeds needed to apply commits."""
    alice, alice_seed, alice_memo = mls.generate_member("alice")
    bob, _, bob_memo = mls.generate_member("bob")
    return mls.new("team", [alice, bob]), alice_seed, alice_memo, bob_memo


def test_epoch_rotation_keeps_old_history_readable() -> None:
    group, alice_seed, alice_memo, bob_memo = _group()
    bob_view = mls.join(group.welcome("bob"), "bob", bob_memo)

    sealed = group.seal(b"before")
    commit = group.commit(mls.ADD, mls.generate_member("carol")[0], mls.Signer("alice", alice_seed))
    group.apply(commit, "alice", alice_memo)

    assert group.epoch == 1
    assert group.open(sealed) == b"before"
    assert bob_view.epoch == 0
    bob_view.apply(commit, "bob", bob_memo)
    assert bob_view.epoch == 1


def test_removed_member_cannot_apply_the_removal() -> None:
    group, alice_seed, alice_memo, bob_memo = _group()
    bob_view = mls.join(group.welcome("bob"), "bob", bob_memo)

    removal = group.commit(mls.REMOVE, mls.Member("bob", b"", b""), mls.Signer("alice", alice_seed))
    group.apply(removal, "alice", alice_memo)

    with pytest.raises(mls.MlsError) as caught:
        bob_view.apply(removal, "bob", bob_memo)
    assert caught.value.code == mls.NOT_MEMBER


def test_commit_signature_is_checked() -> None:
    group, alice_seed, alice_memo, bob_memo = _group()

    tampered = group.commit(
        mls.ADD, mls.generate_member("carol")[0], mls.Signer("alice", alice_seed)
    )
    tampered.epoch = 7  # changes the signed body
    with pytest.raises(mls.MlsError) as caught:
        group.apply(tampered, "alice", alice_memo)
    assert caught.value.code == mls.STALE

    forged = group.commit(mls.ADD, mls.generate_member("dave")[0], mls.Signer("alice", alice_seed))
    forged.sig = b"\x00" * 64
    with pytest.raises(mls.MlsError) as caught:
        group.apply(forged, "alice", bob_memo)
    assert caught.value.code == mls.SIGNATURE


def test_group_endpoints_round_trip() -> None:
    node, _ = make_node()
    client = TestClient(create_app(node, ApiConfig(devnet=True)))

    created = client.post("/v1/channels/team/group", json={"members": ["bob", "alice"]})
    assert created.status_code == 200
    body = created.json()
    assert body["epoch"] == 0
    assert [m["id"] for m in body["members"]] == ["alice", "bob"]
    assert all(len(m["identity"]) == 64 for m in body["members"])

    duplicate = client.post("/v1/channels/team/group", json={"members": ["alice"]})
    assert duplicate.status_code == 409
    assert duplicate.json()["error"]["code"] == "GROUP_EXISTS"

    missing = client.get("/v1/channels/other/group")
    assert missing.status_code == 404
    assert missing.json()["error"]["code"] == "GROUP_NOT_FOUND"

    sealed = client.post(
        "/v1/channels/team/group/seal",
        json={"plaintext": base64.b64encode(b"hello team").decode()},
    )
    assert sealed.status_code == 200 and sealed.json()["epoch"] == 0
    opened = client.post(
        "/v1/channels/team/group/open",
        json={"ciphertext": sealed.json()["ciphertext"]},
    )
    assert base64.b64decode(opened.json()["plaintext"]) == b"hello team"

    added = client.post(
        "/v1/channels/team/group/commits",
        json={"action": "add", "member": "carol", "signer": "alice"},
    )
    assert added.status_code == 200 and added.json()["epoch"] == 1
    assert [m["id"] for m in added.json()["members"]] == ["alice", "bob", "carol"]

    removed = client.post(
        "/v1/channels/team/group/commits",
        json={"action": "remove", "member": "carol", "signer": "alice"},
    )
    assert removed.status_code == 200 and removed.json()["epoch"] == 2
    assert [m["id"] for m in removed.json()["members"]] == ["alice", "bob"]

    stranger = client.post(
        "/v1/channels/team/group/commits",
        json={"action": "remove", "member": "bob", "signer": "nobody"},
    )
    assert stranger.status_code == 403
    assert stranger.json()["error"]["code"] == "NOT_GROUP_MEMBER"

    assert client.post("/v1/channels/team/group", json={"members": []}).status_code == 400
    assert client.post("/v1/channels/team/group/seal", json={}).status_code == 400


def test_workspace_signer_cannot_be_spoofed() -> None:
    node, _ = make_node()
    workspace = Workspace(
        {"owner": OWNER, "alice": MEMBER},
        {"owner-key": "owner", "alice-key": "alice"},
    )
    client = TestClient(create_app(node, ApiConfig(devnet=True, workspace=workspace)))
    headers = {"Authorization": "Bearer alice-key"}

    created = client.post(
        "/v1/channels/team/group", json={"members": ["alice", "bob"]}, headers=headers
    )
    assert created.status_code == 200

    spoof = client.post(
        "/v1/channels/team/group/commits",
        json={"action": "remove", "member": "bob", "signer": "bob"},
        headers=headers,
    )
    assert spoof.status_code == 403
    assert spoof.json()["error"]["code"] == "FORBIDDEN"

    own = client.post(
        "/v1/channels/team/group/commits",
        json={"action": "add", "member": "carol"},
        headers=headers,
    )
    assert own.status_code == 200
