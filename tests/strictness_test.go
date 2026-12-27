package tests

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/anorebel/coin/internal/compliance/policy"
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

// TestStrictness holds inputs on which two parsers could disagree. A node that
// accepts what another refuses leaves the chain, so tests/test_strictness.py
// checks the same file.
func TestStrictness(t *testing.T) {
	raw, err := os.ReadFile("../spec/vectors/strictness.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Policies []struct {
			Name, Document string
			Valid          bool
		}
		Upgrades []struct {
			Name   string
			Params map[string]any
			Valid  bool
		}
		TxVersions []struct {
			V       string
			Decodes bool
		} `json:"tx_versions"`
		Periods []struct {
			Seconds string
			Valid   bool
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	number := func(text string) uint64 {
		n, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range v.Policies {
		if _, err := policy.ParseStrict([]byte(c.Document)); (err == nil) != c.Valid {
			t.Errorf("policy %s: %v", c.Name, err)
		}
	}
	for _, c := range v.Upgrades {
		_, err := governance.NewUpgrade(governance.Action{Type: "code_upgrade", Params: c.Params})
		if (err == nil) != c.Valid {
			t.Errorf("upgrade %s: %v", c.Name, err)
		}
	}
	for _, c := range v.TxVersions {
		_, err := protocol.TxFromCBOR(map[string]any{
			"v": number(c.V), "network": "", "chain": "", "type": "", "signer": "", "nonce": uint64(0),
			"created_at": uint64(0), "expires_at": uint64(0), "fee_asset": "", "max_fee": uint64(0),
			"priority_fee": uint64(0), "payload": map[string]any{}, "signatures": []any{},
		})
		if (err == nil) != c.Decodes {
			t.Errorf("transaction version %s: %v", c.V, err)
		}
	}
	for _, c := range v.Periods {
		p, g := ledger.DefaultParams(), governance.DefaultParams()
		p.UnbondingSeconds, g.VotingPeriod = number(c.Seconds), number(c.Seconds)
		if (p.Validate() == nil) != c.Valid || (g.Validate() == nil) != c.Valid {
			t.Errorf("period %s: %v, %v", c.Seconds, p.Validate(), g.Validate())
		}
	}
}
