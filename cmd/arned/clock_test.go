package main

import (
	"errors"
	"testing"

	cmtproto "github.com/cometbft/cometbft/api/cometbft/types/v1"
	cmtcrypto "github.com/cometbft/cometbft/crypto"

	"github.com/anorebel/coin/internal/timesync"
)

type fakePV struct {
	votes, proposals, bytes int
}

func (f *fakePV) GetPubKey() (cmtcrypto.PubKey, error) { return nil, nil }
func (f *fakePV) SignVote(string, *cmtproto.Vote, bool) error {
	f.votes++
	return nil
}
func (f *fakePV) SignProposal(string, *cmtproto.Proposal) error {
	f.proposals++
	return nil
}
func (f *fakePV) SignBytes(b []byte) ([]byte, error) {
	f.bytes++
	return b, nil
}

func TestGatedPVStopsSigningOnUnsafeClock(t *testing.T) {
	inner := &fakePV{}
	allowed := false
	pv := &gatedPV{PrivValidator: inner, allowed: func() bool { return allowed }}

	if err := pv.SignVote("arne-devnet-1", &cmtproto.Vote{}, false); !errors.Is(err, timesync.ErrUnsafeClock) {
		t.Fatalf("SignVote = %v", err)
	}
	if err := pv.SignProposal("arne-devnet-1", &cmtproto.Proposal{}); !errors.Is(err, timesync.ErrUnsafeClock) {
		t.Fatalf("SignProposal = %v", err)
	}
	if _, err := pv.SignBytes([]byte("x")); !errors.Is(err, timesync.ErrUnsafeClock) {
		t.Fatalf("SignBytes = %v", err)
	}
	if inner.votes+inner.proposals+inner.bytes != 0 {
		t.Fatal("unsafe clock reached the underlying signer")
	}

	allowed = true
	if err := pv.SignVote("arne-devnet-1", &cmtproto.Vote{}, false); err != nil {
		t.Fatal(err)
	}
	if err := pv.SignProposal("arne-devnet-1", &cmtproto.Proposal{}); err != nil {
		t.Fatal(err)
	}
	if _, err := pv.SignBytes([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if inner.votes != 1 || inner.proposals != 1 || inner.bytes != 1 {
		t.Fatalf("underlying calls = %+v", inner)
	}
}
