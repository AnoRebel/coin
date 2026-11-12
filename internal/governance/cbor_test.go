package governance

import (
	"bytes"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

func TestStateCBORRoundTrip(t *testing.T) {
	params := DefaultParams()
	state, err := New("arne:devnet", params)
	if err != nil {
		t.Fatal(err)
	}
	proposal := Proposal{
		Kind: Parameter, Proposer: "arce-devnet1qproposer", Nonce: 7,
		Title: "change the base fee", ActivationHeight: 42,
		Deposit: params.MinDeposit,
		Actions: []Action{{Type: "set_parameter", Params: map[string]any{
			"name": "base_fee", "value": uint64(2000),
		}}},
	}
	if err := state.Submit(proposal, 1_000_000, 100); err != nil {
		t.Fatal(err)
	}
	id := ProposalID(state.Network, proposal.Proposer, proposal.Nonce)
	state.Advance(params.DepositPeriod + 100)
	if err := state.Vote(id, proposal.Proposer, Yes, 400_000, params.DepositPeriod+101); err != nil {
		t.Fatal(err)
	}

	encoded, err := protocol.Encode(state.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := protocol.DecodeMap(encoded)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := FromCBOR(decoded)
	if err != nil {
		t.Fatal(err)
	}
	again, err := protocol.Encode(restored.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, again) {
		t.Fatal("governance state did not round-trip byte-for-byte")
	}
	if got := restored.Proposals[id].Votes[proposal.Proposer].Weight; got != 400_000 {
		t.Fatalf("vote weight = %d", got)
	}
}

func TestFromCBORRejectsUnknownVersion(t *testing.T) {
	state, err := New("arne:devnet", DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	m := state.ToCBOR()
	m["v"] = uint64(2)
	if _, err := FromCBOR(m); err == nil {
		t.Fatal("accepted an unknown state version")
	}
}
