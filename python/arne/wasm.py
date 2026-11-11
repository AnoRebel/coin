"""Deterministic WebAssembly runtime, matching the Go implementation.

The runtime is optional: importing this module works without the `wasmtime`
package, but `Engine()` raises :class:`WasmUnavailable`. Install the `wasm`
extra to enable it.

Fuel and resource limits are per call, and every call gets a fresh store and
instance, so a module cannot carry state between transactions. The engine
configuration disables threads, GC, exceptions, and the component model, turns
off parallel compilation, canonicalises NaNs, and caps the wasm stack at 1 MiB.
"""

from __future__ import annotations

from dataclasses import dataclass

try:  # pragma: no cover - exercised only without the extra
    import wasmtime
except ImportError:  # pragma: no cover
    wasmtime = None

DEFAULT_FUEL = 10_000_000
DEFAULT_MEMORY_BYTES = 16 << 20
DEFAULT_TABLE_ELEMENTS = 10_000
MAX_WASM_STACK = 1 << 20


class WasmError(Exception):
    """Base class for runtime errors."""


class WasmUnavailable(WasmError):
    """The `wasmtime` package is not installed."""


class CompileError(WasmError):
    """The module is not valid WebAssembly."""


class OutOfFuel(WasmError):
    """The call exceeded its fuel limit."""


class ExportNotFound(WasmError):
    """The module has no such function export."""


class Trap(WasmError):
    """The module trapped for a reason other than fuel."""


@dataclass(frozen=True)
class Limits:
    """Bounds for one call. Zero values take the package defaults."""

    fuel: int = DEFAULT_FUEL
    memory_bytes: int = DEFAULT_MEMORY_BYTES
    table_elements: int = DEFAULT_TABLE_ELEMENTS


@dataclass(frozen=True)
class Result:
    """One call's return value and the fuel it consumed."""

    value: int
    fuel_used: int


def _config() -> wasmtime.Config:
    if wasmtime is None:
        raise WasmUnavailable("wasm: runtime not built (install the 'wasm' extra)")
    cfg = wasmtime.Config()
    cfg.consume_fuel = True
    cfg.parallel_compilation = False
    cfg.cranelift_debug_verifier = False
    cfg.cranelift_nan_canonicalization = True
    cfg.debug_info = False
    cfg.epoch_interruption = False
    cfg.wasm_threads = False
    cfg.wasm_component_model = False
    cfg.wasm_gc = False
    cfg.wasm_exceptions = False
    cfg.wasm_relaxed_simd_deterministic = True
    cfg.max_wasm_stack = MAX_WASM_STACK
    return cfg


def _translate(exc: wasmtime.Trap) -> WasmError:
    if exc.trap_code == wasmtime.TrapCode.OUT_OF_FUEL:
        return OutOfFuel(exc.message or "out of fuel")
    return Trap(exc.message or "trap")


class Engine:
    """Compiles modules once and shares them across calls."""

    def __init__(self) -> None:
        cfg = _config()
        self._engine = wasmtime.Engine(cfg)

    def compile(self, wasm: bytes) -> Module:
        try:
            inner = wasmtime.Module(self._engine, wasm)
        except wasmtime.WasmtimeError as exc:
            raise CompileError(str(exc)) from exc
        return Module(self._engine, inner)


class Module:
    """A compiled module. Each call instantiates it from its initial state."""

    def __init__(self, engine: wasmtime.Engine, inner: wasmtime.Module) -> None:
        self._engine = engine
        self._module = inner

    def call(self, export: str, *args: int, limits: Limits | None = None) -> Result:
        limits = limits or Limits()
        fuel = limits.fuel or DEFAULT_FUEL
        memory = limits.memory_bytes or DEFAULT_MEMORY_BYTES
        tables = limits.table_elements or DEFAULT_TABLE_ELEMENTS
        if fuel < 0 or memory < 0 or tables < 0:
            raise ValueError("wasm: limits must not be negative")
        store = wasmtime.Store(self._engine)
        store.set_limits(memory, tables, 1, 10, 1)
        store.set_fuel(fuel)
        try:
            instance = wasmtime.Instance(store, self._module, [])
        except wasmtime.Trap as exc:
            raise _translate(exc) from exc
        fn = instance.exports(store).get(export)
        if fn is None:
            raise ExportNotFound(export)
        try:
            value = fn(store, *args)
        except wasmtime.Trap as exc:
            raise _translate(exc) from exc
        return Result(value=value, fuel_used=fuel - store.get_fuel())
