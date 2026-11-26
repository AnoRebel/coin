package ledger

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

// TestFailedTransactionPaysFee: an admitted transaction that fails in
// execution pays its fee and uses its nonce, and nothing else changes.
func TestFailedTransactionPaysFee(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	before := f.state.Balance(f.bob.Address, native)
	aliceBefore := f.state.Balance(f.alice.Address, native)
	overdraw := f.tx(t, f.bob, protocol.TxTransfer, map[string]any{
		"asset": native, "to": f.alice.Address, "amount": before * 2,
	}, 0)

	sim := f.state.SimulateTx(overdraw, 1_700_000_100, 1)
	if sim.Success || sim.Code != CodeInsufficientFunds || sim.Fee == 0 {
		t.Fatalf("simulation = %+v", sim)
	}
	if f.state.Balance(f.bob.Address, native) != before {
		t.Fatal("simulation changed state")
	}

	r := f.state.ApplyTx(overdraw, 1_700_000_100, 1)
	if r.Success || r.Code != CodeInsufficientFunds || r.Fee != sim.Fee || len(r.Events) != 0 {
		t.Fatalf("receipt = %+v", r)
	}
	if got := f.state.Balance(f.bob.Address, native); got != before-r.Fee {
		t.Fatalf("bob = %d, want %d", got, before-r.Fee)
	}
	if got := f.state.Balance(f.alice.Address, native); got != aliceBefore {
		t.Fatalf("alice = %d, want unchanged %d", got, aliceBefore)
	}
	if err := f.state.CheckConservation(native); err != nil {
		t.Fatal(err)
	}

	// The same failing transaction cannot be included again for free.
	again := f.state.ApplyTx(overdraw, 1_700_000_101, 2)
	if again.Success || again.Code != CodeBadNonce || again.Fee != 0 {
		t.Fatalf("replay = %+v", again)
	}

	// A transaction that fails admission is still free.
	poor := f.tx(t, f.bob, protocol.TxTransfer, map[string]any{
		"asset": native, "to": f.alice.Address, "amount": uint64(1),
	}, 7)
	if r := f.state.ApplyTx(poor, 1_700_000_102, 3); r.Success || r.Code != CodeBadNonce || r.Fee != 0 {
		t.Fatalf("bad nonce = %+v", r)
	}
	if got := f.state.Balance(f.bob.Address, native); got != before-sim.Fee {
		t.Fatalf("admission failure charged: bob = %d", got)
	}
}

// TestCheckTxLeavesStateUntouched: the mempool check runs execution inside
// an inner section and must not leave any write behind.
func TestCheckTxLeavesStateUntouched(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	root := f.state.Root()
	ok := f.tx(t, f.alice, protocol.TxTransfer, map[string]any{
		"asset": native, "to": f.bob.Address, "amount": uint64(5),
	}, 0)
	if err := f.state.CheckTx(ok, 1_700_000_100); err != nil {
		t.Fatal(err)
	}
	if f.state.Root() != root {
		t.Fatal("CheckTx changed the state root")
	}
}

// requireOnlyFeeCharged checks that a failed transaction changed nothing but
// its fee and nonce: the signer's nonce went up by one, its fee-asset balance
// went down by exactly the fee, and the fee reached the pools or was burned.
func requireOnlyFeeCharged(t *testing.T, s *State, before map[string][]byte, r Receipt, signer string) {
	t.Helper()
	if r.Success || r.Fee == 0 {
		t.Fatalf("expected a failed, charged receipt: %+v", r)
	}
	after := s.Snapshot()
	allowed := func(key string) bool {
		return key == fmt.Sprintf(kNonce, signer) ||
			key == fmt.Sprintf(kAuth, signer) ||
			key == fmt.Sprintf(kBalance, signer, r.FeeAsset) ||
			strings.HasPrefix(key, "pool/") ||
			strings.HasPrefix(key, "burned/")
	}
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		if !bytes.Equal(before[k], after[k]) && !allowed(k) {
			t.Fatalf("failed transaction changed %s", k)
		}
	}
	balance := fmt.Sprintf(kBalance, signer, r.FeeAsset)
	if got, want := decodeUintOrZero(after[balance]), decodeUintOrZero(before[balance])-r.Fee; got != want {
		t.Fatalf("signer fee balance = %d, want %d", got, want)
	}
	nonce := fmt.Sprintf(kNonce, signer)
	if got, want := decodeUintOrZero(after[nonce]), decodeUintOrZero(before[nonce])+1; got != want {
		t.Fatalf("signer nonce = %d, want %d", got, want)
	}
}

func decodeUintOrZero(raw []byte) uint64 {
	if raw == nil {
		return 0
	}
	return decodeUint(raw)
}
