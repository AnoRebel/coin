package node

import (
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
)

// benchBlock measures producing a one-transfer block on a Pebble store whose
// state holds n extra accounts, so per-block cost that follows state size
// shows up.
func benchBlock(b *testing.B, n int) {
	const network = "arne:devnet"
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	genesis := DevnetGenesis(network, 1_700_000_000, funder, faucet)
	native := protocol.NativeAsset(network)
	for i := 0; i < n; i++ {
		kp, _, err := protocol.NewKeyPair(network)
		if err != nil {
			b.Fatal(err)
		}
		genesis.Allocations = append(genesis.Allocations, ledger.Allocation{Address: kp.Address, Asset: native, Amount: 1})
	}
	store, err := storage.OpenPebble(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(storage.SchemaVersion); err != nil {
		b.Fatal(err)
	}
	node, err := New(Config{
		Network: network, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: funder.Address, Faucet: faucet, FaucetAmount: 1, Devnet: true,
	}, genesis, store)
	if err != nil {
		b.Fatal(err)
	}
	now := uint64(time.Now().Unix())
	_ = node.Status() // hash the genesis state once, outside the timing
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: protocol.TxTransfer, Signer: funder.Address, Nonce: uint64(i),
			CreatedAt: now, ExpiresAt: now + 600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": faucet.Address, "amount": uint64(1)},
		}
		if err := tx.Sign(funder); err != nil {
			b.Fatal(err)
		}
		raw, _ := protocol.Encode(tx.ToCBOR())
		if _, err := node.SubmitTx(raw); err != nil {
			b.Fatal(err)
		}
		if _, err := node.ProduceBlock(now + uint64(i) + 1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBlock1k(b *testing.B)  { benchBlock(b, 1_000) }
func BenchmarkBlock50k(b *testing.B) { benchBlock(b, 50_000) }
