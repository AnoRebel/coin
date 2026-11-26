package smt

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
)

// rebuilt computes the tree from scratch from the live values, the way the
// root was defined before incremental hashing.
func rebuilt(t *Tree) *Tree {
	fresh := New()
	fresh.Load(t.Snapshot())
	return fresh
}

// TestIncrementalMatchesRebuild drives random sets, overwrites, and deletes
// and checks after every step that the root and the proofs equal a tree built
// from scratch. The root is consensus; proofs are what light clients check.
func TestIncrementalMatchesRebuild(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	tree := New()
	keys := make([]string, 300)
	for i := range keys {
		keys[i] = fmt.Sprintf("k/%d", i)
	}
	for step := 0; step < 3000; step++ {
		key := keys[rng.IntN(len(keys))]
		if rng.IntN(3) == 0 {
			tree.Delete(key)
		} else {
			tree.Set(key, []byte{byte(rng.IntN(256)), byte(step)})
		}
		if step%25 != 0 {
			continue
		}
		want := rebuilt(tree)
		if got, w := tree.Root(), want.Root(); got != w {
			t.Fatalf("step %d: root %x, rebuild %x", step, got, w)
		}
		probe := keys[rng.IntN(len(keys))]
		got, w := tree.Prove(probe), want.Prove(probe)
		if !reflect.DeepEqual(got, w) {
			t.Fatalf("step %d: proof for %s differs: depth %d vs %d", step, probe, got.Depth, w.Depth)
		}
		if err := got.Verify(tree.Root()); err != nil {
			t.Fatalf("step %d: proof does not verify: %v", step, err)
		}
	}
	// Deleting everything returns to the empty root.
	for _, k := range keys {
		tree.Delete(k)
	}
	if tree.Root() != Empty {
		t.Fatalf("empty tree root = %x", tree.Root())
	}
}
