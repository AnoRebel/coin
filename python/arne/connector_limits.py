"""Connector exposure caps, rate limits, and governed limit changes.

Mirrors internal/connector/limits. A reservation is the connector's promise to
move value; submitting one checks the single-transfer size, the counterparty's
rate window, the asset-wide exposure cap, and the counterparty exposure cap, in
that order, before any value moves. Releasing a reservation gives the exposure
back.
"""

from __future__ import annotations

import json
import secrets
from dataclasses import dataclass, field, replace


class LimitsError(Exception):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"limits: {code}: {message}")
        self.code = code


def _fail(code: str, message: str) -> None:
    raise LimitsError(code, message)


def _text(field: str, value: str, maximum: int) -> None:
    if not value.strip():
        _fail("invalid", f"{field} is required")
    if len(value) > maximum:
        _fail("invalid", f"{field} must be at most {maximum} characters")


@dataclass(frozen=True)
class Policy:
    asset: str
    max_exposure: int
    max_counterparty_exposure: int
    max_transfer: int
    rate_count: int
    rate_window: int

    def validate(self) -> None:
        _text("asset", self.asset, 128)
        if self.max_exposure <= 0 or self.max_counterparty_exposure <= 0 or self.max_transfer <= 0:
            _fail("invalid", "caps must be positive")
        if self.max_transfer > self.max_counterparty_exposure:
            _fail("invalid", "max_transfer above max_counterparty_exposure")
        if self.max_counterparty_exposure > self.max_exposure:
            _fail("invalid", "max_counterparty_exposure above max_exposure")
        if self.rate_count <= 0 or self.rate_window <= 0:
            _fail("invalid", "rate_count and rate_window must be positive")


@dataclass(frozen=True)
class Reservation:
    id: str
    asset: str
    counterparty: str
    amount: int
    at: int
    released: bool = False


@dataclass(frozen=True)
class Change:
    asset: str
    actor: str
    reason: str
    at: int
    prior: Policy | None
    next: Policy


