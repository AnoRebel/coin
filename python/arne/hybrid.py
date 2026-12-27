"""Hybrid Ed25519 + ML-DSA-65 registration and signatures.

Mirrors internal/crypto/hybrid. Verification requires both components, so a
hybrid account cannot be downgraded by stripping one signature.
"""

from __future__ import annotations

from dataclasses import dataclass

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import (
    Ed25519PrivateKey,
    Ed25519PublicKey,
)
from cryptography.hazmat.primitives.asymmetric.mldsa import MLDSA65PrivateKey, MLDSA65PublicKey
from dilithium_py.ml_dsa import ML_DSA_65

CONTEXT = b"arne-hybrid-v1"

ED25519_PUBLIC_KEY_SIZE = 32
ED25519_SIGNATURE_SIZE = 64
ML_DSA_PUBLIC_KEY_SIZE = 1952
ML_DSA_SIGNATURE_SIZE = 3309
# A packed key or signature is the Ed25519 part, then the ML-DSA-65 part.
PUBLIC_KEY_SIZE = ED25519_PUBLIC_KEY_SIZE + ML_DSA_PUBLIC_KEY_SIZE
SIGNATURE_SIZE = ED25519_SIGNATURE_SIZE + ML_DSA_SIGNATURE_SIZE


class HybridError(Exception):
    pass


class InvalidKey(HybridError):
    pass


class PartialSignature(HybridError):
    pass


class VerifyFailed(HybridError):
    pass


@dataclass
class Key:
    ed25519: bytes
    ml_dsa_65: bytes


@dataclass
class Signature:
    ed25519: bytes
    ml_dsa_65: bytes


def register(key: Key) -> None:
    if len(key.ed25519) != ED25519_PUBLIC_KEY_SIZE:
        raise InvalidKey("ed25519 public key")
    if len(key.ml_dsa_65) != ML_DSA_PUBLIC_KEY_SIZE:
        raise InvalidKey("ml-dsa-65 public key")


def sign(ed_seed: bytes, ml_private: bytes, message: bytes) -> Signature:
    if len(ed_seed) != 32:
        raise InvalidKey("ed25519 seed")
    if len(ml_private) != 4032:  # ML-DSA-65 private key size
        raise InvalidKey("ml-dsa-65 private key")
    if not message:
        raise InvalidKey("empty message")
    private = Ed25519PrivateKey.from_private_bytes(ed_seed)
    return Signature(
        ed25519=private.sign(message),
        ml_dsa_65=ML_DSA_65.sign(ml_private, message, ctx=CONTEXT, deterministic=True),
    )


def verify(key: Key, message: bytes, signature: Signature) -> None:
    register(key)
    if not message:
        raise InvalidKey("empty message")
    if not signature.ed25519 or not signature.ml_dsa_65:
        raise PartialSignature("signature is missing a component")
    if len(signature.ed25519) != ED25519_SIGNATURE_SIZE or len(signature.ml_dsa_65) != ML_DSA_SIGNATURE_SIZE:
        raise InvalidKey("signature size")
    try:
        Ed25519PublicKey.from_public_bytes(key.ed25519).verify(signature.ed25519, message)
    except (InvalidSignature, ValueError) as exc:
        raise VerifyFailed("ed25519") from exc
    try:
        MLDSA65PublicKey.from_public_bytes(key.ml_dsa_65).verify(signature.ml_dsa_65, message, CONTEXT)
    except (InvalidSignature, ValueError) as exc:
        raise VerifyFailed("ml-dsa-65") from exc


def packed_public_key(ed_seed: bytes, ml_seed: bytes) -> bytes:
    return (
        Ed25519PrivateKey.from_private_bytes(ed_seed).public_key().public_bytes_raw()
        + MLDSA65PrivateKey.from_seed_bytes(ml_seed).public_key().public_bytes_raw()
    )


def sign_packed(ed_seed: bytes, ml_seed: bytes, message: bytes) -> bytes:
    """Sign with both keys. Unlike sign, the ML-DSA half is randomized, so two
    signatures over one message differ."""
    if not message:
        raise InvalidKey("empty message")
    return (
        Ed25519PrivateKey.from_private_bytes(ed_seed).sign(message)
        + MLDSA65PrivateKey.from_seed_bytes(ml_seed).sign(message, CONTEXT)
    )


def verify_packed(public: bytes, message: bytes, signature: bytes) -> None:
    if len(public) != PUBLIC_KEY_SIZE or len(signature) != SIGNATURE_SIZE:
        raise InvalidKey("size")
    verify(
        Key(public[:ED25519_PUBLIC_KEY_SIZE], public[ED25519_PUBLIC_KEY_SIZE:]),
        message,
        Signature(signature[:ED25519_SIGNATURE_SIZE], signature[ED25519_SIGNATURE_SIZE:]),
    )
