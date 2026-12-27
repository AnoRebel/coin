package p2p

import (
	"context"
	"strings"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtcfg "github.com/cometbft/cometbft/config"
)

func TestAllowlistIsEnforced(t *testing.T) {
	c, err := Default("arne:consortium/acme")
	if err != nil {
		t.Fatal(err)
	}
	listed, anchor, stranger := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	c.Allowlist = []string{strings.ToUpper(listed)}
	c.AnchorPeers = []string{anchor + "@10.0.0.2:26656"}
	cfg := cmtcfg.DefaultConfig()
	if err := c.Apply(cfg); err != nil || !cfg.FilterPeers {
		t.Fatalf("filter off: %v", err)
	}
	app := c.FilterPeers(abci.NewBaseApplication())
	for path, want := range map[string]bool{
		"/p2p/filter/id/" + listed: true, "/p2p/filter/id/" + anchor: true,
		"/p2p/filter/id/" + stranger: false, "/p2p/filter/addr/10.0.0.9:1": true,
	} {
		res, err := app.Query(context.Background(), &abci.QueryRequest{Path: path})
		if err != nil || res.IsOK() != want {
			t.Errorf("%s: ok = %v, want %v (%v)", path, res.IsOK(), want, err)
		}
	}
	open, _ := Default("arne:devnet")
	if base := abci.NewBaseApplication(); open.FilterPeers(base) != abci.Application(base) {
		t.Error("a devnet must not be filtered")
	}
}
