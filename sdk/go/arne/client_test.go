package arne_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	arne "github.com/anorebel/coin/sdk/go/arne"
)

func server(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(arne.Status{Network: "arne:devnet", Height: 7, StateRoot: "ab"})
	})
	mux.HandleFunc("/v1/accounts/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/accounts/arce-devnet1x" {
			http.Error(w, "{}", 404)
			return
		}
		json.NewEncoder(w).Encode(arne.Account{Address: "arce-devnet1x", Exists: true, Nonce: 3, Balances: map[string]uint64{"arce:devnet": 5}})
	})
	mux.HandleFunc("/v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/cbor" {
			http.Error(w, `{"error":{"code":"INVALID_ARGUMENT","message":"content type"}}`, 400)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"hash": "deadbeef", "status": "accepted"})
	})
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": 7})
	})
	mux.HandleFunc("/v1/channels/team/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var m arne.ChannelMessage
			raw, err := io.ReadAll(r.Body)
			// The node refuses fields it does not know, and "channel" is one.
			if err != nil || strings.Contains(string(raw), `"channel"`) || json.Unmarshal(raw, &m) != nil || m.Text != "hello" {
				http.Error(w, "{}", 400)
				return
			}
			m.ID, m.Channel, m.Seq, m.Time = "m1", "team", 1, 1700000000
			json.NewEncoder(w).Encode(arne.ChannelPublishResult{Message: m})
			return
		}
		if r.URL.Query().Get("after") != "1" {
			http.Error(w, "{}", 400)
			return
		}
		json.NewEncoder(w).Encode(arne.ChannelPage{Items: []arne.ChannelMessage{{ID: "m2", Seq: 2, Text: "next"}}, NextCursor: 2})
	})
	mux.HandleFunc("/v1/governance/params", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(arne.GovernanceParams{QuorumBps: 2000, MaxVoterBps: 1000})
	})
	mux.HandleFunc("/v1/governance/proposals", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") != "voting" || r.URL.Query().Get("limit") != "5" {
			http.Error(w, "{}", 400)
			return
		}
		json.NewEncoder(w).Encode(arne.ProposalPage{
			Items:  []arne.Proposal{{ID: "ab", Title: "raise fee", Status: "voting"}},
			Cursor: "ab",
		})
	})
	mux.HandleFunc("/v1/governance/proposals/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/governance/proposals/ab" {
			http.Error(w, `{"error":{"code":"PROPOSAL_NOT_FOUND","message":"missing"}}`, 404)
			return
		}
		json.NewEncoder(w).Encode(arne.Proposal{ID: "ab", Title: "raise fee", Deposit: 100})
	})
	mux.HandleFunc("/v1/faucet", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":"UNAUTHORIZED","message":"faucet is only available on devnet"}}`, 403)
	})
	return httptest.NewServer(mux)
}

func TestClientReadsAndWrites(t *testing.T) {
	srv := server(t)
	defer srv.Close()
	client := arne.New(srv.URL)
	ctx := context.Background()

	status, err := client.Status(ctx)
	if err != nil || status.Height != 7 || status.Network != "arne:devnet" {
		t.Fatalf("status: %+v %v", status, err)
	}
	acct, err := client.Account(ctx, "arce-devnet1x")
	if err != nil || acct.Nonce != 3 || acct.Balances["arce:devnet"] != 5 {
		t.Fatalf("account: %+v %v", acct, err)
	}
	hash, err := client.Submit(ctx, []byte{0xa0})
	if err != nil || hash != "deadbeef" {
		t.Fatalf("submit: %q %v", hash, err)
	}
	var height uint64
	if err := client.RPC(ctx, "arne_blockNumber", nil, &height); err != nil || height != 7 {
		t.Fatalf("rpc: %d %v", height, err)
	}
	if _, err := client.Faucet(ctx, "arce-devnet1x"); err == nil || !strings.Contains(err.Error(), "UNAUTHORIZED") {
		t.Fatalf("faucet error: %v", err)
	}

	published, err := client.PublishMessage(ctx, "team", arne.ChannelMessage{
		Sender: "alice", ClientID: "c1", Text: "hello",
	})
	if err != nil || published.Message.Seq != 1 || published.Message.Channel != "team" {
		t.Fatalf("publish: %+v %v", published, err)
	}
	page, err := client.Messages(ctx, "team", 1, 10)
	if err != nil || len(page.Items) != 1 || page.NextCursor != 2 {
		t.Fatalf("messages: %+v %v", page, err)
	}
}

func TestFormatAmount(t *testing.T) {
	cases := []struct {
		value    uint64
		decimals uint8
		want     string
	}{
		{0, 0, "0"},
		{123, 0, "123"},
		{1_250_000_000, 8, "12.5"},
		{100, 2, "1"},
		{101, 2, "1.01"},
	}
	for _, c := range cases {
		if got := arne.FormatAmount(c.value, c.decimals); got != c.want {
			t.Fatalf("FormatAmount(%d,%d)=%q want %q", c.value, c.decimals, got, c.want)
		}
	}
}
