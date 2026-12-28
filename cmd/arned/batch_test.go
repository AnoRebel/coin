package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

func TestReadBatch(t *testing.T) {
	rows, err := readBatch(strings.NewReader("Amount,to,name,memo\n12.5, addr1 ,\"Juma, Asha\",May\n3,addr2,,\n"), "arce:devnet")
	if err != nil || len(rows) != 2 {
		t.Fatalf("%+v %v", rows, err)
	}
	if r := rows[0]; r.Name != "Juma, Asha" || r.To != "addr1" || r.Amount != "12.5" || r.Asset != "arce:devnet" || r.memo != "May" {
		t.Fatalf("%+v", r)
	}
	for _, bad := range []string{
		"", "to,amount\n", "to,amount,refund_of\na,1,x\n", "to,to,amount\na,a,1\n",
		"to,amount\na\n", "to,amount\na,\n", "to,amount,memo_to\na,1,ff\n",
	} {
		if _, err := readBatch(strings.NewReader(bad), "arce:devnet"); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, long := range []string{strings.Repeat("a,1,\n", 101), "a,1," + strings.Repeat("x", 257) + "\n"} {
		if _, err := readBatch(strings.NewReader("to,amount,memo\n"+long), "arce:devnet"); err == nil {
			t.Errorf("accepted %d bytes over a limit", len(long))
		}
	}
	if _, err := readBatch(strings.NewReader("to,amount\na,1\n"), ""); err == nil {
		t.Error("accepted a row without an asset")
	}
}

func TestBatchReceipt(t *testing.T) {
	events := []ledger.Event{
		{Type: "batch_item", Attrs: map[string]string{"index": "0", "success": "true", "transfer": "h:0"}},
		{Type: "batch_item", Attrs: map[string]string{"index": "1", "success": "false", "code": "INSUFFICIENT_FUNDS"}},
	}
	rows := make([]batchRow, 2)
	if n := applyBatchReceipt(rows, ledger.Receipt{Success: true, Events: events}); n != 1 ||
		!*rows[0].Paid || rows[0].Transfer != "h:0" || *rows[1].Paid || rows[1].Code != "INSUFFICIENT_FUNDS" {
		t.Fatalf("%d unpaid, %+v", n, rows)
	}
	if n := applyBatchReceipt(rows, ledger.Receipt{}); n != 2 || *rows[0].Paid {
		t.Fatal("a failed batch paid someone")
	}
}

// After an unclear answer the hash must be shown, or the file is paid again.
func TestSendTxNamesATransactionThatMayLand(t *testing.T) {
	kp, _, err := protocol.NewKeyPair("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().Unix())
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: "arne:devnet", Chain: "arne-devnet-1",
		Type: protocol.TxTransfer, Signer: kp.Address, CreatedAt: now, ExpiresAt: now + 60,
		FeeAsset: "arce:devnet", MaxFee: 10_000,
		Payload: map[string]any{"asset": "arce:devnet", "to": kp.Address, "amount": uint64(1)},
	}
	if err := tx.Sign(kp); err != nil {
		t.Fatal(err)
	}
	raw, _ := protocol.Encode(tx.ToCBOR())
	hash, _ := tx.Hash()
	for _, c := range []struct {
		status  int
		body    string
		refused bool
	}{
		{400, `{"error":{"code":"INSUFFICIENT_FUNDS","message":"x"}}`, true},
		{400, `{"error":{"code":"BAD_NONCE","message":"x"}}`, false},
		{400, `{"error":{"code":"EXPIRED","message":"x"}}`, false},
		{429, `{"error":{"code":"RATE_LIMITED","message":"x"}}`, false},
		{401, `{"error":{"code":"UNAUTHORIZED","message":"token expired"}}`, false},
		{200, `{}`, false},
		{200, "<html>sign in</html>", false},
		{408, "<html>timeout</html>", false},
		{502, "<html>bad gateway</html>", false},
		{500, `{"error":{"code":"INSUFFICIENT_FUNDS","message":"x"}}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		t.Setenv("ARNE_API", server.URL)
		_, err := sendTx(raw)
		server.Close()
		if err == nil || strings.Contains(err.Error(), hash) == c.refused {
			t.Errorf("%d %s: %v", c.status, c.body, err)
		}
	}
}
