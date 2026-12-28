"""Paying a CSV file as one batch from the command line."""

import json

import httpx
import pytest
from arne import cli, types
from arne.keys import keypair_from_mnemonic

WORDS = "abandon " * 11 + "about"
PAYEE = keypair_from_mnemonic(WORDS, "", 0, 0, 1, "arne:devnet").address


def _file(tmp_path, text: str) -> str:
    path = tmp_path / "pay.csv"
    path.write_text(text, encoding="utf-8")
    return str(path)


def test_read_batch(tmp_path) -> None:
    rows = cli._read_batch(
        _file(tmp_path, '\ufeffAmount,to,name,memo\n12.5, addr1 ,"Juma, Asha",May\n\n3,addr2,,\n'), "arce:devnet")
    assert [(r["to"], r["amount"], r["name"], r["memo"], r["asset"]) for r in rows] == [
        ("addr1", "12.5", "Juma, Asha", "May", "arce:devnet"), ("addr2", "3", "", "", "arce:devnet")]


@pytest.mark.parametrize("text", [
    "", "to,amount\n", "to,amount,refund_of\na,1,x\n", "to,to,amount\na,a,1\n", "to,amount\na\n",
    "to,amount\na,\n", "to,amount,memo_to\na,1,ff\n", "to,amount\n" + "a,1\n" * 101,
    "to,amount,memo\na,1," + "x" * 257 + "\n",
])
def test_read_batch_refuses(tmp_path, text) -> None:
    with pytest.raises(ValueError):
        cli._read_batch(_file(tmp_path, text), "arce:devnet")


def test_dry_run_checks_addresses(tmp_path, monkeypatch, capsys) -> None:
    monkeypatch.setattr(cli, "_get", lambda url, path: {"decimals": 8, "symbol": "ARCE"})
    base = ["batch", "--mnemonic", WORDS, "--asset", "arce:devnet", "--dry-run", "--json", "--file"]
    assert cli.main([*base, _file(tmp_path, f"to,amount\n{PAYEE},2\n")]) == 0
    assert json.loads(capsys.readouterr().out)["payments"][0]["to"] == PAYEE
    args = cli.build_parser().parse_args([*base, _file(tmp_path, "to,amount\nnonsense,2\n")])
    with pytest.raises(ValueError, match="line 2"):
        cli.cmd_batch(args)


@pytest.mark.parametrize(("status", "body", "refused"), [
    (400, {"error": {"code": "INSUFFICIENT_FUNDS", "message": "x"}}, True),
    (400, {"error": {"code": "BAD_NONCE", "message": "x"}}, False),
    (400, {"error": {"code": "EXPIRED", "message": "x"}}, False),
    (429, {"error": {"code": "RATE_LIMITED", "message": "x"}}, False),
    (401, {"error": {"code": "UNAUTHORIZED", "message": "token expired"}}, False),
    (200, {}, False),
    (200, "<html>sign in</html>", False),
    (408, "<html>timeout</html>", False),
    (502, "<html>bad gateway</html>", False),
    (500, {"error": {"code": "INSUFFICIENT_FUNDS", "message": "x"}}, False),
])
def test_unclear_answer_names_the_transaction(monkeypatch, status, body, refused) -> None:
    text = body if isinstance(body, str) else json.dumps(body)
    transport = httpx.MockTransport(lambda _: httpx.Response(status, text=text))
    monkeypatch.setattr(cli, "_client", lambda url: httpx.Client(transport=transport, base_url="http://node"))
    kp = keypair_from_mnemonic(WORDS, "", 0, 0, 0, "arne:devnet")
    tx = types.Tx(
        version=1, network="arne:devnet", chain="arne-devnet-1", tx_type=types.TX_TRANSFER,
        signer=kp.address, nonce=0, created_at=1, expires_at=61, fee_asset="arce:devnet",
        max_fee=10_000, payload={"asset": "arce:devnet", "to": PAYEE, "amount": 1},
    )
    tx.sign(kp)
    with pytest.raises(SystemExit) as caught:
        cli._send("http://node", tx)
    assert (tx.hash() in str(caught.value)) is not refused
