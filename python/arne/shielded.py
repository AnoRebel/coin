"""Shielded-pool cryptography: commitments, range proofs, nullifiers, and keys.

Amounts and assets are hidden. The note owner is public so the pool can verify
spend authorization; a zero-knowledge spend proof arrives with the
shield/transfer/unshield flows. Byte-compatible with internal/shielded.
"""

from __future__ import annotations

import hashlib
import os
from dataclasses import dataclass

from cryptography.hazmat.primitives.asymmetric.ed25519 import (
    Ed25519PrivateKey,
    Ed25519PublicKey,
)
from py_ecc.bls.hash_to_curve import hash_to_G1
from py_ecc.bls.point_compression import compress_G1, decompress_G1
from py_ecc.optimized_bls12_381 import G1, Z1, add, curve_order, multiply

from . import cbor, memo, smt

VERSION = 1
RANGE_BITS = 64
DST = b"ARNE_SHIELDED_V1"

NOTE_DOMAIN = b"arne-note-commit-v1"
ASSET_DOMAIN = b"arne-asset-tag-v1"
NULLIFIER_DOMAIN = b"arne-nullifier-v1"
RANGE_DOMAIN = b"arne-range-v1"
NK_DOMAIN = b"arne-shielded-nk-v1"
IVK_DOMAIN = b"arne-shielded-ivk-v1"
AUDITOR_DOMAIN = b"arne-shielded-audit-v1"
SPEND_AUTH_DOMAIN = b"arne-spend-auth-v1"

NOTE_PREFIX = "shielded/note/"
NULLIFIER_PREFIX = "shielded/nullifier/"


class ShieldedError(ValueError):
    pass


class DoubleUse(ShieldedError):
    pass


class Forged(ShieldedError):
    pass


class UnknownNote(ShieldedError):
    pass


def _sha(*parts: bytes) -> bytes:
    h = hashlib.sha256()
    for part in parts:
        h.update(part)
    return h.digest()


def _point_bytes(p) -> bytes:
    return compress_G1(p).to_bytes(48, "big")


def _point_from_bytes(raw: bytes):
    if len(raw) != 48:
        raise ShieldedError("point length")
    value = int.from_bytes(raw, "big")
    try:
        point = decompress_G1(value)
    except Exception as exc:  # noqa: BLE001 - py-ecc raises ValueError variants
        raise ShieldedError("point encoding") from exc
    if _point_bytes(point) != raw:
        raise ShieldedError("point encoding")
    return point


def _neg(p):
    return (p[0], -p[1], p[2])


def _sub(a, b):
    return add(a, _neg(b))


def _scalar(raw: bytes) -> int:
    return int.from_bytes(raw, "big") % curve_order


def _scalar_bytes(value: int) -> bytes:
    return (value % curve_order).to_bytes(32, "big")


def _read(rnd, n: int) -> bytes:
    raw = rnd.read(n) if rnd is not None else os.urandom(n)
    if len(raw) != n:
        raise ShieldedError("randomness exhausted")
    return raw


def _h_generator():
    return hash_to_G1(b"arne-pedersen-h-v1", DST, hashlib.sha256)


H_GENERATOR = _h_generator()
ASSET_GENERATOR = hash_to_G1(b"arne-pedersen-asset-v1", DST, hashlib.sha256)


def generators() -> tuple[bytes, bytes]:
    """Return the two fixed generators so vectors can pin them."""
    return _point_bytes(H_GENERATOR), _point_bytes(ASSET_GENERATOR)


def asset_tag(asset: str) -> bytes:
    return _sha(ASSET_DOMAIN, asset.encode())


@dataclass
class Note:
    asset: str
    amount: int
    owner: bytes
    rcm: bytes

    def commitment(self) -> bytes:
        if not self.asset:
            raise ShieldedError("empty asset")
        if len(self.owner) != 32:
            raise ShieldedError("owner key length")
        if len(self.rcm) != 32:
            raise ShieldedError("note randomness")
        return _sha(
            NOTE_DOMAIN,
            asset_tag(self.asset),
            self.amount.to_bytes(8, "big"),
            self.owner,
            self.rcm,
        )


