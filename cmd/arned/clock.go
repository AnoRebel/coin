package main

import (
	cmtproto "github.com/cometbft/cometbft/api/cometbft/types/v1"
	cmttypes "github.com/cometbft/cometbft/types"

	"github.com/anorebel/coin/internal/timesync"
)

// gatedPV refuses CometBFT signatures while the clock is unsafe. Embedding the
// interface keeps GetPubKey and any future read-only methods intact.
type gatedPV struct {
	cmttypes.PrivValidator
	allowed func() bool
}

func (g *gatedPV) SignVote(chainID string, vote *cmtproto.Vote, signExtension bool) error {
	if !g.allowed() {
		return timesync.ErrUnsafeClock
	}
	return g.PrivValidator.SignVote(chainID, vote, signExtension)
}

func (g *gatedPV) SignProposal(chainID string, proposal *cmtproto.Proposal) error {
	if !g.allowed() {
		return timesync.ErrUnsafeClock
	}
	return g.PrivValidator.SignProposal(chainID, proposal)
}

func (g *gatedPV) SignBytes(b []byte) ([]byte, error) {
	if !g.allowed() {
		return nil, timesync.ErrUnsafeClock
	}
	return g.PrivValidator.SignBytes(b)
}
