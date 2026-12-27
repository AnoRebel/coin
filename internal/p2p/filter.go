package p2p

import (
	"context"
	"strings"

	abci "github.com/cometbft/cometbft/abci/types"

	"github.com/anorebel/coin/internal/protocol"
)

type filteredApp struct {
	abci.Application
	allowed map[string]bool
}

// FilterPeers enforces a consortium allowlist. CometBFT authenticates a peer's
// node ID, then asks the app whether to keep it; only listed peers and the
// relays, anchors, persistent peers, and seeds the operator configured pass.
// Other network classes get the app back unchanged.
func (c Config) FilterPeers(app abci.Application) abci.Application {
	if c.Class != protocol.ClassConsortium {
		return app
	}
	allowed := map[string]bool{}
	for _, id := range c.Allowlist {
		allowed[strings.ToLower(strings.TrimSpace(id))] = true
	}
	for _, peers := range [][]string{c.PersistentPeers, c.RelayPeers, c.AnchorPeers, c.Seeds} {
		for _, id := range peerIDs(peers) {
			allowed[strings.ToLower(id)] = true
		}
	}
	return &filteredApp{Application: app, allowed: allowed}
}

func (f *filteredApp) Query(ctx context.Context, req *abci.QueryRequest) (*abci.QueryResponse, error) {
	if id, ok := strings.CutPrefix(req.Path, "/p2p/filter/id/"); ok {
		if f.allowed[strings.ToLower(id)] {
			return &abci.QueryResponse{}, nil
		}
		return &abci.QueryResponse{Code: 1, Log: "peer is not on the allowlist"}, nil
	}
	// Addresses are not restricted: the node ID is what is authenticated.
	if strings.HasPrefix(req.Path, "/p2p/filter/addr/") {
		return &abci.QueryResponse{}, nil
	}
	return f.Application.Query(ctx, req)
}
