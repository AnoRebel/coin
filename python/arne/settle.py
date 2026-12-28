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
from .sdk import ApiError, Client, Wallet, refused

UNRESOLVED = "unresolved"
INVALID = "invalid"
DUPLICATE = "duplicate"  # the message IDs were paid with other content
# Not decided: sent with an unknown outcome, or not sent because of something other
# than the message, such as an unreachable node. Settle the same message again.
PENDING = "pending"
FAILED = "failed"  # the ledger refused the payment, so nothing moved


class SettleError(Exception):
    """A settlement was refused, or it is still open."""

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


# How long a payment may wait for a block, in seconds. It also bounds how long a
# payment with an unknown outcome can hold up the next one.
DEFAULT_TTL = 600

# How often a message is signed again when sending it gets no answer.
MAX_RETRIES = 2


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

    def _resolve(self, key: str = "") -> int:
        """Settle what earlier calls left open; one payment is in flight at a time.

        Returns how many payments of the message ``key`` ended without being made."""
        retries = 0
        try:  # glob would hide a directory that cannot be read
            names = sorted(os.listdir(self.journal.dir))
        except OSError as exc:
            _fail(PENDING, f"journal: {exc}")
        for path in (self.journal.dir / name for name in names if name.endswith(".open.json")):
            entry = self.journal.read(path)
            paid = entry["result"]
            # Its exposure is missing after a crash, or when another connector that
            # shares this journal opened it.
            self.config.limits.hold(connector_limits.Reservation(
                paid["reservation"], paid["asset"], paid["to"], paid["amount"], int(self.now()),
            ))
            try:
                # Not sent again if its message is already paid, as after joining two
                # journals.
                self._confirm(entry, resend=not self.journal.done_path(entry["key"]).exists())
            except SettleError as exc:
                # A failed payment is closed, and its message starts afresh, unless
                # this is the message and a node had refused it: that would only repeat.
                if exc.code != FAILED or (entry["key"] == key and entry.get("refused")):
                    raise
                if entry["key"] == key:
                    retries = entry.get("retries", 0) + 1
        return retries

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
            try:
                receipt = self.client.receipt(tx_hash)
                if not isinstance(receipt, dict) or receipt.get("hash") != tx_hash:
                    # Something other than a node answered, such as a maintenance page.
                    raise ValueError("the reply is not this payment's receipt")
            except Exception as exc:
                undecided = isinstance(exc, ApiError) and exc.status == 404
                if not undecided:
                    reason = str(exc)
            else:
                if receipt["success"]:
                    self._finish(entry)
                    return
                if receipt.get("fee"):
                    self._close_failed(entry)
                    _fail(FAILED, f"{receipt.get('code')}: {receipt.get('error')}")
                # A failure that cost nothing did not use the nonce, so the
                # transaction can still be included.
                undecided = True
            if undecided:
                paid = self._on_ledger(tx, entry["result"])
                if paid:
                    self._finish(entry)
                    return
                if paid is False:
                    self._close_failed(entry)
                    if entry.get("refused"):
                        _fail(FAILED, f"refused and expired: {entry['refused']}")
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

    def _on_ledger(self, tx: types.Tx, want: dict[str, Any]) -> bool | None:
        """Look a payment up in the ledger's own record of transfers.

        Every validator agrees on that record, and unlike receipts it is complete on
        a node that started from a snapshot. False means the payment was not made and
        cannot be any more: the same answer that lacks it is from a block past its
        expiry. The two must come together, because a load balancer can send two
        requests to nodes at different heights. None means it is not decided."""
        try:
            got = self.client.transfer(want["hash"])
            # Something other than a node may have answered, such as a maintenance page.
            same = isinstance(got, dict) and all(
                got.get(field) == want[field] for field in ("hash", "to", "asset", "amount")
            )
            return True if same else None
        except Exception as exc:
            final = (
                isinstance(exc, ApiError) and exc.status == 404
                and exc.code == "TRANSFER_NOT_FOUND" and exc.chain == tx.chain
                and isinstance(exc.block_time, int) and 0 < tx.expires_at < exc.block_time
            )
            return False if final else None

    def _note_refusal(self, entry: dict[str, Any], exc: Exception) -> None:
        """Record the error a node or proxy answered a payment with, or that the last
        retry got no answer.

        It is not final by itself: with several nodes behind a proxy, one that is behind
        can refuse for lack of funds what another accepted. Without the record, a message
        that always fails the same way would be signed afresh after every expiry, and
        hold up the ones behind it for good."""
        if isinstance(exc, ApiError) or entry.get("retries", 0) >= MAX_RETRIES:
            entry["refused"] = str(exc)
            try:
                self.journal.write(self.journal.open_path(entry["key"]), entry, create=False)
            except OSError as failed:
                _fail(PENDING, f"tx {entry['result']['hash']}: {exc} (journal: {failed})")

    def _note(self, entry: dict[str, Any], kind: str) -> None:
        """Tell the Go connector, which saves its exposure, how a payment it opened
        ended: ``.release`` if it failed, ``.hold`` if it was made."""
        if not entry.get("counted"):
            return
        paid = entry["result"]
        self.journal.write(self.journal.dir / f"{paid['reservation']}{kind}", {
            "id": paid["reservation"], "asset": paid["asset"], "counterparty": paid["to"],
            "amount": paid["amount"], "at": int(self.now()),
        }, create=False)

    def _finish(self, entry: dict[str, Any]) -> None:
        self._note(entry, ".hold")
        self.journal.finish(entry)

    def _close_failed(self, entry: dict[str, Any]) -> None:
        self._note(entry, ".release")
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
        retries = 0
        if self.journal is not None:
            retries = self._resolve(key)
            if self.journal.done_path(key).exists():
                paid = self.journal.read(self.journal.done_path(key))
                if paid["document"] != document:
                    _fail(DUPLICATE, "message IDs were already used for a different payment: "
                                     f"tx {paid['result']['hash']}")
                return Result(**{**paid["result"], "duplicate": True})

        at = int(self.now())
        # Before the limits, so that attempts during an outage do not use up the rate.
        try:
            nonce = int(self.client.account(self.wallet.address)["nonce"])
        except Exception as exc:
            raise SettleError(PENDING, f"nothing was sent: account: {exc}") from exc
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

        wallet = replace(self.wallet, max_fee=self.max_fee or self.wallet.max_fee, ttl=DEFAULT_TTL)
        try:
            tx = wallet.build(self.client, types.TX_TRANSFER, payload, nonce=nonce, now=at)
            result = Result(
                tx.hash(), transfer.end_to_end_id, mapping.canonical, amount, to, reservation.id,
            )
            stored = asdict(result)
            del stored["duplicate"]
            entry = {
                "key": key, "document": document, "tx": cbor.encode(tx.to_cbor()).hex(),
                "nonce": tx.nonce, "expires": tx.expires_at, "result": stored,
            }
            if retries:
                entry["retries"] = retries
            if self.journal is not None:
                try:
                    self.journal.write(self.journal.open_path(key), entry, create=True)
                except OSError as exc:
                    self.config.limits.unsent(reservation.id)
                    raise SettleError(PENDING, f"nothing was sent: journal: {exc}") from exc
        except Exception:
            self.config.limits.release(reservation.id)
            raise
        try:
            self.client.submit(tx)
        except Exception as exc:
            if self.journal is not None:
                self._note_refusal(entry, exc)
            elif refused(exc):
                self.config.limits.release(reservation.id)
                raise
            # The money may have moved, so the exposure stays held.
            raise SettleError(PENDING, f"tx {result.hash}: {exc}") from exc
        if self.journal is not None:
            self._confirm(entry, resend=False)
        return result
