package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	cmted25519 "github.com/cometbft/cometbft/crypto/ed25519"
	cmtrpc "github.com/cometbft/cometbft/rpc/client/http"
)

// TestFetchValidatorsPages walks both pages of a 150-validator set so the
// console never silently truncates at the first page.
func TestFetchValidatorsPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Params struct {
				Page *string `json:"page"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		page := 1
		if req.Params.Page != nil {
			parsed, err := strconv.Atoi(*req.Params.Page)
			if err != nil {
				t.Error(err)
				return
			}
			page = parsed
		}
		count := 100
		if page == 2 {
			count = 50
		}
		// CometBFT's JSON-RPC encodes int64 fields as strings and public keys
		// as {type, value} interface wrappers.
		vals := make([]any, 0, count)
		for i := 0; i < count; i++ {
			pub := cmted25519.GenPrivKey().PubKey()
			vals = append(vals, map[string]any{
				"address": hex.EncodeToString(pub.Address()),
				"pub_key": map[string]any{
					"type":  "tendermint/PubKeyEd25519",
					"value": base64.StdEncoding.EncodeToString(pub.Bytes()),
				},
				"voting_power":      strconv.Itoa(i + 1),
				"proposer_priority": "0",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"result": map[string]any{
				"block_height": "9", "validators": vals,
				"count": strconv.Itoa(count), "total": "150",
			},
		})
	}))
	defer srv.Close()

	client, err := cmtrpc.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	page, err := fetchValidators(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	if page.Height != 9 || page.Total != 150 || len(page.Items) != 150 {
		t.Fatalf("height = %d, total = %d, items = %d", page.Height, page.Total, len(page.Items))
	}
	if page.Items[0].Address == "" || page.Items[0].PubKey == "" || page.Items[0].PubKeyType == "" {
		t.Fatalf("first validator = %+v", page.Items[0])
	}
	if page.Items[149].VotingPower != int64(50) {
		t.Fatalf("last voting power = %d, want 50", page.Items[149].VotingPower)
	}
}
