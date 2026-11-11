"""Contract lifecycle for the deterministic WebAssembly runtime.

Mirrors internal/contracts. Deploy records code and a versioned ABI,
instantiate derives an address, execute and query delegate to an executor,
migrate replaces code under the declared authority, and freeze blocks execution
while leaving queries open.

State is one blob per contract and is replaced only after a successful call.
Key isolation and nested calls belong to the next layer.
"""

from __future__ import annotations

import hashlib
from dataclasses import dataclass

ERR_NETWORK = "missing_network"
ERR_CODE = "unknown_code"
ERR_ABI = "abi_incompatible"
ERR_CONTRACT = "unknown_contract"
ERR_DUPLICATE_CODE = "duplicate_code"
ERR_DUPLICATE_CONTRACT = "duplicate_contract"
ERR_AUTHORITY = "unauthorized"
ERR_IMMUTABLE = "immutable"
ERR_INCOMPATIBLE = "incompatible_migration"
ERR_FROZEN = "frozen"
ERR_ENTRYPOINT = "unknown_entrypoint"
ERR_GAS = "gas_limit"
ERR_NO_RUNTIME = "no_runtime"

QUERY_GAS = 10_000_000


class ContractError(Exception):
    """A stable, machine-readable contract error."""

    def __init__(self, code: str, message: str = "") -> None:
        super().__init__(code)
        self.code = code
        self.message = message


@dataclass(frozen=True)
class Entrypoint:
    name: str
    args: tuple[str, ...] = ()
    returns: tuple[str, ...] = ()
    mutating: bool = False


@dataclass(frozen=True)
class ABI:
    version: int
    entrypoints: tuple[Entrypoint, ...] = ()
    events: tuple[str, ...] = ()

    def validate(self) -> None:
        if self.version == 0 or not self.entrypoints:
            raise ContractError(ERR_ABI)
        seen: set[str] = set()
        for entry in self.entrypoints:
            if (
                not entry.name
                or entry.name in seen
                or any(t != "i64" for t in entry.args)
                or any(t != "i64" for t in entry.returns)
            ):
                raise ContractError(ERR_ABI)
            seen.add(entry.name)
        if len(set(self.events)) != len(self.events) or any(not e for e in self.events):
            raise ContractError(ERR_ABI)

    def find(self, name: str) -> Entrypoint | None:
        for entry in self.entrypoints:
            if entry.name == name:
                return entry
        return None


@dataclass(frozen=True)
class Code:
    hash: str
    wasm: bytes
    abi: ABI
    owner: str
    authority: str = ""


@dataclass
class Contract:
    address: str
    code_hash: str
    abi: ABI
    storage_version: int
    state: bytes = b""
    owner: str = ""
    authority: str = ""
    frozen: bool = False
    freeze_reason: str = ""


@dataclass(frozen=True)
class Outcome:
    output: int
    gas_used: int
    state: bytes | None = None


class Executor:
    """Runs one entrypoint. Implementations must be deterministic."""

    def execute(self, wasm: bytes, export: str, gas: int, *args: int) -> Outcome:
        raise NotImplementedError


