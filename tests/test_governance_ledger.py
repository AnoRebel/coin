"""On-chain governance parity with internal/ledger/governance_test.go."""

from __future__ import annotations

import pytest
from arne import cbor, ledger, types
from arne import governance as gov
from arne.keys import keypair_from_mnemonic

NETWORK = "arne:devnet"
CHAIN = "arne-devnet-1"
NATIVE = "arce:devnet"
MNEMONIC = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
NOW = 1_700_000_100


class Fixture:
    def __init__(self, treasury: int = 0) -> None:
        self.alice = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
        self.bob = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 1, NETWORK)
        self.state = ledger.new_genesis(
            ledger.Genesis(
                network=NETWORK, chain=CHAIN, time=1_700_000_000,
                params=ledger.default_params(),
                allocations=[
                    ledger.Allocation(self.alice.address, NATIVE, 1_000_000_000),
                    ledger.Allocation(self.bob.address, NATIVE, 100_000_000),
                ],
                pools={
                    ledger.POOL_FEE_SWAP: {NATIVE: 1_000_000_000},
                    ledger.POOL_TREASURY: {NATIVE: treasury},
                },
            )
        )

    def tx(self, kp, tx_type: str, payload: dict) -> types.Tx:
        account, _ = self.state.account(kp.address)
        tx = types.Tx(
            version=1, network=NETWORK, chain=CHAIN, tx_type=tx_type, signer=kp.address,
            nonce=account.nonce, created_at=NOW, expires_at=NOW + 25 * 24 * 3600,
            fee_asset=NATIVE, max_fee=10_000, payload=payload,
        )
        tx.sign(kp)
        return tx

    def apply(self, tx: types.Tx, now: int = NOW) -> ledger.Receipt:
        return self.state.apply_tx(tx, now, 1)

    def bond(self, kp, now: int = NOW) -> None:
        if self.state.stake(kp.address):
            return
        receipt = self.apply(self.tx(kp, types.TX_BOND, {"amount": 50_000_000}), now)
        assert receipt.success, receipt

    def run_proposal(self, kp, kind: str, actions: list[dict], now: int = NOW) -> str:
        self.bond(kp, now)
        self.bond(self.bob, now)
        submit = self.tx(kp, types.TX_SUBMIT_PROPOSAL, {
            "kind": kind, "title": "test proposal", "deposit": 100_000_000,
            "activation_height": 10, "actions": actions,
        })
        receipt = self.apply(submit, now)
        assert receipt.success, receipt
        pid = gov.proposal_id(NETWORK, kp.address, submit.nonce)

        proposal = self.state.governance().proposals[pid]
        self.state.advance_governance(proposal.voting_start)
        for voter in (kp, self.bob):
            vote = self.apply(
                self.tx(voter, types.TX_VOTE_PROPOSAL, {"id": pid, "option": "yes"}),
                proposal.voting_start,
            )
            assert vote.success, vote
        self.state.advance_governance(proposal.voting_end)

        queue = self.apply(
            self.tx(kp, types.TX_QUEUE_PROPOSAL, {"id": pid}), proposal.voting_end
        )
        assert queue.success, queue
        proposal = self.state.governance().proposals[pid]
        assert proposal.status == gov.TIMELOCK

        early = self.apply(
            self.tx(kp, types.TX_EXECUTE_PROPOSAL, {"id": pid}), proposal.timelock_end - 1
        )
        assert not early.success and early.code == ledger.PROPOSAL_STATE, early
        execute = self.apply(
            self.tx(kp, types.TX_EXECUTE_PROPOSAL, {"id": pid}), proposal.timelock_end
        )
        assert execute.success, execute
        return pid


@pytest.fixture()
def f() -> Fixture:
    return Fixture()


