//go:build !wasmtime

package wasm

// New reports that this build has no WebAssembly runtime.
func New() (*Engine, error) { return nil, ErrUnavailable }

// Engine is a compile host. The stub never yields one.
type Engine struct{}

// Module is a compiled module. The stub never yields one.
type Module struct{}
