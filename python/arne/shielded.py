"""Shielded-pool cryptography: algebraic commitments, range proofs, nullifiers
with a spend proof, and keys. Byte-compatible with internal/shielded.

The note commitment and the value commitment are Pedersen commitments over
BLS12-381 G1. A published blinding difference binds them to the same hidden
amount:

    cm = amount*G + rcm*H + asset*Ha + owner*Ho
    cv = amount*G + r*H
    d  = rcm - r

Anyone can check cm - asset*Ha - owner*Ho - cv == d*H without learning the
amount. Nullifiers are group elements with a Chaum-Pedersen proof that the
same scalar underlies the public owner key and the nullifier.
"""

from __future__ import annotations

import hashlib
import os
from dataclasses import dataclass
from functools import lru_cache

from py_ecc.bls.hash_to_curve import hash_to_G1
from py_ecc.bls.point_compression import compress_G1, decompress_G1
from py_ecc.optimized_bls12_381 import (
    FQ,
    G1,
    Z1,
    add,
    curve_order,
    eq,
    field_modulus,
    neg,
)
from py_ecc.optimized_bls12_381 import multiply as _py_multiply

from . import cbor, core, memo, smt

VERSION = 2
# New range proofs use circuit 3 (one Borromean ring signature); version 2
# range proofs stay verifiable.
RANGE_VERSION = 3
RANGE_BITS = 64
DST = b"ARNE_SHIELDED_V1"

ASSET_SCALAR_DOMAIN = b"arne-asset-scalar-v1"
OWNER_SCALAR_DOMAIN = b"arne-owner-scalar-v1"
CV_BLIND_DOMAIN = b"arne-cv-blind-v1"
NULLIFIER_DOMAIN = b"arne-nullifier-v2"
RANGE_DOMAIN = b"arne-range-v1"
RANGE_V3_DOMAIN = b"arne-range-v3"
RANGE_V3_RING_DOMAIN = b"arne-range-v3-ring"
DLEQ_DOMAIN = b"arne-nullifier-proof-v1"
NK_DOMAIN = b"arne-shielded-nk-v1"
IVK_DOMAIN = b"arne-shielded-ivk-v1"
AUDITOR_DOMAIN = b"arne-shielded-audit-v1"

ATTESTATION_PREFIX = "attestation:"
ATTESTATION_DOMAIN = "arne-shielded-attestation-v1"

NOTE_PREFIX = "shielded/note/"
OWNER_PREFIX = "shielded/owner/"
SPENT_PREFIX = "shielded/spent/"
NULLIFIER_PREFIX = "shielded/nullifier/"
CIRCUIT_PREFIX = "shielded/circuit/"
MAX_ENVELOPE = 3072  # two hybrid sealed parts at their largest, 2864 bytes

H_LABEL = b"arne-pedersen-h-v1"
ASSET_LABEL = b"arne-pedersen-asset-v1"
OWNER_LABEL = b"arne-pedersen-owner-v1"


class ShieldedError(ValueError):
    pass


_CORE_G1 = core.has_g1()
_CORE_BATCH = core.has_g1_batch()


def _affine(point) -> bytes:
    x, y, z = (int(v) for v in point)
    if z != 1:
        inverse = pow(z, -1, field_modulus)
        x, y = x * inverse % field_modulus, y * inverse % field_modulus
    return x.to_bytes(48, "big") + y.to_bytes(48, "big")


def multiply(point, scalar: int):
    """Multiply a point of the prime-order group.

    The shared Rust core does it many times faster than Python, which matters
    because checking a proof takes hundreds of multiplications. Without the core
    the result is the same, only slower.
    """
    if not _CORE_G1 or int(point[2]) == 0:
        return _py_multiply(point, scalar)
    scalar %= curve_order
    if scalar == 0:
        return Z1
    raw = core.g1_mul(_affine(point), scalar.to_bytes(32, "big"))
    return FQ(int.from_bytes(raw[:48], "big")), FQ(int.from_bytes(raw[48:], "big")), FQ(1)


def _sub_muls(points: list, a: list[int], b: list[int]) -> list[bytes]:
    """Return a[i]*H - b[i]*points[i], compressed. Only for public scalars."""
    if _CORE_BATCH and all(int(p[2]) for p in points):
        return core.g1_sub_muls(
            _affine(H_GENERATOR), [_affine(p) for p in points],
            [_scalar_bytes(x) for x in a], [_scalar_bytes(x) for x in b],
        )
    return [
        _point_bytes(_sub(multiply(H_GENERATOR, x), multiply(p, y)))
        for p, x, y in zip(points, a, b, strict=True)
    ]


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
    if not isinstance(raw, (bytes, bytearray)) or len(raw) != 48:
        raise ShieldedError("point length")
    return _decode_point(bytes(raw))


@lru_cache(maxsize=4096)
def _decode_point(raw: bytes):
    value = int.from_bytes(raw, "big")
    try:
        point = decompress_G1(value)
    except Exception as exc:  # noqa: BLE001 - py-ecc raises ValueError variants
        raise ShieldedError("point encoding") from exc
    if _point_bytes(point) != raw:
        raise ShieldedError("point encoding")
    # The curve has points outside the prime-order group. Accepting one as a
    # nullifier would give a note several nullifiers, and so several spends.
    if not _in_subgroup(point):
        raise ShieldedError("point subgroup")
    return point


