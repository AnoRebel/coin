package smt

import (
	"fmt"
	"testing"
)

// TestPresentKeyCannotBeProvenAbsent covers both ways to forge an exclusion proof:
// dropping the value, and opening the terminal as the key's own leaf.
func TestPresentKeyCannotBeProvenAbsent(t *testing.T) {
	tr := New()
	for i := range 50 {
		tr.Set(fmt.Sprint("k", i), []byte("v"))
	}
	tr.Set("empty", nil)
	root := tr.Root()
	for i := range 50 {
		p := tr.Prove(fmt.Sprint("k", i))
		p.Value = nil
		if p.Verify(root) == nil {
			t.Fatal("value dropped: accepted")
		}
		p.LeafPath, p.LeafValue = KeyPath(p.Key), HashValue([]byte("v"))
		if p.Verify(root) == nil {
			t.Fatal("own leaf as another key: accepted")
		}
		absent := tr.Prove(fmt.Sprint("absent", i))
		if absent.Value != nil || absent.Verify(root) != nil {
			t.Fatalf("honest exclusion refused: %v", absent.Verify(root))
		}
		// An honest leaf cannot be reused for a key it does not neighbour.
		if absent.Terminal != Empty {
			absent.LeafPath[31] ^= 1
			if absent.Verify(root) == nil {
				t.Fatal("altered leaf accepted")
			}
		}
	}
	if p := tr.Prove("empty"); p.Value == nil || p.Verify(root) != nil {
		t.Fatal("a key with an empty value must be provable")
	}
}
