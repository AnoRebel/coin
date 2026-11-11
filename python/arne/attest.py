"""Reproducible-build and source-attestation verification.

Mirrors internal/attest. A builder signs a manifest of source digest, compiler,
version, flags, and deployed code hash. A verifier checks the signature, the
source archive it fetched, and the rebuilt artifact.
"""

from __future__ import annotations

import hashlib
import re
from dataclasses import dataclass

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey

DOMAIN = "arne-attest-v1"

ERR_SEED = "bad_seed"
ERR_MANIFEST = "invalid_manifest"

REASON_MANIFEST = "invalid_manifest"
REASON_SIGNATURE = "invalid_signature"
REASON_SOURCE = "source_mismatch"
REASON_HASH = "hash_mismatch"

_HASH = re.compile(r"[0-9a-f]{64}")


class AttestError(Exception):
    def __init__(self, code: str, message: str = "") -> None:
        super().__init__(code)
        self.code = code
        self.message = message


@dataclass(frozen=True)
class Build:
    source: str = ""
    compiler: str = ""
    version: str = ""
    flags: tuple[str, ...] = ()
    code_hash: str = ""

    def payload(self) -> bytes:
        return (
            f"{DOMAIN}\n{self.source}\n{self.compiler}\n{self.version}\n"
            f"{','.join(self.flags)}\n{self.code_hash}"
        ).encode()

    def validate(self) -> None:
        if (
            not _HASH.fullmatch(self.source)
            or not _HASH.fullmatch(self.code_hash)
            or not self.compiler
            or not self.version
        ):
            raise AttestError(ERR_MANIFEST)
        for flag in self.flags:
            if not flag or "," in flag or "\n" in flag:
                raise AttestError(ERR_MANIFEST)


@dataclass(frozen=True)
class Attestation:
    build: Build
    public_key: str = ""
    signature: str = ""


@dataclass(frozen=True)
class Report:
    verified: bool
    deployed_hash: str
    rebuilt_hash: str
    reasons: tuple[str, ...] = ()


def sign(seed: bytes, build: Build) -> Attestation:
    if len(seed) != 32:
        raise AttestError(ERR_SEED)
    build.validate()
    key = Ed25519PrivateKey.from_private_bytes(seed)
    public = key.public_key().public_bytes(
        serialization.Encoding.Raw, serialization.PublicFormat.Raw
    )
    return Attestation(
        build=build,
        public_key=public.hex(),
        signature=key.sign(build.payload()).hex(),
    )


def verify(attestation: Attestation, source: str, rebuilt: bytes) -> Report:
    deployed = attestation.build.code_hash
    reasons: list[str] = []
    try:
        attestation.build.validate()
    except AttestError:
        return Report(False, deployed, "", (REASON_MANIFEST,))
    try:
        public = Ed25519PublicKey.from_public_bytes(bytes.fromhex(attestation.public_key))
        public.verify(bytes.fromhex(attestation.signature), attestation.build.payload())
    except Exception:
        reasons.append(REASON_SIGNATURE)
    if not _HASH.fullmatch(source) or source != attestation.build.source:
        reasons.append(REASON_SOURCE)
    rebuilt_hash = hashlib.sha256(rebuilt).hexdigest()
    if rebuilt_hash != deployed:
        reasons.append(REASON_HASH)
    return Report(
        verified=not reasons,
        deployed_hash=deployed,
        rebuilt_hash=deployed if not reasons else rebuilt_hash,
        reasons=tuple(reasons),
    )