# On the prime-order subgroup, and only there, the curve endomorphism
# (x, y) -> (beta*x, y) equals multiplication by -z^2, where z is the curve
# parameter. This is about three times faster than multiplying by the order.
_Z = 0xD201000000010000
_BETA = FQ(pow(2, (field_modulus - 1) // 3, field_modulus))
if not eq((G1[0] * _BETA, G1[1], G1[2]), neg(multiply(multiply(G1, _Z), _Z))):
    _BETA = _BETA * _BETA


def _in_subgroup(point) -> bool:
    x, y, z = point
    if _CORE_G1 and int(z) != 0:
        return core.g1_in_group(_affine(point))
    return eq((x * _BETA, y, z), neg(_py_multiply(_py_multiply(point, _Z), _Z)))


def parse_point(raw: bytes) -> bytes:
    """Validate a compressed G1 point and return it unchanged."""
    _point_from_bytes(raw)
    return bytes(raw)


def _neg(p):
    return (p[0], -p[1], p[2])


def _sub(a, b):
    return add(a, _neg(b))


def _scalar(raw: bytes) -> int:
    return int.from_bytes(raw, "big") % curve_order


def _wire_scalar(raw) -> int:
    """A scalar from a transaction or proof: exactly 32 bytes, as in Go."""
    if not isinstance(raw, (bytes, bytearray)) or len(raw) != 32:
        raise ShieldedError("scalar length")
    return _scalar(raw)


def _scalar_bytes(value: int) -> bytes:
    return (value % curve_order).to_bytes(32, "big")


def _read(rnd, n: int) -> bytes:
    raw = rnd.read(n) if rnd is not None else os.urandom(n)
    if len(raw) != n:
        raise ShieldedError("randomness exhausted")
    return raw


def attestation_key(requirement: str) -> bytes | None:
    """Return the issuer key encoded in a policy requirement ID."""
    if not requirement.startswith(ATTESTATION_PREFIX):
        return None
    raw = requirement[len(ATTESTATION_PREFIX):]
    if len(raw) != 64:
        return None
    try:
        return bytes.fromhex(raw)
    except ValueError:
        return None


def attestation_message(
    network: str, asset: str, requirement: str, policy_version: int, signer: str
) -> bytes:
    """The digest an issuer signs, bound to network, asset, policy, and signer."""
    encoded = cbor.encode(
        {
            "domain": ATTESTATION_DOMAIN,
            "network": network,
            "asset": asset,
            "requirement": requirement,
            "policy_version": policy_version,
            "signer": signer,
        }
    )
    return hashlib.sha256(encoded).digest()


def verify_attestation(
    requirement: str,
    network: str,
    asset: str,
    signer: str,
    policy_version: int,
    signature: bytes,
) -> bool:
    key = attestation_key(requirement)
    if key is None or len(signature) != 64:
        return False
    return core.ed25519_verify(
        key, attestation_message(network, asset, requirement, policy_version, signer), signature
    )


H_GENERATOR = hash_to_G1(b"arne-pedersen-h-v1", DST, hashlib.sha256)
ASSET_GENERATOR = hash_to_G1(b"arne-pedersen-asset-v1", DST, hashlib.sha256)
OWNER_GENERATOR = hash_to_G1(b"arne-pedersen-owner-v1", DST, hashlib.sha256)
BIT_GENERATORS = [multiply(G1, 1 << i) for i in range(RANGE_BITS)]


def generators() -> tuple[bytes, bytes, bytes]:
    """Return the three fixed generators so vectors can pin them."""
    return (
        _point_bytes(H_GENERATOR),
        _point_bytes(ASSET_GENERATOR),
        _point_bytes(OWNER_GENERATOR),
    )


def asset_scalar(asset: str) -> int:
    return _scalar(_sha(ASSET_SCALAR_DOMAIN, asset.encode()))


def owner_scalar(owner: bytes) -> int:
    if len(owner) != 48:
        raise ShieldedError("owner key length")
    return _scalar(_sha(OWNER_SCALAR_DOMAIN, owner))


def cv_blind(rcm: bytes) -> int:
    if len(rcm) != 32:
        raise ShieldedError("note randomness")
    return _scalar(_sha(CV_BLIND_DOMAIN, rcm))


@dataclass
class Note:
    asset: str
    amount: int
    owner: bytes
    rcm: bytes

    def commitment(self) -> bytes:
        if not self.asset:
            raise ShieldedError("empty asset")
        if self.owner == b"":
            raise ShieldedError("owner key")
        if len(self.rcm) != 32:
            raise ShieldedError("note randomness")
        cm = add(multiply(G1, self.amount), multiply(H_GENERATOR, _scalar(self.rcm)))
        cm = add(cm, multiply(ASSET_GENERATOR, asset_scalar(self.asset)))
        cm = add(cm, multiply(OWNER_GENERATOR, owner_scalar(self.owner)))
        return _point_bytes(cm)

    def blinding(self) -> bytes:
        return _scalar_bytes(cv_blind(self.rcm))

    def value_commitment(self, rnd=None) -> tuple[bytes, bytes, bytes]:
        return commit_value(self.amount, rnd, blind=cv_blind(self.rcm))

    def blinding_difference(self, blind: bytes) -> bytes:
        return _scalar_bytes(_scalar(self.rcm) - _scalar(blind))


def net_blinding(notes_in: list[Note], notes_out: list[Note]) -> bytes:
    total = 0
    for note in notes_in:
        total += cv_blind(note.rcm)
    for note in notes_out:
        total -= cv_blind(note.rcm)
    return _scalar_bytes(total)


def verify_binding(cm: bytes, cv: bytes, asset: str, owner: bytes, d: bytes) -> None:
    left = _point_from_bytes(cm)
    left = _sub(left, multiply(ASSET_GENERATOR, asset_scalar(asset)))
    left = _sub(left, multiply(OWNER_GENERATOR, owner_scalar(owner)))
    left = _sub(left, _point_from_bytes(cv))
    if _point_bytes(left) != _point_bytes(multiply(H_GENERATOR, _wire_scalar(d))):
        raise ShieldedError("commitment does not bind the value commitment")


def verify_balance(
    inputs: list[bytes],
    outputs: list[bytes],
    public_in: int,
    public_out: int,
    net_r: bytes,
) -> None:
    left = multiply(G1, public_in)
    for raw in inputs:
        left = add(left, _point_from_bytes(raw))
    right = multiply(G1, public_out)
    for raw in outputs:
        right = add(right, _point_from_bytes(raw))
    right = add(right, multiply(H_GENERATOR, _wire_scalar(net_r)))
    if _point_bytes(left) != _point_bytes(right):
        raise ShieldedError("transaction does not conserve value")


def _challenge(
    version: int, cv: bytes, index: int, c: bytes, a0: bytes, a1: bytes
) -> int:
    return _scalar(
        _sha(
            RANGE_DOMAIN,
            version.to_bytes(8, "big"),
            cv,
            index.to_bytes(8, "big"),
            c,
            a0,
            a1,
        )
    )


@dataclass(frozen=True)
class _Transcript:
    """Separates the statements the ring prover is used for. The value range
    proof (circuit v3) has no statement bytes, so its challenges are the
    original ones; a threshold proof binds its claim through statement."""

    domain: bytes
    ring_domain: bytes
    version: int
    statement: bytes = b""


_RANGE_V3 = _Transcript(RANGE_V3_DOMAIN, RANGE_V3_RING_DOMAIN, RANGE_VERSION)


def _ring_challenge(t: _Transcript, cv: bytes, index: int, c: bytes, r0: bytes) -> int:
    return _scalar(
        _sha(
            t.ring_domain,
            t.version.to_bytes(8, "big"),
            t.statement,
            cv,
            index.to_bytes(8, "big"),
            c,
            r0,
        )
    )


def _borromean_challenge(
    t: _Transcript, cv: bytes, cs: list[bytes], lasts: list[bytes]
) -> int:
    return _scalar(
        _sha(
            t.domain,
            t.version.to_bytes(8, "big"),
            t.statement,
            cv,
            len(cs).to_bytes(8, "big"),
            *cs,
            *lasts,
        )
    )


def commit_value(amount: int, rnd=None, blind: int | None = None) -> tuple[bytes, bytes, bytes]:
    """Commit to an amount and prove it lies in [0, 2^64).

    Returns (commitment, proof, blinding). Each bit gets C_i = b_i*(2^i*G) +
    r_i*H; the value commitment is their sum. The proof is a Borromean ring
    signature (circuit version 3): per bit, a two-member ring over C_i and
    C_i - 2^i*G with base H, all rings sharing one challenge. Randomness is
    drawn in the same order as the Go and browser provers.
    """
    if amount < 0 or amount > 0xFFFFFFFFFFFFFFFF:
        raise ShieldedError("amount out of range")
    if blind is None:
        blind = _scalar(_read(rnd, 32))
    cv, proof = _prove_rings(_RANGE_V3, amount, blind, rnd)
    return _point_bytes(cv), proof, _scalar_bytes(blind)


def _prove_rings(t: _Transcript, amount: int, blind: int, rnd):
    """Prove cv = amount*G + blind*H opens to [0, 2^64); return (cv, proof)."""
    bits = RANGE_BITS
    rs = []
    total = 0
    for _ in range(bits - 1):
        r = _scalar(_read(rnd, 32))
        rs.append(r)
        total += r
    rs.append((blind - total) % curve_order)

    cs = []
    cv = Z1
    for i in range(bits):
        c = multiply(H_GENERATOR, rs[i])
        if (amount >> i) & 1:
            c = add(c, BIT_GENERATORS[i])
        cs.append(c)
        cv = add(cv, c)

    cv_raw, cs_raw = _point_bytes(cv), [_point_bytes(c) for c in cs]
    nonces, lasts = [], []
    s0s, s1s = [0] * bits, [0] * bits
    for i in range(bits):
        k = _scalar(_read(rnd, 32))
        fake = _scalar(_read(rnd, 32))
        nonces.append(k)
        if (amount >> i) & 1 == 0:
            e1 = _ring_challenge(
                t, cv_raw, i, cs_raw[i], _point_bytes(multiply(H_GENERATOR, k))
            )
            s1s[i] = fake
            lasts.append(_point_bytes(
                _sub(multiply(H_GENERATOR, fake), multiply(_sub(cs[i], BIT_GENERATORS[i]), e1))
            ))
        else:
            s0s[i] = fake
            lasts.append(_point_bytes(multiply(H_GENERATOR, k)))

    e = _borromean_challenge(t, cv_raw, cs_raw, lasts)
    for i in range(bits):
        if (amount >> i) & 1 == 0:
            s0s[i] = (nonces[i] + e * rs[i]) % curve_order
        else:
            r0 = _sub(multiply(H_GENERATOR, s0s[i]), multiply(cs[i], e))
            e1 = _ring_challenge(t, cv_raw, i, cs_raw[i], _point_bytes(r0))
            s1s[i] = (nonces[i] + e1 * rs[i]) % curve_order

    proof = cbor.encode(
        {
            "v": t.version,
            "bits": bits,
            "cs": cs_raw,
            "e": _scalar_bytes(e),
            "s0": [_scalar_bytes(x) for x in s0s],
            "s1": [_scalar_bytes(x) for x in s1s],
        }
    )
    return cv, proof


def verify_value(commitment: bytes, proof: bytes) -> None:
    """Raise ShieldedError unless the range proof and commitment agree.

    The proof is checked against the circuit version it claims. Callers that
    accept proofs from the wire should check that version is committed first
    and then call verify_value_at.
    """
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"range proof: {exc}") from exc
    version = m.get("v")
    if not isinstance(version, int) or version == 0:
        raise ShieldedError("range proof version")
    verify_value_at(commitment, proof, version)


def verify_value_at(commitment: bytes, proof: bytes, version: int) -> None:
    """Verify a range proof against an explicit circuit version."""
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"range proof: {exc}") from exc
    if m.get("v") != version:
        raise ShieldedError("range proof version")
    cv = _point_from_bytes(commitment)
    if version == VERSION:
        _verify_range_v2(m, cv)
    elif version == RANGE_VERSION:
        _verify_rings(_RANGE_V3, m, cv)
    else:
        raise ShieldedError("range proof version")


