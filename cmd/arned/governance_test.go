package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

func TestGovernanceCLIFlow(t *testing.T) {
	const phrase = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	const network = "arne:devnet"
	kp, err := protocol.KeyPairFromMnemonic(phrase, "", 0, 0, 0, network)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("ab", 16)
	var submitted []protocol.Tx
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			m, err := protocol.DecodeMap(body)
			var tx protocol.Tx
			if err == nil {
				tx, err = protocol.TxFromCBOR(m)
				if err == nil {
					err = tx.Verify()
					submitted = append(submitted, tx)
				}
			}
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			hash, _ := tx.Hash()
			_ = json.NewEncoder(w).Encode(map[string]string{"hash": hash})
			return
		}
		switch {
		case r.URL.Path == "/v1/status":
			_ = json.NewEncoder(w).Encode(map[string]string{"network": network})
		case r.URL.Path == "/v1/accounts/"+kp.Address:
			_ = json.NewEncoder(w).Encode(map[string]any{"address": kp.Address, "nonce": 7})
		case r.URL.Path == "/v1/governance/params":
			_ = json.NewEncoder(w).Encode(governance.Params{QuorumBps: 2000, MaxVoterBps: 1000})
		case r.URL.Path == "/v1/governance/proposals":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []governance.Proposal{{ID: id, Title: "raise fee", Status: governance.Deposit}},
			})
		case r.URL.Path == "/v1/governance/proposals/"+id:
			_ = json.NewEncoder(w).Encode(governance.Proposal{ID: id, Title: "raise fee"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "arce:devnet", "symbol": "ARCE", "decimals": 8})
		}
	}))
	defer srv.Close()
	t.Setenv("ARNE_API", srv.URL)

	run := func(args ...string) {
		t.Helper()
		cmd := governanceCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	run("params")
	run("proposals", "--status", "deposit", "--limit", "5")
	run("show", "--network", network, "--id", id)
	run("submit", "--network", network, "--mnemonic", phrase, "--kind", "parameter",
		"--title", "raise fee", "--deposit", "1", "--activation-height", "12",
		"--action", `{"type":"set_parameter","params":{"name":"base_fee","value":2000}}`)
	run("vote", "--network", network, "--mnemonic", phrase, "--id", id, "--option", "yes")
	run("queue", "--network", network, "--mnemonic", phrase, "--id", id)
	run("execute", "--network", network, "--mnemonic", phrase, "--id", id)
	run("cancel", "--network", network, "--mnemonic", phrase, "--id", id)

	want := []string{
		protocol.TxSubmitProposal, protocol.TxVoteProposal, protocol.TxQueueProposal,
		protocol.TxExecuteProposal, protocol.TxCancelProposal,
	}
	if len(submitted) != len(want) {
		t.Fatalf("submitted %d transactions", len(submitted))
	}
	for i, typ := range want {
		if submitted[i].Type != typ || submitted[i].Nonce != 7 {
			t.Fatalf("tx %d = %s nonce %d", i, submitted[i].Type, submitted[i].Nonce)
		}
	}
	submit := submitted[0]
	if submit.Payload["deposit"] != uint64(100_000_000) ||
		submit.Payload["activation_height"] != uint64(12) ||
		submit.Payload["title"] != "raise fee" {
		t.Fatalf("submit payload = %#v", submit.Payload)
	}
	actions, _ := submit.Payload["actions"].([]any)
	params, _ := actions[0].(map[string]any)["params"].(map[string]any)
	if params["value"] != uint64(2000) {
		t.Fatalf("action params = %#v", params)
	}
	if submitted[1].Payload["option"] != "yes" || submitted[1].Payload["id"] != id {
		t.Fatalf("vote payload = %#v", submitted[1].Payload)
	}
}

func TestGovernanceCLIRejectsBadInput(t *testing.T) {
	cmd := governanceCmd()
	cmd.SetArgs([]string{"vote", "--id", "nope", "--mnemonic", "x"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("invalid proposal id accepted")
	}
	cmd = governanceCmd()
	cmd.SetArgs([]string{"vote", "--id", strings.Repeat("ab", 16), "--option", "maybe", "--mnemonic", "x"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("invalid option accepted")
	}
	if _, err := decodeAction(`{"type":"set_parameter","params":{"value":1.5}}`); err == nil {
		t.Fatal("fractional action value accepted")
	}
}