def derive_nullifier(nullifier_key: bytes, commitment: bytes) -> bytes:
    if len(nullifier_key) != 32 or len(commitment) != 32:
        raise ShieldedError("nullifier input length")
    return _sha(NULLIFIER_DOMAIN, nullifier_key, commitment)


def _challenge(cv, index: int, c, a0, a1) -> int:
    return _scalar(
        _sha(
            RANGE_DOMAIN,
            _point_bytes(cv),
            index.to_bytes(8, "big"),
            _point_bytes(c),
            _point_bytes(a0),
            _point_bytes(a1),
        )
    )


def commit_value(amount: int, rnd=None) -> tuple[bytes, bytes]:
    """Commit to an amount and prove it lies in [0, 2^64).

    Returns (commitment, proof). The proof is a two-branch Chaum-Pedersen
    argument per bit; the value commitment is the sum of the bit commitments.
    """
    if amount < 0 or amount > 0xFFFFFFFFFFFFFFFF:
        raise ShieldedError("amount out of range")
    bits = RANGE_BITS
    cs, rs, nonces = [], [], []
    a0s, a1s = [], []
    e0s, e1s = [0] * bits, [0] * bits
    s0s, s1s = [0] * bits, [0] * bits

    for i in range(bits):
        r = _scalar(_read(rnd, 32))
        rs.append(r)
        c = multiply(H_GENERATOR, r)
        bit = (amount >> i) & 1
        if bit == 1:
            c = add(c, G1)
        cs.append(c)
        k = _scalar(_read(rnd, 32))
        nonces.append(k)
        if bit == 0:
            a0s.append(multiply(H_GENERATOR, k))
            e1 = _scalar(_read(rnd, 32))
            e1s[i] = e1
            s1 = _scalar(_read(rnd, 32))
            s1s[i] = s1
            a1s.append(_sub(multiply(H_GENERATOR, s1), multiply(_sub(c, G1), e1)))
        else:
            a1s.append(multiply(H_GENERATOR, k))
            e0 = _scalar(_read(rnd, 32))
            e0s[i] = e0
            s0 = _scalar(_read(rnd, 32))
            s0s[i] = s0
            a0s.append(_sub(multiply(H_GENERATOR, s0), multiply(c, e0)))

    cv = Z1
    for c in cs:
        cv = add(cv, c)

    for i in range(bits):
        e = _challenge(cv, i, cs[i], a0s[i], a1s[i])
        if (amount >> i) & 1 == 0:
            e0s[i] = (e - e1s[i]) % curve_order
            s0s[i] = (nonces[i] + e0s[i] * rs[i]) % curve_order
        else:
            e1s[i] = (e - e0s[i]) % curve_order
            s1s[i] = (nonces[i] + e1s[i] * rs[i]) % curve_order

    proof = cbor.encode(
        {
            "v": VERSION,
            "bits": bits,
            "cs": [_point_bytes(c) for c in cs],
            "e0": [_scalar_bytes(e) for e in e0s],
            "e1": [_scalar_bytes(e) for e in e1s],
            "s0": [_scalar_bytes(s) for s in s0s],
            "s1": [_scalar_bytes(s) for s in s1s],
        }
    )
    return _point_bytes(cv), proof


