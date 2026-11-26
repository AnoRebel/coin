package ledger

import (
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

// benchTransfer measures one transfer against a state holding n extra
// accounts, so cost that grows with state size shows up.
func benchTransfer(b *testing.B, n int) {
	native := protocol.NativeAsset(testNet)
	alice, _, err := protocol.NewKeyPair(testNet)
	if err != nil {
		b.Fatal(err)
	}
	g := Genesis{
		Network: testNet, Chain: "arne-devnet-1", Time: 1_700_000_000, Params: DefaultParams(),
		Allocations: []Allocation{{Address: alice.Address, Asset: native, Amount: 1 << 50}},
		Pools:       map[string]map[string]uint64{PoolFeeSwap: {native: 1_000_000_000}},
	}
	for i := 0; i < n; i++ {
		kp, _, err := protocol.NewKeyPair(testNet)
		if err != nil {
			b.Fatal(err)
		}
		g.Allocations = append(g.Allocations, Allocation{Address: kp.Address, Asset: native, Amount: 1})
	}
	s, err := NewGenesis(g)
	if err != nil {
		b.Fatal(err)
	}
	to := g.Allocations[1].Address
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: testNet, Chain: "arne-devnet-1",
			Type: protocol.TxTransfer, Signer: alice.Address, Nonce: uint64(i),
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": to, "amount": uint64(1)},
		}
		if err := tx.Sign(alice); err != nil {
			b.Fatal(err)
		}
		if r := s.ApplyTx(tx, 1_700_000_100, 1); !r.Success {
			b.Fatalf("%s %s", r.Code, r.Error)
		}
	}
}

func BenchmarkTransfer1k(b *testing.B)  { benchTransfer(b, 1_000) }
func BenchmarkTransfer10k(b *testing.B) { benchTransfer(b, 10_000) }
func BenchmarkTransfer50k(b *testing.B) { benchTransfer(b, 50_000) }
