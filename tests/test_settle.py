"""Settlement pipeline tests: ISO 20022 message in, ledger transfer out."""

from __future__ import annotations

import json
import pathlib
import re
import subprocess
import sys

import pytest
from arne import assetmap, connector_limits, iso20022, ledger, node, settle, types
from arne.keys import new_keypair
from arne.sdk import ApiError, Wallet

NETWORK = "arne:devnet"
NOW = 1_700_000_100
CONFIG = pathlib.Path(__file__).parent.parent / "docs" / "connectors.md"
PACS008 = pathlib.Path(__file__).parent.parent / "spec" / "vectors" / "iso20022" / "pacs008.xml"


def _config_body() -> str:
    raw = CONFIG.read_text(encoding="utf-8")
    match = re.search(r"<!-- arne-sample=settle-config -->\n```json\n(.*?)\n```", raw, re.S)
    assert match, "docs/connectors.md is missing the settle-config sample"
    return match.group(1)


def _config() -> settle.Config:
    return settle.Config.load(_config_body())


class FakeClient:
    """Records submissions instead of talking to a node."""

    def __init__(self, state: ledger.State | None = None, fail: bool = False) -> None:
        self.state = state
        self.fail = fail
        self.submitted: list[types.Tx] = []

    def account(self, address: str) -> dict:
        if self.state is None:
            return {"address": address, "nonce": 7}
        info, _ = self.state.account(address)
        return {"address": address, "nonce": info.nonce}

    def submit(self, tx: types.Tx) -> str:
        if self.fail:
            raise RuntimeError("node down")
        if self.state is None:
            self.submitted.append(tx)
            return "hash-1"
        receipt = self.state.apply_tx(tx, NOW, 1)
        if not receipt.success:
            raise RuntimeError(f"{receipt.code}: {receipt.error}")
        return receipt.hash


@pytest.mark.parametrize(
    ("value", "decimals", "want"),
    [
        ("1", 0, 1),
        ("1.00", 2, 100),
        ("1500.50", 2, 150050),
        ("0.5", 2, 50),
        ("12.340", 2, 1234),
        ("1", 8, 100_000_000),
    ],
)
def test_base_units(value: str, decimals: int, want: int) -> None:
    assert settle.base_units(value, decimals) == want


@pytest.mark.parametrize(
    ("value", "decimals"),
    [("12.345", 2), ("", 2), ("-1", 2), ("1.2.3", 2), ("18446744073709551616", 0), ("1", 19)],
)
def test_base_units_rejects(value: str, decimals: int) -> None:
    with pytest.raises(settle.SettleError):
        settle.base_units(value, decimals)


def test_config_rejects_unknown_fields() -> None:
    with pytest.raises(settle.SettleError):
        settle.Config.load(json.dumps({
            "assets": {"version": 1, "mappings": []}, "accounts": {"a": "b"}, "extra": 1,
        }))


def test_settle_pays_creditor() -> None:
    keypair, _ = new_keypair(NETWORK)
    client = FakeClient()
    pipeline = settle.Pipeline(
        _config(), Wallet(keypair), client, now=lambda: NOW, max_fee=10_000,
    )
    result = pipeline.settle(PACS008.read_bytes())

    assert result.asset == "tzs:devnet"
    assert result.amount == 150_050
    assert result.end_to_end_id == "ARNE-E2E-0001"
    assert len(client.submitted) == 1
    tx = client.submitted[0]
    assert tx.tx_type == types.TX_TRANSFER and tx.nonce == 7
    assert tx.payload["to"] == result.to
    assert tx.payload["amount"] == 150_050
    assert tx.payload["memo"] == "ARNE-E2E-0001"
    assert pipeline.config.limits.exposure("tzs:devnet") == 150_050


def test_settle_rejects_unresolved_account() -> None:
    keypair, _ = new_keypair(NETWORK)
    config = settle.Config(
        _config().assets, connector_limits.Book(), {},
    )
    pipeline = settle.Pipeline(config, Wallet(keypair), FakeClient(), now=lambda: NOW)
    with pytest.raises(settle.SettleError) as excinfo:
        pipeline.settle(PACS008.read_bytes())
    assert excinfo.value.code == settle.UNRESOLVED