# A node checks the same range proof several times: on submission, in a proposal,
# and in the block. Verification depends only on its inputs, so the result, good
# or bad, is remembered under a hash of all of them.
_verified: dict[bytes, str] = {}
_MAX_VERIFIED = 4096


def _verified_key(commitment: bytes, proof: bytes, version: int) -> bytes:
    return hashlib.sha256(
        version.to_bytes(8, "big") + len(commitment).to_bytes(8, "big") + commitment + proof
    ).digest()


def verify_once(commitment: bytes, proof: bytes, version: int) -> None:
    """verify_value_at, remembering the result."""
    key = _verified_key(commitment, proof, version)
    error = _verified.get(key)
    if error is None:
        try:
            verify_value_at(commitment, proof, version)
            error = ""
        except ShieldedError as exc:
            error = str(exc)
        if len(_verified) >= _MAX_VERIFIED:
            _verified.clear()
        _verified[key] = error
    if error:
        raise ShieldedError(error)


def warm_range(commitment: bytes, proof: bytes) -> None:
    """Verify a proof ahead of Pool.insert, which then uses the result."""
    try:
        version = cbor.decode_map(proof).get("v")
    except cbor.CBORError as exc:
        raise ShieldedError(f"range proof: {exc}") from exc
    if version not in (VERSION, RANGE_VERSION):
        raise ShieldedError("range proof version")
    verify_once(commitment, proof, version)