def test_parameter_lifecycle(f: Fixture) -> None:
    pid = f.run_proposal(f.alice, "parameter", [
        {"type": "set_parameter", "params": {"name": "base_fee", "value": 2000}},
    ])
    assert f.state.params.base_fee == 2000
    assert f.state.governance().proposals[pid].status == gov.EXECUTED
    assert f.state.pool_balance(ledger.POOL_GOVERNANCE, NATIVE) == 0
    f.state.check_all()


def test_cancel_refunds_deposit(f: Fixture) -> None:
    f.bond(f.alice)
    submit = f.tx(f.alice, types.TX_SUBMIT_PROPOSAL, {
        "kind": "parameter", "deposit": 100_000_000, "activation_height": 10,
        "actions": [{
            "type": "set_parameter",
            "params": {"name": "min_fee", "value": 1500},
        }],
    })
    receipt = f.apply(submit)
    assert receipt.success, receipt
    assert f.state.pool_balance(ledger.POOL_GOVERNANCE, NATIVE) == 100_000_000
    pid = gov.proposal_id(NETWORK, f.alice.address, submit.nonce)
    receipt = f.apply(f.tx(f.alice, types.TX_CANCEL_PROPOSAL, {"id": pid}))
    assert receipt.success, receipt
    assert f.state.pool_balance(ledger.POOL_GOVERNANCE, NATIVE) == 0
    f.state.check_all()


def test_treasury_spend_and_failure_rollback() -> None:
    f = Fixture(treasury=500_000_000)
    f.bond(f.alice)
    f.bond(f.bob)
    # A category without a budget cannot spend at all.
    unbudgeted = f.run_proposal(f.alice, "treasury", [{
        "type": "treasury_spend",
        "params": {"asset": NATIVE, "to": f.bob.address, "amount": 1, "category": "unbudgeted"},
    }])
    assert f.state.governance().proposals[unbudgeted].status == gov.FAILED

    f.run_proposal(f.alice, "treasury", [{
        "type": "set_treasury_budget",
        "params": {"category": "grants", "asset": NATIVE, "limit": 100_000_000},
    }], now=NOW + 500_000)

    before = f.state.balance(f.bob.address, NATIVE)
    treasury_before = f.state.pool_balance(ledger.POOL_TREASURY, NATIVE)
    f.run_proposal(f.alice, "treasury", [{
        "type": "treasury_spend",
        "params": {"asset": NATIVE, "to": f.bob.address, "amount": 50_000_000, "category": "grants"},
    }], now=NOW + 1_000_000)

    # Bob signs only the vote inside run_proposal, so his fee is the base fee.
    assert f.state.balance(f.bob.address, NATIVE) == before + 50_000_000 - f.state.params.base_fee
    treasury = f.state.pool_balance(ledger.POOL_TREASURY, NATIVE)
    # Fees also credit the treasury, so compare a range.
    assert treasury_before - 50_000_000 < treasury < treasury_before

    base_fee = f.state.params.base_fee
    pid = f.run_proposal(f.alice, "treasury", [
        {"type": "set_parameter", "params": {"name": "base_fee", "value": base_fee + 1}},
        {"type": "treasury_spend", "params": {
            "asset": NATIVE, "to": f.bob.address, "amount": 999_000_000_000, "category": "grants",
        }},
    ], now=NOW + 1_000_000)

    assert f.state.params.base_fee == base_fee
    assert f.state.pool_balance(ledger.POOL_TREASURY, NATIVE) > 400_000_000
    assert f.state.governance().proposals[pid].status == gov.FAILED
    f.state.check_all()


