"""Opt-in sealed memos: only the recipient's viewing key decrypts them.

Version 2 is HPKE (RFC 9180) with the X25519 + ML-KEM-768 hybrid KEM, so a memo
recorded today stays sealed unless both algorithms are broken. Version 1 used
X25519 alone; it still opens, and a 32-byte recipient key still seals to it, so
keys shared before version 2 keep working. Mirrors internal/memo.
"""

from __future__ import annotations

import hashlib
import os
from dataclasses import dataclass

from cryptography.hazmat.primitives import hashes, hpke
from cryptography.hazmat.primitives.asymmetric.mlkem import MLKEM768PrivateKey, MLKEM768PublicKey
from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey, X25519PublicKey
from cryptography.hazmat.primitives.ciphers.aead import ChaCha20Poly1305
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

from . import cbor

VERSION_X25519 = 1
VERSION_HYBRID = 2
PUBLIC_KEY_SIZE = 1216
LEGACY_PUBLIC_KEY_SIZE = 32
MAX_PLAINTEXT = 256
_INFO = b"arne-memo-v1"
_HYBRID_INFO = b"arne-memo-v2"
_ML_KEM_PUBLIC = 1184
_HYBRID_OVERHEAD = 1120 + 16  # encapsulated key and tag
_SUITE = hpke.Suite(hpke.KEM.MLKEM768_X25519, hpke.KDF.HKDF_SHA256, hpke.AEAD.CHACHA20_POLY1305)


class MemoError(ValueError):
    pass


@dataclass
class _Envelope:
    version: int
    epk: bytes
    nonce: bytes
    ct: bytes


def _derive(seed: bytes) -> tuple[bytes, bytes]:
    """Ed25519 seed to deterministic, explicitly clamped X25519 key pair."""
    if len(seed) != 32:
        raise MemoError("seed length")
    scalar = bytearray(hashlib.sha256(_INFO + seed).digest())
    scalar[0] &= 248
    scalar[31] &= 127
    scalar[31] |= 64
    private = X25519PrivateKey.from_private_bytes(bytes(scalar))
    public = private.public_key().public_bytes_raw()
    return bytes(scalar), public


def _hybrid_parts(seed: bytes) -> tuple[MLKEM768PrivateKey, X25519PrivateKey]:
    """Expand the wallet seed into the hybrid KEM's two private keys."""
    if len(seed) != 32:
        raise MemoError("seed length")
    root = hashlib.sha256(_HYBRID_INFO + seed).digest()
    expanded = hashlib.shake_256(root).digest(96)
    return (
        MLKEM768PrivateKey.from_seed_bytes(expanded[:64]),
        X25519PrivateKey.from_private_bytes(expanded[64:]),
    )


def _hybrid_recipient(key: bytes) -> hpke.MLKEM768X25519PublicKey:
    try:
        return hpke.MLKEM768X25519PublicKey(
            MLKEM768PublicKey.from_public_bytes(key[:_ML_KEM_PUBLIC]),
            X25519PublicKey.from_public_bytes(key[_ML_KEM_PUBLIC:]),
        )
    except ValueError as exc:
        raise MemoError("recipient key") from exc


def public_key(seed: bytes) -> bytes:
    """Hybrid memo public key to share with senders."""
    ml_kem, x25519 = _hybrid_parts(seed)
    return ml_kem.public_key().public_bytes_raw() + x25519.public_key().public_bytes_raw()


def legacy_public_key(seed: bytes) -> bytes:
    """X25519-only key. Not post-quantum: use it only to recognise a key shared
    before version 2."""
    return _derive(seed)[1]


def matches(seed: bytes, key: bytes) -> bool:
    """Whether key is one of the seed's memo public keys."""
    try:
        want = legacy_public_key(seed) if len(key) == LEGACY_PUBLIC_KEY_SIZE else public_key(seed)
    except MemoError:
        return False
    return want == key


def check_public_key(key: bytes) -> None:
    """Reject a recipient key that seal could not use."""
    if len(key) == PUBLIC_KEY_SIZE:
        _hybrid_recipient(key)
    elif len(key) != LEGACY_PUBLIC_KEY_SIZE:
        raise MemoError("recipient key")


def _key(shared: bytes) -> bytes:
    return HKDF(algorithm=hashes.SHA256(), length=32, salt=None, info=_INFO).derive(shared)


