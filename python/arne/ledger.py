"""ARNE multi-asset account ledger. Mirrors internal/ledger."""

from __future__ import annotations

import base64
import json
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from typing import Any

from . import cbor, policy, shielded, smt, types
from . import governance as gov
from . import memo as memo_codec
from .address import validate_address
from .keys import verify_ed25519
from .types import Tx

# --- error codes (stable API contract, identical to Go) ---

INVALID_SCHEMA = "INVALID_SCHEMA"
INVALID_PAYLOAD = "INVALID_PAYLOAD"
BAD_SIGNATURE = "BAD_SIGNATURE"
WRONG_NETWORK = "WRONG_NETWORK"
EXPIRED = "EXPIRED"
BAD_NONCE = "BAD_NONCE"
MEMPOOL_CONFLICT = "MEMPOOL_CONFLICT"
FEE_TOO_LOW = "FEE_TOO_LOW"
NO_FEE_ROUTE = "NO_FEE_ROUTE"
INSUFFICIENT_FUNDS = "INSUFFICIENT_FUNDS"
UNKNOWN_ASSET = "UNKNOWN_ASSET"
ASSET_EXISTS = "ASSET_EXISTS"
UNAUTHORIZED = "UNAUTHORIZED"
SUPPLY_LIMIT = "SUPPLY_LIMIT"
ESCROW_NOT_FOUND = "ESCROW_NOT_FOUND"
ESCROW_CLOSED = "ESCROW_CLOSED"
INTENT_NOT_FOUND = "INTENT_NOT_FOUND"
INTENT_PAID = "INTENT_PAID"
INTENT_EXPIRED = "INTENT_EXPIRED"
INTENT_EXISTS = "INTENT_EXISTS"
INTENT_MISMATCH = "INTENT_MISMATCH"
REFUND_NOT_FOUND = "REFUND_NOT_FOUND"
REFUND_MISMATCH = "REFUND_MISMATCH"
REFUND_EXCEEDED = "REFUND_EXCEEDED"
SUB_NOT_FOUND = "SUBSCRIPTION_NOT_FOUND"
SUB_EXISTS = "SUBSCRIPTION_EXISTS"
SUB_CLOSED = "SUBSCRIPTION_CLOSED"
SUB_EXPIRED = "SUBSCRIPTION_EXPIRED"
SUB_LIMIT = "SUBSCRIPTION_LIMIT"
ALLOWANCE_EXCEEDED = "ALLOWANCE_EXCEEDED"
LIMIT_EXCEEDED = "LIMIT_EXCEEDED"
INSUFFICIENT_STAKE = "INSUFFICIENT_STAKE"
DELEGATION = "DELEGATION_INVALID"
PROPOSAL_NOT_FOUND = "PROPOSAL_NOT_FOUND"
PROPOSAL_EXISTS = "PROPOSAL_EXISTS"
PROPOSAL_STATE = "PROPOSAL_STATE"
PROPOSAL_VOTED = "PROPOSAL_VOTED"
PROPOSAL_POWER = "PROPOSAL_POWER"
CONSERVATION = "CONSERVATION_VIOLATION"
INVARIANT = "INVARIANT_VIOLATION"
POLICY_DENIED = "POLICY_DENIED"
POLICY_HOLD = "POLICY_HOLD"
COMPLIANCE_REQUIRED = "COMPLIANCE_REQUIRED"
INVALID_ATTESTATION = "INVALID_ATTESTATION"


