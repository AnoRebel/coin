package node

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
)

func persistentNode(t *testing.T, dir string, funder, faucet *protocol.KeyPair) *Node {
	t.Helper()
	const network = "arne:devnet"
	store, err := storage.OpenPebble(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(storage.SchemaVersion); err != nil {
		t.Fatal(err)
	}
	genesis := DevnetGenesis(network, 1_700_000_000, funder, faucet)
	n, err := New(Config{
		Network: network, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: funder.Address, Faucet: faucet, FaucetAmount: 1_000_000, Devnet: true,
	}, genesis, store)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	closeStore := func() { once.Do(func() { _ = store.Close() }) }
	t.Cleanup(closeStore)
	closers[n] = closeStore
	return n
}

// closers lets a test close a node's store before reopening the directory.
var closers = map[*Node]func(){}

// TestRestartFromChangeOnlyCommits: blocks persist only the keys they change,
// so a restart must rebuild exactly the state the node had.
func TestRestartFromChangeOnlyCommits(t *testing.T) {
	const network = "arne:devnet"
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	dir := t.TempDir()
	n := persistentNode(t, dir, funder, faucet)
	native := protocol.NativeAsset(network)
	now := uint64(time.Now().Unix())
	for i := uint64(0); i < 5; i++ {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: n.cfg.Chain,
			Type: protocol.TxTransfer, Signer: funder.Address, Nonce: i,
			CreatedAt: now, ExpiresAt: now + 600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": faucet.Address, "amount": 7 + i},
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, _ := protocol.Encode(tx.ToCBOR())
		if _, err := n.SubmitTx(raw); err != nil {
			t.Fatal(err)
		}
		if _, err := n.ProduceBlock(now + i + 1); err != nil {
			t.Fatal(err)
		}
	}
	want := n.Status()
	closers[n]()

	again := persistentNode(t, dir, funder, faucet)
	got := again.Status()
	if got.Halted != "" || got.Height != want.Height || got.StateRoot != want.StateRoot {
		t.Fatalf("after restart: %+v, want height %d root %s", got, want.Height, want.StateRoot)
	}
}

// TestHaltOnTamperedStateEntry: a damaged per-key state entry changes the
// state root, and the node refuses to run on it.
func TestHaltOnTamperedStateEntry(t *testing.T) {
	const network = "arne:devnet"
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	dir := t.TempDir()
	n := persistentNode(t, dir, funder, faucet)
	if _, err := n.ProduceBlock(uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	balance := "balance/" + funder.Address + "/" + protocol.NativeAsset(network)
	if err := n.store.SaveCommit(ledger.Block{Height: 1, StateRoot: n.Status().StateRoot}, map[string][]byte{
		balance: {0, 0, 0, 0, 0, 0, 0, 1},
	}); err != nil {
		t.Fatal(err)
	}
	closers[n]()
	again := persistentNode(t, dir, funder, faucet)
	if !strings.Contains(again.Status().Halted, "state-root divergence") {
		t.Fatalf("halted = %q", again.Status().Halted)
	}
}
