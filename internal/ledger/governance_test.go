package ledger

import (
	"fmt"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

func newGovernanceFixture(t *testing.T, treasury uint64) *fixture {
	t.Helper()
	f := newFixture(t)
	if treasury > 0 {
		f.state.addPool(PoolTreasury, protocol.NativeAsset(testNet), treasury)
		supply := f.state.Supply(protocol.NativeAsset(testNet))
		f.state.setUint("supply/"+protocol.NativeAsset(testNet), supply+treasury)
	}
	return f
}

type proposalInput struct {
	kind    string
	actions []any
}

func (f *fixture) mkGovTx(t *testing.T, kp *protocol.KeyPair, typ string, payload map[string]any, now uint64) protocol.Tx {
	t.Helper()
	info, _ := f.state.Account(kp.Address)
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: testNet, Chain: "arne-devnet-1",
		Type: typ, Signer: kp.Address, Nonce: info.Nonce, CreatedAt: now,
		ExpiresAt: now + 25*24*3600, FeeAsset: protocol.NativeAsset(testNet),
		MaxFee: 10_000, Payload: payload,
	}
	if err := tx.Sign(kp); err != nil {
		t.Fatal(err)
	}
	return tx
}

func (f *fixture) ensureBonded(t *testing.T, kp *protocol.KeyPair, now uint64) {
	t.Helper()
	if f.state.Stake(kp.Address) > 0 {
		return
	}
	amount := uint64(50_000_000)
	f.applyAt(t, f.mkGovTx(t, kp, protocol.TxBond, map[string]any{
		"amount": amount,
	}, now), now)
}

func (f *fixture) runProposal(t *testing.T, kp *protocol.KeyPair, in proposalInput, now uint64) string {
	t.Helper()
	f.ensureBonded(t, kp, now)
	f.ensureBonded(t, f.bob, now)
	submitTx := f.mkGovTx(t, kp, protocol.TxSubmitProposal, map[string]any{
		"kind": in.kind, "title": "test proposal", "deposit": uint64(100_000_000),
		"activation_height": uint64(10), "actions": in.actions,
	}, now)
	submitNonce := submitTx.Nonce
	r := f.applyAt(t, submitTx, now)
	if !r.Success {
		t.Fatalf("submit failed: %s %s", r.Code, r.Error)
	}
	id := governance.ProposalID(testNet, kp.Address, submitNonce)
	st, err := f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := st.Get(id)
	if !ok {
		t.Fatal("proposal missing after submit")
	}
	if err := f.state.AdvanceGovernance(p.VotingStart); err != nil {
		t.Fatal(err)
	}
	voters := []*protocol.KeyPair{kp}
	if kp.Address != f.bob.Address {
		voters = append(voters, f.bob)
	}
	for _, voter := range voters {
		if r := f.applyAt(t, f.mkGovTx(t, voter, protocol.TxVoteProposal, map[string]any{
			"id": id, "option": "yes",
		}, p.VotingStart), p.VotingStart); !r.Success {
			t.Fatalf("vote failed: %s %s", r.Code, r.Error)
		}
	}
	if err := f.state.AdvanceGovernance(p.VotingEnd); err != nil {
		t.Fatal(err)
	}
	if r := f.applyAt(t, f.mkGovTx(t, kp, protocol.TxQueueProposal, map[string]any{
		"id": id,
	}, p.VotingEnd), p.VotingEnd); !r.Success {
		t.Fatalf("queue failed: %s %s", r.Code, r.Error)
	}
	st, _ = f.state.Governance()
	p, _ = st.Get(id)
	if p.Status != governance.Timelocked {
		t.Fatalf("status = %s", p.Status)
	}
	if r := f.applyAt(t, f.mkGovTx(t, kp, protocol.TxExecuteProposal, map[string]any{
		"id": id,
	}, p.TimelockEnd-1), p.TimelockEnd-1); r.Success || r.Code != CodeProposalState {
		t.Fatalf("early execute: success=%v code=%s", r.Success, r.Code)
	}
	// The failed attempt did not consume the nonce.
	if r := f.applyAt(t, f.mkGovTx(t, kp, protocol.TxExecuteProposal, map[string]any{
		"id": id,
	}, p.TimelockEnd), p.TimelockEnd); !r.Success {
		t.Fatalf("execute failed: %s %s", r.Code, r.Error)
	}
	return id
}

func TestGovernanceParameterLifecycle(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	native := protocol.NativeAsset(testNet)

	id := f.runProposal(t, f.alice, proposalInput{
		kind: "parameter",
		actions: []any{map[string]any{
			"type":   "set_parameter",
			"params": map[string]any{"name": "base_fee", "value": uint64(2000)},
		}},
	}, 1_700_000_100)

	if f.state.Params.BaseFee != 2000 {
		t.Fatalf("base_fee = %d", f.state.Params.BaseFee)
	}
	st, err := f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := st.Get(id)
	if p.Status != governance.Executed {
		t.Fatalf("status = %s", p.Status)
	}
	if got := f.state.PoolBalance(PoolGovernance, native); got != 0 {
		t.Fatalf("deposit pool = %d, want refunded", got)
	}
	if err := f.state.CheckAll(); err != nil {
		t.Fatal(err)
	}
}

