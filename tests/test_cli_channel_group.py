"""Channel group CLI: keygen, create, join, commit, seal, and open."""

from __future__ import annotations

import base64
import json
from pathlib import Path

import httpx
from arne import cli, memo, mls
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey


def _key_file(tmp_path: Path, member_id: str, byte: int) -> tuple[Path, mls.Member]:
    private = Ed25519PrivateKey.from_private_bytes(bytes([byte]) * 32)
    memo_seed = bytes([byte + 1]) * 32
    path = tmp_path / f"{member_id}.key"
    path.write_text(
        json.dumps(
            {
                "id": member_id,
                "identity": base64.b64encode(private.private_bytes_raw()).decode(),
                "memo_seed": base64.b64encode(memo_seed).decode(),
            }
        ),
        encoding="utf-8",
    )
    member = mls.Member(
        member_id, private.public_key().public_bytes_raw(), memo.public_key(memo_seed)
    )
    return path, member


def _token(member: mls.Member) -> str:
    return f"{member.id}={member.identity.hex()}={member.key.hex()}"


def test_channel_group_cli(monkeypatch, tmp_path, capsys) -> None:
    alice_key, alice = _key_file(tmp_path, "alice", 1)
    bob_key, bob = _key_file(tmp_path, "bob", 2)
    carol_key, carol = _key_file(tmp_path, "carol", 3)
    group = mls.new("general/ops", [alice, bob])
    server = {"doc": group.document()}
    seen: list[tuple[str, str, dict]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        payload = json.loads(request.content or b"{}")
        seen.append((request.method, request.url.path, payload))
        if request.url.path.endswith("/group/commits"):
            commit = mls.commit_from_json(payload["commit"])
            mls.verify_commit(server["doc"], commit)
            server["doc"] = mls.Document(
                commit.v, commit.group, commit.epoch, commit.members, commit.wrapped
            )
            return httpx.Response(200, json=mls.document_json(server["doc"]))
        if request.method == "POST" and request.url.path.endswith("/group"):
            server["doc"] = mls.document_from_json(payload)
            mls.validate_document(server["doc"])
            return httpx.Response(200, json=mls.document_json(server["doc"]))
        if request.method == "GET" and request.url.path.endswith("/group"):
            return httpx.Response(200, json=mls.document_json(server["doc"]))
        return httpx.Response(404, json={"error": {"code": "NOT_FOUND", "message": request.url.path}})

    monkeypatch.setattr(
        cli,
        "_client",
        lambda url: httpx.Client(base_url=url, transport=httpx.MockTransport(handler)),
    )
    base = ["--url", "http://node.test"]
    state = str(tmp_path / "state")
    alice_state = f"{state}-alice.group"
    bob_state = f"{state}-bob.group"

    assert cli.main([
        "channel", "group", "join", *base, "--channel", "general/ops",
        "--id", "alice", "--key", str(alice_key), "--state", alice_state,
    ]) == 0
    assert cli.main([
        "channel", "group", "join", *base, "--channel", "general/ops",
        "--id", "bob", "--key", str(bob_key), "--state", bob_state,
    ]) == 0
    assert cli.main(["channel", "group", "show", *base, "--channel", "general/ops"]) == 0
    capsys.readouterr()

    assert cli.main([
        "channel", "group", "seal", "--state", alice_state, "--text", "hello",
    ]) == 0
    sealed = json.loads(capsys.readouterr().out)["ciphertext"]
    assert cli.main([
        "channel", "group", "open", "--state", bob_state, "--ciphertext", sealed,
    ]) == 0
    assert json.loads(capsys.readouterr().out)["plaintext"] == "hello"

    assert cli.main([
        "channel", "group", "commit", *base, "--state", alice_state,
        "--action", "add", "--member", _token(carol),
    ]) == 0
    assert server["doc"].epoch == 1
    assert [member.id for member in server["doc"].members] == ["alice", "bob", "carol"]
    capsys.readouterr()

    assert cli.main([
        "channel", "group", "join", *base, "--channel", "general/ops",
        "--id", "carol", "--key", str(carol_key), "--state", f"{state}-carol.group",
    ]) == 0
    capsys.readouterr()
    assert cli.main([
        "channel", "group", "seal", "--state", alice_state, "--text", "for carol",
    ]) == 0
    sealed = json.loads(capsys.readouterr().out)["ciphertext"]
    assert cli.main([
        "channel", "group", "open", "--state", f"{state}-carol.group",
        "--ciphertext", sealed,
    ]) == 0
    assert json.loads(capsys.readouterr().out)["plaintext"] == "for carol"

    assert cli.main([
        "channel", "group", "commit", *base, "--state", alice_state,
        "--action", "remove", "--member", "bob",
    ]) == 0
    assert server["doc"].epoch == 2
    assert [member.id for member in server["doc"].members] == ["alice", "carol"]

    paths = [path for _, path, _ in seen]
    assert paths[0] == "/v1/channels/general/ops/group"
    assert "/v1/channels/general/ops/group/commits" in paths