class Chain:
    """A fake node that includes what it receives, like a real one."""

    def __init__(self) -> None:
        self.nonce = self.time = 0
        self.receipts: dict[str, dict] = {}
        self.sent: dict[str, dict] = {}
        self.error: Exception | None = None
        self.lose_reply = self.hold = self.reject = False

    def account(self, address: str) -> dict:
        return {"address": address, "nonce": self.nonce}

    def transfer(self, tx_hash: str) -> dict:
        if not self.receipts.get(tx_hash, {}).get("success"):
            raise ApiError(404, "TRANSFER_NOT_FOUND", "unknown", "arne-devnet-1", self.time)
        return {"hash": tx_hash, **self.sent[tx_hash]}

    def receipt(self, tx_hash: str) -> dict:
        if tx_hash not in self.receipts:
            raise ApiError(404, "NOT_FOUND", "unknown")
        return self.receipts[tx_hash]

    def submit(self, tx: types.Tx) -> str:
        if self.error:
            raise self.error
        if tx.nonce != self.nonce:
            raise ApiError(400, "BAD_NONCE", "nonce")
        self.sent[tx.hash()] = tx.payload
        if not self.hold:
            self.receipts[tx.hash()] = {"hash": tx.hash(), "success": not self.reject, "code": "X", "error": "x", "fee": 1000}
            self.nonce += 1
        if self.lose_reply:
            raise ConnectionError("reset")
        return tx.hash()


def _journaled(tmp_path) -> tuple[settle.Pipeline, Chain]:
    client = Chain()
    return settle.Pipeline(
        _config(), Wallet(new_keypair(NETWORK)[0]), client, now=lambda: NOW,
        journal=settle.Journal(tmp_path / "payments"), confirm=0,
    ), client


def _refusal(pipeline: settle.Pipeline, raw: bytes) -> str:
    with pytest.raises(settle.SettleError) as caught:
        pipeline.settle(raw)
    return caught.value.code


