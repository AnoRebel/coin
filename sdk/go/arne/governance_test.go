package arne_test

import (
	"context"
	"reflect"
	"testing"

	arne "github.com/anorebel/coin/sdk/go/arne"
)

func TestGovernanceReads(t *testing.T) {
	srv := server(t)
	defer srv.Close()
	client := arne.New(srv.URL)
	ctx := context.Background()

	params, err := client.GovernanceParams(ctx)
	if err != nil || params.QuorumBps != 2000 || params.MaxVoterBps != 1000 {
		t.Fatalf("params: %+v %v", params, err)
	}
	page, err := client.Proposals(ctx, "voting", 5, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Title != "raise fee" || page.Cursor != "ab" {
		t.Fatalf("proposals: %+v %v", page, err)
	}
	one, err := client.Proposal(ctx, "ab")
	if err != nil || one.Deposit != 100 {
		t.Fatalf("proposal: %+v %v", one, err)
	}
	if _, err := client.Proposal(ctx, "missing"); !arne.IsCode(err, "PROPOSAL_NOT_FOUND") {
		t.Fatalf("missing proposal err = %v", err)
	}
}

func TestGovernancePayloads(t *testing.T) {
	submit := arne.ProposalSubmit{
		Kind: "parameter", Title: "raise fee", Deposit: 100, ActivationHeight: 9,
		Actions: []arne.ProposalAction{{Type: "set_parameter", Params: map[string]any{"name": "base_fee", "value": uint64(2)}}},
	}
	want := map[string]any{
		"kind": "parameter", "title": "raise fee", "deposit": uint64(100),
		"activation_height": uint64(9),
		"actions":           []any{map[string]any{"type": "set_parameter", "params": map[string]any{"name": "base_fee", "value": uint64(2)}}},
	}
	if got := submit.Payload(); !reflect.DeepEqual(got, want) {
		t.Fatalf("submit payload = %#v", got)
	}
	if got := (arne.ProposalVote{ID: "ab", Option: "yes"}).Payload(); got["id"] != "ab" || got["option"] != "yes" {
		t.Fatalf("vote payload = %#v", got)
	}
	if got := (arne.ProposalRef{ID: "ab"}).Payload(); len(got) != 1 || got["id"] != "ab" {
		t.Fatalf("ref payload = %#v", got)
	}
	if id := arne.ProposalID("arne:devnet", "x", 1); len(id) != 32 {
		t.Fatalf("proposal id = %q", id)
	}
}
