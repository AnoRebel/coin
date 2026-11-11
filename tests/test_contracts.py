"""Contract lifecycle: shared vectors, ABI rules, and authority checks."""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from arne import contracts

ROOT = Path(__file__).resolve().parent.parent
VECTORS = ROOT / "spec" / "vectors" / "contracts.json"
WASM = ROOT / "spec" / "wasm"


def _vectors() -> dict:
    return json.loads(VECTORS.read_text(encoding="utf-8"))


def _abi(raw: dict, version: int | None = None) -> contracts.ABI:
    return contracts.ABI(
        version=version if version is not None else raw["version"],
        entrypoints=[
            contracts.Entrypoint(
                name=e["name"],
                args=tuple(e.get("args", ())),
                returns=tuple(e.get("returns", ())),
                mutating=e.get("mutating", False),
            )
            for e in raw["entrypoints"]
        ],
        events=tuple(raw.get("events", ())),
    )


class FakeExecutor:
    """Sums the arguments and burns a fixed amount of gas."""

    def execute(self, wasm: bytes, export: str, gas: int, *args: int) -> contracts.Outcome:
        if gas == 0:
            raise contracts.ContractError("gas_limit")
        return contracts.Outcome(output=sum(args), gas_used=42, state=b"state")


def _code_hash(codes: list[contracts.Code], index: int) -> str:
    return codes[index].hash if 0 <= index < len(codes) else "missing"


def _address(deployed: list[contracts.Contract], index: int) -> str:
    return deployed[index].address if 0 <= index < len(deployed) else "contract:missing"


def _apply(
    manager: contracts.Manager,
    raw: dict,
    abi: contracts.ABI,
    modules: list[bytes],
    codes: list[contracts.Code],
    deployed: list[contracts.Contract],
    step: dict,
) -> None:
    match step["op"]:
        case "deploy":
            codes.append(
                manager.deploy(step["actor"], modules[step["module"]], abi, step["authority"])
            )
        case "instantiate":
            deployed.append(
                manager.instantiate(
                    step["actor"],
                    _code_hash(codes, step["code"]),
                    step["salt"],
                    step["abi"],
                )
            )
        case "execute":
            out = manager.execute(
                step["actor"],
                _address(deployed, step["contract"]),
                step["abi"],
                step["entry"],
                step["gas"],
                *step.get("args", ()),
            )
            if "expect" in step:
                assert (out.output, out.gas_used) == (
                    step["expect"]["output"],
                    step["expect"]["gas_used"],
                )
        case "query":
            value = manager.query(
                step["actor"],
                _address(deployed, step["contract"]),
                step["abi"],
                step["entry"],
                *step.get("args", ()),
            )
            if "expect" in step:
                assert value == step["expect"]["output"]
        case "migrate":
            contract = manager.migrate(
                step["actor"],
                _address(deployed, step["contract"]),
                _code_hash(codes, step["code"]),
                _abi(raw["abi"], step["abi"]),
                step["storage"],
                step["note"],
            )
            for i, existing in enumerate(deployed):
                if existing.address == contract.address:
                    deployed[i] = contract
        case "freeze":
            contract = manager.freeze(
                step["actor"], _address(deployed, step["contract"]), "test freeze"
            )
            for i, existing in enumerate(deployed):
                if existing.address == contract.address:
                    deployed[i] = contract
        case other:
            raise AssertionError(f"unknown op {other}")


def test_lifecycle_vectors() -> None:
    raw = _vectors()
    abi = _abi(raw["abi"])
    modules = [(WASM / name).read_bytes() for name in raw["modules"]]
    for case in raw["cases"]:
        manager = contracts.Manager(raw["network"])
        manager.executor = FakeExecutor()
        codes: list[contracts.Code] = []
        deployed: list[contracts.Contract] = []
        for step in case["steps"]:
            if step.get("error"):
                with pytest.raises(contracts.ContractError) as info:
                    _apply(manager, raw, abi, modules, codes, deployed, step)
                assert info.value.code == step["error"]
            else:
                _apply(manager, raw, abi, modules, codes, deployed, step)


def test_address_is_stable() -> None:
    abi = contracts.ABI(
        version=1,
        entrypoints=[contracts.Entrypoint(name="sum", args=("i64",), returns=("i64",))],
    )
    first = contracts.Manager("arne:devnet")
    code = first.deploy("alice", b"code", abi, "")
    a = first.instantiate("alice", code.hash, "one", 1)
    second = contracts.Manager("arne:devnet")
    second.deploy("alice", b"code", abi, "")
    b = second.instantiate("alice", code.hash, "one", 1)
    assert a.address == b.address
    assert second.instantiate("alice", code.hash, "two", 1).address != a.address


def test_reject_invalid_deploy() -> None:
    manager = contracts.Manager("arne:devnet")
    with pytest.raises(contracts.ContractError) as empty_code:
        manager.deploy("alice", b"", contracts.ABI(version=1), "")
    assert empty_code.value.code == "unknown_code"
    with pytest.raises(contracts.ContractError) as empty_abi:
        manager.deploy("alice", b"x", contracts.ABI(version=0), "")
    assert empty_abi.value.code == "abi_incompatible"
    duplicate = contracts.ABI(
        version=1,
        entrypoints=[contracts.Entrypoint("a"), contracts.Entrypoint("a")],
    )
    with pytest.raises(contracts.ContractError) as dup:
        manager.deploy("alice", b"x", duplicate, "")
    assert dup.value.code == "abi_incompatible"
    with pytest.raises(contracts.ContractError) as network:
        contracts.Manager("")
    assert network.value.code == "missing_network"
