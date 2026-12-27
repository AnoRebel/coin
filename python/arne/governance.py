"""On-chain proposal lifecycles: deposit, voting, timelock, execution.

Mirrors internal/governance. Consensus logic only: callers supply voting power
and action handlers. A failing action reverts every earlier action.
"""

from __future__ import annotations

import hashlib
import os
import re
import sys
from collections.abc import Callable, Mapping
from dataclasses import dataclass, field
from typing import Any

PARAMETER = "parameter"
CODE_UPGRADE = "code_upgrade"
TREASURY = "treasury"
VALIDATOR_ADMISSION = "validator_admission"
ASSET_POLICY = "asset_policy"
COMPLIANCE_POLICY = "compliance_policy"
SUITE_CHANGE = "suite_change"
CONSTITUTIONAL = "constitutional"

KINDS = {
    PARAMETER: True, CODE_UPGRADE: True, TREASURY: True,
    VALIDATOR_ADMISSION: True, ASSET_POLICY: True, COMPLIANCE_POLICY: True,
    SUITE_CHANGE: True, CONSTITUTIONAL: True,
}

DEFAULT_INVARIANTS = {
    "supply_cap": True,
    "value_conservation": True,
    "crypto_suite_floor": True,
    "shielded_pool_solvency": True,
}

YES = "yes"
NO = "no"
ABSTAIN = "abstain"

DEPOSIT = "deposit"
VOTING = "voting"
PASSED = "passed"
REJECTED = "rejected"
TIMELOCK = "timelock"
EXECUTED = "executed"
CANCELLED = "cancelled"
FAILED = "failed"

# Every node loads all governance state each block, so its size is bounded.
MAX_TITLE_BYTES = 256
MAX_ACTION_BYTES = 16 * 1024
MAX_FINISHED = 100
# Unfinished proposals per doubling of the minimum deposit.
LIVE_STEP = 25
# Longest governance period, ten years in seconds, so adding one to a block time
# cannot overflow 64 bits.
MAX_PERIOD = 10 * 365 * 24 * 3600


