"""Governance CLI: reads, submit, vote, and lifecycle commands."""

from __future__ import annotations

import json

import httpx
from arne import cbor, cli, types
from arne.keys import keypair_from_mnemonic

MNEMONIC = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
NETWORK = "arne:devnet"
PROPOSAL_ID = "ab" * 16


def test_governance_cli_flow(monkeypatch, capsys) -> None:
    key = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    submitted: list[dict] = []
    proposal = {
        "id": PROPOSAL_ID, "title": "raise fee", "kind": "parameter",
        "status": "deposit", "deposit": 100_000_000, "actions": [],
    }

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/transactions":
            submitted.append(cbor.decode(request.content))
            return httpx.Response(202, json={"hash": types.Tx.from_cbor(submitted[-1]).hash()})
        if request.url.path == "/v1/status":
            return httpx.Response(200, json={"network": NETWORK})
        if request.url.path == f"/v1/accounts/{key.address}":
            return httpx.Response(200, json={"address": key.address, "nonce": 7})
        if request.url.path == "/v1/governance/params":
            return httpx.Response(200, json={"quorum_bps": 2000, "max_voter_bps": 1000})
        if request.url.path == "/v1/governance/proposals":
            assert request.url.params["status"] == "deposit"
            return httpx.Response(200, json={"items": [proposal], "cursor": PROPOSAL_ID})
        if request.url.path == f"/v1/governance/proposals/{PROPOSAL_ID}":
            return httpx.Response(200, json=proposal)
        return httpx.Response(200, json={"id": "arce:devnet", "symbol": "ARCE", "decimals": 8})

    monkeypatch.setattr(
        cli, "_client", lambda url: httpx.Client(base_url=url, transport=httpx.MockTransport(handler))
    )
    base = ["--url", "http://node.test", "--mnemonic", MNEMONIC]

    assert cli.main(["governance", "params", "--url", "http://node.test"]) == 0
    assert json.loads(capsys.readouterr().out)["quorum_bps"] == 2000
    assert cli.main([
        "governance", "proposals", "--url", "http://node.test",
        "--status", "deposit", "--limit", "5",
    ]) == 0
    assert json.loads(capsys.readouterr().out)["items"][0]["id"] == PROPOSAL_ID
    assert cli.main([
        "governance", "show", "--url", "http://node.test", "--network", NETWORK,
        "--id", PROPOSAL_ID,
    ]) == 0
    assert cli.main([
        "governance", "submit", *base, "--kind", "parameter", "--title", "raise fee",
        "--deposit", "1", "--activation-height", "12",
        "--action", '{"type":"set_parameter","params":{"name":"base_fee","value":2000}}',
    ]) == 0
    assert cli.main([
        "governance", "vote", *base, "--id", PROPOSAL_ID, "--option", "yes",
    ]) == 0
    for name in ("queue", "execute", "cancel"):
        assert cli.main(["governance", name, *base, "--id", PROPOSAL_ID]) == 0

    assert [tx["type"] for tx in submitted] == [
        types.TX_SUBMIT_PROPOSAL, types.TX_VOTE_PROPOSAL, types.TX_QUEUE_PROPOSAL,
        types.TX_EXECUTE_PROPOSAL, types.TX_CANCEL_PROPOSAL,
    ]
    submit = submitted[0]["payload"]
    assert submit["deposit"] == 100_000_000
    assert submit["activation_height"] == 12
    assert submit["title"] == "raise fee"
    assert submit["actions"][0]["params"] == {"name": "base_fee", "value": 2000}
    assert submitted[1]["payload"] == {"id": PROPOSAL_ID, "option": "yes"}
    assert [tx["nonce"] for tx in submitted] == [7] * 5


def test_governance_cli_rejects_bad_input(monkeypatch) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/status":
            return httpx.Response(200, json={"network": NETWORK})
        if request.url.path.startswith("/v1/accounts/"):
            return httpx.Response(200, json={"nonce": 1})
        return httpx.Response(200, json={"decimals": 8})

    monkeypatch.setattr(
        cli, "_client", lambda url: httpx.Client(base_url=url, transport=httpx.MockTransport(handler))
    )
    base = ["--url", "http://node.test", "--mnemonic", MNEMONIC]
    assert cli.main(["governance", "vote", *base, "--id", "nope"]) == 2
    assert cli.main(["governance", "vote", *base, "--id", PROPOSAL_ID, "--option", "maybe"]) == 2
    assert cli.main([
        "governance", "submit", *base, "--deposit", "1", "--action", "not-json",
    ]) == 2