def _range_bits(m: dict, fields: set[str]) -> int:
    if set(m) != fields:
        raise ShieldedError("range proof fields")
    bits = m["bits"]
    if not isinstance(bits, int) or isinstance(bits, bool) or not 0 < bits <= RANGE_BITS:
        raise ShieldedError("range proof width")
    return bits


def _range_lists(m: dict, keys: tuple[str, ...], bits: int) -> list[list[bytes]]:
    lists = []
    for key in keys:
        value = m[key]
        if not isinstance(value, list) or len(value) != bits:
            raise ShieldedError("range proof list")
        if not all(isinstance(v, (bytes, bytearray)) for v in value):
            raise ShieldedError("range proof list")
        lists.append([bytes(v) for v in value])
    return lists


def _canonical_scalar(raw) -> int:
    if not isinstance(raw, (bytes, bytearray)) or len(raw) != 32:
        raise ShieldedError("range proof scalar")
    value = int.from_bytes(raw, "big")
    if value >= curve_order:
        raise ShieldedError("range proof non-canonical scalar")
    return value


def _total(points: list):
    total = Z1
    for point in points:
        total = add(total, point)
    return total


def _verify_rings(t: _Transcript, m: dict, cv) -> None:
    bits = _range_bits(m, {"v", "bits", "cs", "e", "s0", "s1"})
    cs_raw, s0_raw, s1_raw = _range_lists(m, ("cs", "s0", "s1"), bits)
    cs = [_point_from_bytes(raw) for raw in cs_raw]
    e = _canonical_scalar(m["e"])
    s0s = [_canonical_scalar(raw) for raw in s0_raw]
    s1s = [_canonical_scalar(raw) for raw in s1_raw]
    cv_raw = _point_bytes(cv)
    if _point_bytes(_total(cs)) != cv_raw:
        raise ShieldedError("range proof commitment")
    firsts = _sub_muls(cs, s0s, [e] * bits)
    e1s = [_ring_challenge(t, cv_raw, i, cs_raw[i], firsts[i]) for i in range(bits)]
    lasts = _sub_muls([_sub(c, BIT_GENERATORS[i]) for i, c in enumerate(cs)], s1s, e1s)
    if _borromean_challenge(t, cv_raw, cs_raw, lasts) != e:
        raise ShieldedError("range proof challenge")


# --- threshold proofs -------------------------------------------------------
#
# A note owner proves the total V of one or more notes is at least, or at
# most, a bound t without revealing V: a ring proof that sum(cv_i) - t*G (or
# t*G - sum(cv_i)) opens to a value in [0, 2^64), plus a Schnorr signature by
# the spend key showing ownership. Every challenge hashes a statement naming
# the network, direction, bound, verifier context, owner, and each cv_i.
# Mirrors internal/shielded/threshold.go byte for byte.