@dataclass
class Book:
    policies: dict[str, Policy] = field(default_factory=dict)
    exposure_by_asset: dict[str, int] = field(default_factory=dict)
    counterparty_exposure: dict[str, int] = field(default_factory=dict)
    rates: dict[str, list[int]] = field(default_factory=dict)
    held: dict[str, Reservation] = field(default_factory=dict)
    history_log: list[Change] = field(default_factory=list)
    seq: int = 0

    def govern(self, next_policy: Policy, actor: str, reason: str, now: int) -> Change:
        next_policy.validate()
        _text("actor", actor, 128)
        _text("reason", reason, 512)
        if now < 0:
            _fail("invalid", "now must not be negative")
        change = Change(
            asset=next_policy.asset,
            actor=actor,
            reason=reason,
            at=now,
            prior=self.policies.get(next_policy.asset),
            next=next_policy,
        )
        self.policies[next_policy.asset] = next_policy
        self.history_log.append(change)
        return change

    def submit(self, asset: str, counterparty: str, amount: int, now: int) -> Reservation:
        policy = self.policies.get(asset)
        if policy is None:
            _fail("asset is not configured", asset)
        _text("counterparty", counterparty, 128)
        if amount <= 0:
            _fail("invalid", "amount must be positive")
        if now < 0:
            _fail("invalid", "now must not be negative")
        if amount > policy.max_transfer:
            _fail("transfer exceeds the maximum size", f"{amount} above {policy.max_transfer}")

        key = _key(asset, counterparty)
        window = [at for at in self.rates.get(key, []) if at > now - policy.rate_window]
        self.rates[key] = window
        if len(window) >= policy.rate_count:
            _fail("rate limit exceeded", f"{policy.rate_count} per {policy.rate_window}s")

        exposure = self.exposure_by_asset.get(asset, 0)
        if exposure + amount > policy.max_exposure:
            _fail("exposure cap reached", f"asset {asset} has {exposure} of {policy.max_exposure}")
        held = self.counterparty_exposure.get(key, 0)
        if held + amount > policy.max_counterparty_exposure:
            _fail(
                "exposure cap reached",
                f"counterparty {counterparty} has {held} of {policy.max_counterparty_exposure}",
            )

        self.seq += 1
        reservation = Reservation(
            # Random: connectors that share a payment journal must not give two
            # reservations the same ID.
            id=secrets.token_hex(16),
            asset=asset,
            counterparty=counterparty,
            amount=amount,
            at=now,
        )
        self.held[reservation.id] = reservation
        self.exposure_by_asset[asset] = exposure + amount
        self.counterparty_exposure[key] = held + amount
        self.rates[key] = window + [now]
        return reservation

    def unsent(self, reservation_id: str) -> None:
        """Give back the rate slot of a reservation whose payment was never sent, so that
        attempts during a fault do not use up the limit. Its exposure is still held."""
        reservation = self.held.get(reservation_id)
        if reservation is None:
            return
        window = self.rates.get(_key(reservation.asset, reservation.counterparty), [])
        if reservation.at in window:
            window.remove(reservation.at)

    def hold(self, reservation: Reservation) -> bool:
        """Restore a reservation of a payment that is still open, whatever the caps
        say: its money may already have moved. Reports whether the book changed."""
        old = self.held.get(reservation.id)
        if old is not None and not old.released:
            return False
        self.held[reservation.id] = reservation
        key = _key(reservation.asset, reservation.counterparty)
        self.exposure_by_asset[reservation.asset] = (
            self.exposure(reservation.asset) + reservation.amount
        )
        self.counterparty_exposure[key] = (
            self.counterparty_exposure.get(key, 0) + reservation.amount
        )
        return True

    def release(self, reservation_id: str) -> Reservation:
        reservation = self.held.get(reservation_id)
        if reservation is None:
            _fail("unknown reservation", reservation_id)
        if reservation.released:
            _fail("reservation is already released", reservation_id)
        released = replace(reservation, released=True)
        self.held[reservation_id] = released
        key = _key(released.asset, released.counterparty)
        self.exposure_by_asset[released.asset] -= released.amount
        self.counterparty_exposure[key] -= released.amount
        return released

    def exposure(self, asset: str) -> int:
        return self.exposure_by_asset.get(asset, 0)

    def held_for(self, asset: str, counterparty: str) -> int:
        return self.counterparty_exposure.get(_key(asset, counterparty), 0)

    def history(self) -> tuple[Change, ...]:
        return tuple(self.history_log)

    def reservation(self, reservation_id: str) -> Reservation | None:
        return self.held.get(reservation_id)

    def marshal_state(self) -> bytes:
        """Outstanding reservations and rate windows, in the Go state format."""
        return json.dumps(
            {
                "v": 1,
                "seq": self.seq,
                "reservations": [
                    {
                        "id": r.id, "asset": r.asset, "counterparty": r.counterparty,
                        "amount": r.amount, "at": r.at, "released": False,
                    }
                    for r in self.held.values()
                    if not r.released
                ],
                "rates": {key: window for key, window in self.rates.items() if window},
            },
            separators=(",", ":"),
        ).encode()

    def load_state(self, raw: bytes) -> None:
        """Restore saved state into a book that has policies but no reservations."""
        if self.held or self.seq:
            _fail("invalid", "state must be loaded into an empty book")
        try:
            data = json.loads(raw)
        except ValueError as exc:
            raise LimitsError("invalid", f"state: {exc}") from exc
        if not isinstance(data, dict) or set(data) - {"v", "seq", "reservations", "rates"}:
            _fail("invalid", "state has unknown fields")
        if data.get("v") != 1:
            _fail("invalid", f"state version {data.get('v')}")
        seq = data.get("seq", 0)
        if not isinstance(seq, int) or isinstance(seq, bool) or seq < 0:
            _fail("invalid", "state seq")
        for index, item in enumerate(data.get("reservations") or []):
            if not isinstance(item, dict):
                _fail("invalid", f"state reservation {index}")
            amount = item.get("amount")
            if (
                not item.get("id")
                or item.get("released")
                or not isinstance(amount, int)
                or isinstance(amount, bool)
                or amount <= 0
                or item["id"] in self.held
            ):
                _fail("invalid", f"state reservation {index}")
            reservation = Reservation(
                id=str(item["id"]), asset=str(item.get("asset", "")),
                counterparty=str(item.get("counterparty", "")),
                amount=amount, at=int(item.get("at", 0)),
            )
            key = _key(reservation.asset, reservation.counterparty)
            self.held[reservation.id] = reservation
            self.exposure_by_asset[reservation.asset] = (
                self.exposure_by_asset.get(reservation.asset, 0) + amount
            )
            self.counterparty_exposure[key] = self.counterparty_exposure.get(key, 0) + amount
        for key, window in (data.get("rates") or {}).items():
            self.rates[str(key)] = [int(at) for at in window]
        self.seq = seq


def _key(asset: str, counterparty: str) -> str:
    return asset + "\x00" + counterparty
