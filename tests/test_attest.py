"""Reproducible-build and source-attestation verification."""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from arne import attest

ROOT = Path(__file__).resolve().parent.parent
VECTORS = ROOT / "spec" / "vectors" / "attest.json"
WASM = ROOT / "spec" / "wasm"


def _vectors() -> dict:
    return json.loads(VECTORS.read_text(encoding="utf-8"))


def _build(raw: dict) -> attest.Build:
    return attest.Build(
        source=raw["source"],
        compiler=raw["compiler"],
        version=raw["version"],
        flags=tuple(raw["flags"]),
        code_hash=raw["code_hash"],
    )


def test_sign_matches_vector() -> None:
    raw = _vectors()
    signed = attest.sign(bytes.fromhex(raw["seed"]), _build(raw["build"]))
    assert signed.public_key == raw["public_key"]
    assert signed.signature == raw["signature"]


def test_verify_cases() -> None:
    raw = _vectors()
    signed = attest.sign(bytes.fromhex(raw["seed"]), _build(raw["build"]))
    for case in raw["cases"]:
        subject = signed
        if case.get("tamper_signature"):
            first = "0" if signed.signature[0] != "0" else "1"
            subject = attest.Attestation(
                build=signed.build,
                public_key=signed.public_key,
                signature=first + signed.signature[1:],
            )
        rebuilt = (WASM / case["module"]).read_bytes()
        report = attest.verify(subject, case["source"], rebuilt)
        assert report.verified is case["verified"]
        assert list(report.reasons) == case["reasons"]


def test_sign_rejects_bad_input() -> None:
    with pytest.raises(attest.AttestError) as seed:
        attest.sign(b"short", _build(_vectors()["build"]))
    assert seed.value.code == attest.ERR_SEED
    with pytest.raises(attest.AttestError) as manifest:
        attest.sign(bytes(32), attest.Build())
    assert manifest.value.code == attest.ERR_MANIFEST


def test_verify_malformed_manifest() -> None:
    report = attest.verify(attest.Attestation(attest.Build()), "", b"")
    assert report.verified is False
    assert report.reasons[0] == attest.REASON_MANIFEST
