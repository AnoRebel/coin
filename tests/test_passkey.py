"""Passkey vectors: enrollment, scoped assertions, origin and counter checks."""

from __future__ import annotations

import base64
import hashlib
import json
import threading
from pathlib import Path

import pytest
from arne import passkey
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

VECTORS = Path(__file__).resolve().parent.parent / "spec" / "vectors" / "passkey.json"

ERRORS = {
    "invalid": passkey.PasskeyError,
    "credential": passkey.PasskeyError,
    "expired": passkey.PasskeyError,
    "client_data": passkey.PasskeyError,
    "challenge": passkey.PasskeyError,
    "origin": passkey.PasskeyError,
    "rp_id": passkey.PasskeyError,
    "flags": passkey.PasskeyError,
    "counter": passkey.PasskeyError,
    "signature": passkey.PasskeyError,
    "authenticator_data": passkey.PasskeyError,
    "replay": passkey.PasskeyError,
}


def load() -> dict:
    return json.loads(VECTORS.read_text(encoding="utf-8"))


def credential(raw: dict) -> passkey.Credential:
    return passkey.Credential(**raw)


def scope(raw: dict) -> passkey.Scope:
    return passkey.Scope(**raw)


def assertion(raw: dict) -> passkey.Assertion:
    return passkey.Assertion(
        client_data_json=base64.b64decode(raw["client_data"]),
        authenticator_data=base64.b64decode(raw["authenticator_data"]),
        signature=base64.b64decode(raw["signature"]),
    )


def test_challenge_vectors() -> None:
    for case in load()["challenges"]:
        assert passkey.challenge(scope(case["scope"])) == case["challenge"]


def test_invalid_scopes_and_credentials() -> None:
    doc = load()
    for case in doc["invalid_scopes"]:
        with pytest.raises(passkey.PasskeyError) as caught:
            passkey.challenge(scope(case["scope"]))
        assert caught.value.code == "invalid", case["name"]
    for case in doc["invalid_credentials"]:
        manager = passkey.Manager()
        with pytest.raises(passkey.PasskeyError) as caught:
            manager.enroll(credential(case["credential"]))
        assert caught.value.code == "invalid", case["name"]


def test_assertion_vectors() -> None:
    for case in load()["cases"]:
        manager = passkey.Manager()
        manager.enroll(credential(case["credential"]))
        with_error = case.get("error")
        try:
            stored = manager.authorize(
                case["credential"]["id"],
                scope(case["scope"]),
                assertion(case),
                case["at"],
            )
        except passkey.PasskeyError as error:
            assert with_error is not None, f"{case['name']}: {error}"
            assert error.code == with_error, case["name"]
            current = manager.get(case["credential"]["id"])
            assert current is not None
            assert current.counter == case["credential"]["counter"], case["name"]
        else:
            assert with_error is None, case["name"]
            assert stored.counter == case["expect_counter"], case["name"]


def test_sequences() -> None:
    for sequence in load()["sequences"]:
        manager = passkey.Manager()
        for raw_credential in sequence["credentials"]:
            manager.enroll(credential(raw_credential))
        for step in sequence["steps"]:
            assert step["op"] == "authorize"
            error = None
            try:
                manager.authorize(
                    step["credential_id"],
                    scope(step["scope"]),
                    assertion(step),
                    step["at"],
                )
            except passkey.PasskeyError as exc:
                error = exc
            if step.get("error"):
                assert error is not None, (sequence["name"], step)
                assert error.code == step["error"], (sequence["name"], step, error)
            else:
                assert error is None, (sequence["name"], step, error)


def test_concurrent_presentation_authorizes_once() -> None:
    sequence = load()["sequences"][0]
    manager = passkey.Manager()
    manager.enroll(credential(sequence["credentials"][0]))
    step = sequence["steps"][0]
    results: list[str] = []
    lock = threading.Lock()
    barrier = threading.Barrier(50)

    def present() -> None:
        barrier.wait()
        try:
            manager.authorize(
                step["credential_id"], scope(step["scope"]), assertion(step), step["at"]
            )
            code = "ok"
        except passkey.PasskeyError as exc:
            code = exc.code
        with lock:
            results.append(code)

    threads = [threading.Thread(target=present) for _ in range(50)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(5)
    assert results.count("ok") == 1
    assert results.count("replay") == 49


def test_revoke_and_reenroll_still_replays() -> None:
    sequence = load()["sequences"][0]
    raw_credential = sequence["credentials"][0]
    step = sequence["steps"][0]
    manager = passkey.Manager()
    manager.enroll(credential(raw_credential))
    manager.authorize(
        raw_credential["id"], scope(step["scope"]), assertion(step), step["at"]
    )
    manager.revoke(raw_credential["id"])
    manager.enroll(credential(raw_credential))
    with pytest.raises(passkey.PasskeyError) as caught:
        manager.authorize(
            raw_credential["id"], scope(step["scope"]), assertion(step), step["at"] + 1
        )
    assert caught.value.code == "replay"


def _signed_assertion(priv, rpid: str, origin: str, scope_obj: passkey.Scope):
    ch = passkey.challenge(scope_obj)
    client_data = json.dumps(
        {"type": "webauthn.get", "challenge": ch, "origin": origin},
        separators=(",", ":"),
    ).encode()
    auth_data = (
        hashlib.sha256(rpid.encode()).digest()
        + bytes([passkey.FLAG_USER_PRESENT | passkey.FLAG_USER_VERIFIED])
        + (0).to_bytes(4, "big")
    )
    signature = priv.sign(auth_data + hashlib.sha256(client_data).digest())
    return passkey.Assertion(
        client_data_json=client_data,
        authenticator_data=auth_data,
        signature=signature,
    )


def test_expired_challenge_entries_released() -> None:
    priv = Ed25519PrivateKey.generate()
    pub = priv.public_key().public_bytes(
        serialization.Encoding.Raw, serialization.PublicFormat.Raw
    )
    cred = passkey.Credential(
        id="throwaway-expiry", account="acct", rpid="coin.anorebel.net",
        origin="https://coin.anorebel.net", alg=passkey.ALG_ED25519,
        public_key=pub.hex(), user_verification=True, counter=0,
    )
    manager = passkey.Manager()
    manager.enroll(cred)
    scope1 = passkey.Scope("session", "", 100, "expire-1")
    assertion1 = _signed_assertion(priv, cred.rpid, cred.origin, scope1)
    manager.authorize(cred.id, scope1, assertion1, 90)
    scope2 = passkey.Scope("session", "", 1000, "expire-2")
    assertion2 = _signed_assertion(priv, cred.rpid, cred.origin, scope2)
    manager.authorize(cred.id, scope2, assertion2, 100)
    assert len(manager._used) == 1
    with pytest.raises(passkey.PasskeyError) as caught:
        manager.authorize(cred.id, scope1, assertion1, 100)
    assert caught.value.code == "expired"


def test_enrollment_lifecycle() -> None:
    doc = load()
    case = doc["cases"][0]
    manager = passkey.Manager()
    manager.enroll(credential(case["credential"]))
    with pytest.raises(passkey.PasskeyError) as caught:
        manager.enroll(credential(case["credential"]))
    assert caught.value.code == "duplicate"
    manager.revoke(case["credential"]["id"])
    with pytest.raises(passkey.PasskeyError) as caught:
        manager.authorize(
            case["credential"]["id"], scope(case["scope"]), assertion(case), 1
        )
    assert caught.value.code == "credential"
    with pytest.raises(passkey.PasskeyError) as caught:
        manager.authorize("missing", scope(case["scope"]), assertion(case), 1)
    assert caught.value.code == "credential"