def seal(
    recipient: bytes,
    plaintext: bytes,
    ephemeral_seed: bytes | None = None,
    nonce: bytes | None = None,
) -> bytes:
    """Seal to a memo public key: a hybrid key gives a version 2 envelope, a
    32-byte key a version 1 envelope. The seed and nonce apply to version 1 only;
    version 2 always uses fresh randomness."""
    if len(plaintext) > MAX_PLAINTEXT:
        raise MemoError(f"memo above {MAX_PLAINTEXT} bytes")
    if len(recipient) == PUBLIC_KEY_SIZE:
        try:
            ct = _SUITE.encrypt(bytes(plaintext), _hybrid_recipient(bytes(recipient)), _HYBRID_INFO)
        except ValueError as exc:
            raise MemoError("recipient key") from exc
        return cbor.encode({"v": VERSION_HYBRID, "ct": ct})
    if len(recipient) != LEGACY_PUBLIC_KEY_SIZE:
        raise MemoError("recipient key")
    ephemeral_seed = ephemeral_seed or os.urandom(32)
    nonce = nonce or os.urandom(12)
    if len(ephemeral_seed) != 32 or len(nonce) != 12:
        raise MemoError("ephemeral seed or nonce length")
    ephemeral_private, ephemeral_public = _derive(ephemeral_seed)
    try:
        shared = X25519PrivateKey.from_private_bytes(ephemeral_private).exchange(
            X25519PublicKey.from_public_bytes(recipient)
        )
    except ValueError as exc:  # a low-order key
        raise MemoError("recipient key") from exc
    ct = ChaCha20Poly1305(_key(shared)).encrypt(nonce, plaintext, None)
    return cbor.encode({"v": VERSION_X25519, "epk": ephemeral_public, "nonce": nonce, "ct": ct})


def open_memo(seed: bytes, sealed: bytes) -> bytes:
    env = _parse(sealed)
    if env.version == VERSION_HYBRID:
        key = hpke.MLKEM768X25519PrivateKey(*_hybrid_parts(seed))
        try:
            return _SUITE.decrypt(env.ct, key, _HYBRID_INFO)
        except Exception as exc:  # noqa: BLE001 - any failure means no cleartext
            raise MemoError("cannot decrypt") from exc
    private, _ = _derive(seed)
    try:
        shared = X25519PrivateKey.from_private_bytes(private).exchange(
            X25519PublicKey.from_public_bytes(env.epk)
        )
        return ChaCha20Poly1305(_key(shared)).decrypt(env.nonce, env.ct, None)
    except Exception as exc:  # noqa: BLE001 - any failure means no cleartext
        raise MemoError("cannot decrypt") from exc


def validate(sealed: bytes) -> None:
    """Shape and size checks the ledger can perform without decrypting."""
    env = _parse(sealed)
    overhead = _HYBRID_OVERHEAD if env.version == VERSION_HYBRID else 16
    if not overhead <= len(env.ct) <= MAX_PLAINTEXT + overhead:
        raise MemoError("ciphertext length")


def _parse(raw: bytes) -> _Envelope:
    try:
        m = cbor.decode_map(raw)
    except cbor.CBORError as exc:
        raise MemoError(f"malformed sealed memo: {exc}") from exc
    version = m.get("v")
    # bool is an int subclass, and Go rejects anything but an unsigned integer.
    if type(version) is not int or version not in (VERSION_X25519, VERSION_HYBRID):
        raise MemoError("sealed memo version")
    fields = ("ct",) if version == VERSION_HYBRID else ("epk", "nonce", "ct")
    if len(m) != len(fields) + 1:
        raise MemoError("unknown sealed memo field")
    values = []
    for key in fields:
        value = m.get(key)
        if not isinstance(value, (bytes, bytearray)):
            raise MemoError(key)
        values.append(bytes(value))
    if version == VERSION_HYBRID:
        return _Envelope(version, b"", b"", values[0])
    epk, nonce, ct = values
    if len(epk) != 32 or len(nonce) != 12:
        raise MemoError("key or nonce length")
    return _Envelope(version, epk, nonce, ct)


__all__ = [
    "LEGACY_PUBLIC_KEY_SIZE",
    "PUBLIC_KEY_SIZE",
    "MemoError",
    "check_public_key",
    "legacy_public_key",
    "matches",
    "open_memo",
    "public_key",
    "seal",
    "validate",
]