func TestGovernanceCancelRefundsDeposit(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	native := protocol.NativeAsset(testNet)
	f.applyAt(t, f.tx(t, f.alice, protocol.TxBond, map[string]any{
		"amount": uint64(500_000_000),
	}, 0), 1_700_000_100)
	r := f.applyAt(t, f.tx(t, f.alice, protocol.TxSubmitProposal, map[string]any{
		"kind": "parameter", "deposit": uint64(100_000_000), "activation_height": uint64(10),
		"actions": []any{map[string]any{
			"type":   "set_parameter",
			"params": map[string]any{"name": "min_fee", "value": uint64(1500)},
		}},
	}, 1), 1_700_000_101)
	if !r.Success {
		t.Fatalf("submit: %s %s", r.Code, r.Error)
	}
	if got := f.state.PoolBalance(PoolGovernance, native); got != 100_000_000 {
		t.Fatalf("deposit pool = %d", got)
	}
	r = f.applyAt(t, f.tx(t, f.alice, protocol.TxCancelProposal, map[string]any{
		"id": governance.ProposalID(testNet, f.alice.Address, 1),
	}, 2), 1_700_000_102)
	if !r.Success {
		t.Fatalf("cancel: %s %s", r.Code, r.Error)
	}
	if got := f.state.PoolBalance(PoolGovernance, native); got != 0 {
		t.Fatalf("deposit pool = %d after refund", got)
	}
}

func TestGovernanceTreasurySpendAndFailureRollback(t *testing.T) {
	f := newGovernanceFixture(t, 500_000_000)
	native := protocol.NativeAsset(testNet)
	f.ensureBonded(t, f.alice, 1_700_000_100)
	f.ensureBonded(t, f.bob, 1_700_000_100)
	// A category without a budget cannot spend at all.
	failed := f.runProposal(t, f.alice, proposalInput{
		kind: "treasury",
		actions: []any{map[string]any{
			"type": "treasury_spend",
			"params": map[string]any{
				"asset": native, "to": f.bob.Address, "amount": uint64(1),
				"category": "unbudgeted",
			},
		}},
	}, 1_700_000_100)
	st, err := f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := st.Get(failed); p.Status != governance.Failed {
		t.Fatalf("unbudgeted spend status = %s", p.Status)
	}

	f.runProposal(t, f.alice, proposalInput{
		kind: "treasury",
		actions: []any{map[string]any{
			"type": "set_treasury_budget",
			"params": map[string]any{
				"category": "grants", "asset": native, "limit": uint64(100_000_000),
			},
		}},
	}, 1_700_500_000)

	before := f.state.Balance(f.bob.Address, native)
	treasuryBefore := f.state.PoolBalance(PoolTreasury, native)
	f.runProposal(t, f.alice, proposalInput{
		kind: "treasury",
		actions: []any{map[string]any{
			"type": "treasury_spend",
			"params": map[string]any{
				"asset": native, "to": f.bob.Address, "amount": uint64(50_000_000),
				"category": "grants",
			},
		}},
	}, 1_701_000_000)

	// Bob signs only the vote inside runProposal, so his fee is the base fee.
	if got, want := f.state.Balance(f.bob.Address, native), before+50_000_000-f.state.Params.BaseFee; got != want {
		t.Fatalf("bob balance = %d want %d", got, want)
	}
	// Transaction fees also credit the treasury, so compare a range, not a point.
	if got := f.state.PoolBalance(PoolTreasury, native); got >= treasuryBefore || got <= treasuryBefore-50_000_000 {
		t.Fatalf("treasury = %d before %d", got, treasuryBefore)
	}

	// Second proposal applies one valid and one failing action: the valid one
	// must be rolled back and the proposal committed as failed.
	baseFee := f.state.Params.BaseFee
	id := f.runProposal(t, f.alice, proposalInput{
		kind: "treasury",
		actions: []any{
			map[string]any{
				"type":   "set_parameter",
				"params": map[string]any{"name": "base_fee", "value": uint64(baseFee + 1)},
			},
			map[string]any{
				"type": "treasury_spend",
				"params": map[string]any{
					"asset": native, "to": f.bob.Address, "amount": uint64(999_000_000_000),
					"category": "grants",
				},
			},
		},
	}, 1_701_500_000)

	if f.state.Params.BaseFee != baseFee {
		t.Fatalf("base_fee changed to %d after failed proposal", f.state.Params.BaseFee)
	}
	if got := f.state.PoolBalance(PoolTreasury, native); got < 400_000_000 {
		t.Fatalf("failed 999M spend drained treasury to %d", got)
	}
	st, err = f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	proposal, _ := st.Get(id)
	if proposal.Status != governance.Failed {
		t.Fatalf("status = %s", proposal.Status)
	}
	if err := f.state.CheckAll(); err != nil {
		t.Fatal(err)
	}
}