class LedgerError(Exception):
    """Typed transaction error with the same code strings as Go."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code
        self.message = message


class ConservationError(LedgerError):
    def __init__(self, message: str) -> None:
        super().__init__(CONSERVATION, message)


class InvariantError(LedgerError):
    def __init__(self, message: str) -> None:
        super().__init__(INVARIANT, message)


def _err(code: str, message: str) -> LedgerError:
    return LedgerError(code, message)


# --- params ---


@dataclass
class Params:
    base_fee: int = 1000
    min_fee: int = 1000
    max_priority_fee: int = 1_000_000_000_000
    fee_burn_bps: int = 5000
    fee_validator_bps: int = 3000
    fee_treasury_bps: int = 2000
    max_memo_bytes: int = 256
    max_batch_items: int = 100
    native_max_supply: int = 100_000_000_000_000_000  # 1e9 ARCE at 8 decimals
    max_tx_validity: int = 30 * 24 * 3600
    unbonding_seconds: int = 21 * 24 * 3600

    def validate(self) -> None:
        if self.fee_burn_bps + self.fee_validator_bps + self.fee_treasury_bps != 10_000:
            raise types.ValidationError("fee split must total 10000 bps")
        if self.native_max_supply == 0 or self.max_batch_items == 0:
            raise types.ValidationError("zero parameter")
        if max(self.max_memo_bytes, self.max_batch_items) > 2**63 - 1:
            raise types.ValidationError("limit above max_int")
        if max(self.max_tx_validity, self.unbonding_seconds) > gov.MAX_PERIOD:
            raise types.ValidationError(f"period above {gov.MAX_PERIOD} seconds")
        if self.min_fee > self.base_fee:
            raise types.ValidationError("min_fee above base_fee")

    def to_cbor(self) -> dict[str, Any]:
        return {
            "base_fee": self.base_fee, "min_fee": self.min_fee,
            "max_priority_fee": self.max_priority_fee,
            "fee_burn_bps": self.fee_burn_bps,
            "fee_validator_bps": self.fee_validator_bps,
            "fee_treasury_bps": self.fee_treasury_bps,
            "max_memo_bytes": self.max_memo_bytes,
            "max_batch_items": self.max_batch_items,
            "native_max_supply": self.native_max_supply,
            "max_tx_validity": self.max_tx_validity,
            "unbonding_seconds": self.unbonding_seconds,
        }


def _param_uint(mapping: dict[str, Any], key: str) -> int:
    value = mapping.get(key)
    if not isinstance(value, int) or isinstance(value, bool):
        raise types.ValidationError(f"params {key} is not unsigned")
    if value < 0:
        raise types.ValidationError(f"params {key} is negative")
    return value


def params_from_cbor(mapping: dict[str, Any]) -> Params:
    params = Params(
        base_fee=_param_uint(mapping, "base_fee"),
        min_fee=_param_uint(mapping, "min_fee"),
        max_priority_fee=_param_uint(mapping, "max_priority_fee"),
        fee_burn_bps=_param_uint(mapping, "fee_burn_bps"),
        fee_validator_bps=_param_uint(mapping, "fee_validator_bps"),
        fee_treasury_bps=_param_uint(mapping, "fee_treasury_bps"),
        max_memo_bytes=_param_uint(mapping, "max_memo_bytes"),
        max_batch_items=_param_uint(mapping, "max_batch_items"),
        native_max_supply=_param_uint(mapping, "native_max_supply"),
        max_tx_validity=_param_uint(mapping, "max_tx_validity"),
        unbonding_seconds=_param_uint(mapping, "unbonding_seconds"),
    )
    params.validate()
    return params


def default_params() -> Params:
    return Params()


# --- state keys (consensus-critical, mirrored from Go) ---

K_NONCE = "account/%s/nonce"
K_AUTH = "account/%s/auth"
# Marks a suite accounts may use besides Ed25519; the value is a height.
K_SUITE = "suite/%s"
K_BALANCE = "balance/%s/%s"
K_ASSET = "asset/%s"
K_SUPPLY = "supply/%s"
K_BURNED = "burned/%s"
K_ESCROW = "escrow/%s"
K_INTENT = "intent/%s"
K_SUB = "subscription/%s"
K_TRANSFER = "transfer/%s"
K_REFUNDED = "refunded/%s"
K_ESCROW_AMT = "escrow_held/%s"
K_ALLOWANCE = "allowance/%s/%s/%s"
K_ALLOW_EXP = "allowance_expiry/%s/%s/%s"
K_POOL = "pool/%s/%s"
K_ROUTE = "route/%s"
K_META = "meta/%s"
K_STAKE = "stake/%s"
K_DELEGATE = "delegation/%s"
K_UNBOND = "unbonding/%s/%020d"
K_UNBOND_SEQ = "unbond_seq/%s"
K_PARAMS = "meta/params"
K_GOV = "gov/state"
K_GOV_DEPOSIT = "gov/deposit/%s"
K_GOV_TREASURY = "gov/treasury/%s"
K_GOV_BUDGET = "gov/treasury_limit/%s/%s"
K_SHIELDED_POLICY = "shielded/compliance/policy"

POOL_FEE_SWAP = "fee_swap"
POOL_VALIDATORS = "validators"
POOL_TREASURY = "treasury"
POOL_FAUCET = "faucet"
POOL_COMMUNITY = "community"
POOL_STAKED = "staked"
POOL_UNBONDING = "unbonding"
POOL_GOVERNANCE = "governance"
POOL_SHIELDED = "shielded"

MAX_SHIELDED_ITEMS = 8

CHECK_TX_WINDOW = 64


def _encode_uint(value: int) -> bytes:
    return value.to_bytes(8, "big")


def warm_proofs(tx: Tx) -> bool:
    """Verify a transaction's range proofs and remember the results. False means one
    is invalid.

    It reads no state, so it needs no lock.
    """
    try:
        outputs = [(bytes(o["cv"]), bytes(o["proof"])) for o in _payload_outputs(tx.payload)]
    except _TX_ERRORS:
        return True
    try:
        for commitment, proof in outputs:
            shielded.warm_range(commitment, proof)
    except _TX_ERRORS:
        return False
    return True


def _held_asset(key: str) -> str | None:
    """The asset of a balance/<addr>/<asset> or pool/<pool>/<asset> key.

    A consortium asset ID contains a slash itself (usd:consortium/acme).
    """
    if key.startswith(("balance/", "pool/")):
        return key.split("/", 2)[-1]
    return None


def _decode_uint(raw: bytes | None) -> int:
    if not raw or len(raw) != 8:
        return 0
    return int.from_bytes(raw, "big")


@dataclass
class Receipt:
    hash: str
    height: int
    success: bool
    fee: int = 0
    fee_asset: str = ""
    code: str = ""
    error: str = ""
    events: list[dict[str, Any]] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "hash": self.hash, "height": self.height, "success": self.success,
            "fee": self.fee, "fee_asset": self.fee_asset,
            "events": self.events or [],
        }
        if not self.success:
            out["code"] = self.code
            out["error"] = self.error
        return out


@dataclass
class AccountInfo:
    address: str
    nonce: int
    auth: str
    balances: dict[str, int]


@dataclass
class UnbondingEntry:
    amount: int
    release: int


class State:
    """Deterministic ledger state with a rollback journal."""

    def __init__(self, network: str, chain: str, params: Params) -> None:
        types.network_class(network)
        if types.chain_id(network) != chain:
            raise _err(WRONG_NETWORK, f"chain {chain!r}")
        params.validate()
        self.network = network
        self.chain = chain
        self.params = params
        self.tree = smt.Tree()
        # Per asset, the sum of every balance/ and pool/ entry: derived data
        # kept outside the tree so check_conservation is O(1).
        self._held: dict[str, int] = {}
        # Keys written since clear_changes, so storage persists a block's
        # changes instead of the whole state.
        self._changed: set[str] = set()
        self._journal: list[tuple[str, bytes | None, int]] = []
        self._depth = 0
        self._persist_params()
        self._put_governance(gov.new(network, gov.default_params()))
        self._install_genesis_circuits()

    @classmethod
    def from_snapshot(
        cls, network: str, chain: str, params: Params, values: dict[str, bytes]
    ) -> State:
        state = cls(network, chain, params)
        state.tree.load(values)
        state._held = state._recount_held()
        state.clear_changes()  # the loaded values are what storage holds
        # Only the base circuits: a newer one here would change the state root
        # on restart. Newer circuits come from install_shielded_circuit.
        state._install_circuits(shielded.base_circuits())
        state._reload_params()
        return state

    def _install_genesis_circuits(self) -> None:
        self._install_circuits(shielded.genesis_circuits())

    def _install_circuits(self, circuits: list[shielded.Circuit]) -> None:
        pool = shielded.Pool(_PoolStore(self))
        for circuit in circuits:
            pool.install_circuit(circuit)

    # --- journal ---

    def begin(self) -> None:
        self._depth += 1

    def commit(self) -> None:
        """Close the innermost section, keeping its writes. Inside an enclosing
        section they join it, so rolling that section back still undoes them."""
        if self._depth == 0:
            return
        if self._depth == 1:
            self._journal.clear()
        else:
            i = len(self._journal) - 1
            while i >= 0 and int(self._journal[i][2]) >= self._depth:
                key, prev, _ = self._journal[i]
                self._journal[i] = (key, prev, self._depth - 1)
                i -= 1
        self._depth -= 1

    def rollback(self) -> None:
        if self._depth == 0:
            return
        while self._journal and int(self._journal[-1][2]) >= self._depth:
            key, prev, _ = self._journal.pop()
            self._write(key, prev)
        self._depth -= 1
        self._reload_params()

    def _set(self, key: str, value: bytes) -> None:
        if self._depth > 0:
            prev = self.tree.get(key)
            self._journal.append((key, prev, self._depth))
        self._write(key, value)

    def _del(self, key: str) -> None:
        if self._depth > 0:
            prev = self.tree.get(key)
            if prev is not None:
                self._journal.append((key, prev, self._depth))
        self._write(key, None)

    def changes(self) -> dict[str, bytes | None]:
        """Every key written since clear_changes with its current value, or
        None when it no longer exists."""
        return {key: self.tree.get(key) for key in self._changed}

    def clear_changes(self) -> None:
        self._changed = set()

    def _write(self, key: str, value: bytes | None) -> None:
        """The only path to the tree; keeps the held totals and the change
        set in step."""
        self._changed.add(key)
        asset = _held_asset(key)
        if asset is not None:
            delta = _decode_uint(value) - _decode_uint(self.tree.get(key))
            self._held[asset] = self._held.get(asset, 0) + delta
        if value is None:
            self.tree.delete(key)
        else:
            self.tree.set(key, value)

    def _keys_with_prefix(self, prefix: str) -> list[str]:
        """Live keys under prefix, sorted; sorts only the matches."""
        return sorted(k for k in self.tree.values if k.startswith(prefix))

    def _recount_held(self) -> dict[str, int]:
        out: dict[str, int] = {}
        for key, value in self.tree.values.items():
            asset = _held_asset(key)
            if asset is not None:
                out[asset] = out.get(asset, 0) + _decode_uint(value)
        return out

    def _get(self, key: str) -> bytes | None:
        return self.tree.get(key)

    def _set_uint(self, key: str, value: int) -> None:
        self._set(key, _encode_uint(value))

    def _get_uint(self, key: str) -> int:
        return _decode_uint(self._get(key))

    # --- params and governance ---

    def _persist_params(self) -> None:
        self._set(K_PARAMS, cbor.encode(self.params.to_cbor()))

    def _reload_params(self) -> None:
        raw = self._get(K_PARAMS)
        if raw is None:
            return
        try:
            self.params = params_from_cbor(cbor.decode_map(raw))
        except (types.ValidationError, ValueError):
            return

    def governance(self) -> gov.State:
        raw = self._get(K_GOV)
        if raw is None:
            return gov.new(self.network, gov.default_params())
        return gov.state_from_cbor(cbor.decode_map(raw))

    def _put_governance(self, state: gov.State) -> None:
        self._set(K_GOV, cbor.encode(gov.state_to_cbor(state)))

    # --- meta ---

    def root(self) -> bytes:
        return self.tree.state_root()

    def nonce(self, address: str) -> int:
        """The next nonce an address must sign with."""
        return self._get_uint(K_NONCE % address)

    def snapshot(self) -> dict[str, bytes]:
        return self.tree.snapshot()

    def height(self) -> int:
        return self._get_uint(K_META % "height")

    def set_height(self, height: int) -> None:
        self._set_uint(K_META % "height", height)

    def block_time(self) -> int:
        return self._get_uint(K_META % "time")

    def set_block_time(self, when: int) -> None:
        self._set_uint(K_META % "time", when)

    # --- balances ---

    def balance(self, addr: str, asset: str) -> int:
        return self._get_uint(K_BALANCE % (addr, asset))

    def _set_balance(self, addr: str, asset: str, amount: int) -> None:
        if amount < 0:
            raise InvariantError("negative balance")
        self._set_uint(K_BALANCE % (addr, asset), amount)

    def _add_balance(self, addr: str, asset: str, delta: int) -> None:
        self._set_balance(addr, asset, self.balance(addr, asset) + delta)

    def _sub_balance(self, addr: str, asset: str, delta: int) -> None:
        current = self.balance(addr, asset)
        if current < delta:
            raise _err(INSUFFICIENT_FUNDS, f"insufficient {asset} balance")
        self._set_balance(addr, asset, current - delta)

    def pool_balance(self, pool: str, asset: str) -> int:
        return self._get_uint(K_POOL % (pool, asset))

    def _add_pool(self, pool: str, asset: str, delta: int) -> None:
        key = K_POOL % (pool, asset)
        self._set_uint(key, self._get_uint(key) + delta)

    def _sub_pool(self, pool: str, asset: str, delta: int) -> None:
        key = K_POOL % (pool, asset)
        current = self._get_uint(key)
        if current < delta:
            raise _err(INSUFFICIENT_FUNDS, f"pool {pool}/{asset} underfunded")
        self._set_uint(key, current - delta)

    def supply(self, asset: str) -> int:
        return self._get_uint(K_SUPPLY % asset)

    def burned(self, asset: str) -> int:
        return self._get_uint(K_BURNED % asset)

    def _add_burned(self, asset: str, amount: int) -> None:
        key = K_BURNED % asset
        self._set_uint(key, self._get_uint(key) + amount)

    # --- assets ---

    def asset(self, asset_id: str) -> types.Asset | None:
        raw = self._get(K_ASSET % asset_id)
        if raw is None:
            return None
        return types.Asset.from_cbor(cbor.decode_map(raw))

    def _put_asset(self, asset: types.Asset) -> None:
        self._set(K_ASSET % asset.id, cbor.encode(asset.to_cbor()))

    def assets(self) -> list[str]:
        return sorted(k[len("asset/"):] for k in self._keys_with_prefix("asset/") if k.startswith("asset/"))

    def _require_asset(self, asset_id: str) -> None:
        if self.asset(asset_id) is None:
            raise _err(UNKNOWN_ASSET, f"asset {asset_id}")

    # --- escrow / allowances / routes ---

    def escrow(self, escrow_id: str) -> types.Escrow | None:
        raw = self._get(K_ESCROW % escrow_id)
        if raw is None:
            return None
        return types.Escrow.from_cbor(cbor.decode_map(raw))

    def _put_escrow(self, escrow: types.Escrow) -> None:
        self._set(K_ESCROW % escrow.id, cbor.encode(escrow.to_cbor()))

    def intent(self, intent_id: str) -> types.Intent | None:
        raw = self._get(K_INTENT % intent_id)
        return types.Intent.from_cbor(cbor.decode(raw)) if raw is not None else None

    def _put_intent(self, intent: types.Intent) -> None:
        self._set(K_INTENT % intent.id, cbor.encode(intent.to_cbor()))

    def subscription(self, sub_id: str) -> types.Subscription | None:
        raw = self._get(K_SUB % sub_id)
        return types.Subscription.from_cbor(cbor.decode_map(raw)) if raw is not None else None

    def _put_subscription(self, sub: types.Subscription) -> None:
        self._set(K_SUB % sub.id, cbor.encode(sub.to_cbor()))

    def transfer(self, tx_hash: str) -> types.Transfer | None:
        raw = self._get(K_TRANSFER % tx_hash)
        return types.Transfer.from_cbor(cbor.decode_map(raw)) if raw is not None else None

    def _put_transfer(self, tx_hash: str, transfer: types.Transfer) -> None:
        self._set(K_TRANSFER % tx_hash, cbor.encode(transfer.to_cbor()))

    def refunded(self, tx_hash: str) -> int:
        return self._get_uint(K_REFUNDED % tx_hash)

    def allowance(self, owner: str, spender: str, asset: str) -> int:
        return self._get_uint(K_ALLOWANCE % (owner, spender, asset))

    def allowance_expiry(self, owner: str, spender: str, asset: str) -> int:
        return self._get_uint(K_ALLOW_EXP % (owner, spender, asset))

    def route(self, asset: str) -> int:
        return self._get_uint(K_ROUTE % asset)

    def set_route(self, asset: str, rate: int) -> None:
        if rate == 0:
            self._del(K_ROUTE % asset)
            return
        self._set_uint(K_ROUTE % asset, rate)

    # --- bonded stake ---

    def stake(self, addr: str) -> int:
        return self._get_uint(K_STAKE % addr)

    def delegation(self, addr: str) -> str:
        raw = self._get(K_DELEGATE % addr)
        return raw.decode() if raw else ""

    def unbonding(self, addr: str) -> list[UnbondingEntry]:
        prefix = "unbonding/" + addr + "/"
        return [
            self._unbonding_at(key)
            for key in self._keys_with_prefix(prefix)
            if key.startswith(prefix)
        ]

    def _unbonding_at(self, key: str) -> UnbondingEntry:
        raw = self._get(key)
        if raw is None:
            raise InvariantError(f"unbonding {key}: missing")
        data = cbor.decode_map(raw)
        amount = data.get("amount")
        release = data.get("release")
        if isinstance(amount, bool) or not isinstance(amount, int):
            raise InvariantError(f"unbonding {key}: amount")
        if isinstance(release, bool) or not isinstance(release, int):
            raise InvariantError(f"unbonding {key}: release")
        return UnbondingEntry(amount=amount, release=release)

    def bonded_stake(self) -> dict[str, int]:
        out: dict[str, int] = {}
        for key in self._keys_with_prefix("stake/"):
            if key.startswith("stake/"):
                amount = self._get_uint(key)
                if amount > 0:
                    out[key[len("stake/"):]] = amount
        return out

    def delegations(self) -> dict[str, str]:
        out: dict[str, str] = {}
        for key in self._keys_with_prefix("delegation/"):
            if key.startswith("delegation/"):
                raw = self._get(key)
                if raw:
                    out[key[len("delegation/"):]] = raw.decode()
        return out

    # --- accounts ---

    def account(self, addr: str) -> tuple[AccountInfo, bool]:
        info = AccountInfo(address=addr, nonce=0, auth="", balances={})
        auth = self._get(K_AUTH % addr)
        if auth is not None:
            info.auth = auth.decode()
        info.nonce = self._get_uint(K_NONCE % addr)
        # Assets are few; look each up instead of scanning the state.
        for asset in self._held:
            raw = self._get(K_BALANCE % (addr, asset))
            if raw is not None:
                info.balances[asset] = _decode_uint(raw)
        exists = auth is not None or info.nonce > 0 or bool(info.balances)
        return info, exists

    def _ensure_account(self, addr: str) -> None:
        if self._get(K_AUTH % addr) is None:
            self._set(K_AUTH % addr, types.SUITE_ED25519.encode())

    # --- conservation ---

    def check_conservation(self, asset: str) -> None:
        total = self._held.get(asset, 0)
        held = self._get_uint(K_ESCROW_AMT % asset)
        burned = self.burned(asset)
        supply = self.supply(asset)
        if total + held + burned != supply:
            raise ConservationError(
                f"asset {asset}: balances({total})+escrow({held})+burned({burned})"
                f"={total + held + burned} != supply({supply})"
            )

    def check_all(self) -> None:
        """Conservation for every asset, after recounting the held totals that
        make per-transaction checks O(1), so drift cannot outlive a block."""
        recount = self._recount_held()
        for asset in set(recount) | set(self._held):
            if recount.get(asset, 0) != self._held.get(asset, 0):
                raise InvariantError(
                    f"held total for {asset} is {self._held.get(asset, 0)}, "
                    f"recount {recount.get(asset, 0)}"
                )
        for asset_id in self.assets():
            self.check_conservation(asset_id)
        self.check_stake()

    # --- transactions ---

    def apply_tx(self, tx: Tx, now: int, height: int) -> Receipt:
        """Apply a transaction. One that fails admission changes nothing; one
        that is admitted pays its fee and uses its nonce even when execution
        fails, and only the execution is rolled back."""
        receipt = Receipt(hash=tx.hash(), height=height, success=False, fee_asset=tx.fee_asset)
        self.begin()
        try:
            fee = self._admit(tx, now)
        except _TX_ERRORS as exc:
            self.rollback()
            return _failed(receipt, exc)
        self.begin()
        try:
            self._run(tx, now, receipt)
        except _TX_ERRORS as exc:
            self.rollback()
            if isinstance(exc, (ConservationError, InvariantError)):
                # A broken invariant is the ledger's fault: undo everything
                # and charge nothing.
                self.rollback()
                return _failed(receipt, exc)
            try:
                # The fee alone must still conserve supply.
                self._check_fee_conservation(tx)
            except _TX_ERRORS as conservation:
                self.rollback()
                return _failed(receipt, conservation)
            self.commit()
            _failed(receipt, exc)
            receipt.fee = fee
            return receipt
        self.commit()
        self.commit()
        receipt.success = True
        receipt.fee = fee
        return receipt

    def try_tx(self, tx: Tx, now: int, height: int) -> bool:
        """Apply inside the caller's open section and keep it only on success.
        Block planning builds each candidate on the ones already chosen."""
        self.begin()
        if not self.apply_tx(tx, now, height).success:
            self.rollback()
            return False
        self.commit()
        return True

    def simulate_tx(self, tx: Tx, now: int, height: int) -> Receipt:
        """Apply exactly as apply_tx would, fee on failure included, then undo."""
        self.begin()
        try:
            return self.apply_tx(tx, now, height)
        finally:
            self.rollback()

    def precheck_shielded(self, tx: Tx, now: int) -> None:
        """The part of check_tx that costs almost nothing: expiry, nonce, funds,
        unspent notes, and new outputs.

        It verifies no signature or proof, so passing it admits nothing new. It
        decides whether a shielded transaction is worth proof checking, and whether
        one that was admitted before is still worth keeping.
        """
        if tx.expires_at and now > tx.expires_at:
            raise _err(EXPIRED, f"expired at {tx.expires_at}")
        current = self.nonce(tx.signer)
        # Only the next nonce: one further ahead may never be included, and would
        # hold one of the few places for pending shielded transactions for free.
        if tx.nonce != current:
            raise _err(
                BAD_NONCE,
                f"a shielded transaction needs the next nonce {current}, got {tx.nonce}; "
                "wait for earlier transactions first",
            )
        fee = (
            self.params.base_fee * types.base_fee_units(tx.tx_type, tx.payload)
            + tx.priority_fee
        )
        if tx.max_fee < fee:
            raise _err(FEE_TOO_LOW, f"fee {fee} above max_fee {tx.max_fee}")
        if self.balance(tx.signer, tx.fee_asset) < fee:
            raise _err(INSUFFICIENT_FUNDS, f"insufficient {tx.fee_asset} balance")
        pool = self.shielded_pool()
        if "outputs" in tx.payload:
            for index, item in enumerate(_payload_maps(tx.payload, "outputs")):
                if pool.note(_payload_bytes(item, "cm")) is not None:
                    raise _err(INVALID_PAYLOAD, f"output {index}: note already exists")
        if tx.tx_type == types.TX_SHIELD:
            asset = _payload_str(tx.payload, "asset")
            if self.balance(tx.signer, asset) < _payload_uint(tx.payload, "amount"):
                raise _err(INSUFFICIENT_FUNDS, f"insufficient {asset} balance")
            return
        for index, item in enumerate(_payload_maps(tx.payload, "inputs")):
            cm, nf = _payload_bytes(item, "cm"), _payload_bytes(item, "nf")
            if pool.note(cm) is None:
                raise _err(INVALID_PAYLOAD, f"input {index}: unknown note commitment")
            if pool.spent_note(cm) or pool.spent(nf):
                raise _err(INVALID_PAYLOAD, f"input {index}: note already spent")

    def check_tx(self, tx: Tx, now: int) -> None:
        self.begin()
        try:
            current = self._get_uint(K_NONCE % tx.signer)
            if tx.nonce < current or tx.nonce > current + CHECK_TX_WINDOW:
                raise _err(
                    BAD_NONCE,
                    f"expected between {current} and {current + CHECK_TX_WINDOW}, got {tx.nonce}",
                )
            self._set_uint(K_NONCE % tx.signer, tx.nonce)
            self._apply(tx, now, Receipt(hash="", height=0, success=False))
        finally:
            self.rollback()

    def _apply(self, tx: Tx, now: int, receipt: Receipt) -> int:
        fee = self._admit(tx, now)
        self._run(tx, now, receipt)
        return fee

    def _admit(self, tx: Tx, now: int) -> int:
        """Checks a transaction must pass before it may pay; charges the fee
        and advances the nonce."""
        try:
            tx.validate()
        except types.ValidationError as exc:
            raise _err(INVALID_SCHEMA, str(exc)) from exc
        if tx.network != self.network or tx.chain != self.chain:
            raise _err(WRONG_NETWORK, f"expected {self.network}/{self.chain}")
        if tx.expires_at and now > tx.expires_at:
            raise _err(EXPIRED, f"expired at {tx.expires_at}")
        if self.params.max_tx_validity and tx.expires_at > now + self.params.max_tx_validity:
            raise _err(INVALID_SCHEMA, "expiry too far in the future")
        self._check_suites(tx)
        try:
            tx.verify()
        except (types.SignatureError, types.ValidationError) as exc:
            raise _err(BAD_SIGNATURE, str(exc)) from exc
        expected = self._get_uint(K_NONCE % tx.signer)
        if tx.nonce != expected:
            raise _err(BAD_NONCE, f"expected {expected}, got {tx.nonce}")
        fee = self._charge_fee(tx)
        self._ensure_account(tx.signer)
        # An account's suite is unknown until it signs: receiving funds reveals
        # only the address.
        suite = tx.signatures[0].suite
        if suite != types.SUITE_ED25519:
            self._set(K_AUTH % tx.signer, suite.encode())
        self._set_uint(K_NONCE % tx.signer, tx.nonce + 1)
        return fee

    def _run(self, tx: Tx, now: int, receipt: Receipt) -> None:
        self._execute(tx, now, receipt)
        self._check_fee_conservation(tx)

    def _check_fee_conservation(self, tx: Tx) -> None:
        self.check_conservation(tx.fee_asset)
        self.check_conservation(types.native_asset(self.network))

    def _charge_fee(self, tx: Tx) -> int:
        if tx.priority_fee > self.params.max_priority_fee:
            raise _err(LIMIT_EXCEEDED, "priority fee above cap")
        # min_fee is never above base_fee, so the base fee already covers it.
        units = types.base_fee_units(tx.tx_type, tx.payload)
        fee = self.params.base_fee * units + tx.priority_fee
        if tx.max_fee < fee:
            raise _err(FEE_TOO_LOW, f"fee {fee} above max_fee {tx.max_fee}")
        max_arce_fee = 0
        if "max_arce_fee" in tx.payload:
            value = tx.payload["max_arce_fee"]
            if isinstance(value, bool) or not isinstance(value, int) or value <= 0:
                raise _err(INVALID_PAYLOAD, "max_arce_fee must be a positive integer")
            max_arce_fee = value
        native = types.native_asset(self.network)
        if tx.fee_asset == native:
            if max_arce_fee and fee > max_arce_fee:
                raise _err(LIMIT_EXCEEDED, f"fee {fee} above max_arce_fee {max_arce_fee}")
            self._sub_balance(tx.signer, native, fee)
            self._split_fee(native, fee)
            return fee
        if self.asset(tx.fee_asset) is None:
            raise _err(UNKNOWN_ASSET, f"fee asset {tx.fee_asset!r}")
        rate = self.route(tx.fee_asset)
        if rate == 0:
            raise _err(NO_FEE_ROUTE, f"no fee route for {tx.fee_asset!r}")
        arce_fee = fee * rate // 100_000_000
        if max_arce_fee and arce_fee > max_arce_fee:
            raise _err(
                LIMIT_EXCEEDED,
                f"converted fee {arce_fee} above max_arce_fee {max_arce_fee}",
            )
        self._sub_balance(tx.signer, tx.fee_asset, fee)
        self._add_pool(POOL_TREASURY, tx.fee_asset, fee)
        try:
            self._sub_pool(POOL_FEE_SWAP, native, arce_fee)
        except LedgerError as exc:
            raise _err(NO_FEE_ROUTE, "fee-swap reserve underfunded") from exc
        self._split_fee(native, arce_fee)
        return fee

    def _split_fee(self, native: str, fee: int) -> None:
        burn = fee * self.params.fee_burn_bps // 10_000
        validators = fee * self.params.fee_validator_bps // 10_000
        treasury = fee - burn - validators
        self._add_burned(native, burn)
        self._add_pool(POOL_VALIDATORS, native, validators)
        self._add_pool(POOL_TREASURY, native, treasury)

    # --- execution ---

    def _execute(self, tx: Tx, now: int, receipt: Receipt) -> None:
        handler = {
            types.TX_TRANSFER: lambda t, r: self._exec_transfer(t, now, r),
            types.TX_CREATE_INTENT: lambda t, r: self._exec_create_intent(t, now, r),
            types.TX_CREATE_SUB: lambda t, r: self._exec_create_subscription(t, now, r),
            types.TX_CHARGE_SUB: lambda t, r: self._exec_charge_subscription(t, now, r),
            types.TX_CANCEL_SUB: lambda t, r: self._exec_cancel_subscription(t, now, r),
            types.TX_BATCH: self._exec_batch,
            types.TX_REGISTER_ASSET: lambda t, r: self._exec_register_asset(t, now, r),
            types.TX_CREATE_ESCROW: lambda t, r: self._exec_create_escrow(t, now, r),
            types.TX_RELEASE_ESCROW: lambda t, r: self._exec_close_escrow(t, True, now, r),
            types.TX_REFUND_ESCROW: lambda t, r: self._exec_close_escrow(t, False, now, r),
            types.TX_APPROVE: self._exec_approve,
            types.TX_TRANSFER_FROM: lambda t, r: self._exec_transfer_from(t, now, r),
            types.TX_REVOKE_ALLOWANCE: self._exec_revoke,
            types.TX_MINT: self._exec_mint,
            types.TX_BURN: self._exec_burn,
            types.TX_BOND: lambda t, r: self._exec_bond(t, r),
            types.TX_UNBOND: lambda t, r: self._exec_unbond(t, now, r),
            types.TX_DELEGATE: lambda t, r: self._exec_delegate(t, r),
            types.TX_WITHDRAW_UNBONDED: lambda t, r: self._exec_withdraw_unbonded(t, now, r),
            types.TX_SUBMIT_PROPOSAL: lambda t, r: self._exec_submit_proposal(t, now, r),
            types.TX_VOTE_PROPOSAL: lambda t, r: self._exec_vote_proposal(t, now, r),
            types.TX_QUEUE_PROPOSAL: lambda t, r: self._exec_queue_proposal(t, now, r),
            types.TX_EXECUTE_PROPOSAL: lambda t, r: self._exec_execute_proposal(t, now, r),
            types.TX_CANCEL_PROPOSAL: lambda t, r: self._exec_cancel_proposal(t, now, r),
            types.TX_SHIELD: lambda t, r: self._exec_shield(t, r),
            types.TX_SHIELDED_TRANSFER: lambda t, r: self._exec_shielded_transfer(t, r),
            types.TX_UNSHIELD: lambda t, r: self._exec_unshield(t, r),
            types.TX_ROTATE_CONSENSUS_KEY: lambda t, r: self._exec_rotate_consensus_key(t, r),
        }.get(tx.tx_type)
        if handler is None:
            raise _err(INVALID_PAYLOAD, f"unsupported tx type {tx.tx_type!r}")
        handler(tx, receipt)

    def _event(self, receipt: Receipt, event_type: str, /, **attrs: Any) -> None:
        receipt.events.append({"type": event_type, "attrs": {k: str(v) for k, v in attrs.items()}})

    def _require_address(self, addr: str) -> None:
        try:
            validate_address(addr, self.network)
        except Exception as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc

    def _move(self, sender: str, to: str, asset: str, amount: int, receipt: Receipt) -> None:
        self._sub_balance(sender, asset, amount)
        self._ensure_account(to)
        self._add_balance(to, asset, amount)
        self._event(receipt, "transfer", **{"from": sender, "to": to, "asset": asset, "amount": amount})

    def _check_memo(self, payload: dict) -> None:
        """Validate the optional memo of a transfer or batch item."""
        if "memo" in payload:
            text = payload["memo"]
            if not isinstance(text, str) or len(text.encode()) > self.params.max_memo_bytes:
                raise _err(INVALID_PAYLOAD, "memo too long")
            if "memo_enc" in payload:
                raise _err(INVALID_PAYLOAD, "use memo or memo_enc, not both")
        if "memo_enc" in payload:
            sealed = payload["memo_enc"]
            if not isinstance(sealed, (bytes, bytearray)):
                raise _err(INVALID_PAYLOAD, "memo_enc must be bytes")
            try:
                memo_codec.validate(bytes(sealed))
            except memo_codec.MemoError as exc:
                raise _err(INVALID_PAYLOAD, f"memo_enc: {exc}") from exc

    def _exec_transfer(self, tx: Tx, now: int, receipt: Receipt) -> None:
        asset = _payload_str(tx.payload, "asset")
        to = _payload_str(tx.payload, "to")
        amount = _payload_uint(tx.payload, "amount")
        refund_of = ""
        if "refund_of" in tx.payload:
            refund_of = _payload_str(tx.payload, "refund_of")
            if not types.valid_transfer_ref(refund_of):
                raise _err(INVALID_PAYLOAD,
                           "refund_of must be a transaction hash, or hash:index for a batch item")
        intent = None
        if "intent" in tx.payload:
            if refund_of:
                raise _err(INVALID_PAYLOAD, "use intent or refund_of, not both")
            intent_id = _payload_str(tx.payload, "intent")
            if not intent_id:
                raise _err(INVALID_PAYLOAD, "intent must be text")
            intent = self._check_intent(intent_id, to, asset, amount, now)
        self._check_memo(tx.payload)
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        self._require_asset(asset)
        self._require_address(to)
        remaining = 0
        if refund_of:
            remaining = self._check_refund(tx, refund_of, to, asset, amount)
        self._move(tx.signer, to, asset, amount, receipt)
        self._put_transfer(receipt.hash, types.Transfer(
            sender=tx.signer, to=to, asset=asset, amount=amount, refund_of=refund_of,
        ))
        if refund_of:
            self._set_uint(K_REFUNDED % refund_of, self.refunded(refund_of) + amount)
            self._event(receipt, "refund", refund_of=refund_of, **{
                "from": tx.signer, "to": to, "asset": asset, "amount": amount, "remaining": remaining,
            })
        if intent is not None:
            intent.status = types.INTENT_PAID
            intent.payer, intent.tx_hash, intent.paid_at = tx.signer, receipt.hash, now
            self._put_intent(intent)
            self._event(receipt, "intent_paid", id=intent.id, reference=intent.reference, payer=tx.signer)

    def _exec_create_intent(self, tx: Tx, now: int, receipt: Receipt) -> None:
        reference = _payload_str(tx.payload, "reference")
        if not types.valid_intent_reference(reference):
            raise _err(INVALID_PAYLOAD, "reference must be 1-64 letters, digits, _ or -")
        asset = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        self._require_asset(asset)
        expires_at = 0
        if "expires_at" in tx.payload:
            expires_at = _payload_uint(tx.payload, "expires_at")
            if expires_at <= now:
                raise _err(INVALID_PAYLOAD, "expires_at must be in the future")
        memo = tx.payload.get("memo", "")
        if (not isinstance(memo, str) or len(memo.encode()) > self.params.max_memo_bytes
                or any(c in memo for c in "\x00\r\n")):
            raise _err(INVALID_PAYLOAD, "intent memo must fit a payment URI (max 256 bytes; no NUL, CR, or LF)")
        intent_id = types.intent_id(self.network, tx.signer, reference)
        if self.intent(intent_id) is not None:
            raise _err(INTENT_EXISTS, f"intent {intent_id} already exists")
        self._put_intent(types.Intent(
            id=intent_id, payee=tx.signer, reference=reference, asset=asset, amount=amount,
            expires_at=expires_at, memo=memo, status=types.INTENT_OPEN, created_at=now,
        ))
        self._event(receipt, "intent_created", id=intent_id, reference=reference,
                    payee=tx.signer, asset=asset, amount=amount)

    def _check_intent(self, intent_id: str, payee: str, asset: str, amount: int, now: int) -> types.Intent:
        intent = self.intent(intent_id)
        if intent is None:
            raise _err(INTENT_NOT_FOUND, f"intent {intent_id}")
        if intent.status == types.INTENT_PAID:
            raise _err(INTENT_PAID, f"intent {intent_id} already paid")
        if intent.expires_at and now > intent.expires_at:
            raise _err(INTENT_EXPIRED, f"intent {intent_id} expired at {intent.expires_at}")
        if (intent.payee, intent.asset, intent.amount) != (payee, asset, amount):
            raise _err(INTENT_MISMATCH, f"payment does not match intent {intent_id}")
        return intent

    def _exec_create_subscription(self, tx: Tx, now: int, receipt: Receipt) -> None:
        payee = _payload_str(tx.payload, "payee")
        asset = _payload_str(tx.payload, "asset")
        per_period = _payload_uint(tx.payload, "amount_per_period")
        period = _payload_uint(tx.payload, "period")
        total_cap = _payload_uint(tx.payload, "total_cap")
        if per_period == 0 or period == 0 or total_cap == 0:
            raise _err(INVALID_PAYLOAD, "amount_per_period, period, and total_cap must be positive")
        if payee == tx.signer:
            raise _err(INVALID_PAYLOAD, "payee must differ from payer")
        self._require_asset(asset)
        self._require_address(payee)
        expires_at = 0
        if "expires_at" in tx.payload:
            expires_at = _payload_uint(tx.payload, "expires_at")
            if expires_at <= now:
                raise _err(INVALID_PAYLOAD, "expires_at must be in the future")
        sub_id = types.subscription_id(self.network, tx.signer, payee, asset, tx.nonce)
        if self.subscription(sub_id) is not None:
            raise _err(SUB_EXISTS, f"subscription {sub_id} already exists")
        self._put_subscription(types.Subscription(
            id=sub_id, payer=tx.signer, payee=payee, asset=asset,
            amount_per_period=per_period, period=period, total_cap=total_cap,
            charged_period=0, charged_total=0, period_start=now, expires_at=expires_at,
            status=types.SUB_ACTIVE, created_at=now,
        ))
        self._event(receipt, "subscription_created", id=sub_id, payer=tx.signer,
                    payee=payee, asset=asset, amount_per_period=per_period,
                    period=period, total_cap=total_cap, expires_at=expires_at)

    def _exec_charge_subscription(self, tx: Tx, now: int, receipt: Receipt) -> None:
        sub_id = _payload_str(tx.payload, "id")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        sub = self.subscription(sub_id)
        if sub is None:
            raise _err(SUB_NOT_FOUND, f"subscription {sub_id}")
        if sub.status != types.SUB_ACTIVE:
            raise _err(SUB_CLOSED, f"subscription {sub_id} is {sub.status}")
        if tx.signer != sub.payee:
            raise _err(UNAUTHORIZED, "only the subscription payee may charge")
        if sub.expires_at and now > sub.expires_at:
            raise _err(SUB_EXPIRED, f"subscription {sub_id} expired at {sub.expires_at}")
        # Advances reset the per-period counter; unused periods do not accumulate.
        if now >= sub.period_start and now - sub.period_start >= sub.period:
            sub.period_start += ((now - sub.period_start) // sub.period) * sub.period
            sub.charged_period = 0
        if sub.charged_period > sub.amount_per_period or sub.charged_total > sub.total_cap:
            raise _err(SUB_LIMIT, f"subscription {sub_id} totals are inconsistent")
        if (amount > sub.amount_per_period - sub.charged_period
                or amount > sub.total_cap - sub.charged_total):
            raise _err(SUB_LIMIT, f"charge exceeds subscription {sub_id} limits")
        self._move(sub.payer, sub.payee, sub.asset, amount, receipt)
        sub.charged_period += amount
        sub.charged_total += amount
        self._put_subscription(sub)
        self._event(receipt, "subscription_charged", id=sub_id, payer=sub.payer,
                    payee=sub.payee, asset=sub.asset, amount=amount,
                    charged_period=sub.charged_period, charged_total=sub.charged_total,
                    remaining_total=sub.total_cap - sub.charged_total,
                    period_start=sub.period_start)

    def _exec_cancel_subscription(self, tx: Tx, now: int, receipt: Receipt) -> None:
        sub_id = _payload_str(tx.payload, "id")
        sub = self.subscription(sub_id)
        if sub is None:
            raise _err(SUB_NOT_FOUND, f"subscription {sub_id}")
        if sub.status != types.SUB_ACTIVE:
            raise _err(SUB_CLOSED, f"subscription {sub_id} is {sub.status}")
        if tx.signer != sub.payer:
            raise _err(UNAUTHORIZED, "only the subscription payer may cancel")
        sub.status = types.SUB_CANCELLED
        sub.cancelled_at = now
        self._put_subscription(sub)
        self._event(receipt, "subscription_cancelled", id=sub_id, payer=sub.payer, payee=sub.payee)

    def _check_refund(self, tx: Tx, refund_of: str, to: str, asset: str, amount: int) -> int:
        original = self.transfer(refund_of)
        if original is None:
            raise _err(REFUND_NOT_FOUND, f"original transfer {refund_of}")
        if original.refund_of:
            raise _err(REFUND_MISMATCH, "cannot refund a refund")
        if tx.signer != original.to:
            raise _err(UNAUTHORIZED, "only the original payee may refund")
        if (to, asset) != (original.sender, original.asset):
            raise _err(REFUND_MISMATCH, f"refund must return {original.asset} to {original.sender}")
        refunded = self.refunded(refund_of)
        if refunded > original.amount:
            raise _err(REFUND_EXCEEDED, f"refund total exceeds original {original.amount}")
        remaining = original.amount - refunded
        if amount > remaining:
            raise _err(REFUND_EXCEEDED, f"refund {amount} exceeds remaining {remaining}")
        return remaining - amount

    def _exec_batch(self, tx: Tx, receipt: Receipt) -> None:
        items = tx.payload.get("items")
        if not isinstance(items, list) or not items:
            raise _err(INVALID_PAYLOAD, "items must be a non-empty array")
        if len(items) > self.params.max_batch_items:
            raise _err(LIMIT_EXCEEDED, f"batch above {self.params.max_batch_items} items")
        mode = tx.payload.get("mode", "atomic")
        if mode not in ("atomic", "best_effort"):
            raise _err(INVALID_PAYLOAD, "mode must be atomic or best_effort")
        for index, item in enumerate(items):
            if not isinstance(item, dict):
                if mode == "atomic":
                    raise _err(INVALID_PAYLOAD, f"item {index}")
                self._batch_result(receipt, index, INVALID_PAYLOAD)
                continue
            try:
                self._exec_batch_item(tx.signer, f"{receipt.hash}:{index}", item, receipt)
            except (LedgerError, types.ValidationError, ValueError) as exc:
                if mode == "atomic":
                    raise
                self._batch_result(receipt, index, _code_of(exc))
                continue
            self._event(receipt, "batch_item", index=index, success="true",
                        transfer=f"{receipt.hash}:{index}")

    def _exec_batch_item(self, signer: str, ref: str, item: dict, receipt: Receipt) -> None:
        asset = _payload_str(item, "asset")
        to = _payload_str(item, "to")
        amount = _payload_uint(item, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        self._require_asset(asset)
        self._require_address(to)
        self._check_memo(item)
        # Validate before moving so a failed item leaves no partial state. A paid
        # item is indexed, so its payee can refund it like any other transfer.
        self._move(signer, to, asset, amount, receipt)
        self._put_transfer(ref, types.Transfer(sender=signer, to=to, asset=asset, amount=amount))

    def _batch_result(self, receipt: Receipt, index: int, code: str) -> None:
        self._event(receipt, "batch_item", index=index, success="false", code=code)

    def _exec_register_asset(self, tx: Tx, now: int, receipt: Receipt) -> None:
        raw = tx.payload.get("asset")
        if not isinstance(raw, dict):
            raise _err(INVALID_PAYLOAD, "asset must be a map")
        try:
            asset = types.Asset.from_cbor(raw)
        except types.ValidationError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        if asset.asset_class == "native":
            raise _err(UNAUTHORIZED, "native asset is genesis-defined")
        asset.issuer = tx.signer
        asset.registered = now
        try:
            asset.validate(self.network)
        except types.ValidationError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        if self.asset(asset.id) is not None:
            raise _err(ASSET_EXISTS, f"asset {asset.id!r}")
        self._put_asset(asset)
        self._set_uint(K_SUPPLY % asset.id, 0)
        self._event(receipt, "asset_registered", asset=asset.id)

    def _exec_create_escrow(self, tx: Tx, now: int, receipt: Receipt) -> None:
        asset = _payload_str(tx.payload, "asset")
        beneficiary = _payload_str(tx.payload, "beneficiary")
        arbiter = _payload_str(tx.payload, "arbiter")
        amount = _payload_uint(tx.payload, "amount")
        timeout = _payload_uint(tx.payload, "timeout")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        if timeout <= now:
            raise _err(INVALID_PAYLOAD, "timeout must be in the future")
        self._require_asset(asset)
        self._require_address(beneficiary)
        # An empty arbiter means nobody can arbitrate; the field is still
        # required so the payload shape stays fixed.
        if arbiter:
            self._require_address(arbiter)
        escrow_id = _escrow_id(tx.signer, asset, amount, timeout, tx.nonce, beneficiary)
        self._sub_balance(tx.signer, asset, amount)
        key = K_ESCROW_AMT % asset
        self._set_uint(key, self._get_uint(key) + amount)
        self._put_escrow(types.Escrow(
            id=escrow_id, payer=tx.signer, beneficiary=beneficiary, arbiter=arbiter,
            asset=asset, amount=amount, timeout=timeout, status=types.ESCROW_OPEN,
            created_at=now,
        ))
        self._event(receipt, "escrow_created", id=escrow_id, asset=asset, amount=amount)

    def _exec_close_escrow(self, tx: Tx, release: bool, now: int, receipt: Receipt) -> None:
        escrow_id = _payload_str(tx.payload, "id")
        escrow = self.escrow(escrow_id)
        if escrow is None:
            raise _err(ESCROW_NOT_FOUND, f"escrow {escrow_id!r}")
        if escrow.status != types.ESCROW_OPEN:
            raise _err(ESCROW_CLOSED, f"escrow {escrow_id!r} is {escrow.status}")
        # The payer may release at any time, but may only reclaim after the
        # timeout. The beneficiary may claim after it. The arbiter may always act.
        if not (
            tx.signer == escrow.arbiter
            or (release and tx.signer == escrow.payer)
            or (tx.signer == escrow.beneficiary and now >= escrow.timeout)
            or (not release and tx.signer == escrow.payer and now >= escrow.timeout)
        ):
            raise _err(UNAUTHORIZED, "not allowed to close this escrow yet")
        key = K_ESCROW_AMT % escrow.asset
        self._set_uint(key, self._get_uint(key) - escrow.amount)
        if release:
            escrow.status = types.ESCROW_RELEASED
            self._ensure_account(escrow.beneficiary)
            self._add_balance(escrow.beneficiary, escrow.asset, escrow.amount)
        else:
            escrow.status = types.ESCROW_REFUNDED
            self._add_balance(escrow.payer, escrow.asset, escrow.amount)
        self._put_escrow(escrow)
        self._event(receipt, "escrow_" + escrow.status, id=escrow_id)

    def _exec_approve(self, tx: Tx, receipt: Receipt) -> None:
        spender = _payload_str(tx.payload, "spender")
        asset = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        expires = tx.payload.get("expires_at", 0)
        if isinstance(expires, bool) or not isinstance(expires, int) or expires < 0:
            raise _err(INVALID_PAYLOAD, "expires_at must be unsigned")
        self._require_asset(asset)
        self._require_address(spender)
        if amount > 0 and self.balance(tx.signer, asset) == 0:
            raise _err(INSUFFICIENT_FUNDS, f"owner holds no {asset}")
        self._set_uint(K_ALLOWANCE % (tx.signer, spender, asset), amount)
        self._set_uint(K_ALLOW_EXP % (tx.signer, spender, asset), expires)
        self._event(receipt, "allowance_set", owner=tx.signer, spender=spender,
                    asset=asset, amount=amount)

    def _exec_revoke(self, tx: Tx, receipt: Receipt) -> None:
        spender = _payload_str(tx.payload, "spender")
        asset = _payload_str(tx.payload, "asset")
        self._set_uint(K_ALLOWANCE % (tx.signer, spender, asset), 0)
        self._set_uint(K_ALLOW_EXP % (tx.signer, spender, asset), 0)
        self._event(receipt, "allowance_revoked", owner=tx.signer, spender=spender, asset=asset)

    def _exec_transfer_from(self, tx: Tx, now: int, receipt: Receipt) -> None:
        owner = _payload_str(tx.payload, "from")
        to = _payload_str(tx.payload, "to")
        asset = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        self._require_asset(asset)
        self._require_address(to)
        remaining = self.allowance(owner, tx.signer, asset)
        if remaining < amount:
            raise _err(ALLOWANCE_EXCEEDED, f"allowance {remaining} below {amount}")
        expires = self.allowance_expiry(owner, tx.signer, asset)
        if expires != 0 and now > expires:
            raise _err(ALLOWANCE_EXCEEDED, "allowance expired")
        self._move(owner, to, asset, amount, receipt)
        self._put_transfer(receipt.hash, types.Transfer(sender=owner, to=to, asset=asset, amount=amount))
        self._set_uint(K_ALLOWANCE % (owner, tx.signer, asset), remaining - amount)

    def _exec_mint(self, tx: Tx, receipt: Receipt) -> None:
        asset_id = _payload_str(tx.payload, "asset")
        to = _payload_str(tx.payload, "to")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        asset = self.asset(asset_id)
        if asset is None:
            raise _err(UNKNOWN_ASSET, f"asset {asset_id!r}")
        if tx.signer != asset.issuer:
            raise _err(UNAUTHORIZED, "only the issuer may mint")
        if asset.policy == "fixed":
            raise _err(SUPPLY_LIMIT, f"asset {asset_id!r} is fixed-supply")
        supply = self.supply(asset_id)
        cap = asset.max_supply if asset.max_supply > 0 else 2**64 - 1
        if supply > cap or amount > cap - supply:
            raise _err(SUPPLY_LIMIT, "mint exceeds cap")
        self._require_address(to)
        self._set_uint(K_SUPPLY % asset_id, supply + amount)
        self._ensure_account(to)
        self._add_balance(to, asset_id, amount)
        self._event(receipt, "mint", asset=asset_id, to=to, amount=amount)

    def _exec_burn(self, tx: Tx, receipt: Receipt) -> None:
        asset_id = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        asset = self.asset(asset_id)
        if asset is None:
            raise _err(UNKNOWN_ASSET, f"asset {asset_id!r}")
        if asset.policy != "burnable":
            raise _err(UNAUTHORIZED, f"asset {asset_id!r} does not allow burning")
        self._sub_balance(tx.signer, asset_id, amount)
        self._add_burned(asset_id, amount)
        self._event(receipt, "burn", asset=asset_id, amount=amount)

    # --- bonded stake ---

    def _exec_bond(self, tx: Tx, receipt: Receipt) -> None:
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        native = types.native_asset(self.network)
        self._sub_balance(tx.signer, native, amount)
        self._add_pool(POOL_STAKED, native, amount)
        self._set_uint(K_STAKE % tx.signer, self.stake(tx.signer) + amount)
        self._event(receipt, "bond", asset=native, amount=amount)

    def _exec_unbond(self, tx: Tx, now: int, receipt: Receipt) -> None:
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        held = self.stake(tx.signer)
        if amount > held:
            raise _err(INSUFFICIENT_STAKE, f"unbond {amount} above stake {held}")
        native = types.native_asset(self.network)
        self._set_uint(K_STAKE % tx.signer, held - amount)
        self._sub_pool(POOL_STAKED, native, amount)
        self._add_pool(POOL_UNBONDING, native, amount)
        seq = self._get_uint(K_UNBOND_SEQ % tx.signer)
        self._set_uint(K_UNBOND_SEQ % tx.signer, seq + 1)
        release = now + self.params.unbonding_seconds
        self._set(K_UNBOND % (tx.signer, seq), cbor.encode({"amount": amount, "release": release}))
        self._event(receipt, "unbond", asset=native, amount=amount, release=release)

    def _exec_delegate(self, tx: Tx, receipt: Receipt) -> None:
        delegate = _payload_str(tx.payload, "delegate")
        if delegate:
            try:
                validate_address(delegate, self.network)
            except Exception as exc:
                raise _err(DELEGATION, f"delegate address: {exc}") from exc
            if delegate == tx.signer:
                raise _err(DELEGATION, "self-delegation")
            at = delegate
            while at:
                if at == tx.signer:
                    raise _err(DELEGATION, "delegation cycle")
                at = self.delegation(at)
        if self.stake(tx.signer) == 0:
            raise _err(INSUFFICIENT_STAKE, "bond before delegating")
        if delegate:
            self._set(K_DELEGATE % tx.signer, delegate.encode())
        else:
            self._del(K_DELEGATE % tx.signer)
        self._event(receipt, "delegate", delegate=delegate)

    # --- consensus keys (mirrors internal/ledger/consensus_keys.go) ---

    def set_genesis_validators(self, keys: list[tuple[bytes, int]]) -> None:
        """Record the genesis validator set from InitChain. Only Ed25519 keys
        can be rotated, so others are skipped."""
        if self.height() != 0:
            raise InvariantError("genesis validators after height 0")
        for pub, power in keys:
            if len(pub) != 32 or power <= 0:
                continue
            self._set_uint(K_CONSENSUS_POWER % pub.hex(), power)
            self._set_uint(K_CONSENSUS_SINCE % pub.hex(), 0)

    def consensus_power(self, pub: bytes) -> tuple[int, bool]:
        raw = self._get(K_CONSENSUS_POWER % pub.hex())
        if raw is None:
            return 0, False
        return int.from_bytes(raw, "big") if len(raw) == 8 else 0, True

    def _exec_rotate_consensus_key(self, tx: Tx, receipt: Receipt) -> None:
        old = _payload_bytes(tx.payload, "old")
        new = _payload_bytes(tx.payload, "new")
        old_sig = _payload_bytes(tx.payload, "old_sig")
        new_sig = _payload_bytes(tx.payload, "new_sig")
        if len(tx.payload) != 4:
            raise _err(INVALID_PAYLOAD, "payload must be {old, new, old_sig, new_sig}")
        if len(old) != 32 or len(new) != 32:
            raise _err(INVALID_PAYLOAD, "consensus keys must be 32-byte Ed25519 public keys")
        power, known = self.consensus_power(old)
        if not known or power == 0:
            raise _err(UNAUTHORIZED, "old key is not an active validator key")
        if self.consensus_power(new)[1]:
            raise _err(INVALID_PAYLOAD, "new key was already used; consensus keys are never reused")
        since = self._get_uint(K_CONSENSUS_SINCE % old.hex())
        if since != 0 and since == self.height():
            raise _err(
                INVALID_PAYLOAD, "this key became active in this block; rotate it in a later block"
            )
        message = rotation_message(self.chain, old, new)
        if not verify_ed25519(old, message, old_sig):
            raise _err(UNAUTHORIZED, "old key signature does not verify")
        if not verify_ed25519(new, message, new_sig):
            raise _err(UNAUTHORIZED, "new key signature does not verify")
        self._set_uint(K_CONSENSUS_POWER % old.hex(), 0)
        self._set_uint(K_CONSENSUS_POWER % new.hex(), power)
        self._set_uint(K_CONSENSUS_SINCE % new.hex(), self.height())
        self._event(receipt, "rotate_consensus_key", old=old.hex(), new=new.hex(), power=str(power))

    def _exec_withdraw_unbonded(self, tx: Tx, now: int, receipt: Receipt) -> None:
        prefix = "unbonding/" + tx.signer + "/"
        total = 0
        for key in self._keys_with_prefix(prefix):
            if not key.startswith(prefix):
                continue
            entry = self._unbonding_at(key)
            if entry.release > now:
                continue
            total += entry.amount
            self._del(key)
        if total == 0:
            return
        native = types.native_asset(self.network)
        self._sub_pool(POOL_UNBONDING, native, total)
        self._add_balance(tx.signer, native, total)
        self._event(receipt, "withdraw_unbonded", asset=native, amount=total)

    def check_stake(self) -> None:
        native = types.native_asset(self.network)
        stake = sum(
            self._get_uint(key) for key in self._keys_with_prefix("stake/") if key.startswith("stake/")
        )
        if self.pool_balance(POOL_STAKED, native) != stake:
            raise InvariantError(
                f"staked pool {self.pool_balance(POOL_STAKED, native)} != stake {stake}"
            )
        unbonding = sum(
            self._unbonding_at(key).amount
            for key in self._keys_with_prefix("unbonding/")
            if key.startswith("unbonding/")
        )
        if self.pool_balance(POOL_UNBONDING, native) != unbonding:
            raise InvariantError(
                f"unbonding pool {self.pool_balance(POOL_UNBONDING, native)}"
                f" != claims {unbonding}"
            )

    # --- governance ---

    def _voting_power(self) -> gov.VotingPower:
        power = gov.new_voting_power()
        for addr, amount in self.bonded_stake().items():
            gov.set_stake(power, addr, amount)
        for addr, delegate in self.delegations().items():
            if addr in power.stake:
                try:
                    gov.set_delegation(power, addr, delegate)
                except gov.GovernanceError:
                    continue
        power.max_voter_bps = self.governance().params.max_voter_bps
        return power

    def _refund_deposit(self, pid: str, proposer: str) -> None:
        key = K_GOV_DEPOSIT % pid
        amount = self._get_uint(key)
        if amount == 0:
            return
        native = types.native_asset(self.network)
        self._sub_pool(POOL_GOVERNANCE, native, amount)
        self._ensure_account(proposer)
        self._add_balance(proposer, native, amount)
        self._del(key)

    def advance_governance(self, now: int) -> None:
        state = self.governance()
        changed = gov.advance(state, now)
        if not changed:
            return
        for pid in changed:
            proposal = state.proposals.get(pid)
            if proposal is None or proposal.status not in (gov.REJECTED, gov.PASSED):
                continue
            self._refund_deposit(pid, proposal.proposer)
        self._put_governance(state)

    def _exec_submit_proposal(self, tx: Tx, now: int, receipt: Receipt) -> None:
        kind = _payload_str(tx.payload, "kind")
        deposit = _payload_uint(tx.payload, "deposit")
        activation = _payload_uint(tx.payload, "activation_height")
        title = ""
        if "title" in tx.payload:
            value = tx.payload["title"]
            if not isinstance(value, str):
                raise _err(INVALID_PAYLOAD, "title must be text")
            title = value
        actions = _payload_actions(tx.payload)
        state = self.governance()
        power = self._voting_power()
        proposal = gov.Proposal(
            kind=kind, proposer=tx.signer, nonce=tx.nonce, actions=actions,
            deposit=deposit, activation_height=activation, title=title,
        )
        try:
            gov.submit(state, proposal, gov.total(power), now)
        except gov.GovernanceError as exc:
            raise _gov_error(exc) from exc
        native = types.native_asset(self.network)
        self._sub_balance(tx.signer, native, deposit)
        self._add_pool(POOL_GOVERNANCE, native, deposit)
        pid = gov.proposal_id(self.network, tx.signer, tx.nonce)
        self._set_uint(K_GOV_DEPOSIT % pid, deposit)
        self._put_governance(state)
        stored = state.proposals[pid]
        self._event(
            receipt, "proposal_submitted", id=pid, proposer=tx.signer, kind=kind,
            deposit=deposit, voting_start=stored.voting_start,
            voting_end=stored.voting_end,
        )

    def _exec_vote_proposal(self, tx: Tx, now: int, receipt: Receipt) -> None:
        pid = _payload_str(tx.payload, "id")
        option = _payload_str(tx.payload, "option")
        state = self.governance()
        power = self._voting_power()
        try:
            gov.cast_vote(state, pid, tx.signer, option, power, now)
        except gov.GovernanceError as exc:
            raise _gov_error(exc) from exc
        self._put_governance(state)
        weight = state.proposals[pid].votes[tx.signer].weight
        self._event(
            receipt, "proposal_vote", id=pid, voter=tx.signer, option=option, weight=weight
        )

    def _exec_queue_proposal(self, tx: Tx, now: int, receipt: Receipt) -> None:
        pid = _payload_str(tx.payload, "id")
        state = self.governance()
        try:
            gov.queue(state, pid, now)
        except gov.GovernanceError as exc:
            raise _gov_error(exc) from exc
        self._put_governance(state)
        self._event(
            receipt, "proposal_queued", id=pid,
            timelock_end=state.proposals[pid].timelock_end,
        )

    def _exec_execute_proposal(self, tx: Tx, now: int, receipt: Receipt) -> None:
        pid = _payload_str(tx.payload, "id")
        state = self.governance()
        proposal = state.proposals.get(pid)
        if proposal is None:
            raise _err(PROPOSAL_NOT_FOUND, f"proposal {pid}")
        if proposal.status != gov.TIMELOCK:
            raise _err(PROPOSAL_STATE, f"proposal is {proposal.status}")
        if now < proposal.timelock_end:
            raise _err(PROPOSAL_STATE, f"timelock ends at {proposal.timelock_end}")
        try:
            gov.execute(state, pid, now, self._governance_registry())
        except Exception as exc:  # noqa: BLE001 - a failed action is committed
            # State holds the stable code only. Error text may differ between
            # implementations, and state is hashed; the receipt has the text.
            failure = _gov_error(exc) if isinstance(exc, gov.GovernanceError) else exc
            proposal.execution_error = getattr(failure, "code", INVALID_PAYLOAD)
            self._put_governance(state)
            self._event(receipt, "proposal_failed", id=pid, error=str(exc))
            return
        self._put_governance(state)
        self._event(receipt, "proposal_executed", id=pid)

    def _exec_cancel_proposal(self, tx: Tx, now: int, receipt: Receipt) -> None:
        pid = _payload_str(tx.payload, "id")
        state = self.governance()
        try:
            gov.cancel(state, pid, tx.signer, now)
        except gov.GovernanceError as exc:
            raise _gov_error(exc) from exc
        proposal = state.proposals.get(pid)
        if proposal is not None and proposal.refunded:
            self._refund_deposit(pid, proposal.proposer)
        self._put_governance(state)
        self._event(
            receipt, "proposal_cancelled", id=pid,
            refunded=bool(proposal is not None and proposal.refunded),
        )

    def _governance_registry(self) -> gov.Registry:
        registry = gov.Registry()
        registry.register("set_parameter", self._action_set_parameter)
        registry.register("treasury_spend", self._action_treasury_spend)
        registry.register("set_treasury_budget", self._action_treasury_budget)
        registry.register("set_shielded_policy", self._action_shielded_policy)
        registry.register("install_shielded_circuit", self._action_install_circuit)
        registry.register("enable_signature_suite", self._action_enable_suite)
        return registry

    def _action_set_parameter(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None] | None:
        name = _payload_str(action.params, "name")
        value = _payload_uint(action.params, "value")
        previous = self.params
        updated = Params(**previous.to_cbor())
        if name == "base_fee":
            updated.base_fee = value
        elif name == "min_fee":
            updated.min_fee = value
        elif name == "max_priority_fee":
            updated.max_priority_fee = value
        elif name in ("fee_burn_bps", "fee_validator_bps", "fee_treasury_bps"):
            if value > 10_000:
                raise _err(INVALID_PAYLOAD, f"{name} above 10000")
            setattr(updated, name, value)
        elif name == "max_memo_bytes":
            if value > 2**63 - 1:
                raise _err(INVALID_PAYLOAD, "max_memo_bytes above max_int")
            updated.max_memo_bytes = value
        elif name == "max_batch_items":
            if value > 2**63 - 1:
                raise _err(INVALID_PAYLOAD, "max_batch_items above max_int")
            updated.max_batch_items = value
        elif name == "native_max_supply":
            if value < self.supply(types.native_asset(self.network)):
                raise _err(SUPPLY_LIMIT, "cap below current supply")
            updated.native_max_supply = value
        elif name == "max_tx_validity":
            updated.max_tx_validity = value
        elif name == "unbonding_seconds":
            updated.unbonding_seconds = value
        else:
            raise _err(INVALID_PAYLOAD, f"unknown parameter {name}")
        try:
            updated.validate()
        except types.ValidationError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        self.params = updated
        self._persist_params()

        def undo() -> None:
            self.params = previous
            self._persist_params()

        return undo

    def _action_treasury_budget(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None]:
        category = _payload_str(action.params, "category")
        asset = _payload_str(action.params, "asset")
        limit = _payload_uint(action.params, "limit")
        if not category.strip():
            raise _err(INVALID_PAYLOAD, "category is required")
        self._require_asset(asset)
        if proposal.kind != gov.TREASURY:
            raise _err(UNAUTHORIZED, "treasury actions require a treasury proposal")
        key = K_GOV_BUDGET % (category, asset)
        previous = self._get(key)
        self._set_uint(key, limit)

        def undo() -> None:
            if previous is None:
                self._del(key)
            else:
                self._set(key, previous)

        return undo

    def _action_install_circuit(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None]:
        """Commit a newer shielded proof circuit, active from this block."""
        if proposal.kind != gov.SUITE_CHANGE:
            raise _err(UNAUTHORIZED, "circuit installs require a suite_change proposal")
        version = _payload_uint(action.params, "version")
        if not shielded.supported_circuit(version):
            raise _err(INVALID_PAYLOAD, f"circuit {version} is not supported by this node")
        pool = shielded.Pool(_PoolStore(self))
        if pool.circuit(version) is not None:
            raise _err(INVALID_PAYLOAD, f"circuit {version} is already committed")
        try:
            pool.install_circuit(shielded.new_circuit(version, self.height()))
        except shielded.ShieldedError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        key = shielded.CIRCUIT_PREFIX + str(version)
        return lambda: self._del(key)

    # --- signature suites ---

    def signature_suites(self) -> list[str]:
        """Suites this network accepts, Ed25519 first."""
        enabled = self._get(K_SUITE % types.SUITE_HYBRID) is not None
        return [types.SUITE_ED25519] + ([types.SUITE_HYBRID] if enabled else [])

    def enable_suite(self, suite: str) -> None:
        if suite != types.SUITE_HYBRID:
            raise _err(INVALID_PAYLOAD, f'suite "{suite}" is not supported by this node')
        if self._get(K_SUITE % suite) is not None:
            raise _err(INVALID_PAYLOAD, f'suite "{suite}" is already enabled')
        self._set_uint(K_SUITE % suite, self.height())

    def _check_suites(self, tx: Tx) -> None:
        for sig in tx.signatures:
            if sig.suite == types.SUITE_HYBRID and self._get(K_SUITE % sig.suite) is None:
                raise _err(BAD_SIGNATURE, f'suite "{sig.suite}" is not enabled on this network')

    def _action_enable_suite(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None]:
        if proposal.kind != gov.SUITE_CHANGE:
            raise _err(UNAUTHORIZED, "signature suites require a suite_change proposal")
        suite = _payload_str(action.params, "suite")
        self.enable_suite(suite)
        return lambda: self._del(K_SUITE % suite)

    def _action_shielded_policy(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None]:
        if proposal.kind != gov.COMPLIANCE_POLICY:
            raise _err(UNAUTHORIZED, "policy changes require a compliance_policy proposal")
        doc = _payload_str(action.params, "policy")
        try:
            parsed = policy.parse_strict(doc)
        except policy.PolicyError as exc:
            raise _err(INVALID_PAYLOAD, "invalid policy document") from exc
        if parsed.network != self.network:
            raise _err(
                INVALID_PAYLOAD,
                f"policy network {parsed.network} does not match {self.network}",
            )
        _validate_shielded_policy(parsed)
        previous = self._get(K_SHIELDED_POLICY)
        self._set(K_SHIELDED_POLICY, doc.encode())

        def undo() -> None:
            if previous is None:
                self._del(K_SHIELDED_POLICY)
            else:
                self._set(K_SHIELDED_POLICY, previous)

        return undo

    def _treasury_spent(self, category: str, asset: str) -> int:
        total = 0
        for key in self._keys_with_prefix("gov/treasury/"):
            if not key.startswith("gov/treasury/"):
                continue
            raw = self._get(key)
            if raw is None:
                continue
            entry = cbor.decode(raw)
            if not isinstance(entry, dict):
                continue
            if entry.get("category") != category or entry.get("asset") != asset:
                continue
            amount = entry.get("amount")
            if isinstance(amount, int) and not isinstance(amount, bool):
                total += amount
        return total

    def _action_treasury_spend(
        self, action: gov.Action, proposal: gov.Proposal
    ) -> Callable[[], None]:
        asset = _payload_str(action.params, "asset")
        to = _payload_str(action.params, "to")
        amount = _payload_uint(action.params, "amount")
        category = _payload_str(action.params, "category")
        if amount <= 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        if not category.strip():
            raise _err(INVALID_PAYLOAD, "category is required")
        self._require_asset(asset)
        try:
            self._require_address(to)
        except LedgerError as exc:
            raise _err(INVALID_PAYLOAD, "to must be a valid address") from exc
        if proposal.kind != gov.TREASURY:
            raise _err(UNAUTHORIZED, "treasury actions require a treasury proposal")
        # Budgets are cumulative per category and asset, and a category without
        # one cannot spend at all.
        limit_raw = self._get(K_GOV_BUDGET % (category, asset))
        if limit_raw is None:
            raise _err(LIMIT_EXCEEDED, f"category {category} has no budget in {asset}")
        limit = _decode_uint(limit_raw)
        spent = self._treasury_spent(category, asset)
        if spent + amount > limit:
            raise _err(
                LIMIT_EXCEEDED,
                f"category {category} would spend {spent + amount} of {limit} in {asset}",
            )
        self._sub_pool(POOL_TREASURY, asset, amount)
        self._ensure_account(to)
        self._add_balance(to, asset, amount)
        entry = cbor.encode({
            "v": 1, "proposal": proposal.id, "asset": asset, "to": to,
            "amount": amount, "category": category,
            "activation_height": proposal.activation_height,
        })
        key = K_GOV_TREASURY % types.hash_hex(entry)[:32]
        self._set(key, entry)

        def undo() -> None:
            self._del(key)
            self._add_pool(POOL_TREASURY, asset, amount)
            self._sub_balance(to, asset, amount)

        return undo

    # --- shielded pool ---

    def shielded_pool(self) -> shielded.Pool:
        return shielded.Pool(_PoolStore(self))

    def shielded_policy(self) -> policy.PolicySet | None:
        raw = self._get(K_SHIELDED_POLICY)
        if raw is None:
            return None
        try:
            return policy.parse(json.loads(raw.decode("utf-8")))
        except (json.JSONDecodeError, UnicodeDecodeError, policy.PolicyError) as exc:
            raise _err(INVARIANT, f"stored shielded policy: {exc}") from exc

    def _check_shielded_policy(
        self, tx: Tx, height: int, asset: str, amount: int, transfer_type: str
    ) -> None:
        active_policy = self.shielded_policy()
        if active_policy is None or active_policy.at(height) is None:
            return
        outcome = active_policy.evaluate(
            height,
            policy.Context(
                asset=asset,
                amount=amount,
                transfer_type=transfer_type,
                originator_jurisdiction=_payload_optional_str(
                    tx.payload, "originator_jurisdiction"
                ),
                beneficiary_jurisdiction=_payload_optional_str(
                    tx.payload, "beneficiary_jurisdiction"
                ),
            ),
        )
        reason = "; ".join(outcome["reasons"])
        label = f"policy {outcome['policy_version']} rule {outcome['rule_id']}: {reason}"
        if outcome["decision"] == policy.HOLD:
            raise _err(POLICY_HOLD, label)
        if outcome["decision"] != policy.ALLOW:
            raise _err(POLICY_DENIED, label)
        proofs = _payload_compliance(tx.payload)
        for requirement in outcome["requirements"]:
            signature = proofs.get(requirement)
            if signature is None:
                raise _err(
                    COMPLIANCE_REQUIRED,
                    f"requirement {requirement!r} under policy {outcome['policy_version']}",
                )
            if not shielded.verify_attestation(
                requirement, self.network, asset, tx.signer, outcome["policy_version"], signature
            ):
                raise _err(
                    INVALID_ATTESTATION,
                    f"requirement {requirement!r} under policy {outcome['policy_version']}",
                )

    def shielded_reserves(self) -> list[dict[str, Any]]:
        prefix = f"pool/{POOL_SHIELDED}/"
        return [
            {"asset": key[len(prefix):], "amount": self._get_uint(key)}
            for key in self._keys_with_prefix(prefix)
            if key.startswith(prefix)
        ]

    def shielded_notes(
        self, owner: bytes, after: str = "", limit: int = 100
    ) -> tuple[list[dict[str, Any]], str]:
        prefix = shielded.OWNER_PREFIX + owner.hex() + "/"
        pool = self.shielded_pool()
        notes: list[dict[str, Any]] = []
        cursor = ""
        for key in self._keys_with_prefix(prefix):
            if not key.startswith(prefix):
                continue
            cm_hex = key[len(prefix):]
            if after and cm_hex <= after:
                continue
            try:
                cm = shielded.parse_point(bytes.fromhex(cm_hex))
            except (ValueError, shielded.ShieldedError):
                continue
            record = pool.note(cm)
            if record is None:
                continue
            notes.append({
                "commitment": cm.hex(),
                "asset": record["asset"],
                "owner": record["owner"].hex(),
                "cv": record["cv"].hex(),
                "d": record["d"].hex(),
                "enc": record["enc"].hex(),
                "spent": pool.spent_note(cm),
            })
            if len(notes) == limit:
                cursor = cm_hex
                break
        return notes, cursor

    def _insert_outputs(self, asset: str, outputs: list[dict[str, Any]]) -> None:
        pool = self.shielded_pool()
        for index, output in enumerate(outputs):
            try:
                pool.insert(asset, output)
            except shielded.ShieldedError as exc:
                raise _err(INVALID_PAYLOAD, f"output {index}: {exc}") from exc

    def _spend_inputs(self, asset: str, inputs: list[dict[str, Any]]) -> list[bytes]:
        pool = self.shielded_pool()
        cvs: list[bytes] = []
        for index, item in enumerate(inputs):
            try:
                record = pool.spend(asset, item["cm"], item["nf"], item["proof"])
            except shielded.ShieldedError as exc:
                raise _err(INVALID_PAYLOAD, f"input {index}: {exc}") from exc
            cvs.append(record["cv"])
        return cvs

    def _exec_shield(self, tx: Tx, receipt: Receipt) -> None:
        asset = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        self._require_asset(asset)
        self._check_shielded_policy(tx, receipt.height, asset, amount, "shield")
        outputs = _payload_outputs(tx.payload)
        net_r = _payload_bytes(tx.payload, "net_r")
        try:
            shielded.verify_balance([], [o["cv"] for o in outputs], amount, 0, net_r)
        except shielded.ShieldedError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        # Take the funds before checking range proofs, which are slow.
        self._sub_balance(tx.signer, asset, amount)
        self._add_pool(POOL_SHIELDED, asset, amount)
        self._insert_outputs(asset, outputs)
        self._event(receipt, "shield", **{
            "from": tx.signer, "asset": asset, "amount": amount, "outputs": len(outputs),
        })

    def _exec_shielded_transfer(self, tx: Tx, receipt: Receipt) -> None:
        asset = _payload_str(tx.payload, "asset")
        self._require_asset(asset)
        self._check_shielded_policy(tx, receipt.height, asset, 0, "shielded_transfer")
        inputs = _payload_inputs(tx.payload)
        outputs = _payload_outputs(tx.payload)
        net_r = _payload_bytes(tx.payload, "net_r")
        cvs = self._spend_inputs(asset, inputs)
        try:
            shielded.verify_balance(cvs, [o["cv"] for o in outputs], 0, 0, net_r)
        except shielded.ShieldedError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        self._insert_outputs(asset, outputs)
        self._event(receipt, "shielded_transfer", **{
            "asset": asset, "inputs": len(inputs), "outputs": len(outputs),
        })

    def _exec_unshield(self, tx: Tx, receipt: Receipt) -> None:
        asset = _payload_str(tx.payload, "asset")
        amount = _payload_uint(tx.payload, "amount")
        if amount == 0:
            raise _err(INVALID_PAYLOAD, "amount must be positive")
        to = _payload_str(tx.payload, "to")
        self._require_asset(asset)
        self._require_address(to)
        self._check_shielded_policy(tx, receipt.height, asset, amount, "unshield")
        inputs = _payload_inputs(tx.payload)
        net_r = _payload_bytes(tx.payload, "net_r")
        outputs = _payload_outputs(tx.payload) if "outputs" in tx.payload else []
        cvs = self._spend_inputs(asset, inputs)
        try:
            shielded.verify_balance(cvs, [o["cv"] for o in outputs], 0, amount, net_r)
        except shielded.ShieldedError as exc:
            raise _err(INVALID_PAYLOAD, str(exc)) from exc
        if outputs:
            self._insert_outputs(asset, outputs)
        self._sub_pool(POOL_SHIELDED, asset, amount)
        self._ensure_account(to)
        self._add_balance(to, asset, amount)
        self._event(receipt, "unshield", **{
            "to": to, "asset": asset, "amount": amount,
            "inputs": len(inputs), "change": len(outputs),
        })


class _PoolStore:
    """Adapts the journaled ledger state to the shielded pool's store."""

    def __init__(self, state: State) -> None:
        self.state = state

    def get(self, key: str) -> bytes | None:
        return self.state._get(key)

    def set(self, key: str, value: bytes) -> None:
        self.state._set(key, value)

    def keys(self) -> list[str]:
        return self.state.tree.keys()