def test_same_message_is_paid_once(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    raw = PACS008.read_bytes()
    first, again = pipeline.settle(raw), pipeline.settle(raw)
    assert again.duplicate and not first.duplicate and again.hash == first.hash
    assert _refusal(pipeline, raw.replace(b"1500.50", b"1500.51")) == settle.DUPLICATE
    assert client.nonce == 1
    pipeline.settle(raw.replace(b"ARNE-MSG-0001", b"ARNE-MSG-0002"))
    assert client.nonce == 2


def test_lost_reply_is_not_paid_twice(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.lose_reply = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    assert pipeline.config.limits.exposure("tzs:devnet") == 150_050
    client.lose_reply = False
    assert pipeline.settle(PACS008.read_bytes()).duplicate and client.nonce == 1


@pytest.mark.parametrize("code", [
    "BAD_NONCE", "EXPIRED", "RATE_LIMITED", "MEMPOOL_CONFLICT", "UNAUTHORIZED", "FORBIDDEN", "HTTP_ERROR",
])
def test_replayed_submit_is_not_paid_twice(tmp_path, code) -> None:
    pipeline, client = _journaled(tmp_path)
    submit = client.submit

    def replay(tx: types.Tx) -> str:  # a proxy lost the reply and sent it again
        submit(tx)
        raise ApiError(400, code, "copy")

    client.submit = replay
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    client.submit = submit
    assert pipeline.settle(PACS008.read_bytes()).duplicate and client.nonce == 1
    assert pipeline.config.limits.exposure("tzs:devnet") == 150_050


def test_open_payment_is_resent_then_closed_once_it_cannot_land(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.hold = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    pipeline.now = lambda: NOW + 100_000
    client.nonce = 1  # used, receipt unknown: still open
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    # The local clock is past the expiry but the node is still catching up.
    with pytest.raises(settle.SettleError):
        pipeline._resolve()
    client.time = NOW + 100_000
    pipeline._resolve()
    assert pipeline.config.limits.exposure("tzs:devnet") == 0


def test_refused_or_failed_payment_releases_exposure(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    # Not final until it expires: another node behind a proxy may have accepted it.
    client.error = ApiError(400, "INSUFFICIENT_FUNDS", "funds")
    for _ in range(2):
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
        assert pipeline.config.limits.exposure("tzs:devnet") == 150_050
    client.time = NOW + 100_000
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.FAILED
    assert pipeline.config.limits.exposure("tzs:devnet") == 0
    client.error, client.reject = None, True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.FAILED
    assert pipeline.config.limits.exposure("tzs:devnet") == 0
    assert [path.name for path in pipeline.journal.dir.iterdir()] == ["lock"]


def test_receipt_that_cost_nothing_is_not_final(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.lose_reply = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    client.lose_reply = False
    for tx_hash in client.receipts:
        client.receipts[tx_hash] = {"hash": tx_hash, "success": False, "code": "BAD_NONCE", "error": "x", "fee": 0}
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    assert client.nonce == 1 and pipeline.config.limits.exposure("tzs:devnet") == 150_050


def test_journal_is_exclusive_and_stops_on_unreadable_entries(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    with settle.Journal(pipeline.journal.dir).lock():
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    holder = subprocess.Popen(
        [sys.executable, "-c",
         "import fcntl,sys; f=open(sys.argv[1],'a'); fcntl.lockf(f, fcntl.LOCK_EX);"
         "print('held', flush=True); sys.stdin.read()", str(pipeline.journal.dir / "lock")],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
    )
    assert holder.stdout.readline() == b"held\n"
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    holder.communicate()
    (pipeline.journal.dir / "x.open.json").write_text("{}")
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    assert client.nonce == 0


def test_another_wallet_does_not_repay_an_entry(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.lose_reply = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    client.lose_reply = False
    pipeline.wallet = Wallet(new_keypair(NETWORK)[0])
    assert pipeline.settle(PACS008.read_bytes()).duplicate and client.nonce == 1


@pytest.mark.parametrize("change", [
    lambda raw: raw.replace(b"</CdtTrfTxInf>", b"</CdtTrfTxInf><CdtTrfTxInf/>"),
    lambda raw: raw.replace(b"</EndToEndId>", b"</EndToEndId><EndToEndId>X</EndToEndId>"),
    lambda raw: raw.replace(b"</EndToEndId>", b"<x/>Y</EndToEndId>"),
    lambda raw: raw.replace(b"pacs.008.001", b"pacs.009.001"),
    lambda raw: raw.replace(b"<EndToEndId>", b"<EndToEndId> "),
    lambda raw: raw.replace(b"<EndToEndId>", b'<EndToEndId x="1">'),
    lambda raw: raw.replace(b"<EndToEndId>", b'<EndToEndId xmlns="urn:other">'),
    lambda raw: raw.replace(b'Ccy="TZS"', b'Ccy="TZS" xmlns:x="urn:x" x:Ccy="USD"'),
    lambda raw: raw.replace(b'Ccy="TZS"', b'xmlns:x="urn:x" x:Ccy="TZS"'),
    lambda raw: raw.replace(b"<Document", b"<!DOCTYPE Document><Document"),
    lambda raw: b"\xef\xbb\xbf" + raw,
    lambda raw: raw.replace(b"UTF-8", b"ISO-8859-1"),
    lambda raw: raw.replace(b"</Document>", b"</Document><Document/>"),
    lambda raw: raw.replace(b"</Document>", b"</Document>x"),
    lambda raw: raw.replace(b'Ccy="TZS"', b'xmlns:Ccy="USD"'),
    lambda raw: raw.replace(b'Ccy="TZS"', b'Ccy="TZS" xmlns:q="xmlns" q:Ccy="USD"'),
    lambda raw: b" " + raw,
    lambda raw: raw.replace(b"<?xml", b"<?XML"),
    lambda raw: raw.replace(b'<GrpHdr>', b'<GrpHdr><p:x/>'),
    lambda raw: raw.replace(b'<GrpHdr>', b'<GrpHdr p:a="1">'),
    lambda raw: raw.replace(b'<GrpHdr>', b'<GrpHdr a="1" a="1">'),
    lambda raw: raw.replace(b'<GrpHdr>', b'<GrpHdr xmlns:xml="urn:z">'),
    lambda raw: raw.replace(b'<GrpHdr>', '<GrpHdr><€/>'.encode()),
    lambda raw: raw.replace(b'<IBAN>', b'<IBAN xmlns:p="urn:x">'),
    lambda raw: raw.replace(b'<GrpHdr>', b'<GrpHdr><?a b?>'),
    lambda raw: raw.replace(b'<RmtInf>', b'<RmtInf></RmtInf><RmtInf>'),
    lambda raw: raw.replace(b'version="1.0"', b'version="1.0" x="1"'),
    lambda raw: raw.replace(b' version="1.0"', b""),
    lambda raw: raw.replace(b"<NbOfTxs>1<", b"<NbOfTxs>01<"),
    lambda raw: raw.replace(b"<NbOfTxs>1<", b"<NbOfTxs>+1<"),
    lambda raw: raw.replace(b'version="1.0"', b'version="1.1"'),
    lambda raw: raw.decode().replace("UTF-8", "UTF-16").encode("utf-16"),
])
def test_ambiguous_messages_are_refused(change) -> None:
    raw = PACS008.read_bytes()
    assert change(raw) != raw
    with pytest.raises(iso20022.ISO20022Error):
        iso20022.parse_pacs008(change(raw))


def test_settle_into_ledger() -> None:
    connector, _ = new_keypair(NETWORK)
    faucet, _ = new_keypair(NETWORK)
    creditor, _ = new_keypair(NETWORK)
    native = types.native_asset(NETWORK)

    genesis = node.devnet_genesis(NETWORK, 1_700_000_000, connector, faucet)
    genesis.allocations.append(ledger.Allocation(connector.address, native, 10_000 * 100_000_000))
    state = ledger.new_genesis(genesis)

    pipeline = settle.Pipeline(
        settle.Config(
            assetmap.Registry(1, (
                assetmap.Mapping(
                    assetmap.External(rail=assetmap.FIAT, scheme="iso4217", code="TZS"),
                    canonical=native, decimals=8, since=1_700_000_000,
                ),
            )),
            connector_limits.Book(),
            {"DE89370400440532013001": creditor.address},
        ),
        Wallet(connector),
        FakeClient(state),
        now=lambda: NOW,
    )
    pipeline.config.limits.govern(
        connector_limits.Policy(
            native, 1_000_000_000_000, 1_000_000_000_000, 1_000_000_000_000, 10, 60,
        ),
        "ops", "initial", 1_700_000_000,
    )

    result = pipeline.settle(PACS008.read_bytes())
    assert result.amount == 150_050_000_000
    assert state.balance(creditor.address, native) == 150_050_000_000
    state.check_all()


def test_parse_matches_documented_transfer() -> None:
    transfer = iso20022.parse_pacs008(PACS008.read_bytes())
    assert transfer.amount.currency == "TZS"
    assert transfer.creditor.account == "DE89370400440532013001"


def test_resumed_payment_holds_its_exposure_once(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.hold = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    pipeline.config = _config()  # a new process: nothing held in memory
    for _ in range(2):
        with pytest.raises(settle.SettleError):
            pipeline._resolve()
        assert pipeline.config.limits.exposure("tzs:devnet") == 150_050
    client.hold, client.reject, pipeline.confirm = False, True, 5
    pipeline._resolve()
    assert pipeline.config.limits.exposure("tzs:devnet") == 0


def test_closing_a_counted_payment_leaves_a_note(tmp_path) -> None:
    for reject, kind in ((True, "release"), (False, "hold")):
        pipeline, client = _journaled(tmp_path / kind)
        client.hold = True
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
        path = next(pipeline.journal.dir.glob("*.open.json"))
        entry = json.loads(path.read_text())
        path.write_text(json.dumps({**entry, "counted": True}))  # as the Go connector writes it
        client.hold, client.reject, pipeline.confirm = False, reject, 5
        pipeline._resolve()
        note = pipeline.journal.dir / f"{entry['result']['reservation']}.{kind}"
        assert json.loads(note.read_text())["amount"] == 150_050


def test_ledger_record_decides_without_a_receipt(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.lose_reply = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    client.lose_reply, client.time = False, NOW + 100_000

    def lost(tx_hash: str) -> dict:  # a node that started from a snapshot
        raise ApiError(404, "TX_NOT_FOUND", "unknown")

    client.receipt = lost
    assert pipeline.settle(PACS008.read_bytes()).duplicate and client.nonce == 1


def test_failure_on_a_network_without_fees_is_final(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.lose_reply = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    for tx_hash in client.receipts:
        client.receipts[tx_hash] = {"hash": tx_hash, "success": False, "code": "INSUFFICIENT_FUNDS", "fee": 0}
    # It may have failed on its fee, and then it can still run.
    with pytest.raises(settle.SettleError):
        pipeline._resolve()
    client.time = NOW + 100_000
    pipeline._resolve()
    assert pipeline.config.limits.exposure("tzs:devnet") == 0


def test_only_the_recorded_transfer_counts_as_paid(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.hold = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING

    def odd_time(tx_hash: str) -> dict:
        raise ApiError(404, "TRANSFER_NOT_FOUND", "unknown", "arne-devnet-1", "9999999999")

    # A maintenance page, a transfer that is not this one, and a malformed time.
    for answer in (lambda _: {}, lambda _: None, lambda h: {"hash": h, "amount": 1}, odd_time):
        client.transfer = answer
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING


def test_receipt_must_name_the_payment(tmp_path) -> None:
    pipeline, client = _journaled(tmp_path)
    client.hold = True
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    for page in ({"success": True}, {"success": False, "fee": 1, "hash": "other"}, None):
        client.receipt = lambda _, page=page: page
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING


def test_open_payment_of_a_paid_message_is_not_sent(tmp_path) -> None:
    """Joining two journals can put them side by side."""
    pipeline, client = _journaled(tmp_path)
    client.error = ApiError(403, "HTTP_ERROR", "filtered")
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
    (path,) = pipeline.journal.dir.glob("*.open.json")
    paid = json.loads(path.read_text())
    paid["result"]["hash"] = "a" * 64
    path.with_name(path.name.replace(".open.", ".")).write_text(json.dumps(paid))
    client.error = None
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING and client.nonce == 0
    client.time = NOW + 100_000
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.FAILED  # also ends HTTP_ERROR
    assert pipeline.settle(PACS008.read_bytes()).duplicate and client.nonce == 0


def test_unanswered_message_ends_after_its_retries(tmp_path) -> None:
    """Something that drops the connection for one message must not hold up the queue
    for good, and a single dropped connection must not fail the message."""
    pipeline, client = _journaled(tmp_path)
    client.error = ConnectionResetError("reset")
    for _ in range(settle.MAX_RETRIES + 1):
        assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
        client.time = NOW + 100_000
    assert _refusal(pipeline, PACS008.read_bytes()) == settle.FAILED
    assert pipeline.config.limits.exposure("tzs:devnet") == 0 and client.nonce == 0


def test_faults_before_sending_keep_the_message(tmp_path, monkeypatch) -> None:
    """An outage or a full disk is not the message's fault, so it is not given up."""
    pipeline, client = _journaled(tmp_path)

    def broken(*_args, **_kwargs):
        raise OSError("broken")

    for target, name in ((client, "account"), (pipeline.journal, "write")):
        with monkeypatch.context() as patch:
            patch.setattr(target, name, broken)
            for _ in range(200):  # more often than the rate limit allows payments
                assert _refusal(pipeline, PACS008.read_bytes()) == settle.PENDING
        assert pipeline.config.limits.exposure("tzs:devnet") == 0
    pipeline.settle(PACS008.read_bytes())
    assert client.nonce == 1