THRESHOLD_VERSION = 1
THRESHOLD_DOMAIN = b"arne-threshold-v1"
THRESHOLD_RING_DOMAIN = b"arne-threshold-v1-ring"
THRESHOLD_STATEMENT_DOMAIN = b"arne-threshold-v1-statement"
THRESHOLD_OWNER_DOMAIN = b"arne-threshold-v1-owner"
AT_LEAST = "at_least"
AT_MOST = "at_most"
MAX_THRESHOLD_CONTEXT = 256
MAX_THRESHOLD_NOTES = 16
_U64 = 0xFFFFFFFFFFFFFFFF


def _threshold_claim(network: str, direction: str, bound: int, context: bytes) -> None:
    if not network:
        raise ShieldedError("threshold proof: network is required")
    if direction not in (AT_LEAST, AT_MOST):
        raise ShieldedError(f"threshold proof: direction must be {AT_LEAST} or {AT_MOST}")
    if not 0 <= bound <= _U64:
        raise ShieldedError("threshold proof: bound out of range")
    if not 0 < len(context) <= MAX_THRESHOLD_CONTEXT:
        raise ShieldedError(
            f"threshold proof: context must be 1 to {MAX_THRESHOLD_CONTEXT} bytes"
        )


def _threshold_note_set(cvs: list[bytes]) -> None:
    if not 0 < len(cvs) <= MAX_THRESHOLD_NOTES:
        raise ShieldedError(f"threshold proof: 1 to {MAX_THRESHOLD_NOTES} notes")
    if len(set(cvs)) != len(cvs):
        raise ShieldedError("threshold proof: a note is listed twice")


def _threshold_statement(
    network: str, direction: str, bound: int, context: bytes, owner: bytes, cvs: list[bytes]
) -> bytes:
    return _sha(
        THRESHOLD_STATEMENT_DOMAIN,
        cbor.encode({
            "network": network, "direction": direction, "bound": bound,
            "context": bytes(context), "owner": owner, "cvs": list(cvs),
        }),
    )


def _owner_challenge(statement: bytes, owner: bytes, r) -> int:
    return _scalar(_sha(THRESHOLD_OWNER_DOMAIN, statement, owner, _point_bytes(r)))


def _shifted(direction: str, bound: int, cv):
    t_g = multiply(G1, bound)
    return _sub(cv, t_g) if direction == AT_LEAST else _sub(t_g, cv)


def prove_threshold(
    spend: SpendKey, notes: list[Note], network: str, direction: str, bound: int,
    context: bytes, rnd=None,
) -> bytes:
    """Prove a claim about notes the spend key owns; refuse a false one."""
    _threshold_claim(network, direction, bound, context)
    owner = spend.owner()
    cvs: list[bytes] = []
    cv, blind, total = Z1, 0, 0
    for note in notes:
        if note.owner != owner:
            raise ShieldedError("threshold proof: a note belongs to another key")
        if note.asset != notes[0].asset:
            raise ShieldedError("threshold proof: notes must share one asset")
        total += note.amount
        if total > _U64:
            raise ShieldedError("threshold proof: total does not fit in 64 bits")
        r = cv_blind(note.rcm)
        one = add(multiply(G1, note.amount), multiply(H_GENERATOR, r))
        cvs.append(_point_bytes(one))
        cv = add(cv, one)
        blind += r
    _threshold_note_set(cvs)
    if direction == AT_LEAST and total >= bound:
        gap = total - bound
    elif direction == AT_MOST and total <= bound:
        gap, blind = bound - total, -blind
    else:
        raise ShieldedError("threshold proof: the notes do not satisfy the claim")
    statement = _threshold_statement(network, direction, bound, context, owner, cvs)
    t = _Transcript(THRESHOLD_DOMAIN, THRESHOLD_RING_DOMAIN, THRESHOLD_VERSION, statement)
    d, ring = _prove_rings(t, gap, blind % curve_order, rnd)
    if _point_bytes(d) != _point_bytes(_shifted(direction, bound, cv)):
        raise ShieldedError("threshold proof: internal commitment mismatch")
    k = _scalar(_read(rnd, 32))
    r_point = multiply(G1, k)
    s = (k + _owner_challenge(statement, owner, r_point) * spend.nullifier_key) % curve_order
    m = cbor.decode_map(ring)
    m["owner_r"] = _point_bytes(r_point)
    m["owner_s"] = _scalar_bytes(s)
    return cbor.encode(m)


def verify_threshold(
    cvs: list[bytes], owner: bytes, network: str, direction: str, bound: int,
    context: bytes, proof: bytes,
) -> None:
    """Raise ShieldedError unless proof shows the claim for the notes whose
    value commitments and owner key, read from the chain, are cvs and owner."""
    _threshold_claim(network, direction, bound, context)
    cvs = [bytes(c) for c in cvs]
    _threshold_note_set(cvs)
    cv = Z1
    for raw in cvs:
        cv = add(cv, _point_from_bytes(raw))
    owner_point = _point_from_bytes(owner)
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"threshold proof: {exc}") from exc
    if len(m) != 8:
        raise ShieldedError("threshold proof: fields")
    if m.get("v") != THRESHOLD_VERSION:
        raise ShieldedError("threshold proof: version")
    if m.get("bits") != RANGE_BITS:
        raise ShieldedError("threshold proof: bit width")
    try:
        r_point = _point_from_bytes(m["owner_r"])
        s = _canonical_scalar(m["owner_s"])
    except (KeyError, TypeError, ShieldedError) as exc:
        raise ShieldedError("threshold proof: owner signature") from exc
    statement = _threshold_statement(network, direction, bound, context, owner, cvs)
    ring = {key: m[key] for key in ("v", "bits", "cs", "e", "s0", "s1")}
    t = _Transcript(THRESHOLD_DOMAIN, THRESHOLD_RING_DOMAIN, THRESHOLD_VERSION, statement)
    try:
        _verify_rings(t, ring, _shifted(direction, bound, cv))
    except ShieldedError as exc:
        raise ShieldedError(
            "threshold proof: it does not show this claim for these notes on this network"
        ) from exc
    left = multiply(G1, s)
    right = add(r_point, multiply(owner_point, _owner_challenge(statement, owner, r_point)))
    if _point_bytes(left) != _point_bytes(right):
        raise ShieldedError("threshold proof: not signed by the notes' owner")


