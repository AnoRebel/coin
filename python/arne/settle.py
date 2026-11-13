"""Settle inbound ISO 20022 payments into signed ledger transfers.

This is the Python mirror of ``internal/connector/settle``: parse a pacs.008,
map its currency to a registered asset, convert the decimal amount to base
units, resolve the creditor's ISO account, reserve the amount against the
connector's exposure limits, sign a transfer from the connector's own account,
and submit it.

The connector holds a pre-funded settlement account and its own key, never a
customer's, so a compromised connector can only move its float.
"""

from __future__ import annotations

import json
import time
from collections.abc import Callable
from dataclasses import dataclass, replace
from typing import Any

from . import assetmap, connector_limits, iso20022, types
from .sdk import Client, Wallet

UNRESOLVED = "unresolved"
INVALID = "invalid"


class SettleError(Exception):
    """A settlement was refused before anything was signed."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code


def _fail(code: str, message: str) -> None:
    raise SettleError(code, message)


def _strict(raw: Any, allowed: set[str], label: str) -> dict[str, Any]:
    """Reject unknown keys so a typo cannot silently drop a limit."""
    if not isinstance(raw, dict):
        _fail(INVALID, f"{label} must be an object")
    unknown = set(raw) - allowed
    if unknown:
        _fail(INVALID, f"{label} has unknown fields: {sorted(unknown)}")
    return raw


def base_units(value: str, decimals: int) -> int:
    """Convert an ISO 20022 decimal string to ledger base units.

    A value with more precision than the asset supports is refused instead of
    being rounded, because rounding a payment silently changes its amount.
    """
    if decimals > 18:
        _fail(INVALID, f"decimals {decimals} above 18")
    text = value.strip()
    whole, _, fraction = text.partition(".")
    if not whole or whole.strip("0123456789") or fraction.strip("0123456789"):
        _fail(INVALID, f"{value!r} is not a positive decimal")
    if len(fraction) > decimals:
        if fraction[decimals:].strip("0"):
            _fail(INVALID, f"{value} needs more than {decimals} decimals")
        fraction = fraction[:decimals]
    units = int(whole + fraction.ljust(decimals, "0"))
    if units > 2**64 - 1:
        _fail(INVALID, f"{value} is out of range")
    return units


@dataclass(frozen=True)
class Config:
    """Asset map, exposure limits, and ISO account to ledger address table.

    The file holds no secrets, so it can live next to the connector's code.
    """

    assets: assetmap.Registry
    limits: connector_limits.Book
    accounts: dict[str, str]

    @classmethod
    def load(cls, raw: bytes | str) -> Config:
        data = _strict(json.loads(raw), {"assets", "limits", "accounts"}, "config")
        assets_raw = _strict(data.get("assets") or {}, {"version", "mappings"}, "assets")
        mappings = []
        for entry in assets_raw.get("mappings") or ():
            mapping = _strict(
                entry,
                {"external", "canonical", "decimals", "since", "merge_policy"},
                "mapping",
            )
            external = _strict(
                mapping.get("external") or {},
                {"rail", "chain_id", "address", "scheme", "code"},
                "external",
            )
            mappings.append(
                assetmap.Mapping(
                    external=assetmap.External(
                        rail=str(external.get("rail") or ""),
                        chain_id=int(external.get("chain_id") or 0),
                        address=str(external.get("address") or ""),
                        scheme=str(external.get("scheme") or ""),
                        code=str(external.get("code") or ""),
                    ),
                    canonical=str(mapping.get("canonical") or ""),
                    decimals=int(mapping.get("decimals") or 0),
                    since=int(mapping.get("since") or 0),
                )
            )
        registry = assetmap.Registry(int(assets_raw.get("version") or 0), tuple(mappings))

        book = connector_limits.Book()
        now = int(time.time())
        for entry in data.get("limits") or ():
            policy = _strict(
                entry,
                {
                    "asset",
                    "max_exposure",
                    "max_counterparty_exposure",
                    "max_transfer",
                    "rate_count",
                    "rate_window",
                },
                "limits",
            )
            book.govern(connector_limits.Policy(**policy), "config", "startup policy", now)

        accounts = {str(key): str(value) for key, value in (data.get("accounts") or {}).items()}
        if not accounts:
            _fail(INVALID, "accounts map is empty")
        return cls(registry, book, accounts)


@dataclass(frozen=True)
class Result:
    hash: str
    end_to_end_id: str
    asset: str
    amount: int
    to: str
    reservation: str


class Pipeline:
    """Settles inbound pacs.008 messages from one connector account."""

    def __init__(
        self,
        config: Config,
        wallet: Wallet,
        client: Client,
        now: Callable[[], float] = time.time,
        max_fee: int = 0,
    ) -> None:
        self.config = config
        self.wallet = wallet
        self.client = client
        self.now = now
        self.max_fee = max_fee

    def settle(self, raw: bytes) -> Result:
        transfer = iso20022.parse_pacs008(raw)
        mapping = self.config.assets.resolve(
            assetmap.External(
                rail=assetmap.FIAT,
                scheme="iso4217",
                code=transfer.amount.currency,
            )
        )
        amount = base_units(transfer.amount.value, mapping.decimals)
        account = transfer.creditor.account.strip()
        to = self.config.accounts.get(account)
        if not to:
            _fail(UNRESOLVED, f"account {account!r}")

        at = int(self.now())
        # Exposure is reserved before signing, so a burst of messages cannot
        # overshoot a limit while transactions are in flight.
        reservation = self.config.limits.submit(mapping.canonical, to, amount, at)
        payload: dict[str, Any] = {
            "asset": mapping.canonical,
            "to": to,
            "amount": amount,
        }
        if transfer.end_to_end_id.strip():
            payload["memo"] = transfer.end_to_end_id

        wallet = replace(self.wallet, max_fee=self.max_fee or self.wallet.max_fee)
        try:
            tx = wallet.build(self.client, types.TX_TRANSFER, payload, now=at)
            tx_hash = self.client.submit(tx)
        except Exception as exc:
            # A failed submit must not hold exposure, so a retry can succeed.
            self.config.limits.release(reservation.id)
            raise exc
        return Result(
            tx_hash,
            transfer.end_to_end_id,
            mapping.canonical,
            amount,
            to,
            reservation.id,
        )
