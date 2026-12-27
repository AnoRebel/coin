"""Inputs on which two parsers could disagree. A node that accepts what another
refuses leaves the chain, so tests/strictness_test.go checks the same file."""

from __future__ import annotations

import dataclasses
import json
from pathlib import Path

from arne import governance, ledger, policy, types

VECTORS = json.loads(
    (Path(__file__).parent.parent / "spec/vectors/strictness.json").read_text(encoding="utf-8")
)


def _accepts(call, *errors) -> bool:
    try:
        call()
    except errors:
        return False
    return True


def test_policies() -> None:
    for case in VECTORS["policies"]:
        got = _accepts(lambda c=case: policy.parse_strict(c["document"]), policy.PolicyError)
        assert got == case["valid"], case["name"]


def test_upgrades() -> None:
    for case in VECTORS["upgrades"]:
        action = governance.Action("code_upgrade", case["params"])
        got = _accepts(lambda a=action: governance.new_upgrade(a), governance.GovernanceError)
        assert got == case["valid"], case["name"]


def test_transaction_versions() -> None:
    for case in VECTORS["tx_versions"]:
        envelope = {
            "v": int(case["v"]), "network": "", "chain": "", "type": "", "signer": "", "nonce": 0,
            "created_at": 0, "expires_at": 0, "fee_asset": "", "max_fee": 0, "priority_fee": 0,
            "payload": {}, "signatures": [],
        }
        got = _accepts(lambda e=envelope: types.Tx.from_cbor(e), types.ValidationError)
        assert got == case["decodes"], case["v"]


def test_periods() -> None:
    for case in VECTORS["periods"]:
        seconds = int(case["seconds"])
        params = dataclasses.replace(ledger.default_params(), unbonding_seconds=seconds)
        rules = dataclasses.replace(governance.default_params(), voting_period=seconds)
        assert _accepts(params.validate, types.ValidationError) == case["valid"]
        assert _accepts(
            lambda r=rules: governance.new("arne:devnet", r), governance.GovernanceError
        ) == case["valid"]


def test_unfinished_proposals_raise_the_deposit() -> None:
    state = governance.new("arne:devnet", governance.default_params())
    base = state.params.min_deposit

    def submit(nonce: int, deposit: int) -> None:
        governance.submit(state, governance.Proposal(
            kind=governance.PARAMETER, proposer="p", nonce=nonce, deposit=deposit,
            activation_height=1, actions=[governance.Action("x")],
        ), 1, 0)

    for nonce in range(governance.LIVE_STEP):
        submit(nonce, base)
    assert not _accepts(lambda: submit(99, 2 * base - 1), governance.GovernanceError)
    submit(99, 2 * base)


def test_block_proof_limit() -> None:
    limit = types.MAX_BLOCK_SHIELDED_OUTPUTS
    assert types.shielded_outputs(types.TX_SHIELD, {"outputs": [{}] * (limit + 1)}) > limit
    assert types.shielded_outputs(types.TX_TRANSFER, {"outputs": [{}] * 99}) == 0
    assert types.shielded_inputs(types.TX_UNSHIELD, {"inputs": [{}] * 9}) == 9
    assert types.shielded_inputs(types.TX_TRANSFER, {"inputs": [{}] * 9}) == 0
