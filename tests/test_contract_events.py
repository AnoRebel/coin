"""Contract events, receipts, and receipt indexes."""

from __future__ import annotations

import pytest
from arne import contracts

ABI = contracts.ABI(
    version=1,
    entrypoints=(
        contracts.Entrypoint("emit", mutating=True),
        contracts.Entrypoint("nested", mutating=True),
        contracts.Entrypoint("bad", mutating=True),
        contracts.Entrypoint("view"),
    ),
    events=("Transfer", "Note"),
)


class EventExecutor:
    def __init__(self, target: str = "") -> None:
        self.target = target

    def execute(self, request: contracts.Request) -> contracts.Outcome:
        match request.entrypoint:
            case "emit":
                return contracts.Outcome(
                    output=1,
                    gas_used=10,
                    state=b"changed",
                    events=(
                        contracts.Event("", "Transfer", (1, 2)),
                        contracts.Event("", "Transfer", (3, 4)),
                    ),
                )
            case "nested":
                return contracts.Outcome(
                    gas_used=5,
                    calls=(contracts.Call(self.target, "emit"),),
                    events=(contracts.Event("", "Note", (9,)),),
                )
            case "bad":
                return contracts.Outcome(
                    gas_used=5,
                    state=b"bad",
                    events=(contracts.Event("", "Ghost"),),
                )
            case _:
                return contracts.Outcome(output=7, gas_used=1)


def _manager() -> tuple[contracts.Manager, contracts.Contract, contracts.Contract]:
    manager = contracts.Manager("arne:devnet")
    codes = [manager.deploy(name, name.encode(), ABI, "") for name in ("a", "b")]
    a = manager.instantiate("alice", codes[0].hash, "a", 1)
    b = manager.instantiate("alice", codes[1].hash, "b", 1)
    return manager, a, b


def test_receipt_records_events_and_indexes() -> None:
    manager, a, _ = _manager()
    manager.executor = EventExecutor()
    manager.execute("bob", a.address, 1, "emit", 100)
    receipts = manager.receipts()
    assert len(receipts) == 1
    receipt = receipts[0]
    assert (receipt.seq, receipt.contract, receipt.entrypoint) == (1, a.address, "emit")
    assert (receipt.actor, receipt.output, receipt.gas_used) == ("bob", 1, 10)
    assert [event.contract for event in receipt.events] == [a.address, a.address]
    # Two same-named events index the receipt once.
    assert manager.receipts("", "Transfer") == receipts
    assert manager.receipts(a.address) == receipts
    assert manager.receipts(a.address, "Note") == []


def test_nested_events_are_attributed_and_collected() -> None:
    manager, a, b = _manager()
    manager.executor = EventExecutor(b.address)
    outcome = manager.execute("bob", a.address, 1, "nested", 100)
    assert [(e.contract, e.name) for e in outcome.events] == [
        (a.address, "Note"),
        (b.address, "Transfer"),
        (b.address, "Transfer"),
    ]
    assert manager.receipts("", "Note")[0].contract == a.address
    assert manager.receipts(b.address) == []


def test_undeclared_event_rejects_call() -> None:
    manager, a, _ = _manager()
    manager.executor = EventExecutor()
    with pytest.raises(contracts.ContractError) as info:
        manager.execute("bob", a.address, 1, "bad", 100)
    assert info.value.code == contracts.ERR_EVENT
    assert manager.receipts() == []
    assert manager.contract(a.address).state == b""


def test_query_rejects_events_and_records_nothing() -> None:
    manager, a, _ = _manager()
    manager.executor = EventExecutor()
    assert manager.query("bob", a.address, 1, "view") == 7
    assert manager.receipts() == []

    class Ghost:
        def execute(self, request: contracts.Request) -> contracts.Outcome:
            return contracts.Outcome(gas_used=1, events=(contracts.Event("", "Ghost"),))

    manager.executor = Ghost()
    with pytest.raises(contracts.ContractError) as info:
        manager.query("bob", a.address, 1, "view")
    assert info.value.code == contracts.ERR_EVENT