def verify_value(commitment: bytes, proof: bytes) -> None:
    """Raise ShieldedError unless the range proof and commitment agree."""
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"range proof: {exc}") from exc
    if set(m) != {"v", "bits", "cs", "e0", "e1", "s0", "s1"}:
        raise ShieldedError("range proof fields")
    if m["v"] != VERSION:
        raise ShieldedError("range proof version")
    bits = m["bits"]
    if not isinstance(bits, int) or not 0 < bits <= RANGE_BITS:
        raise ShieldedError("range proof width")
    lists = []
    for key in ("cs", "e0", "e1", "s0", "s1"):
        value = m[key]
        if not isinstance(value, list) or len(value) != bits:
            raise ShieldedError("range proof list")
        lists.append([bytes(v) for v in value])
    cs_raw, e0_raw, e1_raw, s0_raw, s1_raw = lists
    cs = [_point_from_bytes(raw) for raw in cs_raw]
    e0s = [_scalar(raw) for raw in e0_raw]
    e1s = [_scalar(raw) for raw in e1_raw]
    s0s = [_scalar(raw) for raw in s0_raw]
    s1s = [_scalar(raw) for raw in s1_raw]
    cv = _point_from_bytes(commitment)
    total = Z1
    for i in range(bits):
        c = cs[i]
        a0 = _sub(multiply(H_GENERATOR, s0s[i]), multiply(c, e0s[i]))
        a1 = _sub(multiply(H_GENERATOR, s1s[i]), multiply(_sub(c, G1), e1s[i]))
        if (e0s[i] + e1s[i]) % curve_order != _challenge(cv, i, c, a0, a1):
            raise ShieldedError("range proof challenge")
        total = add(total, c)
    if _point_bytes(total) != _point_bytes(cv):
        raise ShieldedError("range proof commitment")


def _derive_key(domain: bytes, seed: bytes) -> bytes:
    if len(seed) != 32:
        raise ShieldedError("seed length")
    return _sha(domain, seed)


class IncomingKey:
    """Decrypts notes addressed to the owner; cannot spend or derive nullifiers."""

    def __init__(self, seed: bytes) -> None:
        self.seed = seed

    def public(self) -> bytes:
        return memo.public_key(self.seed)

    def open(self, envelope: bytes) -> Note:
        env = _parse_envelope(envelope)
        try:
            plaintext = memo.open_memo(self.seed, env["note"])
        except memo.MemoError as exc:
            raise ShieldedError("cannot decrypt note") from exc
        return _decode_note(plaintext)


class ViewKey(IncomingKey):
    """Adds nullifier derivation. It has no signing method, so a leaked view
    key cannot move funds."""

    def __init__(self, seed: bytes, nullifier_key: bytes) -> None:
        super().__init__(seed)
        self.nullifier_key = nullifier_key

    def nullifier(self, commitment: bytes) -> bytes:
        return derive_nullifier(self.nullifier_key, commitment)


class SpendKey:
    def __init__(self, seed: bytes) -> None:
        if len(seed) != 32:
            raise ShieldedError("seed length")
        self.seed = bytes(seed)
        self._owner = Ed25519PrivateKey.from_private_bytes(self.seed)
        self.nullifier_key = _derive_key(NK_DOMAIN, self.seed)
        self.ivk_seed = _derive_key(IVK_DOMAIN, self.seed)

    def owner(self) -> bytes:
        return self._owner.public_key().public_bytes_raw()

    def incoming_key(self) -> IncomingKey:
        return IncomingKey(self.ivk_seed)

    def full_view_key(self) -> ViewKey:
        return ViewKey(self.ivk_seed, self.nullifier_key)

    def nullifier(self, commitment: bytes) -> bytes:
        return derive_nullifier(self.nullifier_key, commitment)

    def sign_spend(self, nullifier: bytes, commitment: bytes) -> bytes:
        return self._owner.sign(SPEND_AUTH_DOMAIN + nullifier + commitment)


class AuditorKey:
    def __init__(self, seed: bytes) -> None:
        self.seed = _derive_key(AUDITOR_DOMAIN, seed)

    def public(self) -> bytes:
        return memo.public_key(self.seed)

    def open(self, envelope: bytes) -> tuple[str, int]:
        env = _parse_envelope(envelope)
        if not env["audit"]:
            raise ShieldedError("no audit ciphertext")
        try:
            plaintext = memo.open_memo(self.seed, env["audit"])
        except memo.MemoError as exc:
            raise ShieldedError("cannot decrypt audit") from exc
        m = cbor.decode_map(plaintext)
        if set(m) != {"asset", "amount"}:
            raise ShieldedError("audit plaintext")
        return m["asset"], m["amount"]


