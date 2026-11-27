"""Settlement pipeline tests: ISO 20022 message in, ledger transfer out."""

from __future__ import annotations

import json
import pathlib
import re

import pytest
from arne import assetmap, connector_limits, iso20022, ledger, node, settle, types
from arne.keys import new_keypair
from arne.sdk import Wallet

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


def test_settle_releases_on_submit_failure() -> None:
    keypair, _ = new_keypair(NETWORK)
    client = FakeClient(fail=True)
    pipeline = settle.Pipeline(_config(), Wallet(keypair), client, now=lambda: NOW)
    with pytest.raises(RuntimeError):
        pipeline.settle(PACS008.read_bytes())
    assert pipeline.config.limits.exposure("tzs:devnet") == 0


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
