package smt

import (
	"fmt"
	"testing"
)

func benchRootAfterOneWrite(b *testing.B, n int) {
	t := New()
	for i := 0; i < n; i++ {
		t.Set(fmt.Sprintf("balance/acct%d/arce", i), []byte{1, 2, 3, 4, 5, 6, 7, 8})
	}
	t.Root()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t.Set("balance/acct0/arce", []byte{byte(i), 2, 3, 4, 5, 6, 7, 8})
		t.Root()
	}
}

func BenchmarkRoot1k(b *testing.B)   { benchRootAfterOneWrite(b, 1_000) }
func BenchmarkRoot10k(b *testing.B)  { benchRootAfterOneWrite(b, 10_000) }
func BenchmarkRoot100k(b *testing.B) { benchRootAfterOneWrite(b, 100_000) }