def seal_note(note: Note, recipient: bytes, auditor: bytes | None = None, rnd=None) -> bytes:
    if len(recipient) != 32:
        raise ShieldedError("recipient key")
    plaintext = cbor.encode({"asset": note.asset, "amount": note.amount, "rcm": note.rcm})
    note_ct = memo.seal(recipient, plaintext, _read(rnd, 32), _read(rnd, 12))
    audit_ct = b""
    if auditor:
        if len(auditor) != 32:
            raise ShieldedError("auditor key")
        audit_plain = cbor.encode({"asset": note.asset, "amount": note.amount})
        audit_ct = memo.seal(auditor, audit_plain, _read(rnd, 32), _read(rnd, 12))
    return cbor.encode({"v": VERSION, "note": note_ct, "audit": audit_ct})


def _parse_envelope(raw: bytes) -> dict:
    try:
        m = cbor.decode_map(raw)
    except cbor.CBORError as exc:
        raise ShieldedError(f"envelope: {exc}") from exc
    if set(m) != {"v", "note", "audit"} or m["v"] != VERSION:
        raise ShieldedError("envelope fields")
    if not isinstance(m["note"], (bytes, bytearray)) or not m["note"]:
        raise ShieldedError("note ciphertext")
    if not isinstance(m["audit"], (bytes, bytearray)):
        raise ShieldedError("audit ciphertext")
    return {"v": m["v"], "note": bytes(m["note"]), "audit": bytes(m["audit"])}


def _decode_note(plaintext: bytes) -> Note:
    m = cbor.decode_map(plaintext)
    if set(m) != {"asset", "amount", "rcm"}:
        raise ShieldedError("note plaintext")
    if not isinstance(m["asset"], str) or not m["asset"]:
        raise ShieldedError("note asset")
    if not isinstance(m["amount"], int) or not 0 <= m["amount"] <= 0xFFFFFFFFFFFFFFFF:
        raise ShieldedError("note amount")
    rcm = bytes(m["rcm"])
    if len(rcm) != 32:
        raise ShieldedError("note randomness")
    return Note(m["asset"], m["amount"], b"", rcm)


def _spend_auth_message(nullifier: bytes, commitment: bytes) -> bytes:
    return SPEND_AUTH_DOMAIN + nullifier + commitment


class Pool:
    """Commitment tree plus nullifier set in one sparse Merkle tree."""

    def __init__(self) -> None:
        self.tree = smt.Tree()

    def root(self) -> bytes:
        return self.tree.state_root()

    def insert(self, note: Note) -> bytes:
        cm = note.commitment()
        key = NOTE_PREFIX + cm.hex()
        if self.tree.get(key) is not None:
            raise ShieldedError("duplicate commitment")
        self.tree.set(key, cbor.encode({"owner": note.owner}))
        return cm

    def contains(self, commitment: bytes) -> bool:
        return self.tree.get(NOTE_PREFIX + commitment.hex()) is not None

    def owner(self, commitment: bytes) -> bytes | None:
        raw = self.tree.get(NOTE_PREFIX + commitment.hex())
        if raw is None:
            return None
        m = cbor.decode_map(raw)
        owner = m.get("owner")
        return bytes(owner) if isinstance(owner, (bytes, bytearray)) else None

    def spend(self, commitment: bytes, nullifier: bytes, signature: bytes) -> None:
        owner = self.owner(commitment)
        if owner is None:
            raise UnknownNote("unknown note commitment")
        if len(nullifier) != 32 or nullifier == b"\x00" * 32:
            raise Forged("empty nullifier")
        try:
            Ed25519PublicKey.from_public_bytes(owner).verify(
                signature, _spend_auth_message(nullifier, commitment)
            )
        except Exception as exc:  # noqa: BLE001 - any failure is a bad signature
            raise Forged("spend authorization failed") from exc
        key = NULLIFIER_PREFIX + nullifier.hex()
        if self.tree.get(key) is not None:
            raise DoubleUse("nullifier already spent")
        self.tree.set(key, commitment)

    def spent(self, nullifier: bytes) -> bool:
        return self.tree.get(NULLIFIER_PREFIX + nullifier.hex()) is not None
