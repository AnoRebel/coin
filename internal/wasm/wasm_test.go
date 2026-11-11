//go:build wasmtime

package wasm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type vector struct {
	Module    string `json:"module"`
	Export    string `json:"export"`
	FuelLimit uint64 `json:"fuel_limit"`
	Cases     []struct {
		Args     []int64 `json:"args"`
		Value    int64   `json:"value"`
		FuelUsed uint64  `json:"fuel_used"`
	} `json:"cases"`
}

func loadVector(t *testing.T) vector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "wasm", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func compileFixture(t *testing.T, engine *Engine, name string) *Module {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "wasm", name))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := engine.Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	return mod
}

// TestSumVectors pins the value and fuel of every shared vector. The Python
// suite reads the same file, so a drift between the runtimes fails one of them.
func TestSumVectors(t *testing.T) {
	v := loadVector(t)
	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}
	mod := compileFixture(t, engine, v.Module)
	for _, c := range v.Cases {
		res, err := mod.Call(v.Export, Limits{Fuel: v.FuelLimit}, c.Args...)
		if err != nil {
			t.Fatalf("%v: %v", c.Args, err)
		}
		if res.Value != c.Value || res.FuelUsed != c.FuelUsed {
			t.Fatalf("%v: value=%d fuel=%d, want value=%d fuel=%d",
				c.Args, res.Value, res.FuelUsed, c.Value, c.FuelUsed)
		}
	}
}

func TestDefaultFuel(t *testing.T) {
	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}
	mod := compileFixture(t, engine, "sum.wasm")
	res, err := mod.Call("sum", Limits{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != 0 || res.FuelUsed != 6 {
		t.Fatalf("value=%d fuel=%d, want 0/6", res.Value, res.FuelUsed)
	}
}

func TestOutOfFuel(t *testing.T) {
	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}
	mod := compileFixture(t, engine, "sum.wasm")
	_, err = mod.Call("sum", Limits{Fuel: 100}, 1000)
	if !errors.Is(err, ErrOutOfFuel) {
		t.Fatalf("err = %v, want ErrOutOfFuel", err)
	}
}

func TestUnknownExport(t *testing.T) {
	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}
	mod := compileFixture(t, engine, "sum.wasm")
	if _, err := mod.Call("nope", Limits{}, 1); !errors.Is(err, ErrExport) {
		t.Fatalf("err = %v, want ErrExport", err)
	}
}

func TestTrap(t *testing.T) {
	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}
	mod := compileFixture(t, engine, "trap.wasm")
	if _, err := mod.Call("boom", Limits{}); !errors.Is(err, ErrTrap) {
		t.Fatalf("err = %v, want ErrTrap", err)
	}
}
