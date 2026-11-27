"""Epoch-rotation group messaging, byte-compatible with ``internal/mls``.

Members share one secret per epoch, and every add, remove, or update rotates
it. This is the MLS group-key model, not RFC 9420 on the wire: commits are
Ed25519-signed canonical CBOR and the epoch secret is sealed to each member
with the memo primitive. A removed member keeps the epochs it already had, so
removal protects later epochs, not earlier messages.
"""

from __future__ import annotations

import base64
import os
import threading
from dataclasses import dataclass, field
from typing import Any

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey
from cryptography.hazmat.primitives.ciphers.aead import ChaCha20Poly1305
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

from . import cbor, memo

VERSION = 1
MAX_MEMBERS = 256
MAX_PLAINTEXT = 32 << 10

COMMIT_DOMAIN = "arne-group-commit-v1"
KEY_INFO = "arne-group-key-v1"

ADD = "add"
REMOVE = "remove"
UPDATE = "update"
ACTIONS = frozenset({ADD, REMOVE, UPDATE})

# Stable codes, mirroring the Go sentinels.
GROUP = "group"
MEMBER = "member"
DUPLICATE = "duplicate"
NOT_MEMBER = "not_member"
COMMIT = "commit"
STALE = "stale"
SIGNATURE = "signature"
DECRYPT = "decrypt"