def _verify_range_v2(m: dict, cv) -> None:
    bits = _range_bits(m, {"v", "bits", "cs", "e0", "e1", "s0", "s1"})
    cs_raw, e0_raw, e1_raw, s0_raw, s1_raw = _range_lists(m, ("cs", "e0", "e1", "s0", "s1"), bits)
    cs = [_point_from_bytes(raw) for raw in cs_raw]
    e0s = [_wire_scalar(raw) for raw in e0_raw]
    e1s = [_wire_scalar(raw) for raw in e1_raw]
    s0s = [_wire_scalar(raw) for raw in s0_raw]
    s1s = [_wire_scalar(raw) for raw in s1_raw]
    cv_raw = _point_bytes(cv)
    if _point_bytes(_total(cs)) != cv_raw:
        raise ShieldedError("range proof commitment")
    a0s = _sub_muls(cs, s0s, e0s)
    a1s = _sub_muls([_sub(c, BIT_GENERATORS[i]) for i, c in enumerate(cs)], s1s, e1s)
    for i in range(bits):
        want = _challenge(VERSION, cv_raw, i, cs_raw[i], a0s[i], a1s[i])
        if (e0s[i] + e1s[i]) % curve_order != want:
            raise ShieldedError("range proof challenge")


def _derive_key(domain: bytes, seed: bytes) -> bytes:
    if len(seed) != 32:
        raise ShieldedError("seed length")
    return _sha(domain, seed)


def nullifier_base(commitment: bytes) -> bytes:
    return NULLIFIER_DOMAIN + commitment


def derive_nullifier(nullifier_key: int, commitment: bytes) -> bytes:
    """nf = nk * H(cm). The key is a scalar, the result a 48-byte G1 point."""
    if len(commitment) != 48:
        raise ShieldedError("commitment length")
    base = hash_to_G1(nullifier_base(commitment), DST, hashlib.sha256)
    return _point_bytes(multiply(base, nullifier_key % curve_order))


def _dleq_challenge(version: int, pk: bytes, cm: bytes, nf: bytes, r1, r2) -> int:
    return _scalar(
        _sha(
            DLEQ_DOMAIN,
            version.to_bytes(8, "big"),
            pk,
            cm,
            nf,
            _point_bytes(r1),
            _point_bytes(r2),
        )
    )


def nullifier_proof(nullifier_key: int, commitment: bytes, rnd=None) -> bytes:
    nk = nullifier_key % curve_order
    if nk == 0:
        raise ShieldedError("zero nullifier key")
    k = _scalar(_read(rnd, 32))
    base = hash_to_G1(nullifier_base(commitment), DST, hashlib.sha256)
    pk = _point_bytes(multiply(G1, nk))
    nf = _point_bytes(multiply(base, nk))
    e = _dleq_challenge(VERSION, pk, commitment, nf, multiply(G1, k), multiply(base, k))
    s = (k + e * nk) % curve_order
    return cbor.encode({"v": VERSION, "e": _scalar_bytes(e), "s": _scalar_bytes(s)})


def verify_nullifier_proof(pk: bytes, commitment: bytes, nf: bytes, proof: bytes) -> None:
    """Check a spend authorization against the version the proof claims."""
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"nullifier proof: {exc}") from exc
    version = m.get("v")
    if not isinstance(version, int) or version == 0:
        raise ShieldedError("nullifier proof version")
    verify_nullifier_proof_at(pk, commitment, nf, proof, version)


def verify_nullifier_proof_at(
    pk: bytes, commitment: bytes, nf: bytes, proof: bytes, version: int
) -> None:
    try:
        m = cbor.decode_map(proof)
    except cbor.CBORError as exc:
        raise ShieldedError(f"nullifier proof: {exc}") from exc
    if set(m) != {"v", "e", "s"} or m["v"] != version:
        raise ShieldedError("nullifier proof fields")
    e = _wire_scalar(m["e"])
    s = _wire_scalar(m["s"])
    pk_point = _point_from_bytes(pk)
    nf_point = _point_from_bytes(nf)
    base = hash_to_G1(nullifier_base(commitment), DST, hashlib.sha256)
    r1 = _sub(multiply(G1, s), multiply(pk_point, e))
    r2 = _sub(multiply(base, s), multiply(nf_point, e))
    if _dleq_challenge(version, pk, commitment, nf, r1, r2) != e:
        raise Forged("spend authorization failed")


