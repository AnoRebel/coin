"""Differential CBOR checker used by the Go test suite.

Reads JSON lines with a hex-encoded frame and an optional kind, decodes the
frame with the Python implementation, and writes the re-encoded hex (plus the
transaction hash for transaction frames). The Go side compares those results
with its own encoder, so any divergence fails the build.
"""

from __future__ import annotations

import argparse
import json
import sys
from typing import Any

from . import cbor, contracts, ledger, templates, types
from . import governance as gov


def _check(record: dict[str, Any]) -> dict[str, Any]:
    if record.get("kind") == "state":
        return _check_state(record)
    if record.get("kind") == "governance":
        return _check_governance(record)
    if record.get("kind") == "contracts":
        return _check_contracts(record)
    if record.get("kind") == "templates":
        return _check_templates(record)
    data = bytes.fromhex(record["hex"])
    value = cbor.decode(data)
    if record.get("kind") == "tx":
        tx = types.Tx.from_cbor(value)
        return {"hex": cbor.encode(tx.to_cbor()).hex(), "hash": tx.hash()}
    return {"hex": cbor.encode(value).hex()}


def _check_state(record: dict[str, Any]) -> dict[str, Any]:
    state = ledger.State.from_snapshot(
        record["network"], record["chain"], ledger.default_params(),
        {key: bytes.fromhex(value) for key, value in record["snapshot"].items()},
    )
    roots: list[str] = []
    receipts: list[dict[str, Any]] = []
    for raw in record["txs"]:
        tx = types.Tx.from_cbor(cbor.decode(bytes.fromhex(raw)))
        receipt = state.apply_tx(tx, record["now"], record["height"])
        roots.append(state.root().hex())
        item: dict[str, Any] = {"success": receipt.success, "fee": receipt.fee}
        if not receipt.success:
            item["code"] = receipt.code
        receipts.append(item)
    for at in record.get("advances") or []:
        state.advance_governance(at)
        roots.append(state.root().hex())
    result: dict[str, Any] = {"roots": roots, "receipts": receipts}
    proposals = state.governance().proposals
    if proposals:
        result["proposal_status"] = {
            pid: proposals[pid].status for pid in sorted(proposals)
        }
    return result


def _check_governance(record: dict[str, Any]) -> dict[str, Any]:
    spec = record["governance"]
    state = gov.new(spec["network"], gov.Params(**spec["params"]))
    applied: dict[str, Any] = {}
    registry = gov.Registry()

    def set_action(action: gov.Action, _proposal_: gov.Proposal) -> Any:
        name = action.params.get("name", "")
        value = action.params.get("value", 0)
        applied[name] = value
        return lambda: applied.pop(name, None)

    def fail_action(_action: gov.Action, _proposal_: gov.Proposal) -> Any:
        raise RuntimeError("boom")

    registry.register("set", set_action)
    registry.register("fail", fail_action)
    errors: list[str] = []
    changed: list[list[str]] = []
    for op in spec["ops"]:
        kind = op["op"]
        try:
            if kind == "submit":
                gov.submit(
                    state,
                    _proposal_input(op["proposal"]),
                    op["total_power"],
                    op["now"],
                )
            elif kind == "advance":
                changed.append(gov.advance(state, op["now"]))
            elif kind == "vote":
                gov.vote(
                    state, op["id"], op["voter"], op["option"],
                    op["weight"], op["now"],
                )
            elif kind == "queue":
                gov.queue(state, op["id"], op["now"])
            elif kind == "execute":
                gov.execute(state, op["id"], op["now"], registry)
            elif kind == "cancel":
                gov.cancel(state, op["id"], op["actor"], op["now"])
            else:
                raise ValueError(f"unknown governance op {kind}")
            errors.append("")
        except gov.GovernanceError as exc:
            errors.append(exc.code)
        except Exception:  # noqa: BLE001 - handler failures are a verdict
            errors.append("failed")
    proposals = []
    for pid in sorted(state.proposals):
        proposal = state.proposals[pid]
        proposals.append(
            {
                "id": proposal.id,
                "status": proposal.status,
                "yes": proposal.yes,
                "no": proposal.no,
                "abstain": proposal.abstain,
                "timelock_end": proposal.timelock_end,
                "refunded": proposal.refunded,
                "execution_error": proposal.execution_error,
            }
        )
    return {
        "proposals": proposals,
        "errors": errors,
        "changed": changed,
        "applied": [f"{key}={value}" for key, value in sorted(applied.items())],
    }