def _gov_error(exc: gov.GovernanceError) -> LedgerError:
    code = {
        "unknown": PROPOSAL_NOT_FOUND,
        "duplicate": PROPOSAL_EXISTS,
        "voted": PROPOSAL_VOTED,
        "power": PROPOSAL_POWER,
        "status": PROPOSAL_STATE,
        "unauthorized": UNAUTHORIZED,
        "constitutional": UNAUTHORIZED,
    }.get(exc.code, INVALID_PAYLOAD)
    return _err(code, str(exc))


def _payload_actions(payload: dict[str, Any]) -> list[gov.Action]:
    raw = payload.get("actions")
    if not isinstance(raw, list) or not raw:
        raise _err(INVALID_PAYLOAD, "actions must be a non-empty array")
    if len(cbor.encode(raw)) > gov.MAX_ACTION_BYTES:
        raise _err(INVALID_PAYLOAD, f"actions are larger than {gov.MAX_ACTION_BYTES} bytes")
    actions: list[gov.Action] = []
    for index, item in enumerate(raw):
        if not isinstance(item, dict):
            raise _err(INVALID_PAYLOAD, f"action {index} must be a map")
        action_type = item.get("type")
        if not isinstance(action_type, str):
            raise _err(INVALID_PAYLOAD, f"action {index} type must be text")
        params = item.get("params", {})
        if not isinstance(params, dict):
            raise _err(INVALID_PAYLOAD, f"action {index} params must be a map")
        actions.append(gov.Action(type=action_type, params=params))
    return actions


