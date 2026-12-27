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

import contextlib
import fcntl
import hashlib
import json
import os
import tempfile
import threading
import time
from collections.abc import Callable, Iterator
from dataclasses import asdict, dataclass, replace
from pathlib import Path
from typing import Any

from . import assetmap, cbor, connector_limits, iso20022, types
from .sdk import ApiError, Client, Wallet

UNRESOLVED = "unresolved"
INVALID = "invalid"
DUPLICATE = "duplicate"  # the message IDs were paid with other content
PENDING = "pending"  # sent, outcome unknown; settle the same message again
FAILED = "failed"  # the ledger refused the payment, so nothing moved


class SettleError(Exception):
    """A settlement was refused, or its outcome is not known yet."""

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
    # Set when the message was paid earlier; nothing was sent now.
    duplicate: bool = False


_GUARD = threading.Lock()
_HELD: set[str] = set()  # journal directories this process is using


class Journal:
    """Records every payment on disk before it is submitted.

    A payment is ``<key>.open.json`` until the ledger has executed it, then
    ``<key>.json``. The key covers the message IDs, so a crash, a lost reply, or
    a resent file continues the same signed transaction instead of paying again.
    The Go connector reads and writes the same files.
    """

    def __init__(self, directory: str | os.PathLike[str]) -> None:
        self.dir = Path(directory)
        self.dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        self._mutex = threading.Lock()

    def open_path(self, key: str) -> Path:
        return self.dir / f"{key}.open.json"

    def done_path(self, key: str) -> Path:
        return self.dir / f"{key}.json"

    @contextlib.contextmanager
    def lock(self) -> Iterator[None]:
        """Admit one payment at a time, across threads and processes. Without it two
        of them could both find a message unpaid. The Go connector takes the same
        lock, a POSIX record lock on the file."""
        path = str(self.dir.resolve())
        with self._mutex:
            # A record lock does not exclude its own process, and closing any handle
            # on the file drops it, so claim the directory here first.
            with _GUARD:
                if path in _HELD:
                    raise SettleError(PENDING, f"journal {self.dir} is in use")
                _HELD.add(path)
            try:
                with open(self.dir / "lock", "a", encoding="utf-8") as handle:
                    try:
                        fcntl.lockf(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    except OSError as exc:
                        raise SettleError(PENDING, f"journal {self.dir} is in use") from exc
                    yield
            finally:
                _HELD.discard(path)

    def read(self, path: Path) -> dict[str, Any]:
        """Read an entry. Its payment may have been made, so an unreadable one stops
        everything until an operator has looked."""
        try:
            entry = json.loads(path.read_text(encoding="utf-8"))
            if entry["key"] != path.name.split(".")[0] or len(entry["result"]["hash"]) != 64:
                raise ValueError("not a payment record")
            return entry
        except (OSError, ValueError, KeyError, TypeError) as exc:
            raise SettleError(PENDING, f"unreadable journal file {path}: {exc}") from exc

    def write(self, path: Path, entry: dict[str, Any], create: bool) -> None:
        descriptor, temp = tempfile.mkstemp(prefix=".tmp-", dir=self.dir)
        try:
            with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
                json.dump(entry, handle)
                handle.flush()
                os.fsync(handle.fileno())
            if create:
                os.link(temp, path)  # fails if another process has it
            else:
                os.replace(temp, path)
        finally:
            Path(temp).unlink(missing_ok=True)
        self._sync()

    def _sync(self) -> None:
        descriptor = os.open(self.dir, os.O_RDONLY)
        try:
            os.fsync(descriptor)
        finally:
            os.close(descriptor)

    def finish(self, entry: dict[str, Any]) -> None:
        self.write(self.done_path(entry["key"]), entry, create=False)
        self.drop(entry)

    def drop(self, entry: dict[str, Any]) -> None:
        self.open_path(entry["key"]).unlink()
        self._sync()


def _payment_key(network: str, transfer: iso20022.Transfer) -> str:
    """Identify a message on a network. The signing account is left out, so changing
    it does not pay old messages again."""
    digest = hashlib.sha256()
    for part in (network, transfer.debtor.agent, transfer.message_id, transfer.end_to_end_id):
        raw = part.encode()
        digest.update(f"{len(raw)}:".encode() + raw)
    return digest.hexdigest()


# Failures from before the nonce check, which a repeat of an executed transaction
# always gets. Any other failure without a fee may still have failed on its fee,
# without using the nonce, so it is final only once the transaction has expired.
_NOT_EXECUTED = frozenset((
    "INVALID_SCHEMA", "WRONG_NETWORK", "EXPIRED", "BAD_SIGNATURE", "BAD_NONCE",
))


def _refused(exc: Exception) -> bool:
    """Whether the node definitely did not take the transaction."""
    # HTTP_ERROR came from a proxy in between, which cannot say.
    return isinstance(exc, ApiError) and 400 <= exc.status < 500 and exc.code != "HTTP_ERROR"


class Pipeline:
    """Settles inbound pacs.008 messages from one connector account."""

    def __init__(
        self,
        config: Config,
        wallet: Wallet,
        client: Client,
        now: Callable[[], float] = time.time,
        max_fee: int = 0,
        journal: Journal | None = None,
        confirm: float = 30.0,
    ) -> None:
        self.config = config
        self.wallet = wallet
        self.client = client
        self.now = now
        self.max_fee = max_fee
        # Without a journal, settling a message twice pays it twice.
        self.journal = journal
        self.confirm = confirm

    def _resolve(self) -> None:
        """Settle what earlier calls left open; one payment is in flight at a time."""
        for path in sorted(self.journal.dir.glob("*.open.json")):
            entry = self.journal.read(path)
            paid = entry["result"]
            # Its exposure is missing after a crash, or when another connector that
            # shares this journal opened it.
            self.config.limits.hold(connector_limits.Reservation(
                paid["reservation"], paid["asset"], paid["to"], paid["amount"], int(self.now()),
            ))
            try:
                self._confirm(entry, resend=True)
            except SettleError as exc:
                # A failed payment is closed; its message may be settled afresh.
                if exc.code != FAILED:
                    raise

    def _confirm(self, entry: dict[str, Any], resend: bool) -> None:
        tx_hash = entry["result"]["hash"]
        try:
            tx = types.Tx.from_cbor(cbor.decode_map(bytes.fromhex(entry["tx"])))
            if tx.hash() != tx_hash:
                raise ValueError("transaction does not match its hash")
        except (ValueError, KeyError, TypeError) as exc:
            _fail(PENDING, f"journal {self.journal.open_path(entry['key'])}: {exc}")
        deadline = time.monotonic() + self.confirm
        while True:
            reason = "no receipt yet"
            undecided = False
            # Read before the receipt. Once the chain is past the expiry nothing can
            # change the outcome, so the receipt that follows is the last one.
            over = self._expired(tx)
            try:
                receipt = self.client.receipt(tx_hash)
            except Exception as exc:
                undecided = isinstance(exc, ApiError) and exc.status == 404
                if not undecided:
                    reason = str(exc)
            else:
                if receipt["success"]:
                    self.journal.finish(entry)
                    return
                if receipt.get("fee") or (over and receipt.get("code") not in _NOT_EXECUTED):
                    self._close_failed(entry)
                    _fail(FAILED, f"{receipt.get('code')}: {receipt.get('error')}")
                # A failure that cost nothing did not use the nonce, so the
                # transaction can still be included.
                undecided = True
            if undecided and self._dead(tx):
                self._close_failed(entry)
                _fail(FAILED, "expired before it was included")
            if undecided and resend:
                resend = False
                try:
                    self.client.submit(tx)
                except Exception as sent:
                    reason = str(sent)
            if time.monotonic() >= deadline:
                _fail(PENDING, f"tx {tx_hash}: {reason} "
                               f"(journal {self.journal.open_path(entry['key'])})")
            time.sleep(0.2)

    def _dead(self, tx: types.Tx) -> bool:
        """Whether a transaction can never be included. The chain itself must be past
        the expiry, not just the local clock, with the nonce still unused: a node
        that is catching up shows an old nonce, but also an old block time."""
        try:
            return self._expired(tx) and self.client.account(tx.signer)["nonce"] <= tx.nonce
        except Exception:
            return False

    def _expired(self, tx: types.Tx) -> bool:
        try:
            status = self.client.status()
            return status["chain"] == tx.chain and 0 < tx.expires_at < status["time"]
        except Exception:
            return False

    def _close_failed(self, entry: dict[str, Any]) -> None:
        self.config.limits.release(entry["result"]["reservation"])
        self.journal.drop(entry)

    def settle(self, raw: bytes) -> Result:
        with self.journal.lock() if self.journal else contextlib.nullcontext():
            return self._settle(raw)

    def _settle(self, raw: bytes) -> Result:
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

        key = _payment_key(self.wallet.keypair.network, transfer)
        document = hashlib.sha256(raw).hexdigest()
        if self.journal is not None:
            self._resolve()
            if self.journal.done_path(key).exists():
                paid = self.journal.read(self.journal.done_path(key))
                if paid["document"] != document:
                    _fail(DUPLICATE, "message IDs were already used for a different payment: "
                                     f"tx {paid['result']['hash']}")
                return Result(**{**paid["result"], "duplicate": True})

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
            result = Result(
                tx.hash(), transfer.end_to_end_id, mapping.canonical, amount, to, reservation.id,
            )
            stored = asdict(result)
            del stored["duplicate"]
            entry = {
                "key": key, "document": document, "tx": cbor.encode(tx.to_cbor()).hex(),
                "nonce": tx.nonce, "expires": tx.expires_at, "result": stored,
            }
            if self.journal is not None:
                self.journal.write(self.journal.open_path(key), entry, create=True)
        except Exception:
            self.config.limits.release(reservation.id)
            raise
        try:
            self.client.submit(tx)
        except Exception as exc:
            if not _refused(exc):
                # The money may have moved, so the exposure stays held.
                raise SettleError(PENDING, f"tx {result.hash}: {exc}") from exc
            if self.journal is not None:
                self.journal.drop(entry)
            self.config.limits.release(reservation.id)
            raise
        if self.journal is not None:
            self._confirm(entry, resend=False)
        return result