def _check_contracts(record: dict[str, Any]) -> dict[str, Any]:
    spec = record["contracts"]
    manager = contracts.Manager(spec["network"])
    manager.executor = _ScriptExecutor()
    results: list[dict[str, Any]] = []
    for op in spec["ops"]:
        try:
            results.append(_contract_op(manager, op))
        except contracts.ContractError as exc:
            results.append({"error": exc.code})
    snapshot: dict[str, Any] = {}
    for address in spec["addresses"]:
        contract = manager.contract(address)
        if contract is None:
            snapshot[address] = {"missing": True}
            continue
        snapshot[address] = {
            "state": contract.state.hex(),
            "code_hash": contract.code_hash,
            "abi_version": contract.abi.version,
            "storage_version": contract.storage_version,
            "frozen": contract.frozen,
        }
    result: dict[str, Any] = {"results": results, "snapshot": snapshot}
    receipts = manager.receipts()
    if receipts:
        result["receipts"] = [_receipt_output(receipt) for receipt in receipts]
    return result


def _abi_input(data: dict[str, Any]) -> contracts.ABI:
    return contracts.ABI(
        version=data["version"],
        entrypoints=tuple(
            contracts.Entrypoint(
                name=entry["name"],
                args=tuple(entry.get("args") or ()),
                returns=tuple(entry.get("returns") or ()),
                mutating=bool(entry.get("mutating", False)),
            )
            for entry in data.get("entrypoints") or ()
        ),
        events=tuple(data.get("events") or ()),
    )


def _contract_view(contract: contracts.Contract) -> dict[str, Any]:
    return {
        "address": contract.address,
        "code_hash": contract.code_hash,
        "abi_version": contract.abi.version,
        "storage_version": contract.storage_version,
        "frozen": contract.frozen,
    }


def _contract_op(manager: contracts.Manager, op: dict[str, Any]) -> dict[str, Any]:
    kind = op["op"]
    if kind == "deploy":
        code = manager.deploy(
            op["actor"],
            bytes.fromhex(op.get("wasm", "")),
            _abi_input(op["abi"]),
            op.get("authority", ""),
        )
        return {"hash": code.hash}
    if kind == "instantiate":
        contract = manager.instantiate(
            op["actor"],
            op["code_hash"],
            op["salt"],
            op["abi_version"],
            bytes.fromhex(op.get("initial", "")),
        )
        return _contract_view(contract)
    if kind == "execute":
        outcome = manager.execute(
            op["actor"],
            op["address"],
            op["abi_version"],
            op["entrypoint"],
            op["gas"],
            *op.get("args", ()),
        )
        state = outcome.state
        assert state is not None
        return {
            "output": outcome.output,
            "gas": outcome.gas_used,
            "state": state.hex(),
            **_event_output(outcome.events),
        }
    if kind == "query":
        return {
            "output": manager.query(
                op["actor"],
                op["address"],
                op["abi_version"],
                op["entrypoint"],
                *op.get("args", ()),
            )
        }
    if kind == "migrate":
        contract = manager.migrate(
            op["actor"],
            op["address"],
            op["code_hash"],
            _abi_input(op["abi"]),
            op["storage_version"],
            op.get("note", ""),
        )
        return _contract_view(contract)
    if kind == "freeze":
        return _contract_view(
            manager.freeze(op["actor"], op["address"], op.get("reason", ""))
        )
    raise ValueError(f"unknown contract op {kind}")


