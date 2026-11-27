"""Grant-scoped disclosure for sealed memos and shielded notes.

Mirrors internal/compliance/disclosure. A memo or note opens only through a
grant, and a grant reaches only the items in its scope. A user grant is issued by
the data owner; an exceptional grant needs two distinct approvers and a
legal-process reference. Every grant and every open or denied open is logged.
"""

from __future__ import annotations

import hashlib
import threading
import time
from dataclasses import dataclass, field

from . import memo, shielded

USER = "user"
EXCEPTIONAL = "exceptional"


class DisclosureError(Exception):
    pass


class InvalidGrant(DisclosureError):
    pass


class NoGrant(DisclosureError):
    pass


class Forbidden(DisclosureError):
    pass


class NotActive(DisclosureError):
    pass


class Expired(DisclosureError):
    pass


class OutOfScope(DisclosureError):
    pass


class NoMemo(DisclosureError):
    pass


class NoNote(DisclosureError):
    pass


class DecryptFailed(DisclosureError):
    pass


@dataclass
class Grant:
    kind: str
    subject: str
    scope: list[str]
    from_ts: int
    until: int
    purpose: str
    granted_by: str
    granted_at: int
    approvers: list[str] = field(default_factory=list)
    legal_process: str = ""
    id: str = ""


@dataclass
class Event:
    seq: int
    time: int
    result: str
    actor: str = ""
    grant: str = ""
    kind: str = ""
    transfer: str = ""
    note: str = ""
    reason: str = ""
    scope: list[str] = field(default_factory=list)
    purpose: str = ""
    approvers: list[str] = field(default_factory=list)

    def to_dict(self) -> dict[str, object]:
        out: dict[str, object] = {"seq": self.seq, "time": self.time, "result": self.result}
        for name in ("actor", "grant", "kind", "transfer", "note", "reason", "purpose"):
            value = getattr(self, name)
            if value:
                out[name] = value
        if self.scope:
            out["scope"] = list(self.scope)
        if self.approvers:
            out["approvers"] = list(self.approvers)
        return out