class GovernanceError(Exception):
    """A rejected governance operation, with a stable code."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code


def _fail(code: str, message: str) -> None:
    raise GovernanceError(code, message)


@dataclass(frozen=True)
class Params:
    min_deposit: int
    deposit_period: int
    voting_period: int
    timelock: int
    quorum_bps: int
    threshold_bps: int
    constitutional_threshold_bps: int
    constitutional_timelock: int
    max_actions: int
    max_voter_bps: int = 0


def default_params() -> Params:
    return Params(
        min_deposit=100_000_000,
        deposit_period=3 * 24 * 3600,
        voting_period=7 * 24 * 3600,
        timelock=2 * 24 * 3600,
        quorum_bps=2000,
        threshold_bps=5001,
        constitutional_threshold_bps=6667,
        constitutional_timelock=7 * 24 * 3600,
        max_actions=16,
        max_voter_bps=1000,
    )


@dataclass(frozen=True)
class Action:
    type: str
    params: dict[str, Any] = field(default_factory=dict)


@dataclass(frozen=True)
class Vote:
    option: str
    weight: int
    at: int
    role: str = ""
    delegators: dict[str, int] | None = None


@dataclass
class Proposal:
    kind: str
    proposer: str
    nonce: int
    actions: list[Action]
    deposit: int
    activation_height: int
    title: str = ""
    network: str = ""
    id: str = ""
    status: str = ""
    created_at: int = 0
    voting_start: int = 0
    voting_end: int = 0
    timelock_end: int = 0
    total_power: int = 0
    yes: int = 0
    no: int = 0
    abstain: int = 0
    votes: dict[str, Vote] = field(default_factory=dict)
    attributed: dict[str, str] = field(default_factory=dict)
    refunded: bool = False
    execution_error: str = ""


def proposal_id(network: str, proposer: str, nonce: int) -> str:
    h = hashlib.sha256()
    h.update(b"arne-proposal-v1")
    h.update(b"\x00")
    h.update(network.encode())
    h.update(b"\x00")
    h.update(proposer.encode())
    h.update(b"\x00")
    h.update(str(nonce).encode())
    return h.digest()[:16].hex()


@dataclass
class State:
    network: str
    params: Params
    invariants: dict[str, bool] = field(
        default_factory=lambda: dict(DEFAULT_INVARIANTS)
    )
    proposals: dict[str, Proposal] = field(default_factory=dict)


def _validate_params(params: Params) -> None:
    if params.voting_period == 0:
        _fail("invalid", "voting_period must be positive")
    if params.max_actions <= 0:
        _fail("invalid", "max_actions must be positive")
    if (
        params.quorum_bps > 10_000
        or params.threshold_bps > 10_000
        or params.constitutional_threshold_bps > 10_000
    ):
        _fail("invalid", "bps above 10000")
    if params.max_voter_bps > 10_000:
        _fail("invalid", "max_voter_bps above 10000")
    if max(params.deposit_period, params.voting_period, params.timelock,
           params.constitutional_timelock) > MAX_PERIOD:
        _fail("invalid", f"period above {MAX_PERIOD} seconds")
    if params.constitutional_threshold_bps < params.threshold_bps:
        _fail("invalid", "constitutional threshold below ordinary")
    if params.constitutional_timelock < params.timelock:
        _fail("invalid", "constitutional timelock below ordinary")


def new(network: str, params: Params) -> State:
    if not network:
        _fail("invalid", "network is required")
    _validate_params(params)
    return State(network=network, params=params)


def submit(state: State, proposal: Proposal, total_power: int, now: int) -> None:
    if not proposal.proposer:
        _fail("invalid", "proposer is required")
    if proposal.kind not in KINDS:
        _fail("invalid", f"kind {proposal.kind!r}")
    if proposal.deposit < (needed := required_deposit(state)):
        _fail("invalid", f"deposit below {needed}")
    if proposal.activation_height == 0:
        _fail("invalid", "activation_height is required")
    if total_power == 0:
        _fail("invalid", "total voting power is zero")
    if not proposal.actions or len(proposal.actions) > state.params.max_actions:
        _fail("invalid", f"actions must be 1..{state.params.max_actions}")
    for action in proposal.actions:
        if _blank(action.type):
            _fail("invalid", "action type is required")
        if action.type == "code_upgrade" and proposal.kind != CODE_UPGRADE:
            _fail("invalid", "code_upgrade requires a code upgrade proposal")
        name = action.params.get("name", "")
        if not isinstance(name, str):
            name = ""
        if (
            action.type == "set_parameter"
            and proposal.kind != CONSTITUTIONAL
            and state.invariants.get(name, False)
        ):
            _fail(
                "constitutional",
                f"{action.params['name']} requires a constitutional proposal",
            )
    if proposal.kind == CODE_UPGRADE:
        _validate_code_upgrade(proposal)
    if len(proposal.title.encode()) > MAX_TITLE_BYTES:
        _fail("invalid", f"title is longer than {MAX_TITLE_BYTES} bytes")
    if not proposal.id:
        proposal.id = proposal_id(state.network, proposal.proposer, proposal.nonce)
    if proposal.id in state.proposals:
        _fail("duplicate", f"proposal {proposal.id}")
    proposal.network = state.network
    proposal.status = DEPOSIT
    proposal.created_at = now
    proposal.voting_start = now + state.params.deposit_period
    proposal.voting_end = proposal.voting_start + state.params.voting_period
    proposal.total_power = total_power
    proposal.votes = {}
    proposal.attributed = {}
    if state.params.deposit_period == 0:
        proposal.status = VOTING
    _prune(state)
    state.proposals[proposal.id] = proposal


def required_deposit(state: State) -> int:
    """The minimum deposit, doubled for every LIVE_STEP unfinished proposals.
    Flooding governance state ties up ever more funds until the proposals end,
    and no hard cap exists that could be filled to lock everyone else out."""
    live = sum(p.status in (DEPOSIT, VOTING, PASSED, TIMELOCK) for p in state.proposals.values())
    return min(state.params.min_deposit << (live // LIVE_STEP), 2**64 - 1)


def _blank(text: str) -> bool:
    # str.isspace counts \x1c-\x1f as spaces; Go does not.
    return all(c.isspace() and c not in "\x1c\x1d\x1e\x1f" for c in text)


def _prune(state: State) -> None:
    """Drop the oldest finished proposals beyond MAX_FINISHED. An executed code
    upgrade is kept, because its schedule is read after it executes."""
    finished = sorted(
        (p.created_at, pid) for pid, p in state.proposals.items()
        if p.status in (REJECTED, CANCELLED, FAILED)
        or (p.status == EXECUTED and p.kind != CODE_UPGRADE)
    )
    for _, pid in finished[:max(0, len(finished) - MAX_FINISHED)]:
        del state.proposals[pid]


def get(state: State, proposal_id_: str) -> Proposal:
    proposal = state.proposals.get(proposal_id_)
    if proposal is None:
        _fail("unknown", f"proposal {proposal_id_}")
    return proposal


def advance(state: State, now: int) -> list[str]:
    changed: list[str] = []
    for pid in sorted(state.proposals):
        proposal = state.proposals[pid]
        if proposal.status == DEPOSIT and now >= proposal.voting_start:
            proposal.status = VOTING
            changed.append(pid)
        elif proposal.status == VOTING and now >= proposal.voting_end:
            _tally(state, proposal)
            changed.append(pid)
    return changed


def _tally(state: State, proposal: Proposal) -> None:
    cast = proposal.yes + proposal.no + proposal.abstain
    if cast * 10_000 < proposal.total_power * state.params.quorum_bps:
        proposal.status = REJECTED
        return
    threshold = state.params.threshold_bps
    if proposal.kind == CONSTITUTIONAL:
        threshold = state.params.constitutional_threshold_bps
    decided = proposal.yes + proposal.no
    if decided == 0 or proposal.yes * 10_000 < decided * threshold:
        proposal.status = REJECTED
        return
    proposal.status = PASSED


def vote(
    state: State, pid: str, voter: str, option: str, weight: int, now: int
) -> None:
    _cast(state, pid, voter, option, weight, "", None, now)


def _cast(
    state: State,
    pid: str,
    voter: str,
    option: str,
    weight: int,
    role: str,
    delegators: dict[str, int] | None,
    now: int,
) -> None:
    proposal = state.proposals.get(pid)
    if proposal is None:
        _fail("unknown", f"proposal {pid}")
    if not voter:
        _fail("invalid", "voter is required")
    if weight == 0:
        _fail("invalid", "weight must be positive")
    if option not in (YES, NO, ABSTAIN):
        _fail("invalid", f"option {option!r}")
    if (
        proposal.status != VOTING
        or now < proposal.voting_start
        or now >= proposal.voting_end
    ):
        _fail("status", f"proposal is {proposal.status}")
    if voter in proposal.votes:
        _fail("voted", f"voter {voter}")
    if voter in proposal.attributed:
        _fail("voted", f"voter {voter} already voted through a delegate")
    for delegator in delegators or {}:
        if delegator in proposal.attributed:
            _fail("voted", f"delegator {delegator} already voted")
    if proposal.yes + proposal.no + proposal.abstain + weight > proposal.total_power:
        _fail("power", "cast above snapshot power")
    proposal.votes[voter] = Vote(
        option=option, weight=weight, at=now, role=role, delegators=delegators
    )
    proposal.attributed[voter] = voter
    for delegator in delegators or {}:
        proposal.attributed[delegator] = voter
    if option == YES:
        proposal.yes += weight
    elif option == NO:
        proposal.no += weight
    else:
        proposal.abstain += weight


def queue(state: State, pid: str, now: int) -> None:
    proposal = state.proposals.get(pid)
    if proposal is None:
        _fail("unknown", f"proposal {pid}")
    if proposal.status != PASSED:
        _fail("status", f"proposal is {proposal.status}")
    timelock = state.params.timelock
    if proposal.kind == CONSTITUTIONAL:
        timelock = state.params.constitutional_timelock
    proposal.timelock_end = now + timelock
    proposal.status = TIMELOCK


Handler = Callable[[Action, Proposal], Callable[[], None] | None]


class Registry:
    """Maps action types to handlers and runs them atomically."""

    def __init__(self) -> None:
        self.handlers: dict[str, Handler] = {}

    def register(self, action_type: str, handler: Handler) -> None:
        if not action_type or handler is None:
            _fail("invalid", "action type and handler are required")
        if action_type in self.handlers:
            _fail("duplicate", f"action {action_type}")
        self.handlers[action_type] = handler

    def apply(self, proposal: Proposal) -> None:
        for action in proposal.actions:
            if action.type not in self.handlers:
                _fail("action", f"no handler for {action.type}")
        undos: list[Callable[[], None]] = []
        for action in proposal.actions:
            try:
                undo = self.handlers[action.type](action, proposal)
            except Exception as exc:
                for prior in reversed(undos):
                    prior()
                raise exc
            if undo is not None:
                undos.append(undo)


def execute(state: State, pid: str, now: int, registry: Registry) -> None:
    proposal = state.proposals.get(pid)
    if proposal is None:
        _fail("unknown", f"proposal {pid}")
    if proposal.status != TIMELOCK:
        _fail("status", f"proposal is {proposal.status}")
    if now < proposal.timelock_end:
        _fail("status", f"timelock ends at {proposal.timelock_end}")
    try:
        registry.apply(proposal)
    except Exception as exc:
        proposal.status = FAILED
        proposal.execution_error = str(exc)
        raise
    proposal.status = EXECUTED
    proposal.execution_error = ""


def cancel(state: State, pid: str, actor: str, now: int) -> None:
    proposal = state.proposals.get(pid)
    if proposal is None:
        _fail("unknown", f"proposal {pid}")
    if actor != proposal.proposer:
        _fail("unauthorized", "only the proposer may cancel")
    if proposal.status not in (DEPOSIT, VOTING, PASSED, TIMELOCK):
        _fail("status", f"proposal is {proposal.status}")
    proposal.refunded = proposal.yes + proposal.no + proposal.abstain == 0
    proposal.status = CANCELLED


HASH_RE = re.compile(r"^[0-9a-f]{64}$")


@dataclass(frozen=True)
class Upgrade:
    """The approved code-upgrade plan carried by a code_upgrade action.

    ``target`` is "binary" or "wasm"; ``hash`` is the SHA-256 of the artifact.
    """

    target: str
    hash: str
    previous_hash: str
    migration: str
    rollback: str
    version: str = ""
    proposal: str = ""
    activation_height: int = 0


def new_upgrade(action: Action) -> Upgrade:
    """Validate and read a code_upgrade action."""
    if action.type != "code_upgrade":
        _fail("invalid", f"action {action.type} is not a code upgrade")
    values: dict[str, str] = {}
    for name in ("target", "hash", "previous_hash", "migration", "rollback", "version"):
        value = action.params.get(name, "")
        if not isinstance(value, str):
            _fail("invalid", f"{name} must be a string")
        values[name] = value  # exactly as sent, as in Go
    if values["target"] not in ("binary", "wasm"):
        _fail("invalid", "target must be binary or wasm")
    for name in ("hash", "previous_hash"):
        if not HASH_RE.fullmatch(values[name]):
            _fail("invalid", f"{name} must be 64 lowercase hex characters")
    if not values["migration"].strip():
        _fail("invalid", "migration plan is required")
    if not values["rollback"].strip():
        _fail("invalid", "rollback plan is required")
    return Upgrade(
        target=values["target"],
        hash=values["hash"],
        previous_hash=values["previous_hash"],
        migration=values["migration"],
        rollback=values["rollback"],
        version=values["version"],
    )


def verify(upgrade: Upgrade, running: str) -> None:
    """Refuse an artifact that is not the one governance approved."""
    if running.lower() != upgrade.hash:
        _fail(
            "hash",
            f"{upgrade.target} hash is {running}, governance approved {upgrade.hash}",
        )


def file_hash(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def self_hash() -> str:
    return file_hash(os.path.realpath(sys.argv[0]))


class Upgrader:
    """Registers the code_upgrade action and records the approved plan."""

    def __init__(self, running: Callable[[], str] | None = None) -> None:
        self.running = running or self_hash
        self.applied: Upgrade | None = None

    def register(self, registry: Registry) -> None:
        def handler(action: Action, proposal: Proposal) -> Callable[[], None]:
            plan = new_upgrade(action)
            verify(plan, self.running())
            plan = Upgrade(
                target=plan.target,
                hash=plan.hash,
                previous_hash=plan.previous_hash,
                migration=plan.migration,
                rollback=plan.rollback,
                version=plan.version,
                proposal=proposal.id,
                activation_height=proposal.activation_height,
            )
            previous = self.applied
            self.applied = plan

            def undo() -> None:
                self.applied = previous

            return undo

        registry.register("code_upgrade", handler)


def _validate_code_upgrade(proposal: Proposal) -> None:
    found = False
    for action in proposal.actions:
        if action.type != "code_upgrade":
            continue
        new_upgrade(action)
        found = True
    if not found:
        _fail("invalid", "a code upgrade proposal needs a code_upgrade action")


@dataclass
class VotingPower:
    """Stake- or role-weighted ballots; delegated stake stays attributed."""

    stake: dict[str, int] = field(default_factory=dict)
    delegated_to: dict[str, str] = field(default_factory=dict)
    role_of: dict[str, str] = field(default_factory=dict)
    role_weights: dict[str, int] = field(default_factory=dict)
    max_voter_bps: int = 0
    consortium: bool = False


def new_voting_power() -> VotingPower:
    return VotingPower()


def set_stake(power: VotingPower, member: str, amount: int) -> None:
    if not member:
        _fail("invalid", "member is required")
    power.stake[member] = amount


def set_delegation(power: VotingPower, delegator: str, delegate: str) -> None:
    if delegator not in power.stake:
        _fail("invalid", f"unknown delegator {delegator}")
    if not delegate:
        power.delegated_to.pop(delegator, None)
        return
    if delegate == delegator:
        _fail("invalid", "self-delegation")
    if delegate not in power.stake:
        _fail("invalid", f"unknown delegate {delegate}")
    at = delegate
    while at:
        if at == delegator:
            _fail("invalid", "delegation cycle")
        at = power.delegated_to.get(at, "")
    power.delegated_to[delegator] = delegate


def set_role(power: VotingPower, member: str, role: str, weight: int) -> None:
    if not member or not role:
        _fail("invalid", "member and role are required")
    if weight == 0:
        _fail("invalid", "role weight must be positive")
    power.role_of[member] = role
    power.role_weights[role] = weight
    power.consortium = True


def total(power: VotingPower) -> int:
    if power.consortium:
        return sum(
            power.role_weights[role]
            for role in power.role_of.values()
            if role in power.role_weights
        )
    return sum(power.stake.values())


def ballot(
    power: VotingPower, voter: str, counted: Mapping[str, str] | None = None
) -> tuple[int, str, dict[str, int] | None]:
    """Return (weight, role, delegators) for one voter.

    Delegators in counted already voted on the proposal and are left out. Anyone
    can delegate to anyone, so they must not block the delegate's own vote.
    """
    if voter in power.role_of:
        role = power.role_of[voter]
        weight = power.role_weights.get(role, 0)
        return weight, role, None
    weight = power.stake.get(voter, 0)
    if power.delegated_to.get(voter):
        # Delegated stake is spent; it belongs to the delegate's ballot.
        weight = 0
    delegators: dict[str, int] = {}
    for member, delegate in power.delegated_to.items():
        if delegate == voter and member != voter and member not in (counted or {}):
            delegators[member] = power.stake.get(member, 0)
            weight += power.stake.get(member, 0)
    if 0 < power.max_voter_bps < 10_000:
        cap = total(power) * power.max_voter_bps // 10_000
        if weight > cap:
            weight = cap
    return weight, "", delegators or None


def cast_vote(
    state: State, pid: str, voter: str, option: str, power: VotingPower, now: int
) -> None:
    """Compute a ballot from the power set and record it."""
    proposal = state.proposals.get(pid)
    if proposal is None:
        _fail("unknown", f"proposal {pid}")
    weight, role, delegators = ballot(power, voter, proposal.attributed)
    if weight == 0:
        _fail("power", f"voter {voter} has no voting power")
    _cast(state, pid, voter, option, weight, role, delegators, now)


# --- canonical state encoding (mirrors internal/governance/cbor.go) ---

STATE_VERSION = 1


def _uint_field(mapping: dict[str, Any], key: str) -> int:
    value = mapping.get(key)
    if not isinstance(value, int) or isinstance(value, bool):
        _fail("invalid", f"missing or non-integer {key}")
    if value < 0:
        _fail("invalid", f"{key} is negative")
    return value


def _str_field(mapping: dict[str, Any], key: str) -> str:
    value = mapping.get(key)
    if not isinstance(value, str):
        _fail("invalid", f"missing or non-text {key}")
    return value


def _bool_field(mapping: dict[str, Any], key: str) -> bool:
    value = mapping.get(key)
    if not isinstance(value, bool):
        _fail("invalid", f"missing or non-bool {key}")
    return value


def params_to_cbor(params: Params) -> dict[str, Any]:
    return {
        "min_deposit": params.min_deposit,
        "deposit_period": params.deposit_period,
        "voting_period": params.voting_period,
        "timelock": params.timelock,
        "quorum_bps": params.quorum_bps,
        "threshold_bps": params.threshold_bps,
        "constitutional_threshold_bps": params.constitutional_threshold_bps,
        "constitutional_timelock": params.constitutional_timelock,
        "max_actions": params.max_actions,
        "max_voter_bps": params.max_voter_bps,
    }


def params_from_cbor(mapping: dict[str, Any]) -> Params:
    params = Params(
        min_deposit=_uint_field(mapping, "min_deposit"),
        deposit_period=_uint_field(mapping, "deposit_period"),
        voting_period=_uint_field(mapping, "voting_period"),
        timelock=_uint_field(mapping, "timelock"),
        quorum_bps=_uint_field(mapping, "quorum_bps"),
        threshold_bps=_uint_field(mapping, "threshold_bps"),
        constitutional_threshold_bps=_uint_field(mapping, "constitutional_threshold_bps"),
        constitutional_timelock=_uint_field(mapping, "constitutional_timelock"),
        max_actions=_uint_field(mapping, "max_actions"),
        max_voter_bps=_uint_field(mapping, "max_voter_bps"),
    )
    _validate_params(params)
    return params


def action_to_cbor(action: Action) -> dict[str, Any]:
    return {"type": action.type, "params": dict(action.params)}


def action_from_cbor(mapping: dict[str, Any]) -> Action:
    params = mapping.get("params")
    if params is None:
        params = {}
    if not isinstance(params, dict):
        _fail("invalid", "action params")
    return Action(type=_str_field(mapping, "type"), params=params)


def vote_to_cbor(vote_record: Vote) -> dict[str, Any]:
    return {
        "option": vote_record.option,
        "weight": vote_record.weight,
        "at": vote_record.at,
        "role": vote_record.role,
        "delegators": dict(vote_record.delegators or {}),
    }


def vote_from_cbor(mapping: dict[str, Any]) -> Vote:
    option = _str_field(mapping, "option")
    if option not in (YES, NO, ABSTAIN):
        _fail("invalid", f"option {option!r}")
    delegators = mapping.get("delegators")
    if delegators is None:
        delegators = {}
    if not isinstance(delegators, dict):
        _fail("invalid", "delegators")
    return Vote(
        option=option,
        weight=_uint_field(mapping, "weight"),
        at=_uint_field(mapping, "at"),
        role=_str_field(mapping, "role"),
        delegators={who: int(amount) for who, amount in delegators.items()},
    )


def proposal_to_cbor(proposal: Proposal) -> dict[str, Any]:
    return {
        "id": proposal.id,
        "network": proposal.network,
        "kind": proposal.kind,
        "proposer": proposal.proposer,
        "nonce": proposal.nonce,
        "title": proposal.title,
        "actions": [action_to_cbor(action) for action in proposal.actions],
        "deposit": proposal.deposit,
        "status": proposal.status,
        "created_at": proposal.created_at,
        "voting_start": proposal.voting_start,
        "voting_end": proposal.voting_end,
        "timelock_end": proposal.timelock_end,
        "activation_height": proposal.activation_height,
        "total_power": proposal.total_power,
        "yes": proposal.yes,
        "no": proposal.no,
        "abstain": proposal.abstain,
        "votes": {voter: vote_to_cbor(v) for voter, v in proposal.votes.items()},
        "attributed": dict(proposal.attributed),
        "refunded": proposal.refunded,
        "execution_error": proposal.execution_error,
    }


def proposal_from_cbor(mapping: dict[str, Any]) -> Proposal:
    kind = _str_field(mapping, "kind")
    if kind not in KINDS:
        _fail("invalid", f"kind {kind!r}")
    raw_actions = mapping.get("actions")
    if not isinstance(raw_actions, list):
        _fail("invalid", "actions")
    raw_votes = mapping.get("votes")
    if raw_votes is None:
        raw_votes = {}
    if not isinstance(raw_votes, dict):
        _fail("invalid", "votes")
    raw_attributed = mapping.get("attributed")
    if raw_attributed is None:
        raw_attributed = {}
    if not isinstance(raw_attributed, dict):
        _fail("invalid", "attributed")
    return Proposal(
        kind=kind,
        proposer=_str_field(mapping, "proposer"),
        nonce=_uint_field(mapping, "nonce"),
        actions=[action_from_cbor(item) for item in raw_actions],
        deposit=_uint_field(mapping, "deposit"),
        activation_height=_uint_field(mapping, "activation_height"),
        title=_str_field(mapping, "title"),
        network=_str_field(mapping, "network"),
        id=_str_field(mapping, "id"),
        status=_str_field(mapping, "status"),
        created_at=_uint_field(mapping, "created_at"),
        voting_start=_uint_field(mapping, "voting_start"),
        voting_end=_uint_field(mapping, "voting_end"),
        timelock_end=_uint_field(mapping, "timelock_end"),
        total_power=_uint_field(mapping, "total_power"),
        yes=_uint_field(mapping, "yes"),
        no=_uint_field(mapping, "no"),
        abstain=_uint_field(mapping, "abstain"),
        votes={voter: vote_from_cbor(v) for voter, v in raw_votes.items()},
        attributed={voter: str(by) for voter, by in raw_attributed.items()},
        refunded=_bool_field(mapping, "refunded"),
        execution_error=_str_field(mapping, "execution_error"),
    )


def state_to_cbor(state: State) -> dict[str, Any]:
    return {
        "v": STATE_VERSION,
        "network": state.network,
        "params": params_to_cbor(state.params),
        "invariants": dict(state.invariants),
        "proposals": {pid: proposal_to_cbor(p) for pid, p in state.proposals.items()},
    }


def state_from_cbor(mapping: dict[str, Any]) -> State:
    version = _uint_field(mapping, "v")
    if version != STATE_VERSION:
        _fail("invalid", f"state version {version}")
    state = State(network=_str_field(mapping, "network"), params=default_params())
    raw_params = mapping.get("params")
    if not isinstance(raw_params, dict):
        _fail("invalid", "params")
    state.params = params_from_cbor(raw_params)
    invariants = mapping.get("invariants")
    if invariants is not None:
        if not isinstance(invariants, dict):
            _fail("invalid", "invariants")
        state.invariants = {str(name): bool(on) for name, on in invariants.items()}
    proposals = mapping.get("proposals")
    if proposals is not None:
        if not isinstance(proposals, dict):
            _fail("invalid", "proposals")
        for pid, raw in proposals.items():
            if not isinstance(raw, dict):
                _fail("invalid", f"proposal {pid}")
            state.proposals[pid] = proposal_from_cbor(raw)
    return state
