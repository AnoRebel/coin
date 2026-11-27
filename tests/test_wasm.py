"""Deterministic wasm runtime: shared vectors, limits, and failure modes."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

pytest.importorskip("wasmtime")

from arne import wasm

SPEC = Path(__file__).resolve().parent.parent / "spec" / "wasm"


def _vectors() -> dict:
    return json.loads((SPEC / "vectors.json").read_text(encoding="utf-8"))


def _compile(name: str) -> wasm.Module:
    return wasm.Engine().compile((SPEC / name).read_bytes())


def test_sum_vectors() -> None:
    vectors = _vectors()
    module = _compile(vectors["module"])
    for case in vectors["cases"]:
        result = module.call(
            vectors["export"],
            *case["args"],
            limits=wasm.Limits(fuel=vectors["fuel_limit"]),
        )
        assert (result.value, result.fuel_used) == (case["value"], case["fuel_used"])


def test_default_fuel() -> None:
    result = _compile("sum.wasm").call("sum", 0)
    assert (result.value, result.fuel_used) == (0, 6)


def test_out_of_fuel() -> None:
    module = _compile("sum.wasm")
    with pytest.raises(wasm.OutOfFuel):
        module.call("sum", 1000, limits=wasm.Limits(fuel=100))


def test_unknown_export() -> None:
    with pytest.raises(wasm.ExportNotFound):
        _compile("sum.wasm").call("nope", 1)


def test_trap() -> None:
    with pytest.raises(wasm.Trap):
        _compile("trap.wasm").call("boom")


def test_unavailable_without_wasmtime(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(wasm, "wasmtime", None)
    with pytest.raises(wasm.WasmUnavailable):
        wasm.Engine()
