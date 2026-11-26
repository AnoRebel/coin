package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/protocol"
)

func TestAccountTransactionsEndpoint(t *testing.T) {
	n, funder := newTestNode(t, 0)
	e := New(n, Config{})
	other, _, _ := protocol.NewKeyPair(testNetwork)
	native := protocol.NativeAsset(testNetwork)
	now := uint64(time.Now().Unix())
	for i := uint64(0); i < 3; i++ {
		tx := protocol.Tx{
			Version: 1, Network: testNetwork, Chain: "arne-devnet-1", Type: protocol.TxTransfer,
			Signer: funder.Address, Nonce: i, CreatedAt: now, ExpiresAt: now + 3600,
			FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": other.Address, "amount": 1 + i},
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

	type page struct {
		Items []struct {
			Hash    string `json:"hash"`
			Height  uint64 `json:"height"`
			Index   int    `json:"index"`
			Time    uint64 `json:"time"`
			Signer  string `json:"signer"`
			Success bool   `json:"success"`
		} `json:"items"`
		Next string `json:"next_cursor"`
	}
	read := func(path string) page {
		t.Helper()
		code, body := get(t, e, path)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		var p page
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := read("/v1/accounts/" + other.Address + "/transactions?limit=2")
	if len(first.Items) != 2 || first.Next == "" || first.Items[0].Height <= first.Items[1].Height {
		t.Fatalf("first page = %+v", first)
	}
	if first.Items[0].Signer != funder.Address || first.Items[0].Time == 0 || !first.Items[0].Success {
		t.Fatalf("entry = %+v", first.Items[0])
	}
	rest := read("/v1/accounts/" + other.Address + "/transactions?limit=2&cursor=" + first.Next)
	if len(rest.Items) != 1 || rest.Next != "" || rest.Items[0].Height >= first.Items[1].Height {
		t.Fatalf("second page = %+v", rest)
	}
	// An account with no activity has an empty list, not an error.
	stranger, _, _ := protocol.NewKeyPair(testNetwork)
	if none := read("/v1/accounts/" + stranger.Address + "/transactions"); len(none.Items) != 0 || none.Next != "" {
		t.Fatalf("stranger = %+v", none)
	}

	for _, path := range []string{
		"/v1/accounts/not-an-address/transactions",
		"/v1/accounts/" + other.Address + "/transactions?cursor=7",
		"/v1/accounts/" + other.Address + "/transactions?cursor=07-1",
		"/v1/accounts/" + other.Address + "/transactions?cursor=5--1",
		"/v1/accounts/" + other.Address + "/transactions?limit=201",
		"/v1/accounts/" + other.Address + "/transactions?sort=height",
	} {
		if code, body := get(t, e, path); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
}
