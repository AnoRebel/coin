package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/economics"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

func writeGenesis(t *testing.T, edit func(*ledger.Genesis)) string {
	t.Helper()
	funder, _, _ := protocol.NewKeyPair("arne:devnet")
	faucet, _, _ := protocol.NewKeyPair("arne:devnet")
	g := node.DevnetGenesis("arne:devnet", 1_700_000_000, funder, faucet)
	if edit != nil {
		edit(&g)
	}
	raw, _ := json.Marshal(g)
	path := filepath.Join(t.TempDir(), "genesis.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func failed(r *genesisReview) []string {
	var out []string
	for _, c := range r.Checks {
		if !c.Passed {
			out = append(out, c.Name)
		}
	}
	return out
}

func TestGenesisReviewPassesAndCatchesProblems(t *testing.T) {
	r, err := reviewGenesis(writeGenesis(t, nil), "")
	if err != nil || !r.Passed {
		t.Fatalf("devnet genesis: %v %v", err, failed(r))
	}
	if r.StateRoot == "" || r.Assets[0].ID != "arce:devnet" {
		t.Fatalf("review = %+v", r)
	}
	for name, edit := range map[string]func(*ledger.Genesis){
		"native cap": func(g *ledger.Genesis) { g.Params.NativeMaxSupply = 1 },
		"fee split":  func(g *ledger.Genesis) { g.Params.FeeBurnBps++ },
		"chain id":   func(g *ledger.Genesis) { g.Chain = "arne-testnet-1" },
		"unique allocations": func(g *ledger.Genesis) {
			g.Allocations = append(g.Allocations, g.Allocations[0])
		},
	} {
		r, err := reviewGenesis(writeGenesis(t, edit), "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if r.Passed || !strings.Contains(strings.Join(failed(r), ","), name) {
			t.Errorf("%s: failed checks %v", name, failed(r))
		}
	}
}

func TestGenesisReviewRejectsWrappingTotals(t *testing.T) {
	funder, _, _ := protocol.NewKeyPair("arne:devnet")
	faucet, _, _ := protocol.NewKeyPair("arne:devnet")
	chain, _ := protocol.ChainID("arne:devnet")
	write := func(g ledger.Genesis) string {
		raw, _ := json.Marshal(g)
		path := filepath.Join(t.TempDir(), "genesis.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	base := func(asset protocol.Asset, allocations []ledger.Allocation) ledger.Genesis {
		return ledger.Genesis{
			Network: "arne:devnet", Chain: chain, Time: 1_700_000_000,
			Params: ledger.DefaultParams(), Assets: []protocol.Asset{asset}, Allocations: allocations,
		}
	}
	capped := protocol.Asset{
		ID: "tok:devnet", Class: "fiat", Symbol: "TOK", Name: "Token",
		Decimals: 2, Policy: "capped", MaxSupply: 1000, Issuer: funder.Address,
	}
	uncapped := protocol.Asset{
		ID: "unc:devnet", Class: "fiat", Symbol: "UNC", Name: "Uncapped",
		Decimals: 2, Policy: "mintable", MaxSupply: 0, Issuer: funder.Address,
	}
	cases := []struct {
		name string
		g    ledger.Genesis
		want string
	}{
		{"over cap", base(capped, []ledger.Allocation{
			{Address: funder.Address, Asset: "tok:devnet", Amount: 600},
			{Address: faucet.Address, Asset: "tok:devnet", Amount: 401},
		}), "cap tok:devnet"},
		{"wrapping sum", base(uncapped, []ledger.Allocation{
			{Address: funder.Address, Asset: "unc:devnet", Amount: ^uint64(0)},
			{Address: faucet.Address, Asset: "unc:devnet", Amount: 11},
		}), "supply unc:devnet"},
	}
	for _, c := range cases {
		r, err := reviewGenesis(write(c.g), "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if r.Passed {
			t.Fatalf("%s: review passed", c.name)
		}
		if !strings.Contains(strings.Join(failed(r), ","), c.want) {
			t.Fatalf("%s: failed checks %v, want %s", c.name, failed(r), c.want)
		}
		for _, a := range r.Assets {
			if a.ID != c.g.Assets[0].ID {
				continue
			}
			if a.Genesis == 10 || a.Genesis == 11 {
				t.Fatalf("%s: wrapped totals shown: %+v", c.name, a)
			}
		}
	}
}

func TestGenesisReviewChecksVestingAgainstAllocations(t *testing.T) {
	path := writeGenesis(t, nil)
	r, _ := reviewGenesis(path, "")
	var schedules []economics.Schedule
	for _, a := range r.Allocations {
		schedules = append(schedules, economics.Schedule{Beneficiary: a.Address, Category: "community", Amount: a.Amount, Duration: 100})
	}
	write := func(s []economics.Schedule) string {
		raw, _ := json.Marshal(s)
		p := filepath.Join(t.TempDir(), "vesting.json")
		_ = os.WriteFile(p, raw, 0o600)
		return p
	}
	if r, err := reviewGenesis(path, write(schedules)); err != nil || !r.Passed {
		t.Fatalf("matching vesting: %v %v", err, failed(r))
	}
	schedules[0].Amount--
	r, err := reviewGenesis(path, write(schedules))
	if err != nil || r.Passed || !strings.HasPrefix(strings.Join(failed(r), ","), "vesting matches") {
		t.Fatalf("mismatched vesting: %v %v", err, failed(r))
	}
}
