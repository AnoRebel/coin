"""Contract state isolation, nested calls, and resource limits."""

from __future__ import annotations

import pytest
from arne import contracts


class FuncExecutor:
    def __init__(self, fn):
        self._fn = fn

    def execute(self, request: contracts.Request) -> contracts.Outcome:
        return self._fn(request)


def _manager():
    manager = contracts.Manager("arne:devnet")
    abi = contracts.ABI(
        version=1,
        entrypoints=(
            contracts.Entrypoint(name="sum", args=("i64",), returns=("i64",)),
            contracts.Entrypoint(name="add", args=("i64",), returns=("i64",), mutating=True),
            contracts.Entrypoint(name="outer", mutating=True),
            contracts.Entrypoint(name="reenter", mutating=True),
            contracts.Entrypoint(name="big", mutating=True),
        ),
    )
    codes = [manager.deploy(name, name.encode(), abi, name) for name in ("a", "b")]
    a = manager.instantiate("alice", codes[0].hash, "a", 1, b"a0")
    b = manager.instantiate("alice", codes[1].hash, "b", 1, b"b0")
    return manager, a, b


def test_state_isolation() -> None:
    manager, a, b = _manager()
    seen: list[bytes] = []

    def run(request: contracts.Request) -> contracts.Outcome:
        seen.append(request.state)
        return contracts.Outcome(output=1, gas_used=10, state=b"a1")

    manager.executor = FuncExecutor(run)
    manager.execute("bob", a.address, 1, "add", 100, 1)
    assert seen == [b"a0"]
    assert manager._contracts[a.address].state == b"a1"
    assert manager._contracts[b.address].state == b"b0"


def test_nested_call_commits_both_states() -> None:
    manager, a, b = _manager()

    def run(request: contracts.Request) -> contracts.Outcome:
        if request.contract == a.address:
            return contracts.Outcome(
                gas_used=10,
                state=b"a1",
                calls=(contracts.Call(b.address, "add", (2,)),),
            )
        return contracts.Outcome(output=request.args[0], gas_used=5, state=b"b1")

    manager.executor = FuncExecutor(run)
    out = manager.execute("bob", a.address, 1, "outer", 100)
    assert out.gas_used == 15
    assert manager._contracts[a.address].state == b"a1"
    assert manager._contracts[b.address].state == b"b1"


def test_nested_failure_rolls_back_every_write() -> None:
    manager, a, b = _manager()

    def run(request: contracts.Request) -> contracts.Outcome:
        if request.contract == b.address:
            return contracts.Outcome(state=b"b1")
        return contracts.Outcome(state=b"a1", calls=(contracts.Call(b.address, "add"),))

    def fail(request: contracts.Request) -> contracts.Outcome:
        if request.contract == b.address:
            raise contracts.ContractError("inner_boom")
        return run(request)

    manager.executor = FuncExecutor(fail)
    with pytest.raises(contracts.ContractError):
        manager.execute("bob", a.address, 1, "outer", 100)
    assert manager._contracts[a.address].state == b"a0"
    assert manager._contracts[b.address].state == b"b0"


def test_reentrancy_rejected() -> None:
    manager, a, _ = _manager()
    manager.executor = FuncExecutor(
        lambda request: contracts.Outcome(calls=(contracts.Call(a.address, "reenter"),))
    )
    with pytest.raises(contracts.ContractError) as info:
        manager.execute("bob", a.address, 1, "reenter", 100)
    assert info.value.code == contracts.ERR_REENTRANT


def test_depth_limit() -> None:
    manager, a, _ = _manager()
    manager.executor = FuncExecutor(
        lambda request: contracts.Outcome(
            gas_used=1, calls=(contracts.Call(a.address, "sum", (1,)),)
        )
    )
    with pytest.raises(contracts.ContractError) as info:
        manager.execute("bob", a.address, 1, "sum", 1_000_000, 1)
    assert info.value.code == contracts.ERR_DEPTH


def test_state_limit() -> None:
    manager, a, _ = _manager()
    manager.executor = FuncExecutor(
        lambda request: contracts.Outcome(state=b"x" * (contracts.MAX_STATE_BYTES + 1))
    )
    with pytest.raises(contracts.ContractError) as info:
        manager.execute("bob", a.address, 1, "big", 100)
    assert info.value.code == contracts.ERR_STATE_LIMIT
    assert manager._contracts[a.address].state == b"a0"


def test_nested_gas_budget() -> None:
    manager, a, b = _manager()

    def run(request: contracts.Request) -> contracts.Outcome:
        if request.contract == a.address:
            return contracts.Outcome(gas_used=90, calls=(contracts.Call(b.address, "add"),))
        return contracts.Outcome(gas_used=20)

    manager.executor = FuncExecutor(run)
    with pytest.raises(contracts.ContractError) as info:
        manager.execute("bob", a.address, 1, "outer", 100)
    assert info.value.code == contracts.ERR_GAS