func TestGovernanceTreasuryBudgetOverflowUsesExactSum(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	native := protocol.NativeAsset(testNet)
	f.state.setUint(fmt.Sprintf(kGovBudget, "grants", native), ^uint64(0))
	entry, err := protocol.Encode(map[string]any{
		"v": uint64(1), "proposal": "p", "asset": native, "to": f.bob.Address,
		"amount": ^uint64(0), "category": "grants", "activation_height": uint64(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.state.set("gov/treasury/overflow", entry)
	before := f.state.Balance(f.bob.Address, native)
	_, err = f.state.actionTreasurySpend(governance.Action{
		Type: "treasury_spend",
		Params: map[string]any{
			"asset": native, "to": f.bob.Address, "amount": uint64(1), "category": "grants",
		},
	}, &governance.Proposal{Kind: governance.Treasury, ID: "p"})
	if CodeOf(err) != CodeLimitExceeded {
		t.Fatalf("want limit exceeded, got %v", err)
	}
	if !strings.Contains(err.Error(), "would spend 18446744073709551616 of 18446744073709551615") {
		t.Fatalf("inexact error: %v", err)
	}
	if got := f.state.Balance(f.bob.Address, native); got != before {
		t.Fatalf("balance changed to %d from %d", got, before)
	}
}

func TestGovernanceActionErrorsMatchPython(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	native := protocol.NativeAsset(testNet)
	cases := []struct {
		name   string
		kind   governance.Kind
		action governance.Action
		want   string
	}{
		{"unknown parameter", governance.Parameter, governance.Action{Type: "set_parameter", Params: map[string]any{"name": "nope", "value": uint64(1)}}, "INVALID_PAYLOAD: unknown parameter nope"},
		{"missing parameter name", governance.Parameter, governance.Action{Type: "set_parameter", Params: map[string]any{"value": uint64(1)}}, "INVALID_PAYLOAD: name must be text"},
		{"wrong parameter name", governance.Parameter, governance.Action{Type: "set_parameter", Params: map[string]any{"name": uint64(1), "value": uint64(1)}}, "INVALID_PAYLOAD: name must be text"},
		{"missing asset", governance.Treasury, governance.Action{Type: "set_treasury_budget", Params: map[string]any{"category": "grants", "limit": uint64(1)}}, "INVALID_PAYLOAD: asset must be text"},
		{"wrong asset", governance.Treasury, governance.Action{Type: "set_treasury_budget", Params: map[string]any{"category": "grants", "asset": uint64(1), "limit": uint64(1)}}, "INVALID_PAYLOAD: asset must be text"},
		{"missing amount", governance.Treasury, governance.Action{Type: "treasury_spend", Params: map[string]any{"asset": native, "to": f.bob.Address, "category": "grants"}}, "INVALID_PAYLOAD: amount must be unsigned"},
		{"unknown asset", governance.Treasury, governance.Action{Type: "treasury_spend", Params: map[string]any{"asset": "nope", "to": f.bob.Address, "amount": uint64(1), "category": "grants"}}, "UNKNOWN_ASSET: asset nope"},
		{"bad to address", governance.Treasury, governance.Action{Type: "treasury_spend", Params: map[string]any{"asset": native, "to": "bad", "amount": uint64(1), "category": "grants"}}, "INVALID_PAYLOAD: to must be a valid address"},
		{"min fee above base fee", governance.Parameter, governance.Action{Type: "set_parameter", Params: map[string]any{"name": "min_fee", "value": uint64(2000)}}, "INVALID_PAYLOAD: min_fee above base_fee"},
		{"max memo int overflow", governance.Parameter, governance.Action{Type: "set_parameter", Params: map[string]any{"name": "max_memo_bytes", "value": uint64(1) << 63}}, "INVALID_PAYLOAD: max_memo_bytes above max_int"},
		{"invalid policy document", governance.CompliancePolicy, governance.Action{Type: "set_shielded_policy", Params: map[string]any{"policy": "{"}}, "INVALID_PAYLOAD: invalid policy document"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := f.state.governanceRegistry().Apply(&governance.Proposal{
				Kind: tc.kind, Actions: []governance.Action{tc.action},
			})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestGovernanceRejectsUnknownParameter(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	baseFee := f.state.Params.BaseFee
	id := f.runProposal(t, f.alice, proposalInput{
		kind: "parameter",
		actions: []any{map[string]any{
			"type":   "set_parameter",
			"params": map[string]any{"name": "not_a_parameter", "value": uint64(1)},
		}},
	}, 1_700_000_100)
	if f.state.Params.BaseFee != baseFee {
		t.Fatal("unknown parameter changed state")
	}
	st, _ := f.state.Governance()
	p, _ := st.Get(id)
	if p.Status != governance.Failed {
		t.Fatalf("status = %s", p.Status)
	}
}