class IncomingKey:
    """Decrypts notes addressed to the owner; cannot spend or derive nullifiers."""

    def __init__(self, seed: bytes) -> None:
        self.seed = seed

    def public(self) -> bytes:
        return memo.public_key(self.seed)

    def legacy_public(self) -> bytes:
        """X25519-only key shared before hybrid keys existed."""
        return memo.legacy_public_key(self.seed)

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

    def __init__(self, seed: bytes, nullifier_key: int) -> None:
        super().__init__(seed)
        self.nullifier_key = nullifier_key

    def nullifier(self, commitment: bytes) -> bytes:
        return derive_nullifier(self.nullifier_key, commitment)


class SpendKey:
    def __init__(self, seed: bytes) -> None:
        if len(seed) != 32:
            raise ShieldedError("seed length")
        self.seed = bytes(seed)
        self.nullifier_key = _scalar(_derive_key(NK_DOMAIN, self.seed))
        if self.nullifier_key == 0:
            raise ShieldedError("degenerate nullifier key")
        self.ivk_seed = _derive_key(IVK_DOMAIN, self.seed)

    def owner(self) -> bytes:
        return _point_bytes(multiply(G1, self.nullifier_key))

    def incoming_key(self) -> IncomingKey:
        return IncomingKey(self.ivk_seed)

    def full_view_key(self) -> ViewKey:
        return ViewKey(self.ivk_seed, self.nullifier_key)

    def nullifier(self, commitment: bytes) -> bytes:
        return derive_nullifier(self.nullifier_key, commitment)

    def sign_spend(self, commitment: bytes, rnd=None) -> bytes:
        return nullifier_proof(self.nullifier_key, commitment, rnd)


class AuditorKey:
    def __init__(self, seed: bytes) -> None:
        self.seed = _derive_key(AUDITOR_DOMAIN, seed)

    def public(self) -> bytes:
        return memo.public_key(self.seed)

    def legacy_public(self) -> bytes:
        """X25519-only key shared before hybrid keys existed."""
        return memo.legacy_public_key(self.seed)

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
    try:
        memo.check_public_key(recipient)
    except memo.MemoError as exc:
        raise ShieldedError("recipient key") from exc
    plaintext = cbor.encode({"asset": note.asset, "amount": note.amount, "rcm": note.rcm})
    note_ct = memo.seal(recipient, plaintext, _read(rnd, 32), _read(rnd, 12))
    audit_ct = b""
    if auditor:
        try:
            memo.check_public_key(auditor)
        except memo.MemoError as exc:
            raise ShieldedError("auditor key") from exc
        audit_plain = cbor.encode({"asset": note.asset, "amount": note.amount})
        audit_ct = memo.seal(auditor, audit_plain, _read(rnd, 32), _read(rnd, 12))
    return cbor.encode({"v": VERSION, "note": note_ct, "audit": audit_ct})


def validate_envelope(raw: bytes) -> None:
    """Check the shape of a sealed note envelope without decrypting it."""
    _parse_envelope(raw)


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


@dataclass(frozen=True)
class Circuit:
    """On-chain commitment to one proof-system version.

    The proof system has a transparent setup, so the digest commits to the
    circuit definition (curve, width, domains, generators) instead of a
    proving key.
    """

    version: int
    digest: str
    activated_at: int
    deprecated_at: int = 0


def circuit_digest(version: int) -> bytes:
    h = hashlib.sha256()
    for part in (
        b"arne-circuit-v1",
        b"bls12-381-g1",
        str(version).encode(),
        str(RANGE_BITS).encode(),
        DST,
        H_LABEL,
        ASSET_LABEL,
        OWNER_LABEL,
        ASSET_SCALAR_DOMAIN,
        OWNER_SCALAR_DOMAIN,
        CV_BLIND_DOMAIN,
        NULLIFIER_DOMAIN,
        RANGE_DOMAIN,
        DLEQ_DOMAIN,
        b"note",
        b"range",
        b"nullifier",
        b"balance",
        b"envelope",
    ):
        h.update(b"\x00")
        h.update(part)
    if version >= 3:
        for part in (RANGE_V3_DOMAIN, RANGE_V3_RING_DOMAIN, b"borromean"):
            h.update(b"\x00")
            h.update(part)
    return h.digest()


def new_circuit(version: int, activated_at: int = 0) -> Circuit:
    return Circuit(version, circuit_digest(version).hex(), activated_at)


def supported_circuit(version: int) -> bool:
    return version in (VERSION, RANGE_VERSION)


def base_circuits() -> list[Circuit]:
    """Circuits every chain has had since the pool shipped; re-installing them on
    restore never changes the state root."""
    return [new_circuit(VERSION)]


def genesis_circuits() -> list[Circuit]:
    """Circuits a new chain commits to: the base circuit and the current range
    proof circuit. An existing chain adds newer ones through governance."""
    return [*base_circuits(), new_circuit(RANGE_VERSION)]


def _validate_circuit(c: Circuit) -> None:
    if c.version == 0:
        raise ShieldedError("circuit version")
    if c.digest != circuit_digest(c.version).hex():
        raise ShieldedError("circuit digest")
    if c.activated_at < 0:
        raise ShieldedError("circuit activation")
    if c.deprecated_at != 0 and c.deprecated_at < c.activated_at:
        raise ShieldedError("circuit deprecation")


def _decode_circuit(raw: bytes) -> Circuit | None:
    try:
        m = cbor.decode_map(raw)
    except cbor.CBORError:
        return None
    if set(m) != {"version", "digest", "activated_at", "deprecated_at"}:
        return None
    version, digest = m["version"], m["digest"]
    activated, deprecated = m["activated_at"], m["deprecated_at"]
    if not isinstance(version, int) or not isinstance(digest, str):
        return None
    if not isinstance(activated, int) or not isinstance(deprecated, int):
        return None
    c = Circuit(version, digest, activated, deprecated)
    try:
        _validate_circuit(c)
    except ShieldedError:
        return None
    return c


