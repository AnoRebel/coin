package node

import (
	"testing"

	"github.com/anorebel/coin/internal/ledger"
)

func TestReplayDoesNotHideAPayment(t *testing.T) {
	n := &Node{receipts: map[string]ledger.Receipt{}}
	n.keepReceipt("h", ledger.Receipt{Code: "BAD_NONCE"})
	n.keepReceipt("h", ledger.Receipt{Success: true, Fee: 1000})
	n.keepReceipt("h", ledger.Receipt{Code: "BAD_NONCE"})
	if !n.receipts["h"].Success {
		t.Fatal("a replay replaced the receipt of an executed transaction")
	}
	n.keepReceipt("f", ledger.Receipt{Code: "UNAUTHORIZED", Fee: 1000})
	n.keepReceipt("f", ledger.Receipt{Code: "BAD_NONCE"})
	if n.receipts["f"].Fee == 0 {
		t.Fatal("a replay replaced the receipt of a charged failure")
	}
}
