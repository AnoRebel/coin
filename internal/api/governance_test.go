package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

// governedNode bonds the funder and commits one parameter proposal.
func governedNode(t *testing.T) (*node.Node, string) {
	t.Helper()
	n, funder := newTestNode(t, 0)
	now := uint64(time.Now().Unix())
	submit := func(typ string, payload map[string]any) protocol.Tx {
		var info ledger.AccountInfo
		_ = n.View(func(st *ledger.State) error {
			info, _ = st.Account(funder.Address)
			return nil
		})
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: "arne-devnet-1",
			Type: typ, Signer: funder.Address, Nonce: info.Nonce,
			CreatedAt: now, ExpiresAt: now + 3600,
			FeeAsset: protocol.NativeAsset(testNetwork), MaxFee: 10_000, Payload: payload,
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := n.SubmitTx(raw); err != nil {
			t.Fatalf("%s rejected: %v", typ, err)
		}
		return tx
	}
	submit(protocol.TxBond, map[string]any{"amount": uint64(5_000_000_000)})
	if _, err := n.ProduceBlock(now); err != nil {
		t.Fatal(err)
	}
	proposal := submit(protocol.TxSubmitProposal, map[string]any{
		"kind": "parameter", "title": "read me", "deposit": uint64(100_000_000),
		"activation_height": uint64(10),
		"actions": []any{map[string]any{
			"type":   "set_parameter",
			"params": map[string]any{"name": "base_fee", "value": uint64(2000)},
		}},
	})
	if _, err := n.ProduceBlock(now + 1); err != nil {
		t.Fatal(err)
	}
	return n, governance.ProposalID(testNetwork, funder.Address, proposal.Nonce)
}

func get(t *testing.T, e http.Handler, path string) (int, []byte) {
	t.Helper()
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder.Code, recorder.Body.Bytes()
}

func TestGovernanceParamsAndProposalReads(t *testing.T) {
	n, id := governedNode(t)
	e := New(n, Config{})

	code, body := get(t, e, "/v1/governance/params")
	if code != http.StatusOK {
		t.Fatalf("params: %d %s", code, body)
	}
	var params governance.Params
	if err := json.Unmarshal(body, &params); err != nil {
		t.Fatal(err)
	}
	if params.QuorumBps != 2000 || params.MaxVoterBps != 1000 {
		t.Fatalf("params = %+v", params)
	}

	code, body = get(t, e, "/v1/governance/proposals")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, body)
	}
	var page proposalPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != id {
		t.Fatalf("page = %+v", page)
	}
	if page.Items[0].Status != governance.Deposit || len(page.Items[0].Actions) != 1 {
		t.Fatalf("proposal = %+v", page.Items[0])
	}

	code, body = get(t, e, "/v1/governance/proposals/"+id)
	if code != http.StatusOK {
		t.Fatalf("get: %d %s", code, body)
	}
	var one governance.Proposal
	if err := json.Unmarshal(body, &one); err != nil {
		t.Fatal(err)
	}
	if one.ID != id || one.Title != "read me" || one.Deposit != 100_000_000 {
		t.Fatalf("proposal = %+v", one)
	}

	code, body = get(t, e, "/v1/governance/proposals?status=voting")
	if code != http.StatusOK {
		t.Fatalf("filter: %d %s", code, body)
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("voting filter returned %d items", len(page.Items))
	}
}

func TestGovernanceProposalReadErrors(t *testing.T) {
	n, id := governedNode(t)
	e := New(n, Config{})

	for _, path := range []string{
		"/v1/governance/proposals/not-a-proposal",
		"/v1/governance/proposals/" + id[:31],
		"/v1/governance/proposals?status=bogus",
		"/v1/governance/proposals?cursor=nope",
		"/v1/governance/proposals?unknown=1",
	} {
		if code, body := get(t, e, path); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
	code, body := get(t, e, "/v1/governance/proposals/00000000000000000000000000000000")
	if code != http.StatusNotFound {
		t.Fatalf("missing proposal: %d %s", code, body)
	}
}
