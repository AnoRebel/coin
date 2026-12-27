package node

import (
	"errors"
	"testing"
)

func TestProofGateBoundsFreeWork(t *testing.T) {
	var g ProofGate
	enter := func(signer string) func(bool) {
		t.Helper()
		done, err := g.Enter(signer)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	a, b := enter("a"), enter("b")
	if _, err := g.Enter("c"); !errors.Is(err, ErrProofsBusy) {
		t.Fatalf("third at once: %v", err)
	}
	a(true)
	b(false)
	if _, err := g.Enter("a"); !errors.Is(err, ErrProofsRefused) {
		t.Fatalf("after a refusal: %v", err)
	}
	enter("b")(false)
}
