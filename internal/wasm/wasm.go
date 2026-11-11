// Package wasm hosts the deterministic WebAssembly contract runtime.
//
// The runtime is optional. A build without the `wasmtime` tag returns
// ErrUnavailable; contracts are not part of the base node yet.
package wasm

import "errors"

var (
	// ErrUnavailable means this build has no WebAssembly runtime.
	ErrUnavailable = errors.New("wasm: runtime not built (use -tags wasmtime)")
	// ErrOutOfFuel means the call exceeded its fuel limit.
	ErrOutOfFuel = errors.New("wasm: out of fuel")
	// ErrExport means the module has no such function export.
	ErrExport = errors.New("wasm: export not found")
	// ErrTrap wraps a non-fuel WebAssembly trap.
	ErrTrap = errors.New("wasm: trap")
)

const (
	// DefaultFuel is the per-call fuel limit when Limits.Fuel is zero.
	DefaultFuel uint64 = 10_000_000
	// DefaultMemoryBytes caps each instance's linear memory at 16 MiB.
	DefaultMemoryBytes int64 = 16 << 20
	// DefaultTableElements caps each instance's tables at 10,000 entries.
	DefaultTableElements int64 = 10_000
)

// Limits bounds one module call. Zero fields take the package defaults.
type Limits struct {
	Fuel             uint64 `json:"fuel"`
	MaxMemoryBytes   int64  `json:"max_memory_bytes,omitempty"`
	MaxTableElements int64  `json:"max_table_elements,omitempty"`
}

// Result is one call's return value and the fuel it consumed.
type Result struct {
	Value    int64  `json:"value"`
	FuelUsed uint64 `json:"fuel_used"`
}

func (l Limits) fuel() uint64 {
	if l.Fuel == 0 {
		return DefaultFuel
	}
	return l.Fuel
}

func (l Limits) memory() int64 {
	if l.MaxMemoryBytes <= 0 {
		return DefaultMemoryBytes
	}
	return l.MaxMemoryBytes
}

func (l Limits) tables() int64 {
	if l.MaxTableElements <= 0 {
		return DefaultTableElements
	}
	return l.MaxTableElements
}
