package ledger

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

func TestNestedLengthClaimsDoNotReserveMemory(t *testing.T) {
	const total = 256 << 10
	raw := []byte{}
	for range 60 { // each level claims as many entries as bytes remain
		n := uint32(total - len(raw) - 10)
		raw = append(raw, 0xba, byte(n>>24), byte(n>>16), byte(n>>8), byte(n), 0x60)
	}
	raw = append(raw, make([]byte, total-len(raw))...)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := protocol.DecodeMap(raw); err == nil {
		t.Fatal("malformed input decoded")
	}
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Fatalf("decoding 256 KiB allocated %d MiB", got>>20)
	}
}

func TestExtraSignaturesAreRefused(t *testing.T) {
	f := newFixture(t)
	tx := f.tx(t, f.alice, protocol.TxTransfer, map[string]any{
		"asset": protocol.NativeAsset(testNet), "to": f.bob.Address, "amount": uint64(5),
	}, 0)
	tx.Signatures = append(tx.Signatures, tx.Signatures[0])
	if r := f.apply(t, tx); r.Success || r.Code != CodeBadSignature {
		t.Fatalf("duplicate signature: %+v", r)
	}
}

// TestDelegatorCannotBlockDelegate: a voter who then delegates to a larger holder
// does not stop that holder voting, and is not counted twice.
func TestDelegatorCannotBlockDelegate(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	now := uint64(1_700_000_100)
	do := func(kp *protocol.KeyPair, typ string, payload map[string]any, at uint64) {
		t.Helper()
		if r := f.applyAt(t, f.mkGovTx(t, kp, typ, payload, at), at); !r.Success {
			t.Fatalf("%s: %s %s", typ, r.Code, r.Error)
		}
	}
	do(f.bob, protocol.TxBond, map[string]any{"amount": uint64(50_000_000)}, now)
	do(f.carol, protocol.TxBond, map[string]any{"amount": uint64(1)}, now)
	submit := f.mkGovTx(t, f.alice, protocol.TxSubmitProposal, proposalPayload("p"), now)
	if r := f.applyAt(t, submit, now); !r.Success {
		t.Fatal(r.Error)
	}
	id := governance.ProposalID(testNet, f.alice.Address, submit.Nonce)
	st, _ := f.state.Governance()
	p, _ := st.Get(id)
	at := p.VotingStart
	if err := f.state.AdvanceGovernance(at); err != nil {
		t.Fatal(err)
	}
	do(f.carol, protocol.TxVoteProposal, map[string]any{"id": id, "option": "yes"}, at)
	do(f.carol, protocol.TxDelegate, map[string]any{"delegate": f.bob.Address}, at)
	do(f.bob, protocol.TxVoteProposal, map[string]any{"id": id, "option": "no"}, at)
	st, _ = f.state.Governance()
	if p, _ = st.Get(id); p.Yes != 1 || p.No == 0 || len(p.Votes[f.bob.Address].Delegators) != 0 {
		t.Fatalf("yes=%d no=%d", p.Yes, p.No)
	}
}

func proposalPayload(title string) map[string]any {
	return map[string]any{
		"kind": "parameter", "title": title, "deposit": uint64(100_000_000), "activation_height": uint64(10),
		"actions": []any{map[string]any{
			"type": "set_parameter", "params": map[string]any{"name": "base_fee", "value": uint64(2000)},
		}},
	}
}

func TestGovernanceStateIsBounded(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	now := uint64(1_700_000_100)
	f.ensureBonded(t, f.alice, now)
	big := proposalPayload(strings.Repeat("a", governance.MaxTitleBytes+1))
	if r := f.applyAt(t, f.mkGovTx(t, f.alice, protocol.TxSubmitProposal, big, now), now); r.Success {
		t.Fatal("oversized title accepted")
	}
	big = proposalPayload("p")
	big["actions"].([]any)[0].(map[string]any)["params"].(map[string]any)["pad"] = strings.Repeat("a", governance.MaxActionBytes)
	if r := f.applyAt(t, f.mkGovTx(t, f.alice, protocol.TxSubmitProposal, big, now), now); r.Success {
		t.Fatal("oversized actions accepted")
	}
	var first string
	for i := range governance.MaxFinished + 5 {
		at := now + uint64(i)
		tx := f.mkGovTx(t, f.alice, protocol.TxSubmitProposal, proposalPayload(fmt.Sprint(i)), at)
		id := governance.ProposalID(testNet, f.alice.Address, tx.Nonce)
		if i == 0 {
			first = id
		}
		if r := f.applyAt(t, tx, at); !r.Success {
			t.Fatal(r.Error)
		}
		if r := f.applyAt(t, f.mkGovTx(t, f.alice, protocol.TxCancelProposal, map[string]any{"id": id}, at), at); !r.Success {
			t.Fatal(r.Error)
		}
	}
	st, _ := f.state.Governance()
	if len(st.Proposals) > governance.MaxFinished+1 {
		t.Fatalf("%d proposals kept", len(st.Proposals))
	}
	if _, ok := st.Get(first); ok {
		t.Fatal("the oldest finished proposal was kept")
	}
}

func TestConsortiumAssetsAreHeldUnderTheirFullID(t *testing.T) {
	for key, want := range map[string]string{
		"balance/arce-devnet1q/arce:devnet":              "arce:devnet",
		"balance/arce-consortium1q/arce:consortium/acme": "arce:consortium/acme",
		"pool/treasury/arce:consortium/acme":             "arce:consortium/acme",
	} {
		if got, ok := heldAsset(key); !ok || got != want {
			t.Errorf("%s: %q", key, got)
		}
	}
	if _, ok := heldAsset("nonce/arce-devnet1q"); ok {
		t.Error("a nonce holds no asset")
	}
}
