package node

import (
	"sync"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
)

// TestConcurrentSimulationKeepsStateIntact: dry runs, mempool checks, and
// proposals apply a transaction and roll it back, so they must not overlap
// each other or readers. Run with -race.
func TestConcurrentSimulationKeepsStateIntact(t *testing.T) {
	const network = "arne:devnet"
	funder, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	faucet, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	genesis := DevnetGenesis(network, 1_700_000_000, funder, faucet)
	n, err := New(Config{
		Network: network, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: funder.Address, Faucet: faucet, FaucetAmount: 1_000_000, Devnet: true,
	}, genesis, storage.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().Unix())
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
		Type: protocol.TxTransfer, Signer: funder.Address, CreatedAt: now, ExpiresAt: now + 600,
		FeeAsset: protocol.NativeAsset(network), MaxFee: 10_000,
		Payload: map[string]any{"asset": protocol.NativeAsset(network), "to": faucet.Address, "amount": uint64(1)},
	}
	if err := tx.Sign(funder); err != nil {
		t.Fatal(err)
	}
	raw, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	root := n.Status().StateRoot

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				if r, err := n.Simulate(raw); err != nil || !r.Success {
					t.Errorf("simulate: %+v %v", r, err)
					return
				}
				if _, err := n.CheckRaw(raw, false); err != nil {
					t.Errorf("check: %v", err)
					return
				}
				n.PrepareTxs([][]byte{raw}, 10, 0)
				_ = n.Status()
			}
		}()
	}
	wg.Wait()
	if got := n.Status().StateRoot; got != root {
		t.Fatalf("state root changed: %s -> %s", root, got)
	}
}

// TestBlockPlanBuildsOnEarlierTransactions: a signer's consecutive
// transactions land in one block, and one that would fail only because of an
// earlier one in the same block is left out instead of charged.
func TestBlockPlanBuildsOnEarlierTransactions(t *testing.T) {
	const network = "arne:devnet"
	funder, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	faucet, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	genesis := DevnetGenesis(network, 1_700_000_000, funder, faucet)
	n, err := New(Config{
		Network: network, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: funder.Address, Faucet: faucet, FaucetAmount: 1_000_000, Devnet: true,
	}, genesis, storage.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	balance := n.state.Balance(funder.Address, native)
	now := uint64(time.Now().Unix())
	send := func(nonce, amount uint64) string {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: protocol.TxTransfer, Signer: funder.Address, Nonce: nonce,
			CreatedAt: now, ExpiresAt: now + 600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": faucet.Address, "amount": amount},
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		hash, err := n.SubmitTx(raw)
		if err != nil {
			t.Fatalf("submit nonce %d: %v", nonce, err)
		}
		return hash
	}
	first := send(0, 10)
	second := send(1, 10)
	// Admitted against current state, but the first two leave too little.
	third := send(2, balance-3000)

	block, err := n.ProduceBlock(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(block.TxHashes) != 2 || block.TxHashes[0] != first || block.TxHashes[1] != second {
		t.Fatalf("block txs = %v, want [%s %s]", block.TxHashes, first[:8], second[:8])
	}
	for _, h := range block.TxHashes {
		if h == third {
			t.Fatal("a transaction that would fail was included")
		}
	}
	// It may still succeed after a top-up, so it waits in the pool...
	if got := n.Status().Mempool; got != 1 {
		t.Fatalf("mempool = %d, want the waiting transaction", got)
	}
	// ...until it expires.
	if _, err := n.ProduceBlock(now + 601); err != nil {
		t.Fatal(err)
	}
	if got := n.Status().Mempool; got != 0 {
		t.Fatalf("mempool = %d after expiry", got)
	}
}
