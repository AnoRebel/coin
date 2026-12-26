package safemath

import (
	"math"
	"math/big"
	"math/rand"
	"testing"
)

func TestMulDivEdges(t *testing.T) {
	cases := []struct {
		a, b, d uint64
		want    uint64
		ok      bool
	}{
		{1, 1, 0, 0, false},
		{math.MaxUint64, 2, 1, 0, false},
		{math.MaxUint64, math.MaxUint64, math.MaxUint64, math.MaxUint64, true},
		{math.MaxUint64, math.MaxUint64, 1, 0, false},
		{1e17, 5000, 10_000, 5e16, true},
		{math.MaxUint64, 1, math.MaxUint64, 1, true},
	}
	for _, c := range cases {
		got, ok := MulDiv(c.a, c.b, c.d)
		if ok != c.ok || got != c.want {
			t.Fatalf("MulDiv(%d,%d,%d) = %d,%v; want %d,%v", c.a, c.b, c.d, got, ok, c.want, c.ok)
		}
	}
}

func TestCmpMulEdges(t *testing.T) {
	if got := CmpMul(math.MaxUint64, math.MaxUint64, math.MaxUint64, math.MaxUint64); got != 0 {
		t.Fatalf("equal max products: %d", got)
	}
	if got := CmpMul(math.MaxUint64, 2, 1, math.MaxUint64); got <= 0 {
		t.Fatalf("max*2 should exceed max: %d", got)
	}
	if got := CmpMul(1e16, 10_000, 5e16, 2000); got != 0 {
		t.Fatalf("exact quorum comparison: %d", got)
	}
}

func TestAddEdges(t *testing.T) {
	if _, ok := Add(math.MaxUint64, 1); ok {
		t.Fatal("MaxUint64 + 1 should overflow")
	}
	if got, ok := Add(math.MaxUint64-1, 1); !ok || got != math.MaxUint64 {
		t.Fatalf("MaxUint64-1 + 1 = %d,%v", got, ok)
	}
}

func TestMulDivRandomAgainstBig(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 10_000; i++ {
		a, b, d := rng.Uint64(), rng.Uint64(), rng.Uint64()
		if i%7 == 0 {
			d = rng.Uint64()%10_000 + 1
		}
		want := new(big.Int).Mul(new(big.Int).SetUint64(a), new(big.Int).SetUint64(b))
		want.Quo(want, new(big.Int).SetUint64(d))
		got, ok := MulDiv(a, b, d)
		if want.IsUint64() {
			if !ok || got != want.Uint64() {
				t.Fatalf("MulDiv(%d,%d,%d) = %d,%v; want %d,true", a, b, d, got, ok, want.Uint64())
			}
		} else if ok {
			t.Fatalf("MulDiv(%d,%d,%d) = %d,true; want overflow", a, b, d, got)
		}
	}
}

func TestCmpMulRandomAgainstBig(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 10_000; i++ {
		a, b, c, d := rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()
		left := new(big.Int).Mul(new(big.Int).SetUint64(a), new(big.Int).SetUint64(b))
		right := new(big.Int).Mul(new(big.Int).SetUint64(c), new(big.Int).SetUint64(d))
		want := left.Cmp(right)
		if got := CmpMul(a, b, c, d); got != want {
			t.Fatalf("CmpMul(%d,%d,%d,%d) = %d; want %d", a, b, c, d, got, want)
		}
	}
}