def _payload_str(payload: dict[str, Any], key: str) -> str:
    value = payload.get(key)
    if not isinstance(value, str):
        raise _err(INVALID_PAYLOAD, f"{key} must be text")
    return value


def _payload_uint(payload: dict[str, Any], key: str) -> int:
    value = payload.get(key)
    if isinstance(value, bool) or not isinstance(value, int) or value < 0:
        raise _err(INVALID_PAYLOAD, f"{key} must be unsigned")
    return value


K_CONSENSUS_POWER = "consensus_key/%s/power"
K_CONSENSUS_SINCE = "consensus_key/%s/since"
ROTATION_DOMAIN = "arne-rotate-consensus-key-v1"


def rotation_message(chain: str, old: bytes, new: bytes) -> bytes:
    """What both consensus keys sign for a rotation; binds the chain."""
    return cbor.encode({"domain": ROTATION_DOMAIN, "chain": chain, "old": old, "new": new})


def validator_updates(receipts: list[Receipt]) -> list[tuple[bytes, int]]:
    """A block's validator-set changes from its successful rotations."""
    out: list[tuple[bytes, int]] = []
    for receipt in receipts:
        if not receipt.success:
            continue
        for event in receipt.events or []:
            if event.get("type") != "rotate_consensus_key":
                continue
            attrs = event.get("attrs") or {}
            try:
                old, new = bytes.fromhex(attrs["old"]), bytes.fromhex(attrs["new"])
                power = int(attrs["power"])
            except (KeyError, ValueError):
                continue
            out.extend([(old, 0), (new, power)])
    return out