class Pool:
    """Unspent notes and spent nullifiers over a pluggable key/value store."""

    def __init__(self, store=None) -> None:
        self.store = store if store is not None else smt.Tree()

    # --- circuit commitments ---

    def install_circuit(self, c: Circuit) -> None:
        """Commit a circuit descriptor; idempotent for an identical one."""
        _validate_circuit(c)
        key = CIRCUIT_PREFIX + str(c.version)
        raw = self.store.get(key)
        if raw is not None:
            if _decode_circuit(raw) == c:
                return
            raise ShieldedError(f"circuit {c.version} already committed")
        self.store.set(
            key,
            cbor.encode(
                {
                    "version": c.version,
                    "digest": c.digest,
                    "activated_at": c.activated_at,
                    "deprecated_at": c.deprecated_at,
                }
            ),
        )

    def circuit(self, version: int) -> Circuit | None:
        raw = self.store.get(CIRCUIT_PREFIX + str(version))
        if raw is None:
            return None
        return _decode_circuit(raw)

    def circuits(self) -> list[Circuit]:
        out = []
        for key in self.store.keys():
            if not key.startswith(CIRCUIT_PREFIX):
                continue
            raw = self.store.get(key)
            if raw is None:
                continue
            c = _decode_circuit(raw)
            if c is not None:
                out.append(c)
        return sorted(out, key=lambda c: c.version)

    def circuit_at(self, height: int) -> Circuit | None:
        """Highest circuit active at a height.

        Deprecated circuits still verify their historical proofs; this is only
        the version a new proof should target.
        """
        best = None
        for c in self.circuits():
            if c.activated_at > height:
                continue
            if c.deprecated_at != 0 and height >= c.deprecated_at:
                continue
            if best is None or c.version > best.version:
                best = c
        return best

    def _circuit_version(self, proof: bytes) -> int:
        """Read the version a proof claims and refuse an uncommitted one."""
        try:
            m = cbor.decode_map(proof)
        except cbor.CBORError as exc:
            raise ShieldedError(f"proof: {exc}") from exc
        version = m.get("v")
        if not isinstance(version, int) or version == 0:
            raise ShieldedError("proof version")
        if self.circuit(version) is None:
            raise ShieldedError(f"circuit {version} is not committed")
        return version

    def insert(self, asset: str, output: dict) -> bytes:
        if not asset:
            raise ShieldedError("empty asset")
        cm = bytes(output["cm"])
        if len(cm) != 48:
            raise ShieldedError("commitment length")
        owner = bytes(output["owner"])
        if len(owner) != 48:
            raise ShieldedError("owner key length")
        enc = bytes(output.get("enc", b""))
        if len(enc) > MAX_ENVELOPE:
            raise ShieldedError("envelope too large")
        key = NOTE_PREFIX + cm.hex()
        if self.store.get(key) is not None:
            raise ShieldedError("duplicate commitment")
        cv = bytes(output["cv"])
        verify_binding(cm, cv, asset, owner, bytes(output["d"]))
        version = self._circuit_version(bytes(output["proof"]))
        verify_once(cv, bytes(output["proof"]), version)
        self.store.set(
            key,
            cbor.encode(
                {
                    "asset": asset,
                    "owner": owner,
                    "cv": cv,
                    "d": bytes(output["d"]),
                    "enc": enc,
                }
            ),
        )
        # Derived index so a wallet can find its own notes without scanning the
        # pool; the note record above stays authoritative.
        self.store.set(OWNER_PREFIX + owner.hex() + "/" + cm.hex(), cm)
        return cm

    def note(self, commitment: bytes) -> dict | None:
        raw = self.store.get(NOTE_PREFIX + commitment.hex())
        if raw is None:
            return None
        m = cbor.decode_map(raw)
        if set(m) != {"asset", "owner", "cv", "d", "enc"}:
            return None
        return {
            "asset": m["asset"],
            "owner": bytes(m["owner"]),
            "cv": bytes(m["cv"]),
            "d": bytes(m["d"]),
            "enc": bytes(m["enc"]),
        }

    def spend(self, asset: str, commitment: bytes, nullifier: bytes, proof: bytes) -> dict:
        record = self.note(commitment)
        if record is None:
            raise UnknownNote("unknown note commitment")
        if record["asset"] != asset:
            raise Forged("note is not in this asset")
        if nullifier == b"\x00" * 48:
            raise Forged("empty nullifier")
        # Checked before the proof: it is cheap, and a note is spent only once
        # whatever nullifier is presented.
        if self.spent_note(commitment) or self.spent(nullifier):
            raise DoubleUse("note already spent")
        verify_binding(commitment, record["cv"], record["asset"], record["owner"], record["d"])
        version = self._circuit_version(proof)
        verify_nullifier_proof_at(record["owner"], commitment, nullifier, proof, version)
        self.store.set(NULLIFIER_PREFIX + nullifier.hex(), commitment)
        self.store.set(SPENT_PREFIX + commitment.hex(), nullifier)
        return record

    def spent(self, nullifier: bytes) -> bool:
        return self.store.get(NULLIFIER_PREFIX + nullifier.hex()) is not None

    def spent_note(self, commitment: bytes) -> bool:
        return self.store.get(SPENT_PREFIX + commitment.hex()) is not None
