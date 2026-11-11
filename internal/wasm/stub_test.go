//go:build !wasmtime

package wasm

import (
	"errors"
	"testing"
)

// TestStubUnavailable keeps the default build honest: without the wasmtime
// tag the runtime must refuse to start rather than silently do nothing.
func TestStubUnavailable(t *testing.T) {
	if _, err := New(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}