def _payload_bytes(payload: dict[str, Any], key: str) -> bytes:
    value = payload.get(key)
    if not isinstance(value, (bytes, bytearray)):
        raise _err(INVALID_PAYLOAD, f"{key} must be bytes")
    return bytes(value)


def _payload_optional_str(payload: dict[str, Any], key: str) -> str:
    if key not in payload:
        return ""
    value = payload[key]
    if not isinstance(value, str):
        raise _err(INVALID_PAYLOAD, f"{key} must be text")
    return value


def _payload_compliance(payload: dict[str, Any]) -> dict[str, bytes]:
    if "compliance" not in payload:
        return {}
    raw = payload["compliance"]
    if not isinstance(raw, list) or len(raw) > MAX_SHIELDED_ITEMS:
        raise _err(INVALID_PAYLOAD, f"compliance must be at most {MAX_SHIELDED_ITEMS} items")
    out: dict[str, bytes] = {}
    for index, entry in enumerate(raw):
        if not isinstance(entry, dict) or set(entry) != {"requirement", "signature"}:
            raise _err(
                INVALID_PAYLOAD,
                f"compliance[{index}] must be a requirement/signature object",
            )
        requirement = entry["requirement"]
        signature = entry["signature"]
        if not isinstance(requirement, str) or not requirement:
            raise _err(INVALID_PAYLOAD, f"compliance[{index}].requirement must be text")
        if not isinstance(signature, (bytes, bytearray)) or len(signature) != 64:
            raise _err(INVALID_PAYLOAD, f"compliance[{index}].signature must be 64 bytes")
        if requirement in out:
            raise _err(INVALID_PAYLOAD, f"duplicate compliance requirement {requirement!r}")
        out[requirement] = bytes(signature)
    return out