class MlsError(Exception):
    """A rejected group operation, with a stable code for conformance."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code


def _fail(code: str, message: str) -> None:
    raise MlsError(code, message)


def _random(count: int = 32) -> bytes:
    return os.urandom(count)


@dataclass
class Member:
    id: str
    identity: bytes
    key: bytes

    def validate(self) -> None:
        if not self.id or len(self.id) > 128:
            _fail(GROUP, "member id")
        if len(self.identity) != 32:
            _fail(GROUP, "member identity")
        if len(self.key) != 32:
            _fail(GROUP, "member key")


@dataclass
class Signer:
    id: str
    key: bytes  # 32-byte Ed25519 seed


@dataclass
class Commit:
    v: int
    group: str
    base_epoch: int
    epoch: int
    action: str
    members: list[Member]
    wrapped: dict[str, bytes]
    signer: str
    identity: bytes
    sig: bytes = b""


@dataclass
class Welcome:
    group: str
    epoch: int
    members: list[Member]
    sealed: bytes


@dataclass
class Document:
    """Public group state: member public keys and the epoch secret sealed to
    each member. A node stores and relays it without holding any private key."""

    v: int
    group: str
    epoch: int
    members: list[Member]
    wrapped: dict[str, bytes]


@dataclass
class State:
    """One member's private view: the public document plus the epoch secrets
    that member has recovered."""

    doc: Document
    secrets: dict[int, bytes] = field(default_factory=dict)


@dataclass
class Group:
    id: str
    epoch: int
    members: list[Member]
    secrets: dict[int, bytes] = field(default_factory=dict)
    wrapped: dict[str, bytes] = field(default_factory=dict)
    _lock: threading.RLock = field(default_factory=threading.RLock, repr=False)

    def member(self, member_id: str) -> Member | None:
        with self._lock:
            return _find_member(self.members, member_id)

    def welcome(self, member_id: str) -> Welcome:
        with self._lock:
            member = _find_member(self.members, member_id)
            if member is None:
                _fail(MEMBER, "unknown member")
            sealed = memo.seal(member.key, self.secrets[self.epoch])
            return Welcome(self.id, self.epoch, _clone_members(self.members), sealed)

    def commit(self, action: str, change: Member | None, signer: Signer) -> Commit:
        with self._lock:
            signer_member = _find_member(self.members, signer.id)
            if signer_member is None:
                _fail(NOT_MEMBER, "not a group member")
            if len(signer.key) != 32:
                _fail(COMMIT, "signer key")
            public = (
                Ed25519PrivateKey.from_private_bytes(signer.key).public_key().public_bytes_raw()
            )
            if public != signer_member.identity:
                _fail(SIGNATURE, "bad commit signature")
            next_members = _transition(action, self.members, change)
            secret = _random(32)
            wrapped = {m.id: memo.seal(m.key, secret) for m in next_members}
            commit = Commit(
                v=VERSION,
                group=self.id,
                base_epoch=self.epoch,
                epoch=self.epoch + 1,
                action=action,
                members=_clone_members(next_members),
                wrapped=wrapped,
                signer=signer.id,
                identity=bytes(signer_member.identity),
            )
            body = _commit_body(commit)
            commit.sig = Ed25519PrivateKey.from_private_bytes(signer.key).sign(body)
            return commit

    def apply(self, commit: Commit, member_id: str, seed: bytes) -> None:
        with self._lock:
            verify_commit(self._document_locked(), commit)
            if _find_member(commit.members, member_id) is None:
                _fail(NOT_MEMBER, "not a group member")
            sealed = commit.wrapped.get(member_id)
            if sealed is None:
                _fail(NOT_MEMBER, "not a group member")
            try:
                secret = memo.open_memo(seed, sealed)
            except memo.MemoError:
                _fail(DECRYPT, "cannot decrypt")
            if len(secret) != 32:
                _fail(DECRYPT, "cannot decrypt")
            self.epoch = commit.epoch
            self.members = _clone_members(commit.members)
            self.wrapped = dict(commit.wrapped)
            self.secrets[self.epoch] = secret

    def document(self) -> Document:
        """Return the public group state: safe to store on an untrusted node."""
        with self._lock:
            return self._document_locked()

    def _document_locked(self) -> Document:
        return Document(
            VERSION, self.id, self.epoch, _clone_members(self.members), dict(self.wrapped)
        )

    def state(self) -> State:
        """Return this member's private view, including every epoch secret."""
        with self._lock:
            return State(
                doc=self._document_locked(),
                secrets={epoch: bytes(secret) for epoch, secret in self.secrets.items()},
            )

    def seal(self, plaintext: bytes) -> bytes:
        if len(plaintext) > MAX_PLAINTEXT:
            _fail(GROUP, "plaintext too large")
        with self._lock:
            secret = self.secrets.get(self.epoch)
            epoch = self.epoch
            group = self.id
        if secret is None:
            _fail(DECRYPT, "cannot decrypt")
        nonce = _random(12)
        ct = _epoch_aead(group, secret).encrypt(nonce, plaintext, None)
        return cbor.encode({"v": VERSION, "epoch": epoch, "nonce": nonce, "ct": ct})

    def open(self, envelope: bytes) -> bytes:
        try:
            value = cbor.decode_map(envelope)
        except cbor.CBORError:
            _fail(DECRYPT, "envelope")
        if len(value) != 4:
            _fail(DECRYPT, "envelope")
        if value.get("v") != VERSION:
            _fail(DECRYPT, "envelope version")
        epoch = value.get("epoch")
        nonce = value.get("nonce")
        ct = value.get("ct")
        if not isinstance(epoch, int) or isinstance(epoch, bool):
            _fail(DECRYPT, "envelope epoch")
        if not isinstance(nonce, bytes) or len(nonce) != 12:
            _fail(DECRYPT, "envelope nonce")
        if not isinstance(ct, bytes):
            _fail(DECRYPT, "envelope ciphertext")
        with self._lock:
            secret = self.secrets.get(epoch)
            group = self.id
        if secret is None:
            _fail(DECRYPT, "cannot decrypt")
        try:
            return _epoch_aead(group, secret).decrypt(nonce, ct, None)
        except Exception:
            _fail(DECRYPT, "cannot decrypt")


def new(id: str, members: list[Member]) -> Group:
    """Create a group at epoch 0."""
    _validate_group_id(id)
    _validate_members(members)
    secret = _random(32)
    wrapped = {m.id: memo.seal(m.key, secret) for m in _clone_members(members)}
    return Group(
        id=id, epoch=0, members=_clone_members(members),
        secrets={0: secret}, wrapped=wrapped,
    )


def generate_member(member_id: str) -> tuple[Member, bytes, bytes]:
    """Create a member's signing seed, memo seed, and public record."""
    private = Ed25519PrivateKey.generate()
    seed = private.private_bytes_raw()
    identity = private.public_key().public_bytes_raw()
    memo_seed = _random(32)
    return Member(member_id, identity, memo.public_key(memo_seed)), seed, memo_seed