class Manager:
    """Deployed code and contracts for one network."""

    def __init__(self, network: str) -> None:
        if not network.strip():
            raise ContractError(ERR_NETWORK)
        self.network = network
        self.executor: Executor | None = None
        self._codes: dict[str, Code] = {}
        self._contracts: dict[str, Contract] = {}

    def deploy(self, actor: str, wasm: bytes, abi: ABI, authority: str) -> Code:
        if not actor or not wasm:
            raise ContractError(ERR_CODE)
        abi.validate()
        digest = hashlib.sha256(wasm).hexdigest()
        if digest in self._codes:
            raise ContractError(ERR_DUPLICATE_CODE)
        code = Code(hash=digest, wasm=bytes(wasm), abi=abi, owner=actor, authority=authority)
        self._codes[digest] = code
        return code

    def instantiate(
        self,
        actor: str,
        code_hash: str,
        salt: str,
        abi_version: int,
        initial: bytes | None = None,
    ) -> Contract:
        code = self._codes.get(code_hash)
        if code is None:
            raise ContractError(ERR_CODE)
        if code.abi.version != abi_version:
            raise ContractError(ERR_ABI)
        if not actor or not salt:
            raise ContractError(ERR_CONTRACT)
        address = self._address(code_hash, actor, salt)
        if address in self._contracts:
            raise ContractError(ERR_DUPLICATE_CONTRACT)
        contract = Contract(
            address=address,
            code_hash=code_hash,
            abi=code.abi,
            storage_version=1,
            state=bytes(initial or b""),
            owner=actor,
            authority=code.authority,
        )
        self._contracts[address] = contract
        return contract

    def _address(self, code_hash: str, actor: str, salt: str) -> str:
        preimage = (
            f"arne-contract-v1\x00{self.network}\x00{code_hash}\x00{actor}\x00{salt}".encode()
        )
        return "contract:" + hashlib.sha256(preimage).hexdigest()[:40]

    def execute(
        self,
        actor: str,
        address: str,
        abi_version: int,
        entrypoint: str,
        gas: int,
        *args: int,
    ) -> Outcome:
        contract = self._contracts.get(address)
        if contract is None:
            raise ContractError(ERR_CONTRACT)
        if contract.frozen:
            raise ContractError(ERR_FROZEN)
        if contract.abi.version != abi_version:
            raise ContractError(ERR_ABI)
        if contract.abi.find(entrypoint) is None:
            raise ContractError(ERR_ENTRYPOINT)
        if gas == 0:
            raise ContractError(ERR_GAS)
        if self.executor is None:
            raise ContractError(ERR_NO_RUNTIME)
        code = self._codes.get(contract.code_hash)
        if code is None:
            raise ContractError(ERR_CODE)
        outcome = self.executor.execute(code.wasm, entrypoint, gas, *args)
        if outcome.state is not None:
            contract.state = bytes(outcome.state)
        return outcome

    def query(
        self,
        actor: str,
        address: str,
        abi_version: int,
        entrypoint: str,
        *args: int,
    ) -> int:
        contract = self._contracts.get(address)
        if contract is None:
            raise ContractError(ERR_CONTRACT)
        if contract.abi.version != abi_version:
            raise ContractError(ERR_ABI)
        entry = contract.abi.find(entrypoint)
        if entry is None or entry.mutating:
            raise ContractError(ERR_ENTRYPOINT)
        if self.executor is None:
            raise ContractError(ERR_NO_RUNTIME)
        code = self._codes.get(contract.code_hash)
        if code is None:
            raise ContractError(ERR_CODE)
        return self.executor.execute(code.wasm, entrypoint, QUERY_GAS, *args).output

    def migrate(
        self,
        actor: str,
        address: str,
        code_hash: str,
        abi: ABI,
        storage_version: int,
        note: str,
    ) -> Contract:
        contract = self._contracts.get(address)
        if contract is None:
            raise ContractError(ERR_CONTRACT)
        if not contract.authority:
            raise ContractError(ERR_IMMUTABLE)
        if actor != contract.authority:
            raise ContractError(ERR_AUTHORITY)
        if code_hash not in self._codes:
            raise ContractError(ERR_CODE)
        abi.validate()
        if abi.version <= contract.abi.version:
            raise ContractError(ERR_ABI)
        if storage_version != contract.storage_version and not note:
            raise ContractError(ERR_INCOMPATIBLE)
        contract.code_hash = code_hash
        contract.abi = abi
        contract.storage_version = storage_version
        return contract

    def freeze(self, actor: str, address: str, reason: str) -> Contract:
        contract = self._contracts.get(address)
        if contract is None:
            raise ContractError(ERR_CONTRACT)
        if actor != contract.owner and actor != contract.authority:
            raise ContractError(ERR_AUTHORITY)
        contract.frozen = True
        contract.freeze_reason = reason
        return contract