def _validate_shielded_policy(ps: policy.PolicySet) -> None:
    for version in ps.versions:
        requirements = list(version.default.requirements)
        for rule in version.rules:
            requirements.extend(rule.requirements)
        for requirement in requirements:
            if shielded.attestation_key(requirement) is None:
                raise _err(
                    INVALID_PAYLOAD,
                    f"requirement {requirement} must be attestation:<64 hex>",
                )


def _payload_point(payload: dict[str, Any], key: str) -> bytes:
    raw = _payload_bytes(payload, key)
    try:
        return shielded.parse_point(raw)
    except shielded.ShieldedError as exc:
        raise _err(INVALID_PAYLOAD, f"{key}: {exc}") from exc


def _payload_maps(payload: dict[str, Any], key: str) -> list[dict[str, Any]]:
    raw = payload.get(key)
    if not isinstance(raw, list) or not 0 < len(raw) <= MAX_SHIELDED_ITEMS:
        raise _err(INVALID_PAYLOAD, f"{key} must be 1-{MAX_SHIELDED_ITEMS} items")
    out: list[dict[str, Any]] = []
    for index, item in enumerate(raw):
        if not isinstance(item, dict):
            raise _err(INVALID_PAYLOAD, f"{key}[{index}] must be an object")
        out.append(item)
    return out