def test_treasury_budget_overflow_uses_exact_sum() -> None:
    f = Fixture()
    f.state._set(ledger.K_GOV_BUDGET % ("grants", NATIVE), ledger._encode_uint(2**64 - 1))
    entry = cbor.encode({
        "v": 1, "proposal": "p", "asset": NATIVE, "to": f.bob.address,
        "amount": 2**64 - 1, "category": "grants", "activation_height": 1,
    })
    f.state._set("gov/treasury/overflow", entry)
    action = gov.Action(type="treasury_spend", params={
        "asset": NATIVE, "to": f.bob.address, "amount": 1, "category": "grants",
    })
    proposal = gov.Proposal(
        kind=gov.TREASURY, proposer=f.alice.address, nonce=1,
        actions=[], deposit=0, activation_height=1,
    )
    with pytest.raises(ledger.LedgerError) as exc:
        f.state._action_treasury_spend(action, proposal)
    assert exc.value.code == ledger.LIMIT_EXCEEDED
    assert "would spend 18446744073709551616 of 18446744073709551615" in str(exc.value)
    assert f.state.balance(f.bob.address, NATIVE) == 100_000_000


def test_governance_action_errors_match_go() -> None:
    f = Fixture()
    cases = [
        ("unknown parameter", gov.PARAMETER,
         {"type": "set_parameter", "params": {"name": "nope", "value": 1}},
         "INVALID_PAYLOAD: unknown parameter nope"),
        ("missing parameter name", gov.PARAMETER,
         {"type": "set_parameter", "params": {"value": 1}},
         "INVALID_PAYLOAD: name must be text"),
        ("wrong parameter name", gov.PARAMETER,
         {"type": "set_parameter", "params": {"name": 1, "value": 1}},
         "INVALID_PAYLOAD: name must be text"),
        ("missing asset", gov.TREASURY,
         {"type": "set_treasury_budget", "params": {"category": "grants", "limit": 1}},
         "INVALID_PAYLOAD: asset must be text"),
        ("wrong asset", gov.TREASURY,
         {"type": "set_treasury_budget", "params": {"category": "grants", "asset": 1, "limit": 1}},
         "INVALID_PAYLOAD: asset must be text"),
        ("missing amount", gov.TREASURY,
         {"type": "treasury_spend", "params": {
             "asset": NATIVE, "to": f.bob.address, "category": "grants"}},
         "INVALID_PAYLOAD: amount must be unsigned"),
        ("unknown asset", gov.TREASURY,
         {"type": "treasury_spend", "params": {
             "asset": "nope", "to": f.bob.address, "amount": 1, "category": "grants"}},
         "UNKNOWN_ASSET: asset nope"),
        ("bad to address", gov.TREASURY,
         {"type": "treasury_spend", "params": {
             "asset": NATIVE, "to": "bad", "amount": 1, "category": "grants"}},
         "INVALID_PAYLOAD: to must be a valid address"),
        ("min fee above base fee", gov.PARAMETER,
         {"type": "set_parameter", "params": {"name": "min_fee", "value": 2000}},
         "INVALID_PAYLOAD: min_fee above base_fee"),
        ("max memo int overflow", gov.PARAMETER,
         {"type": "set_parameter", "params": {"name": "max_memo_bytes", "value": 1 << 63}},
         "INVALID_PAYLOAD: max_memo_bytes above max_int"),
        ("invalid policy document", gov.COMPLIANCE_POLICY,
         {"type": "set_shielded_policy", "params": {"policy": "{"}},
         "INVALID_PAYLOAD: invalid policy document"),
    ]
    for name, kind, action, want in cases:
        proposal = gov.Proposal(
            kind=kind, proposer=f.alice.address, nonce=1,
            actions=[gov.Action(type=action["type"], params=action["params"])],
            deposit=0, activation_height=1,
        )
        with pytest.raises(ledger.LedgerError) as exc:
            f.state._governance_registry().apply(proposal)
        assert str(exc.value) == want, (name, str(exc.value))


def test_unknown_parameter_fails(f: Fixture) -> None:
    base_fee = f.state.params.base_fee
    pid = f.run_proposal(f.alice, "parameter", [
        {"type": "set_parameter", "params": {"name": "not_a_parameter", "value": 1}},
    ])
    assert f.state.params.base_fee == base_fee
    assert f.state.governance().proposals[pid].status == gov.FAILED