def join(welcome: Welcome, member_id: str, seed: bytes) -> Group:
    """Build a member's view from a welcome sealed to that member's key."""
    _validate_group_id(welcome.group)
    _validate_members(welcome.members)
    member = _find_member(welcome.members, member_id)
    if member is None:
        _fail(MEMBER, "unknown member")
    try:
        public = memo.public_key(seed)
    except memo.MemoError:
        _fail(NOT_MEMBER, "not a group member")
    if public != member.key:
        _fail(NOT_MEMBER, "not a group member")
    try:
        secret = memo.open_memo(seed, welcome.sealed)
    except memo.MemoError:
        _fail(DECRYPT, "cannot decrypt")
    if len(secret) != 32:
        _fail(DECRYPT, "cannot decrypt")
    return Group(
        id=welcome.group,
        epoch=welcome.epoch,
        members=_clone_members(welcome.members),
        secrets={welcome.epoch: secret},
        wrapped={member_id: bytes(welcome.sealed)},
    )


def restore(state: State, member_id: str, seed: bytes) -> Group:
    """Rebuild a member's view from a public document and the epoch secrets it
    already holds. A fresh joiner recovers the current epoch from the document;
    a removed member keeps the epochs it had."""
    _validate_document_core(state.doc)
    group = Group(
        id=state.doc.group,
        epoch=state.doc.epoch,
        members=_clone_members(state.doc.members),
        secrets={epoch: bytes(secret) for epoch, secret in state.secrets.items()},
        wrapped=dict(state.doc.wrapped),
    )
    for secret in group.secrets.values():
        if len(secret) != 32:
            _fail(GROUP, "epoch secret")
    member = _find_member(group.members, member_id)
    if member is None:
        if not group.secrets:
            _fail(NOT_MEMBER, "not a group member")
        return group
    try:
        public = memo.public_key(seed)
    except memo.MemoError:
        _fail(NOT_MEMBER, "not a group member")
    if public != member.key:
        _fail(NOT_MEMBER, "not a group member")
    if group.epoch not in group.secrets:
        sealed = state.doc.wrapped.get(member_id)
        if sealed is None:
            _fail(NOT_MEMBER, "not a group member")
        try:
            secret = memo.open_memo(seed, sealed)
        except memo.MemoError:
            _fail(DECRYPT, "cannot decrypt")
        if len(secret) != 32:
            _fail(DECRYPT, "cannot decrypt")
        group.secrets[group.epoch] = secret
    return group


def validate_document(doc: Document) -> None:
    """Check a public document received from a client."""
    _validate_document_core(doc)
    if len(doc.wrapped) != len(doc.members):
        _fail(GROUP, "wrapped secrets")
    for member in doc.members:
        if not doc.wrapped.get(member.id):
            _fail(GROUP, f"no wrapped secret for {member.id}")


def _validate_document_core(doc: Document) -> None:
    if doc.v != VERSION:
        _fail(GROUP, "version")
    _validate_group_id(doc.group)
    _validate_members(doc.members)


def verify_commit(current: Document, commit: Commit) -> None:
    """Check a commit against the public document without applying it."""
    _validate_document_core(current)
    if commit.v != VERSION or commit.group != current.group:
        _fail(COMMIT, "version or group")
    if commit.base_epoch != current.epoch or commit.epoch != current.epoch + 1:
        _fail(STALE, "commit does not extend this epoch")
    _validate_members(commit.members)
    signer = _find_member(current.members, commit.signer)
    if signer is None or signer.identity != commit.identity:
        _fail(SIGNATURE, "bad commit signature")
    try:
        Ed25519PublicKey.from_public_bytes(commit.identity).verify(
            commit.sig, _commit_body(commit)
        )
    except InvalidSignature:
        _fail(SIGNATURE, "bad commit signature")
    _validate_transition(commit.action, current.members, commit.members)
    if len(commit.wrapped) != len(commit.members):
        _fail(COMMIT, "wrapped secrets")
    for member in commit.members:
        if not commit.wrapped.get(member.id):
            _fail(COMMIT, f"no wrapped secret for {member.id}")


