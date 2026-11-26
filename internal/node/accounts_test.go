package node

import (
	"testing"
	"time"

	"github.com/anorebel/coin/internal/protocol"
)

// TestAccountHistory covers the per-account index: it lists what an account
// signed (failed transactions included) and what names it, newest first, in
// pages, across both commit paths and a restart.
func TestAccountHistory(t *testing.T) {
	const network = "arne:devnet"
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	other, _, _ := protocol.NewKeyPair(network)
	dir := t.TempDir()
	n := persistentNode(t, dir, funder, faucet)
	native := protocol.NativeAsset(network)
	now := uint64(time.Now().Unix())
	transfer := func(nonce, amount uint64, to string) []byte {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: n.cfg.Chain,
			Type: protocol.TxTransfer, Signer: funder.Address, Nonce: nonce,
			CreatedAt: now, ExpiresAt: now + 600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": to, "amount": amount},
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, _ := protocol.Encode(tx.ToCBOR())
		return raw
	}
	// Three transfers through local production.
	for i := uint64(0); i < 3; i++ {
		if _, err := n.SubmitTx(transfer(i, 10+i, faucet.Address)); err != nil {
			t.Fatal(err)
		}
		if _, err := n.ProduceBlock(now + i + 1); err != nil {
			t.Fatal(err)
		}
	}
	// Through the consensus path: one that fails in execution (more than the
	// funder holds) and one to a third account.
	height := n.Status().Height
	block, receipts, err := n.FinalizeTxs([][]byte{
		transfer(3, 1<<62, other.Address), transfer(4, 5, other.Address),
	}, height+1, now+10, n.cfg.Proposer)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.CommitBlock(); err != nil {
		t.Fatal(err)
	}
	if len(receipts) != 2 || receipts[0].Success || !receipts[1].Success {
		t.Fatalf("receipts = %+v", receipts)
	}
	if got, ok := n.Block(block.Height); !ok || got.Height != block.Height {
		t.Fatal("a block committed through consensus is not listed")
	}

	check := func(n *Node) {
		t.Helper()
		all, next := n.AccountTxs(funder.Address, 100, nil)
		if len(all) != 5 || next != nil {
			t.Fatalf("funder history = %d entries, next %v", len(all), next)
		}
		if all[0].Hash != receipts[1].Hash || all[1].Hash != receipts[0].Hash || all[1].Success {
			t.Fatal("history is not newest first, or lost the failed transaction")
		}
		if all[0].Signer != funder.Address || all[0].Time != now+10 || all[0].Index != 1 {
			t.Fatalf("entry = %+v", all[0])
		}
		// Pages of two walk the same list.
		var paged []string
		var cursor *TxRef
		for {
			page, next := n.AccountTxs(funder.Address, 2, cursor)
			for _, entry := range page {
				paged = append(paged, entry.Hash)
			}
			if next == nil {
				break
			}
			cursor = next
		}
		if len(paged) != 5 {
			t.Fatalf("paged %d entries", len(paged))
		}
		for i := range paged {
			if paged[i] != all[i].Hash {
				t.Fatalf("page order differs at %d", i)
			}
		}
		// The recipient sees the transfers that reached it, not the failure.
		if got, _ := n.AccountTxs(faucet.Address, 100, nil); len(got) != 3 {
			t.Fatalf("faucet history = %d entries", len(got))
		}
		if got, _ := n.AccountTxs(other.Address, 100, nil); len(got) != 1 || got[0].Hash != receipts[1].Hash {
			t.Fatalf("other history = %+v", got)
		}
	}
	check(n)
	closers[n]()
	check(persistentNode(t, dir, funder, faucet))
}

// TestAccountHistoryFollowsPruning: history only reaches as far back as the
// retained blocks.
func TestAccountHistoryFollowsPruning(t *testing.T) {
	n := &Node{accounts: map[string][]TxRef{
		"a": {{Height: 1}, {Height: 2}, {Height: 3}},
		"b": {{Height: 1}},
	}}
	n.unindexBefore(2)
	if len(n.accounts["a"]) != 2 || n.accounts["a"][0].Height != 2 {
		t.Fatalf("a = %+v", n.accounts["a"])
	}
	if _, ok := n.accounts["b"]; ok {
		t.Fatal("an account with no retained entries is kept")
	}
}