class _ScriptExecutor(contracts.Executor):
    """Deterministic stand-in for the wasm runtime, mirrored by the Go test."""

    def execute(self, request: contracts.Request) -> contracts.Outcome:
        program = request.wasm.decode()
        if program.startswith("add"):
            return contracts.Outcome(
                output=sum(request.args),
                gas_used=10,
                state=request.state + b"a",
            )
        if program.startswith("set"):
            return contracts.Outcome(
                output=len(request.args),
                gas_used=5,
                state=request.state + bytes(a & 0xFF for a in request.args),
            )
        if program.startswith("query"):
            return contracts.Outcome(output=len(request.state), gas_used=1)
        if program == "forward":
            return contracts.Outcome(
                gas_used=5,
                calls=(contracts.Call(request.state.decode(), "add", tuple(request.args)),),
            )
        if program.startswith("emit"):
            return contracts.Outcome(
                gas_used=7,
                state=request.state + b"e",
                events=(contracts.Event("", "changed", (len(request.args),)),),
            )
        if program == "forward_write":
            target = request.state.decode()
            return contracts.Outcome(
                gas_used=5,
                state=request.state + b"w",
                calls=(contracts.Call(target, "set", tuple(request.args)),),
            )
        if program == "burn":
            return contracts.Outcome(gas_used=request.gas)
        raise contracts.ContractError("unknown_program")


def _check_templates(record: dict[str, Any]) -> dict[str, Any]:
    cases = []
    for case in record["templates"]["cases"]:
        try:
            template, creation = templates.new(
                case["network"],
                case["kind"],
                _params_input(case["params"]),
                case["height"],
            )
        except templates.TemplateError as exc:
            cases.append({"error": exc.code})
            continue
        steps = []
        for raw in case["actions"]:
            action = templates.Action(raw["name"], raw["actor"], raw["height"])
            try:
                steps.append({"effects": template.apply(action).to_dict()})
            except templates.TemplateError as exc:
                steps.append({"error": exc.code})
        cases.append(
            {
                "id": template.id,
                "creation": creation.to_dict(),
                "steps": steps,
                "final": _final_state(template),
            }
        )
    return {"cases": cases}


def _final_state(template: templates.Template) -> dict[str, Any]:
    state: dict[str, Any] = {
        "status": template.status,
        "locked": template.locked,
        "charged": template.charged,
        "rounds": template.rounds,
    }
    if template.approvals:
        state["approvals"] = list(template.approvals)
    return state


def _params_input(data: dict[str, Any]) -> templates.Params:
    values = dict(data)
    values["owners"] = tuple(data.get("owners") or ())
    values["recipients"] = tuple(
        templates.Recipient(payee=item["payee"], amount=item["amount"])
        for item in data.get("recipients") or ()
    )
    return templates.Params(**values)


def _event_output(events: tuple[contracts.Event, ...]) -> dict[str, Any]:
    if not events:
        return {}
    return {
        "events": [
            {"contract": event.contract, "name": event.name, "args": list(event.args)}
            for event in events
        ]
    }


def _receipt_output(receipt: contracts.Receipt) -> dict[str, Any]:
    item: dict[str, Any] = {
        "seq": receipt.seq,
        "contract": receipt.contract,
        "entrypoint": receipt.entrypoint,
        "actor": receipt.actor,
        "output": receipt.output,
        "gas_used": receipt.gas_used,
    }
    if receipt.events:
        item["events"] = [
            {"contract": event.contract, "name": event.name, "args": list(event.args)}
            for event in receipt.events
        ]
    return item


def _proposal_input(data: dict[str, Any]) -> gov.Proposal:
    return gov.Proposal(
        kind=data["kind"],
        proposer=data["proposer"],
        nonce=data["nonce"],
        actions=[
            gov.Action(type=action["type"], params=dict(action.get("params") or {}))
            for action in data["actions"]
        ],
        deposit=data["deposit"],
        activation_height=data["activation_height"],
        title=data.get("title", ""),
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="arne.diffcheck")
    parser.add_argument("corpus", help="JSON-lines corpus written by the Go test")
    args = parser.parse_args(argv)
    with open(args.corpus, encoding="utf-8") as corpus:
        for line in corpus:
            record = json.loads(line)
            try:
                result = _check(record)
            except Exception as exc:  # noqa: BLE001 - the Go side wants a verdict
                result = {"reject": str(exc)}
            sys.stdout.write(json.dumps(result, separators=(",", ":")) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
