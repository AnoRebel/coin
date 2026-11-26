package ledger

import (
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

// TestHeldTotalsTrackEveryWrite: the O(1) conservation check relies on running
// totals kept outside the tree. Successful, charged-failure, admission-failure,
// simulated, and mempool-checked transactions all write and roll back, and the
// totals must equal a full recount after each one.
func TestHeldTotalsTrackEveryWrite(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	rng := rand.New(rand.NewPCG(3, 4))
	people := []*protocol.KeyPair{f.alice, f.bob, f.carol}
	for step := 0; step < 300; step++ {
		from := people[rng.IntN(3)]
		to := people[rng.IntN(3)]
		var tx protocol.Tx
		switch rng.IntN(4) {
		case 0: // may overdraw: a charged failure
			tx = f.tx(t, from, protocol.TxTransfer, map[string]any{
				"asset": native, "to": to.Address, "amount": uint64(rng.IntN(300_000_000) + 1),
			}, 0)
		case 1: // atomic batch whose second item may fail
			tx = f.tx(t, from, protocol.TxBatch, map[string]any{"items": []any{
				map[string]any{"asset": native, "to": to.Address, "amount": uint64(5)},
				map[string]any{"asset": native, "to": to.Address, "amount": uint64(rng.IntN(300_000_000) + 1)},
			}}, 0)
		case 2: // a stale nonce: an admission failure
			tx = f.tx(t, from, protocol.TxTransfer, map[string]any{
				"asset": native, "to": to.Address, "amount": uint64(1),
			}, 1_000_000)
		default:
			tx = f.tx(t, from, protocol.TxTransfer, map[string]any{
				"asset": native, "to": to.Address, "amount": uint64(rng.IntN(1000) + 1),
			}, 0)
		}
		switch rng.IntN(3) {
		case 0:
			f.state.SimulateTx(tx, 1_700_000_100, 1)
		case 1:
			_ = f.state.CheckTx(tx, 1_700_000_100)
		default:
			f.state.ApplyTx(tx, 1_700_000_100, 1)
		}
		if got, want := f.state.held, f.state.recountHeld(); !reflect.DeepEqual(nonzero(got), nonzero(want)) {
			t.Fatalf("step %d: held %v, recount %v", step, got, want)
		}
	}
	if err := f.state.CheckAll(); err != nil {
		t.Fatal(err)
	}
	// A restored state starts from a recount and agrees too.
	restored, err := StateFromSnapshot(testNet, "arne-devnet-1", f.state.Params, f.state.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nonzero(restored.held), nonzero(f.state.held)) {
		t.Fatal("restored held totals differ")
	}
}

func nonzero(m map[string]uint64) map[string]uint64 {
	out := map[string]uint64{}
	for k, v := range m {
		if v != 0 {
			out[k] = v
		}
	}
	return out
}