class Manager:
    def __init__(self) -> None:
        self._memos: dict[str, bytes] = {}
        self._notes: dict[str, bytes] = {}
        self._grants: dict[str, Grant] = {}
        self._events: list[Event] = []
        self._lock = threading.Lock()

    def add_memo(self, transfer: str, sealed: bytes) -> None:
        if not transfer.strip() or not sealed:
            raise InvalidGrant("transfer and sealed memo are required")
        try:
            memo.validate(sealed)
        except memo.MemoError as exc:
            raise InvalidGrant(str(exc)) from exc
        with self._lock:
            if transfer in self._memos:
                raise InvalidGrant(f"transfer {transfer!r} already registered")
            self._memos[transfer] = bytes(sealed)

    def add_note(self, commitment: str, envelope: bytes) -> None:
        commitment = commitment.strip().lower()
        try:
            raw = bytes.fromhex(commitment)
        except ValueError as exc:
            raise InvalidGrant("commitment must be a 48-byte hex point") from exc
        if len(raw) != 48:
            raise InvalidGrant("commitment must be a 48-byte hex point")
        try:
            shielded.parse_point(raw)
            shielded.validate_envelope(envelope)
        except shielded.ShieldedError as exc:
            raise InvalidGrant(str(exc)) from exc
        with self._lock:
            if commitment in self._notes:
                raise InvalidGrant(f"commitment {commitment!r} already registered")
            self._notes[commitment] = bytes(envelope)

    def grant(self, grant: Grant) -> Grant:
        grant.subject = grant.subject.strip()
        grant.purpose = grant.purpose.strip()
        grant.granted_by = grant.granted_by.strip()
        grant.legal_process = grant.legal_process.strip()
        grant.scope = _normalize(grant.scope)
        grant.approvers = _normalize(grant.approvers)
        _validate(grant)
        if not grant.id:
            grant.id = _grant_id(grant)
        with self._lock:
            if grant.id in self._grants:
                raise InvalidGrant(f"grant {grant.id!r} already exists")
            self._grants[grant.id] = grant
            self._append(Event(
                seq=0, time=grant.granted_at, result="granted", actor=grant.granted_by,
                grant=grant.id, kind=grant.kind, scope=list(grant.scope),
                purpose=grant.purpose, approvers=list(grant.approvers),
            ))
        return grant

    def grant_by_id(self, grant_id: str) -> Grant | None:
        with self._lock:
            return self._grants.get(grant_id)

    def open(self, actor: str, grant_id: str, transfer: str, seed: bytes, at: int) -> bytes:
        grant = self._authorize(actor, grant_id, transfer, at, False)
        with self._lock:
            sealed = self._memos.get(transfer)
        if sealed is None:
            self._deny(actor, grant_id, grant.kind, transfer, at, "unknown transfer", False)
            raise NoMemo(transfer)
        try:
            plaintext = memo.open_memo(seed, sealed)
        except memo.MemoError as exc:
            self._deny(actor, grant_id, grant.kind, transfer, at, "decrypt failed", False)
            raise DecryptFailed(transfer) from exc
        self._opened(grant, actor, transfer, at, False)
        return plaintext

    def open_note(self, actor: str, grant_id: str, commitment: str, seed: bytes, at: int) -> tuple[str, int]:
        commitment = commitment.strip().lower()
        grant = self._authorize(actor, grant_id, commitment, at, True)
        with self._lock:
            envelope = self._notes.get(commitment)
        if envelope is None:
            self._deny(actor, grant_id, grant.kind, commitment, at, "unknown note", True)
            raise NoNote(commitment)
        try:
            asset, amount = shielded.AuditorKey(seed).open(envelope)
        except shielded.ShieldedError as exc:
            self._deny(actor, grant_id, grant.kind, commitment, at, "decrypt failed", True)
            raise DecryptFailed(commitment) from exc
        self._opened(grant, actor, commitment, at, True)
        return asset, amount

    def _authorize(self, actor: str, grant_id: str, item: str, at: int, note: bool) -> Grant:
        with self._lock:
            grant = self._grants.get(grant_id)
        if grant is None:
            self._deny(actor, grant_id, "", item, at, "no grant", note)
            raise NoGrant(grant_id)
        if grant.subject != actor.strip():
            self._deny(actor, grant_id, grant.kind, item, at, "not grant subject", note)
            raise Forbidden(actor)
        if at < grant.from_ts:
            self._deny(actor, grant_id, grant.kind, item, at, "not active yet", note)
            raise NotActive(grant_id)
        if at >= grant.until:
            self._deny(actor, grant_id, grant.kind, item, at, "expired", note)
            raise Expired(grant_id)
        if item not in grant.scope:
            self._deny(actor, grant_id, grant.kind, item, at, "outside scope", note)
            raise OutOfScope(item)
        return grant

    def events(self, after: int = 0, limit: int = 100) -> list[dict[str, object]]:
        limit = 100 if limit <= 0 else min(limit, 1000)
        with self._lock:
            return [event.to_dict() for event in self._events if event.seq > after][:limit]

    def _deny(self, actor: str, grant_id: str, kind: str, item: str, at: int, reason: str, note: bool) -> None:
        with self._lock:
            self._append(Event(
                seq=0, time=at or int(time.time()), result="denied", actor=actor,
                grant=grant_id, kind=kind, note=item if note else "",
                transfer="" if note else item, reason=reason,
            ))

    def _opened(self, grant: Grant, actor: str, item: str, at: int, note: bool) -> None:
        with self._lock:
            self._append(Event(
                seq=0, time=at, result="opened", actor=actor, grant=grant.id,
                kind=grant.kind, note=item if note else "",
                transfer="" if note else item, scope=list(grant.scope),
                purpose=grant.purpose, approvers=list(grant.approvers),
            ))

    def _append(self, event: Event) -> None:
        event.seq = self._events[-1].seq + 1 if self._events else 1
        if not event.time:
            event.time = int(time.time())
        self._events.append(event)


def _validate(grant: Grant) -> None:
    if not grant.subject:
        raise InvalidGrant("subject is required")
    if not grant.purpose:
        raise InvalidGrant("purpose is required")
    if not 1 <= len(grant.scope) <= 64:
        raise InvalidGrant("scope must list 1 to 64 items")
    if grant.from_ts <= 0 or grant.until <= grant.from_ts:
        raise InvalidGrant("until must be after a positive from")
    if grant.granted_at <= 0:
        raise InvalidGrant("granted_at is required")
    if grant.kind == USER:
        if grant.approvers or grant.legal_process:
            raise InvalidGrant("a user grant takes no approvers or legal process")
    elif grant.kind == EXCEPTIONAL:
        if len(grant.approvers) < 2:
            raise InvalidGrant("exceptional access needs at least two approvers")
        if not grant.legal_process:
            raise InvalidGrant("exceptional access needs a legal process reference")
    else:
        raise InvalidGrant("kind must be user or exceptional")


def _normalize(values: list[str]) -> list[str]:
    return sorted({value.strip() for value in values if value.strip()})


def _grant_id(grant: Grant) -> str:
    digest = hashlib.sha256()
    digest.update(b"arne-disclosure-grant-v1")
    parts = [
        grant.kind, grant.subject.strip(), grant.purpose.strip(),
        str(grant.from_ts), str(grant.until),
        *_normalize(grant.scope), "", *_normalize(grant.approvers),
    ]
    for part in parts:
        digest.update(b"\x00" + part.encode())
    return digest.digest()[:16].hex()
