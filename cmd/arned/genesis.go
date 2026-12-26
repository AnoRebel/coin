package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/economics"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/safemath"
)

func genesisCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "genesis", Short: "Inspect a network genesis before launch"}
	cmd.AddCommand(genesisReviewCmd())
	return cmd
}

// genesisReview is the publishable summary of one genesis file.
type genesisReview struct {
	File        string                       `json:"file"`
	SHA256      string                       `json:"sha256"`
	Network     string                       `json:"network"`
	Chain       string                       `json:"chain"`
	Time        string                       `json:"time"`
	StateRoot   string                       `json:"state_root"`
	Params      ledger.Params                `json:"params"`
	Assets      []reviewAsset                `json:"assets"`
	Allocations []ledger.Allocation          `json:"allocations"`
	Pools       map[string]map[string]uint64 `json:"pools,omitempty"`
	Validators  []reviewValidator            `json:"validators,omitempty"`
	Vesting     []economics.Schedule         `json:"vesting,omitempty"`
	Checks      []reviewCheck                `json:"checks"`
	Passed      bool                         `json:"passed"`
}

type reviewAsset struct {
	ID        string `json:"id"`
	Symbol    string `json:"symbol"`
	Decimals  uint8  `json:"decimals"`
	Policy    string `json:"policy"`
	MaxSupply uint64 `json:"max_supply"`
	Genesis   uint64 `json:"genesis_supply"`
}

type reviewValidator struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	PubKey  string `json:"pub_key"`
	Power   int64  `json:"power"`
}

type reviewCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