def _payload_outputs(payload: dict[str, Any]) -> list[dict[str, Any]]:
    outputs = []
    for item in _payload_maps(payload, "outputs"):
        outputs.append({
            "cm": _payload_point(item, "cm"),
            "cv": _payload_point(item, "cv"),
            "owner": _payload_point(item, "owner"),
            "d": _payload_bytes(item, "d"),
            "proof": _payload_bytes(item, "proof"),
            "enc": _payload_bytes(item, "enc"),
        })
    return outputs


def _payload_inputs(payload: dict[str, Any]) -> list[dict[str, Any]]:
    inputs = []
    for item in _payload_maps(payload, "inputs"):
        inputs.append({
            "cm": _payload_point(item, "cm"),
            "nf": _payload_point(item, "nf"),
            "proof": _payload_bytes(item, "proof"),
        })
    return inputs


def _escrow_id(signer: str, asset: str, amount: int, timeout: int, nonce: int,
               beneficiary: str) -> str:
    body = cbor.encode({
        "dom": "arne-escrow-v1", "signer": signer, "nonce": nonce,
        "asset": asset, "amount": amount, "timeout": timeout, "beneficiary": beneficiary,
    })
    return "esc_" + types.hash_hex(body)[:32]


# The parsers reject bad types themselves. The built-in errors here are a backstop
# so a missed case fails one transaction instead of stopping the validator.
_TX_ERRORS = (
    types.ValidationError, types.SignatureError, LedgerError, ValueError, OverflowError,
    TypeError, KeyError, AttributeError, IndexError,
)


