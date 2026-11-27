"""Epoch-rotation group messaging: library and HTTP surface."""

from __future__ import annotations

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

    group, alice_seed, alice_memo, _ = _group()
    document = mls.document_json(group.document())
    created = client.post("/v1/channels/team/group", json=document)
    assert created.status_code == 200
    body = created.json()
    assert body["epoch"] == 0
    assert [m["id"] for m in body["members"]] == ["alice", "bob"]
    assert len(body["wrapped"]) == 2

    duplicate = client.post("/v1/channels/team/group", json=document)
    assert duplicate.status_code == 409
    assert duplicate.json()["error"]["code"] == "GROUP_EXISTS"

    missing = client.get("/v1/channels/other/group")
    assert missing.status_code == 404
    assert missing.json()["error"]["code"] == "GROUP_NOT_FOUND"

    # The node has no route that seals or opens a message.
    assert client.post("/v1/channels/team/group/seal", json={}).status_code == 404
    assert client.post("/v1/channels/team/group/open", json={}).status_code == 404

    signer = mls.Signer("alice", alice_seed)
    carol = mls.generate_member("carol")[0]
    add = group.commit(mls.ADD, carol, signer)
    added = client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(add)}
    )
    assert added.status_code == 200 and added.json()["epoch"] == 1
    assert [m["id"] for m in added.json()["members"]] == ["alice", "bob", "carol"]
    group.apply(add, "alice", alice_memo)

    remove = group.commit(mls.REMOVE, mls.Member("carol", b"", b""), signer)
    removed = client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(remove)}
    )
    assert removed.status_code == 200 and removed.json()["epoch"] == 2
    assert [m["id"] for m in removed.json()["members"]] == ["alice", "bob"]

    stranger = group.commit(mls.REMOVE, mls.Member("bob", b"", b""), signer)
    stranger.signer = "nobody"
    rejected = client.post(
        "/v1/channels/team/group/commits", json={"commit": mls.commit_json(stranger)}
    )
    assert rejected.status_code == 403
    assert rejected.json()["error"]["code"] == "NOT_GROUP_MEMBER"

    broken = dict(document, wrapped={})
    assert client.post("/v1/channels/team/group", json=broken).status_code == 400


def test_workspace_signer_cannot_be_spoofed() -> None:
    node, _ = make_node()
    workspace = Workspace(
        {"owner": OWNER, "alice": MEMBER},
        {"owner-key": "owner", "alice-key": "alice"},
    )
    client = TestClient(create_app(node, ApiConfig(devnet=True, workspace=workspace)))
    headers = {"Authorization": "Bearer alice-key"}

    group, alice_seed, alice_memo, _ = _group()
    created = client.post(
        "/v1/channels/team/group",
        json=mls.document_json(group.document()),
        headers=headers,
    )
    assert created.status_code == 200

    signer = mls.Signer("alice", alice_seed)
    spoof = group.commit(mls.REMOVE, mls.Member("bob", b"", b""), signer)
    spoof.signer = "bob"
    refused = client.post(
        "/v1/channels/team/group/commits",
        json={"commit": mls.commit_json(spoof)},
        headers=headers,
    )
    assert refused.status_code == 403
    assert refused.json()["error"]["code"] == "FORBIDDEN"

    own = group.commit(mls.ADD, mls.generate_member("carol")[0], signer)
    accepted = client.post(
        "/v1/channels/team/group/commits",
        json={"commit": mls.commit_json(own)},
        headers=headers,
    )
    assert accepted.status_code == 200
    group.apply(own, "alice", alice_memo)