def _b64(raw: bytes) -> str:
    return base64.b64encode(raw).decode()


def _unb64(value: Any, field: str) -> bytes:
    if not isinstance(value, str) or not value:
        _fail(GROUP, f"{field} is required")
    try:
        return base64.b64decode(value, validate=True)
    except Exception:
        _fail(GROUP, f"{field} must be base64")


def _members_json(members: list[Member]) -> list[dict[str, str]]:
    return [
        {"id": m.id, "identity": _b64(m.identity), "key": _b64(m.key)}
        for m in _clone_members(members)
    ]


def _members_from_json(items: Any) -> list[Member]:
    if not isinstance(items, list):
        _fail(GROUP, "members")
    members = []
    for item in items:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str):
            _fail(GROUP, "member")
        members.append(
            Member(item["id"], _unb64(item.get("identity"), "identity"), _unb64(item.get("key"), "key"))
        )
    return members


def _int(value: Any, field: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        _fail(GROUP, f"{field} must be an integer")
    return value


def document_json(doc: Document) -> dict[str, Any]:
    return {
        "v": doc.v,
        "group": doc.group,
        "epoch": doc.epoch,
        "members": _members_json(doc.members),
        "wrapped": {key: _b64(value) for key, value in doc.wrapped.items()},
    }


def document_from_json(data: Any) -> Document:
    if not isinstance(data, dict):
        _fail(GROUP, "document")
    group = data.get("group")
    if not isinstance(group, str):
        _fail(GROUP, "group")
    return Document(
        v=_int(data.get("v"), "v"),
        group=group,
        epoch=_int(data.get("epoch"), "epoch"),
        members=_members_from_json(data.get("members")),
        wrapped={
            key: _unb64(value, "wrapped")
            for key, value in (data.get("wrapped") or {}).items()
        },
    )


def commit_json(commit: Commit) -> dict[str, Any]:
    return {
        "v": commit.v,
        "group": commit.group,
        "base_epoch": commit.base_epoch,
        "epoch": commit.epoch,
        "action": commit.action,
        "members": _members_json(commit.members),
        "wrapped": {key: _b64(value) for key, value in commit.wrapped.items()},
        "signer": commit.signer,
        "identity": _b64(commit.identity),
        "sig": _b64(commit.sig),
    }


def commit_from_json(data: Any) -> Commit:
    if not isinstance(data, dict):
        _fail(COMMIT, "commit")
    group = data.get("group")
    action = data.get("action")
    signer = data.get("signer")
    if not isinstance(group, str) or not isinstance(action, str) or not isinstance(signer, str):
        _fail(COMMIT, "commit")
    return Commit(
        v=_int(data.get("v"), "v"),
        group=group,
        base_epoch=_int(data.get("base_epoch"), "base_epoch"),
        epoch=_int(data.get("epoch"), "epoch"),
        action=action,
        members=_members_from_json(data.get("members")),
        wrapped={
            key: _unb64(value, "wrapped")
            for key, value in (data.get("wrapped") or {}).items()
        },
        signer=signer,
        identity=_unb64(data.get("identity"), "identity"),
        sig=_unb64(data.get("sig"), "sig"),
    )


def state_json(state: State) -> dict[str, Any]:
    return {
        "doc": document_json(state.doc),
        "secrets": {str(epoch): _b64(secret) for epoch, secret in state.secrets.items()},
    }


def state_from_json(data: Any) -> State:
    if not isinstance(data, dict):
        _fail(GROUP, "state")
    secrets = data.get("secrets") or {}
    if not isinstance(secrets, dict):
        _fail(GROUP, "secrets")
    restored: dict[int, bytes] = {}
    for epoch, value in secrets.items():
        try:
            index = int(epoch)
        except (TypeError, ValueError):
            _fail(GROUP, "secret epoch")
        restored[index] = _unb64(value, "secret")
    return State(doc=document_from_json(data.get("doc")), secrets=restored)


def _epoch_aead(group: str, secret: bytes) -> ChaCha20Poly1305:
    info = KEY_INFO.encode() + b"\x00" + group.encode()
    key = HKDF(algorithm=hashes.SHA256(), length=32, salt=None, info=info).derive(secret)
    return ChaCha20Poly1305(key)


def _commit_body(commit: Commit) -> bytes:
    members = [{"id": m.id, "identity": m.identity, "key": m.key} for m in commit.members]
    return cbor.encode(
        {
            "dom": COMMIT_DOMAIN,
            "v": commit.v,
            "group": commit.group,
            "base_epoch": commit.base_epoch,
            "epoch": commit.epoch,
            "action": commit.action,
            "members": members,
            "wrapped": commit.wrapped,
            "signer": commit.signer,
            "identity": commit.identity,
        }
    )


def _transition(action: str, current: list[Member], change: Member | None) -> list[Member]:
    if action == ADD:
        if change is None:
            _fail(COMMIT, "action")
        if _find_member(current, change.id) is not None:
            _fail(DUPLICATE, "duplicate member")
        change.validate()
        return _clone_members([*current, change])
    if action == REMOVE:
        if change is None or _find_member(current, change.id) is None:
            _fail(MEMBER, "unknown member")
        return [m for m in current if m.id != change.id]
    if action == UPDATE:
        if change is None:
            _fail(COMMIT, "action")
        change.validate()
        next_members = _clone_members(current)
        for index, member in enumerate(next_members):
            if member.id == change.id:
                next_members[index] = change
                return next_members
        _fail(MEMBER, "unknown member")
    _fail(COMMIT, "action")


def _validate_transition(action: str, old: list[Member], next_members: list[Member]) -> None:
    if not next_members:
        _fail(COMMIT, "empty group")
    if action == ADD and len(next_members) != len(old) + 1:
        _fail(COMMIT, "add size")
    if action == REMOVE and len(next_members) != len(old) - 1:
        _fail(COMMIT, "remove size")
    if action == UPDATE and len(next_members) != len(old):
        _fail(COMMIT, "update size")
    if action not in ACTIONS:
        _fail(COMMIT, "action")
    changed = 0
    for member in next_members:
        previous = _find_member(old, member.id)
        if previous is None:
            if action != ADD:
                _fail(COMMIT, "unexpected member")
            changed += 1
            continue
        if previous.identity != member.identity or previous.key != member.key:
            changed += 1
    if action == ADD and changed != 1:
        _fail(COMMIT, "add change count")
    if action == REMOVE and changed != 0:
        _fail(COMMIT, "remove changed a member")
    if action == UPDATE and changed != 1:
        _fail(COMMIT, "update change count")


def _validate_group_id(value: str) -> None:
    if not value or len(value) > 128:
        _fail(GROUP, "group id")


def _validate_members(members: list[Member]) -> None:
    if not members or len(members) > MAX_MEMBERS:
        _fail(GROUP, "member count")
    seen: set[str] = set()
    for member in members:
        member.validate()
        if member.id in seen:
            _fail(DUPLICATE, "duplicate member")
        seen.add(member.id)


def _find_member(members: list[Member], member_id: str) -> Member | None:
    for member in members:
        if member.id == member_id:
            return member
    return None


def _clone_members(members: list[Member]) -> list[Member]:
    # Sorted by id, like the Go implementation, so commit bytes match.
    cloned = [Member(m.id, bytes(m.identity), bytes(m.key)) for m in members]
    cloned.sort(key=lambda m: m.id)
    return cloned


__all__ = [
    "ACTIONS",
    "ADD",
    "COMMIT",
    "COMMIT_DOMAIN",
    "DECRYPT",
    "DUPLICATE",
    "GROUP",
    "Group",
    "KEY_INFO",
    "MAX_MEMBERS",
    "MAX_PLAINTEXT",
    "MEMBER",
    "Member",
    "MlsError",
    "NOT_MEMBER",
    "REMOVE",
    "SIGNATURE",
    "STALE",
    "Signer",
    "UPDATE",
    "VERSION",
    "Welcome",
    "Commit",
    "Document",
    "State",
    "commit_from_json",
    "commit_json",
    "document_from_json",
    "document_json",
    "generate_member",
    "join",
    "new",
    "restore",
    "state_from_json",
    "state_json",
    "validate_document",
    "verify_commit",
]
