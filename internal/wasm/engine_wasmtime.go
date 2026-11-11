//go:build wasmtime

package wasm

import (
	"errors"
	"fmt"

	"github.com/bytecodealliance/wasmtime-go/v50"
)

// Engine compiles and runs modules with a deterministic Wasmtime
// configuration: fuel metering on, no threads, no GC, no exceptions, no
// component model, parallel compilation off, NaN canonicalisation on, and a
// 1 MiB wasm stack. Fuel and limits are per call, so a module cannot carry
// state between transactions.
type Engine struct {
	inner *wasmtime.Engine
}

// Module is a compiled WebAssembly module. Reuse it across calls; each call
// gets a fresh store and instance.
type Module struct {
	inner  *wasmtime.Module
	engine *Engine
}

// New builds the engine. The only failure is an unavailable runtime, which is
// already excluded by the build tag, so the error keeps the API stable.
func New() (*Engine, error) {
	cfg := wasmtime.NewConfig()
	cfg.SetConsumeFuel(true)
	cfg.SetParallelCompilation(false)
	cfg.SetCraneliftDebugVerifier(false)
	cfg.SetCraneliftNanCanonicalization(true)
	cfg.SetDebugInfo(false)
	cfg.SetEpochInterruption(false)
	cfg.SetWasmThreads(false)
	cfg.SetWasmComponentModel(false)
	cfg.SetWasmGC(false)
	cfg.SetWasmExceptions(false)
	cfg.SetWasmRelaxedSIMDDeterministic(true)
	cfg.SetMaxWasmStack(1 << 20)
	return &Engine{inner: wasmtime.NewEngineWithConfig(cfg)}, nil
}

// Compile validates and compiles a wasm binary.
func (e *Engine) Compile(wasm []byte) (*Module, error) {
	m, err := wasmtime.NewModule(e.inner, wasm)
	if err != nil {
		return nil, err
	}
	return &Module{inner: m, engine: e}, nil
}

// Call instantiates the module in a fresh store, invokes export with the given
// i64 arguments, and reports the i64 result and the fuel it consumed. The
// instance is discarded, so every call starts from the module's initial state.
func (m *Module) Call(export string, limits Limits, args ...int64) (Result, error) {
	fuel := limits.fuel()
	store := wasmtime.NewStore(m.engine.inner)
	store.Limiter(limits.memory(), limits.tables(), 1, 10, 1)
	if err := store.SetFuel(fuel); err != nil {
		return Result{}, err
	}
	inst, err := wasmtime.NewInstance(store, m.inner, nil)
	if err != nil {
		return Result{}, trapErr(err)
	}
	fn := inst.GetFunc(store, export)
	if fn == nil {
		return Result{}, ErrExport
	}
	callArgs := make([]interface{}, len(args))
	for i, a := range args {
		callArgs[i] = a
	}
	out, err := fn.Call(store, callArgs...)
	if err != nil {
		return Result{}, trapErr(err)
	}
	left, err := store.GetFuel()
	if err != nil {
		return Result{}, err
	}
	value, ok := out.(int64)
	if !ok {
		return Result{}, fmt.Errorf("wasm: export %q returned %T, want int64", export, out)
	}
	return Result{Value: value, FuelUsed: fuel - left}, nil
}

func trapErr(err error) error {
	var trap *wasmtime.Trap
	if errors.As(err, &trap) {
		if code := trap.Code(); code != nil && *code == wasmtime.OutOfFuel {
			return fmt.Errorf("%w: %v", ErrOutOfFuel, err)
		}
		return fmt.Errorf("%w: %v", ErrTrap, err)
	}
	return err
}
