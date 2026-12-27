package ledger

import (
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

// TestHybridSuiteThroughProposal: hybrid accounts can receive funds at any time
// but spend them only after a suite_change proposal executes, and a restart
// keeps the setting.
func TestHybridSuiteThroughProposal(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	hybrid := f.carol.Hybrid()
	if hybrid.Address == f.carol.Address {
		t.Fatal("hybrid account shares the Ed25519 address")
	}
	const start = uint64(1_700_000_100)
	native := protocol.NativeAsset(testNet)
	pay := func(from *protocol.KeyPair, to string, amount, now uint64) Receipt {
		return f.applyAt(t, f.mkGovTx(t, from, protocol.TxTransfer, map[string]any{
			"to": to, "asset": native, "amount": amount,
		}, now), now)
	}
	if r := pay(f.alice, hybrid.Address, 10_000_000, start); !r.Success {
		t.Fatalf("fund: %s %s", r.Code, r.Error)
	}
	if r := pay(hybrid, f.bob.Address, 1_000, start); r.Success || r.Code != CodeBadSignature {
		t.Fatalf("hybrid spend before enabling: %+v", r)
	}

	enable := []any{map[string]any{
		"type": "enable_signature_suite", "params": map[string]any{"suite": protocol.SuiteHybrid},
	}}
	for _, step := range []struct {
		kind string
		now  uint64
		want governance.Status
	}{
		{"parameter", start, governance.Failed},
		{"suite_change", 1_700_500_000, governance.Executed},
		{"suite_change", 1_701_000_000, governance.Failed}, // already enabled
	} {
		id := f.runProposal(t, f.alice, proposalInput{kind: step.kind, actions: enable}, step.now)
		st, err := f.state.Governance()
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := st.Get(id); p.Status != step.want {
			t.Fatalf("%s at %d: status %s, want %s", step.kind, step.now, p.Status, step.want)
		}
		if got := len(f.state.SignatureSuites()) == 2; got != (step.kind == "suite_change") {
			t.Fatalf("after %s: suites %v", step.kind, f.state.SignatureSuites())
		}
	}

	const later = uint64(1_701_500_000)
	if r := pay(hybrid, f.bob.Address, 1_000, later); !r.Success {
		t.Fatalf("hybrid spend: %s %s", r.Code, r.Error)
	}
	if info, _ := f.state.Account(hybrid.Address); info.Auth != protocol.SuiteHybrid {
		t.Fatalf("auth = %q", info.Auth)
	}

	// The Ed25519 half alone cannot spend, under either suite name.
	for _, suite := range []string{protocol.SuiteEd25519, protocol.SuiteHybrid} {
		tx := f.mkGovTx(t, f.carol, protocol.TxTransfer, map[string]any{
			"to": f.bob.Address, "asset": native, "amount": uint64(1),
		}, later)
		tx.Signer, tx.Nonce, tx.Signatures = hybrid.Address, 1, nil
		payload, err := tx.SigningPayload(suite, "tx")
		if err != nil {
			t.Fatal(err)
		}
		tx.Signatures = []protocol.Signature{{Suite: suite, PubKey: f.carol.Public, Sig: f.carol.Sign(payload)}}
		if r := f.applyAt(t, tx, later); r.Success || r.Code != CodeBadSignature {
			t.Fatalf("%s half-signature accepted: %+v", suite, r)
		}
	}
	// Breaking either half breaks the whole signature.
	for _, at := range []int{0, 64} {
		tx := f.mkGovTx(t, hybrid, protocol.TxTransfer, map[string]any{
			"to": f.bob.Address, "asset": native, "amount": uint64(1),
		}, later)
		tx.Signatures[0].Sig[at] ^= 1
		if r := f.applyAt(t, tx, later); r.Success || r.Code != CodeBadSignature {
			t.Fatalf("tampered byte %d accepted: %+v", at, r)
		}
	}

	restored, err := StateFromSnapshot(testNet, f.state.Chain, f.state.Params, f.state.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if restored.Root() != f.state.Root() || len(restored.SignatureSuites()) != 2 {
		t.Fatal("restart changed the root or lost the suite")
	}
}
