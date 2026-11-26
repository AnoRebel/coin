package ledger

import (
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/shielded"
)

func installCircuit(s *State, version uint64, kind governance.Kind) (func(), error) {
	return s.actionInstallCircuit(
		governance.Action{Type: "install_shielded_circuit", Params: map[string]any{"version": version}},
		&governance.Proposal{Kind: kind},
	)
}

// TestCircuitUpgradeThroughGovernance models a chain that started with only
// the base circuit: a restart must not add circuit 3 on its own, and a
// suite_change proposal adds it.
func TestCircuitUpgradeThroughGovernance(t *testing.T) {
	f := newFixture(t)
	// Simulate an older chain by dropping the genesis range circuit.
	f.state.del(shielded.CircuitKey(shielded.RangeVersion))
	root := f.state.Root()

	restored, err := StateFromSnapshot(testNet, "arne-devnet-1", f.state.Params, f.state.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if restored.Root() != root {
		t.Fatal("restoring a state changed its root")
	}
	if _, ok := restored.ShieldedPool().Circuit(shielded.RangeVersion); ok {
		t.Fatal("restore installed a circuit governance never approved")
	}

	if _, err := installCircuit(restored, shielded.RangeVersion, governance.Treasury); err == nil {
		t.Fatal("wrong proposal kind accepted")
	}
	if _, err := installCircuit(restored, 99, governance.SuiteChange); err == nil {
		t.Fatal("unsupported circuit accepted")
	}
	restored.SetHeight(42)
	undo, err := installCircuit(restored, shielded.RangeVersion, governance.SuiteChange)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := restored.ShieldedPool().Circuit(shielded.RangeVersion)
	if !ok || c.ActivatedAt != 42 {
		t.Fatalf("installed circuit = %+v, %v", c, ok)
	}
	if _, err := installCircuit(restored, shielded.RangeVersion, governance.SuiteChange); err == nil {
		t.Fatal("installed the same circuit twice")
	}
	undo()
	if _, ok := restored.ShieldedPool().Circuit(shielded.RangeVersion); ok {
		t.Fatal("undo left the circuit installed")
	}
}

// TestCircuitInstallThroughProposal runs the real path: bonded voters submit,
// vote, queue, and execute a suite_change proposal, and only then does the
// pool accept version 3 proofs.
func TestCircuitInstallThroughProposal(t *testing.T) {
	f := newGovernanceFixture(t, 0)
	f.state.del(shielded.CircuitKey(shielded.RangeVersion))
	f.ensureBonded(t, f.alice, 1_700_000_100)
	f.ensureBonded(t, f.bob, 1_700_000_100)
	install := []any{map[string]any{
		"type": "install_shielded_circuit", "params": map[string]any{"version": uint64(shielded.RangeVersion)},
	}}

	// The wrong proposal kind fails at execution and leaves the pool alone.
	wrong := f.runProposal(t, f.alice, proposalInput{kind: "parameter", actions: install}, 1_700_000_100)
	st, err := f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := st.Get(wrong); p.Status != governance.Failed {
		t.Fatalf("parameter-kind install status = %s", p.Status)
	}
	if _, ok := f.state.ShieldedPool().Circuit(shielded.RangeVersion); ok {
		t.Fatal("a failed proposal installed the circuit")
	}

	id := f.runProposal(t, f.alice, proposalInput{kind: "suite_change", actions: install}, 1_700_500_000)
	st, err = f.state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := st.Get(id); p.Status != governance.Executed {
		t.Fatalf("suite_change status = %s", p.Status)
	}
	c, ok := f.state.ShieldedPool().Circuit(shielded.RangeVersion)
	if !ok || c.ActivatedAt != int64(f.state.Height()) {
		t.Fatalf("circuit = %+v ok=%v height=%d", c, ok, f.state.Height())
	}
	if err := f.state.CheckAll(); err != nil {
		t.Fatal(err)
	}
}