func genesisReviewCmd() *cobra.Command {
	var vestingPath, format string
	cmd := &cobra.Command{
		Use:   "review <genesis.json>",
		Short: "Check a genesis and print a report for publication (Markdown or JSON)",
		Long: "Reads a CometBFT genesis (or a bare ledger genesis), builds the initial " +
			"state, and checks the supply and conservation invariants. With --vesting, " +
			"it also checks the published vesting schedules against the allocations. " +
			"Exits non-zero when any check fails.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			review, err := reviewGenesis(args[0], vestingPath)
			if err != nil {
				return err
			}
			switch format {
			case "json":
				if err := printJSON(review); err != nil {
					return err
				}
			case "markdown":
				writeReviewMarkdown(os.Stdout, review)
			default:
				return fmt.Errorf("--format must be markdown or json")
			}
			if !review.Passed {
				return errors.New("genesis review failed; see the checks above")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&vestingPath, "vesting", "", "JSON list of vesting schedules {beneficiary, category, amount, cliff, duration} for the native asset")
	cmd.Flags().StringVar(&format, "format", "markdown", "markdown or json")
	return cmd
}

func reviewGenesis(path, vestingPath string) (*genesisReview, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	r := &genesisReview{File: path, SHA256: hex.EncodeToString(sum[:])}
	var g ledger.Genesis
	if doc, err := cmttypes.GenesisDocFromJSON(raw); err == nil && len(doc.AppState) > 0 {
		if g, err = ledgerGenesis(doc); err != nil {
			return nil, err
		}
		for _, v := range doc.Validators {
			r.Validators = append(r.Validators, reviewValidator{
				Name: v.Name, Address: v.Address.String(), PubKey: hex.EncodeToString(v.PubKey.Bytes()), Power: v.Power,
			})
		}
	} else if err := json.Unmarshal(raw, &g); err != nil || g.Network == "" {
		return nil, fmt.Errorf("%s is neither a CometBFT genesis nor a ledger genesis", path)
	}
	r.Network, r.Chain, r.Params = g.Network, g.Chain, g.Params
	r.Time = time.Unix(int64(g.Time), 0).UTC().Format(time.RFC3339)
	r.Allocations, r.Pools = g.Allocations, g.Pools
	check := func(name string, ok bool, detail string, args ...any) {
		r.Checks = append(r.Checks, reviewCheck{Name: name, Passed: ok, Detail: fmt.Sprintf(detail, args...)})
	}

	chain, chainErr := protocol.ChainID(g.Network)
	check("chain id", chainErr == nil && chain == g.Chain, "network %s expects chain %s; genesis has %s", g.Network, chain, g.Chain)
	state, err := ledger.NewGenesis(g)
	check("genesis builds", err == nil, "%v", errString(err, "the initial state builds"))
	if err == nil {
		root := state.Root()
		r.StateRoot = hex.EncodeToString(root[:])
		check("conservation", state.CheckAll() == nil, "%v", errString(state.CheckAll(), "every asset's balances and pools equal its supply"))
	}

	totals := map[string]uint64{}
	overflow := map[string]bool{}
	addTotal := func(asset string, amount uint64) {
		total, ok := safemath.Add(totals[asset], amount)
		if !ok {
			overflow[asset] = true
			totals[asset] = ^uint64(0)
			return
		}
		totals[asset] = total
	}
	seen := map[string]bool{}
	dup := ""
	for _, a := range g.Allocations {
		addTotal(a.Asset, a.Amount)
		key := a.Address + "/" + a.Asset
		if seen[key] {
			dup = key
		}
		seen[key] = true
		if a.Amount == 0 {
			check("allocation "+key, false, "zero allocation")
		}
	}
	for _, pools := range g.Pools {
		for asset, amount := range pools {
			addTotal(asset, amount)
		}
	}
	for _, asset := range sortedKeysOf(overflow) {
		if overflow[asset] {
			check("supply "+asset, false, "supply sum overflows 64 bits")
		}
	}
	check("unique allocations", dup == "", "%s", map[bool]string{true: "each address appears once per asset", false: "duplicate allocation " + dup}[dup == ""])
	native := protocol.NativeAsset(g.Network)
	// The native asset is implicit: it is not registered in the genesis.
	r.Assets = append(r.Assets, reviewAsset{
		ID: native, Symbol: "ARCE", Decimals: 8, Policy: "capped",
		MaxSupply: g.Params.NativeMaxSupply, Genesis: totals[native],
	})
	for _, a := range g.Assets {
		r.Assets = append(r.Assets, reviewAsset{
			ID: a.ID, Symbol: a.Symbol, Decimals: a.Decimals, Policy: a.Policy,
			MaxSupply: a.MaxSupply, Genesis: totals[a.ID],
		})
		if a.MaxSupply > 0 {
			check("cap "+a.ID, totals[a.ID] <= a.MaxSupply, "genesis supply %d of cap %d", totals[a.ID], a.MaxSupply)
		}
	}
	if g.Params.NativeMaxSupply > 0 {
		check("native cap", totals[native] <= g.Params.NativeMaxSupply, "genesis %s %d of native_max_supply %d", native, totals[native], g.Params.NativeMaxSupply)
	}
	bps := uint32(g.Params.FeeBurnBps) + g.Params.FeeValidatorBps + g.Params.FeeTreasuryBps
	check("fee split", bps == 10_000, "burn + validator + treasury = %d bps", bps)
	if len(r.Validators) > 0 {
		var power int64
		for _, v := range r.Validators {
			power += v.Power
		}
		check("validators", power > 0, "%d validators, total power %d", len(r.Validators), power)
	}

	if vestingPath != "" {
		rawV, err := os.ReadFile(vestingPath)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(rawV, &r.Vesting); err != nil {
			return nil, fmt.Errorf("--vesting: %w", err)
		}
		cap := g.Params.NativeMaxSupply
		total, verr := economics.ValidateGenesis(cap, r.Vesting)
		check("vesting schedules", verr == nil, "%v", errString(verr, fmt.Sprintf("%d schedules, %d %s within cap %d", len(r.Vesting), total, native, cap)))
		byBeneficiary := map[string]uint64{}
		for _, s := range r.Vesting {
			byBeneficiary[s.Beneficiary] += s.Amount
		}
		allocated := map[string]uint64{}
		for _, a := range g.Allocations {
			if a.Asset == native {
				allocated[a.Address] += a.Amount
			}
		}
		for _, who := range sortedStrings(byBeneficiary, allocated) {
			check("vesting matches "+short(who), byBeneficiary[who] == allocated[who],
				"schedules %d, genesis allocation %d", byBeneficiary[who], allocated[who])
		}
	}

	r.Passed = true
	for _, c := range r.Checks {
		r.Passed = r.Passed && c.Passed
	}
	sort.Slice(r.Allocations, func(i, j int) bool {
		if r.Allocations[i].Asset != r.Allocations[j].Asset {
			return r.Allocations[i].Asset < r.Allocations[j].Asset
		}
		return r.Allocations[i].Amount > r.Allocations[j].Amount
	})
	return r, nil
}

func writeReviewMarkdown(w io.Writer, r *genesisReview) {
	status := "PASSED"
	if !r.Passed {
		status = "FAILED"
	}
	fmt.Fprintf(w, "# Genesis review: %s\n\n", r.Network)
	fmt.Fprintf(w, "| | |\n| --- | --- |\n| Result | **%s** |\n| Chain | `%s` |\n| Genesis time | %s |\n| File SHA-256 | `%s` |\n| Initial state root | `%s` |\n\n",
		status, r.Chain, r.Time, r.SHA256, r.StateRoot)
	fmt.Fprintf(w, "## Checks\n\n| Check | Result | Detail |\n| --- | --- | --- |\n")
	for _, c := range r.Checks {
		mark := "pass"
		if !c.Passed {
			mark = "**FAIL**"
		}
		fmt.Fprintf(w, "| %s | %s | %s |\n", c.Name, mark, c.Detail)
	}
	fmt.Fprintf(w, "\n## Assets\n\n| Asset | Symbol | Decimals | Policy | Max supply | Genesis supply |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, a := range r.Assets {
		fmt.Fprintf(w, "| `%s` | %s | %d | %s | %s | %s |\n", a.ID, a.Symbol, a.Decimals, a.Policy,
			units(a.MaxSupply, a.Decimals), units(a.Genesis, a.Decimals))
	}
	fmt.Fprintf(w, "\n## Allocations\n\n| Address | Asset | Amount (base units) |\n| --- | --- | --- |\n")
	for _, a := range r.Allocations {
		fmt.Fprintf(w, "| `%s` | `%s` | %d |\n", a.Address, a.Asset, a.Amount)
	}
	if len(r.Pools) > 0 {
		fmt.Fprintf(w, "\n## Pools\n\n| Pool | Asset | Amount |\n| --- | --- | --- |\n")
		for _, pool := range sortedKeysOf(r.Pools) {
			for _, asset := range sortedKeysOf(r.Pools[pool]) {
				fmt.Fprintf(w, "| %s | `%s` | %d |\n", pool, asset, r.Pools[pool][asset])
			}
		}
	}
	if len(r.Vesting) > 0 {
		fmt.Fprintf(w, "\n## Vesting\n\n| Beneficiary | Category | Amount | Cliff (s) | Duration (s) |\n| --- | --- | --- | --- | --- |\n")
		for _, v := range r.Vesting {
			fmt.Fprintf(w, "| `%s` | %s | %d | %d | %d |\n", v.Beneficiary, v.Category, v.Amount, v.Cliff, v.Duration)
		}
	}
	if len(r.Validators) > 0 {
		fmt.Fprintf(w, "\n## Validators\n\n| Name | Address | Ed25519 public key | Power |\n| --- | --- | --- | --- |\n")
		for _, v := range r.Validators {
			fmt.Fprintf(w, "| %s | `%s` | `%s` | %d |\n", v.Name, v.Address, v.PubKey, v.Power)
		}
	}
	p := r.Params
	fmt.Fprintf(w, "\n## Parameters\n\n| Parameter | Value |\n| --- | --- |\n")
	for _, row := range [][2]any{
		{"base_fee", p.BaseFee}, {"min_fee", p.MinFee}, {"max_priority_fee", p.MaxPriorityFee},
		{"fee_burn_bps", p.FeeBurnBps}, {"fee_validator_bps", p.FeeValidatorBps}, {"fee_treasury_bps", p.FeeTreasuryBps},
		{"max_memo_bytes", p.MaxMemoBytes}, {"max_batch_items", p.MaxBatchItems},
		{"native_max_supply", p.NativeMaxSupply}, {"max_tx_validity", p.MaxTxValidity}, {"unbonding_seconds", p.UnbondingSeconds},
	} {
		fmt.Fprintf(w, "| %s | %v |\n", row[0], row[1])
	}
}

func units(v uint64, decimals uint8) string {
	if v == 0 {
		return "0"
	}
	return strings.TrimRight(strings.TrimRight(formatAmount(v, decimals), "0"), ".")
}

func errString(err error, ok string) string {
	if err != nil {
		return err.Error()
	}
	return ok
}

func short(addr string) string {
	if len(addr) > 24 {
		return addr[:16] + "…" + addr[len(addr)-6:]
	}
	return addr
}

func sortedStrings(maps ...map[string]uint64) []string {
	set := map[string]bool{}
	for _, m := range maps {
		for k := range m {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