def _failed(receipt: Receipt, exc: Exception) -> Receipt:
    receipt.success = False
    receipt.code = _code_of(exc)
    receipt.error = str(exc)
    receipt.events = []
    return receipt


def _code_of(exc: Exception) -> str:
    if isinstance(exc, LedgerError):
        return exc.code
    if isinstance(exc, types.SignatureError):
        return BAD_SIGNATURE
    return INVALID_PAYLOAD


# --- genesis and blocks ---


@dataclass
class Allocation:
    address: str
    asset: str
    amount: int


@dataclass
class Genesis:
    network: str
    chain: str
    time: int
    params: Params
    assets: list[types.Asset] = field(default_factory=list)
    allocations: list[Allocation] = field(default_factory=list)
    pools: dict[str, dict[str, int]] = field(default_factory=dict)
    governance: gov.Params | None = None
    # Account suites besides Ed25519 enabled from the start.
    signature_suites: list[str] = field(default_factory=list)


def new_genesis(genesis: Genesis) -> State:
    state = State(genesis.network, genesis.chain, genesis.params)
    if genesis.governance is not None:
        state._put_governance(gov.new(genesis.network, genesis.governance))
    native = types.native_asset(genesis.network)
    arce = types.Asset(
        id=native, asset_class="native", symbol=types.NATIVE_ASSET_SYMBOL,
        name="AnoRebelCoin", decimals=8, policy="capped",
        max_supply=genesis.params.native_max_supply, issuer="",
    )
    state._put_asset(arce)
    for asset in genesis.assets:
        asset.validate(genesis.network)
        if asset.asset_class == "native":
            continue
        if state.asset(asset.id) is not None:
            raise InvariantError(f"genesis: duplicate asset {asset.id}")
        state._put_asset(asset)
    for suite in genesis.signature_suites:
        state.enable_suite(suite)

    limit = 2**64 - 1

    def add_supply(asset_id: str, amount: int) -> None:
        if amount < 0 or amount > limit:
            raise InvariantError(f"genesis: {asset_id} amount outside 64 bits")
        total = supply.get(asset_id, 0) + amount
        if total > limit:
            raise InvariantError(f"genesis: {asset_id} supply overflows 64 bits")
        supply[asset_id] = total

    supply: dict[str, int] = {}

    def credit(addr: str, asset_id: str, amount: int) -> None:
        if amount < 0 or amount > limit:
            raise InvariantError(f"genesis: {asset_id} amount outside 64 bits")
        if amount == 0:
            return
        add_supply(asset_id, amount)
        state._require_asset(asset_id)
        validate_address(addr, genesis.network)
        state._ensure_account(addr)
        state._add_balance(addr, asset_id, amount)

    for allocation in genesis.allocations:
        credit(allocation.address, allocation.asset, allocation.amount)
    for pool_name in sorted(genesis.pools):
        for asset_id in sorted(genesis.pools[pool_name]):
            amount = genesis.pools[pool_name][asset_id]
            if amount < 0 or amount > limit:
                raise InvariantError(f"genesis: {asset_id} amount outside 64 bits")
            if amount == 0:
                continue
            add_supply(asset_id, amount)
            state._require_asset(asset_id)
            state._add_pool(pool_name, asset_id, amount)
    for asset_id in sorted(supply):
        asset_record = state.asset(asset_id)
        if asset_record is None:
            raise InvariantError(f"genesis: unknown asset {asset_id}")
        if asset_record.max_supply > 0 and supply[asset_id] > asset_record.max_supply:
            raise InvariantError(
                f"genesis: {asset_id} supply {supply[asset_id]} above max_supply {asset_record.max_supply}"
            )
    for asset_id in sorted(supply):
        state._set_uint(K_SUPPLY % asset_id, supply[asset_id])
    state.set_block_time(genesis.time)
    state.check_all()
    return state


@dataclass
class Block:
    height: int
    time: int
    proposer: str
    prev_root: str
    state_root: str
    tx_root: str
    tx_hashes: list[str] = field(default_factory=list)
    txs: list[bytes] = field(default_factory=list)
    receipts: list[Receipt] = field(default_factory=list)

    def hash(self) -> str:
        payload = cbor.encode({
            "height": self.height, "time": self.time, "proposer": self.proposer,
            "prev_root": self.prev_root, "state_root": self.state_root,
            "tx_root": self.tx_root, "tx_hashes": list(self.tx_hashes),
        })
        return types.hash_hex(payload)

    def to_record(self) -> dict[str, Any]:
        """The stored form, field for field the Go node's JSON: raw
        transactions are standard base64, as Go encodes []byte."""
        return {
            "height": self.height, "time": self.time, "proposer": self.proposer,
            "prev_root": self.prev_root, "state_root": self.state_root,
            "tx_root": self.tx_root, "tx_hashes": list(self.tx_hashes),
            "txs": [base64.b64encode(raw).decode() for raw in self.txs],
            "receipts": [r.to_dict() for r in self.receipts],
        }

    @classmethod
    def from_record(cls, record: dict[str, Any]) -> Block:
        return cls(
            height=record["height"], time=record["time"], proposer=record["proposer"],
            prev_root=record["prev_root"], state_root=record["state_root"],
            tx_root=record["tx_root"], tx_hashes=list(record.get("tx_hashes") or []),
            # Blocks written before raw transactions were stored have none.
            txs=[base64.b64decode(raw) for raw in record.get("txs") or []],
            receipts=[
                Receipt(
                    hash=r["hash"], height=r["height"], success=r["success"],
                    fee=r.get("fee", 0), fee_asset=r.get("fee_asset", ""),
                    code=r.get("code", ""), error=r.get("error", ""),
                    events=r.get("events") or [],
                )
                for r in record.get("receipts") or []
            ],
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "height": self.height, "hash": self.hash(), "time": self.time,
            "proposer": self.proposer, "prev_root": self.prev_root,
            "state_root": self.state_root, "tx_root": self.tx_root,
            "tx_hashes": list(self.tx_hashes),
            "cursor": self.height - 1 if self.height > 1 else 0,
        }


def tx_root(hashes: Iterable[str]) -> str:
    raw = b"".join(bytes.fromhex(h) for h in hashes)
    return types.hash_hex(raw)


def order_txs(txs: list[Tx]) -> list[Tx]:
    groups: dict[str, list[Tx]] = {}
    signers: list[str] = []
    for tx in txs:
        if tx.signer not in groups:
            signers.append(tx.signer)
        groups.setdefault(tx.signer, []).append(tx)
    for signer in signers:
        groups[signer].sort(key=lambda t: (t.nonce, t.hash()))
    signers.sort(key=lambda s: (-max(t.priority_fee for t in groups[s]), s))
    out: list[Tx] = []
    for signer in signers:
        out.extend(groups[signer])
    return out


def apply_block(state: State, txs: list[Tx], now: int, height: int,
                proposer: str) -> tuple[Block, list[Receipt]]:
    return apply_ordered_block(state, order_txs(txs), now, height, proposer)


def apply_ordered_block(state: State, txs: list[Tx], now: int, height: int,
                        proposer: str) -> tuple[Block, list[Receipt]]:
    """Apply decided transactions in the given order.

    Consensus already fixed the order; reordering here would fork a Python
    validator from the Go node on a non-canonical proposal.
    """
    if height != state.height() + 1:
        raise InvariantError(f"height {height} after {state.height()}")
    prev = state.root()
    block = Block(height=height, time=now, proposer=proposer, prev_root=prev.hex(),
                  state_root="", tx_root="")
    state.set_height(height)
    state.set_block_time(now)
    for tx in txs:
        receipt = state.apply_tx(tx, now, height)
        block.tx_hashes.append(receipt.hash)
        block.txs.append(cbor.encode(tx.to_cbor()))
        block.receipts.append(receipt)
    state.advance_governance(now)
    state.check_all()
    block.state_root = state.root().hex()
    block.tx_root = tx_root(block.tx_hashes)
    return block, block.receipts
