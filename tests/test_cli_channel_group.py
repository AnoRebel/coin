"""Channel group CLI: create, show, commit, seal, and open."""

from __future__ import annotations

import base64
import json

import httpx
from arne import cli


def test_channel_group_cli(monkeypatch) -> None:
    seen: list[tuple[str, str, dict]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        payload = json.loads(request.content or b"{}")
        seen.append((request.method, request.url.raw_path.decode(), payload))
        path = request.url.path
        if path.endswith("/group/commits"):
            return httpx.Response(200, json={"group": "general", "epoch": 1, "members": []})
        if path.endswith("/group/seal"):
            return httpx.Response(200, json={"ciphertext": base64.b64encode(b"ct").decode(), "epoch": 0})
        if path.endswith("/group/open"):
            return httpx.Response(200, json={"plaintext": base64.b64encode(b"hello").decode()})
        if path.endswith("/group"):
            return httpx.Response(200, json={"group": "general", "epoch": 0, "members": []})
        return httpx.Response(404, json={"error": {"code": "NOT_FOUND", "message": path}})

    monkeypatch.setattr(
        cli, "_client",
        lambda url: httpx.Client(base_url=url, transport=httpx.MockTransport(handler)),
    )
    base = ["--url", "http://node.test"]
    assert cli.main([
        "channel", "group", "create", *base, "--channel", "general/ops",
        "--member", "alice", "--member", "bob",
    ]) == 0
    assert cli.main(["channel", "group", "show", *base, "--channel", "general/ops"]) == 0
    assert cli.main([
        "channel", "group", "commit", *base, "--channel", "general/ops",
        "--action", "add", "--member", "carol", "--signer", "alice",
    ]) == 0
    assert cli.main(["channel", "group", "seal", *base, "--channel", "general/ops", "--text", "hello"]) == 0
    assert cli.main([
        "channel", "group", "open", *base, "--channel", "general/ops",
        "--ciphertext", base64.b64encode(b"ct").decode(),
    ]) == 0

    assert [(method, path) for method, path, _ in seen] == [
        ("POST", "/v1/channels/general%2Fops/group"),
        ("GET", "/v1/channels/general%2Fops/group"),
        ("POST", "/v1/channels/general%2Fops/group/commits"),
        ("POST", "/v1/channels/general%2Fops/group/seal"),
        ("POST", "/v1/channels/general%2Fops/group/open"),
    ]
    assert seen[0][2] == {"members": ["alice", "bob"]}
    assert seen[2][2] == {"action": "add", "member": "carol", "signer": "alice"}
    assert seen[3][2] == {"plaintext": base64.b64encode(b"hello").decode()}
    assert seen[4][2] == {"ciphertext": base64.b64encode(b"ct").decode()}
