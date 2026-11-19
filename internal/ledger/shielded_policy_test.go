package ledger

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/anorebel/coin/internal/compliance/policy"
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

func policyDocument(t *testing.T, version uint64, activation uint64, rules []policy.Rule, def policy.Default) string {
	t.Helper()
	raw, err := json.Marshal(policy.PolicySet{
		Network:  testNet,
		Versions: []policy.Version{{Version: version, ActivationHeight: activation, Default: def, Rules: rules}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func commitPolicy(t *testing.T, s *State, doc string) error {
	t.Helper()
	_, err := s.actionShieldedPolicy(
		governance.Action{Type: "set_shielded_policy", Params: map[string]any{"policy": doc}},
		&governance.Proposal{Kind: governance.CompliancePolicy},
	)
	return err
}

func attest(t *testing.T, priv ed25519.PrivateKey, asset, requirement string, version uint64, signer string) []byte {
	t.Helper()
	return ed25519.Sign(priv, shielded.AttestationMessage(testNet, asset, requirement, version, signer))
}

func complianceEntry(requirement string, signature []byte) map[string]any {
	return map[string]any{"requirement": requirement, "signature": signature}
}

func TestShieldedPolicyRequiresAttestation(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	requirement := shielded.AttestationPrefix + hex.EncodeToString(pub)

	rule := policy.Rule{
		ID: "allowlist", Priority: 10, Decision: policy.Allow,
		Requirements: []string{requirement},
		Match:        policy.Match{Assets: []string{native}},
	}
	doc := policyDocument(t, 1, 0, []policy.Rule{rule}, policy.Default{Decision: policy.Allow})
	if err := commitPolicy(t, f.state, doc); err != nil {
		t.Fatal(err)
	}
	if got, err := f.state.ShieldedPolicy(); err != nil || got == nil || got.Network != testNet {
		t.Fatalf("stored policy = %+v %v", got, err)
	}
	if raw, ok := f.state.ShieldedPolicyDocument(); !ok || string(raw) != doc {
		t.Fatalf("stored document = %q, want byte-identical", raw)
	}

	note := shielded.Note{Asset: native, Amount: 10, Owner: testSpendKey(t, 1).Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, testSpendKey(t, 1).IncomingKey().Public(), testRand(2))
	shield := func(nonce uint64, extra map[string]any) protocol.Tx {
		payload := map[string]any{
			"asset": native, "amount": uint64(10),
			"outputs": []any{outPayload(out)},
			"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
		}
		for k, v := range extra {
			payload[k] = v
		}
		return f.tx(t, f.alice, protocol.TxShield, payload, nonce)
	}

	if r := f.apply(t, shield(0, nil)); r.Success || r.Code != CodeComplianceRequired {
		t.Fatalf("missing attestation = %s %s", r.Code, r.Error)
	}
	bad := attest(t, priv, native, requirement, 1, f.bob.Address)
	if r := f.apply(t, shield(0, map[string]any{
		"compliance": []any{complianceEntry(requirement, bad)},
	})); r.Success || r.Code != CodeInvalidAttestation {
		t.Fatalf("wrong signer = %s %s", r.Code, r.Error)
	}
	good := attest(t, priv, native, requirement, 1, f.alice.Address)
	if r := f.apply(t, shield(0, map[string]any{
		"compliance": []any{complianceEntry(requirement, good)},
	})); !r.Success {
		t.Fatalf("valid attestation = %s %s", r.Code, r.Error)
	}
}

func TestShieldedPolicyActivationAndDecisions(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	requirement := shielded.AttestationPrefix + hex.EncodeToString(pub)
	rule := policy.Rule{
		ID: "deny-native", Priority: 10, Decision: policy.Deny, Reason: "jurisdiction",
		Requirements: []string{requirement},
		Match:        policy.Match{Assets: []string{native}},
	}
	// Active from height 5; before that no policy is in force.
	doc := policyDocument(t, 1, 5, []policy.Rule{rule}, policy.Default{Decision: policy.Allow})
	if err := commitPolicy(t, f.state, doc); err != nil {
		t.Fatal(err)
	}

	note := shielded.Note{Asset: native, Amount: 10, Owner: testSpendKey(t, 1).Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, testSpendKey(t, 1).IncomingKey().Public(), testRand(2))
	payload := map[string]any{
		"asset": native, "amount": uint64(10),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}
	tx := f.tx(t, f.alice, protocol.TxShield, payload, 0)
	if r := f.state.ApplyTx(tx, 1_700_000_100, 4); !r.Success {
		t.Fatalf("before activation = %s %s", r.Code, r.Error)
	}
	tx = f.tx(t, f.alice, protocol.TxShield, payload, 1)
	if r := f.state.ApplyTx(tx, 1_700_000_100, 5); r.Success || r.Code != CodePolicyDenied {
		t.Fatalf("deny = %s %s", r.Code, r.Error)
	}

	hold := policy.Rule{
		ID: "hold-native", Priority: 10, Decision: policy.Hold, Reason: "review",
		Match: policy.Match{Assets: []string{native}},
	}
	if err := commitPolicy(t, f.state, policyDocument(t, 2, 0, []policy.Rule{hold}, policy.Default{Decision: policy.Allow})); err != nil {
		t.Fatal(err)
	}
	tx = f.tx(t, f.alice, protocol.TxShield, payload, 1)
	if r := f.state.ApplyTx(tx, 1_700_000_100, 5); r.Success || r.Code != CodePolicyHold {
		t.Fatalf("hold = %s %s", r.Code, r.Error)
	}
}

func TestShieldedPolicyValidation(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)

	// A requirement the ledger cannot verify is refused at commit time.
	rule := policy.Rule{
		ID: "opaque", Priority: 1, Decision: policy.Allow,
		Requirements: []string{"allowlist"},
		Match:        policy.Match{Assets: []string{native}},
	}
	if err := commitPolicy(t, f.state, policyDocument(t, 1, 0, []policy.Rule{rule}, policy.Default{Decision: policy.Allow})); err == nil {
		t.Fatal("opaque requirement accepted")
	}

	// The document must name this network.
	raw, err := json.Marshal(policy.PolicySet{
		Network:  "arce:mainnet",
		Versions: []policy.Version{{Version: 1, Default: policy.Default{Decision: policy.Allow}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := commitPolicy(t, f.state, string(raw)); err == nil {
		t.Fatal("foreign network accepted")
	}

	// Only a compliance_policy proposal may set it.
	doc := policyDocument(t, 1, 0, nil, policy.Default{Decision: policy.Allow})
	_, err = f.state.actionShieldedPolicy(
		governance.Action{Type: "set_shielded_policy", Params: map[string]any{"policy": doc}},
		&governance.Proposal{Kind: governance.Treasury},
	)
	if err == nil {
		t.Fatal("wrong proposal kind accepted")
	}
}
