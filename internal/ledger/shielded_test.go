package ledger

import (
	"bytes"
	"io"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

func testSpendKey(t *testing.T, fill byte) *shielded.SpendKey {
	t.Helper()
	k, err := shielded.NewSpendKey(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func testRand(fill byte) io.Reader { return bytes.NewReader(bytes.Repeat([]byte{fill}, 64*1024)) }

func testOutput(t *testing.T, note shielded.Note, recipient []byte, rnd io.Reader) shielded.Output {
	t.Helper()
	out, err := shielded.BuildOutput(note, recipient, nil, rnd)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func outPayload(o shielded.Output) map[string]any {
	return map[string]any{
		"cm": o.CM[:], "cv": o.CV[:], "owner": o.Owner[:],
		"d": o.D, "proof": o.Proof, "enc": o.Enc,
	}
}

func inPayload(cm, nf shielded.Point, proof []byte) map[string]any {
	return map[string]any{"cm": cm[:], "nf": nf[:], "proof": proof}
}

func makeSpendInput(t *testing.T, spend *shielded.SpendKey, note shielded.Note) (shielded.Point, shielded.Point, []byte) {
	t.Helper()
	cm, err := note.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	proof, err := spend.SignSpend(cm, testRand(7))
	if err != nil {
		t.Fatal(err)
	}
	return cm, nf, proof
}

func TestShieldTransferUnshield(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	alice := testSpendKey(t, 1)
	bob := testSpendKey(t, 2)

	note := shielded.Note{Asset: native, Amount: 1_000_000, Owner: alice.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, alice.IncomingKey().Public(), testRand(3))
	before := f.state.Balance(f.alice.Address, native)

	r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(1_000_000),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0))
	if !r.Success {
		t.Fatalf("shield failed: %s %s", r.Code, r.Error)
	}
	if got := f.state.ShieldedReserve(native); got != 1_000_000 {
		t.Fatalf("reserve = %d", got)
	}
	if got := f.state.Balance(f.alice.Address, native); got != before-1_000_000-r.Fee {
		t.Fatalf("alice balance = %d", got)
	}
	if rec, ok := f.state.ShieldedPool().Note(out.CM); !ok || rec.Asset != native {
		t.Fatal("note not stored")
	}

	// Alice sends the whole note to Bob.
	bobNote := shielded.Note{Asset: native, Amount: 1_000_000, Owner: bob.Owner(), Rcm: [32]byte{2}}
	bobOut := testOutput(t, bobNote, bob.IncomingKey().Public(), testRand(4))
	cm, nf, proof := makeSpendInput(t, alice, note)
	r = f.apply(t, f.tx(t, f.alice, protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(bobOut)},
		"net_r":   shielded.NetBlinding([]shielded.Note{note}, []shielded.Note{bobNote}),
	}, 1))
	if !r.Success {
		t.Fatalf("transfer failed: %s %s", r.Code, r.Error)
	}

	// Bob withdraws 600_000 to Carol and keeps 400_000 as change.
	change := shielded.Note{Asset: native, Amount: 400_000, Owner: bob.Owner(), Rcm: [32]byte{5}}
	changeOut := testOutput(t, change, bob.IncomingKey().Public(), testRand(6))
	cm, nf, proof = makeSpendInput(t, bob, bobNote)
	carolBefore := f.state.Balance(f.carol.Address, native)
	r = f.apply(t, f.tx(t, f.bob, protocol.TxUnshield, map[string]any{
		"asset": native, "amount": uint64(600_000), "to": f.carol.Address,
		"inputs":  []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(changeOut)},
		"net_r":   shielded.NetBlinding([]shielded.Note{bobNote}, []shielded.Note{change}),
	}, 0))
	if !r.Success {
		t.Fatalf("unshield failed: %s %s", r.Code, r.Error)
	}
	if got := f.state.Balance(f.carol.Address, native); got != carolBefore+600_000 {
		t.Fatalf("carol balance = %d", got)
	}
	if got := f.state.ShieldedReserve(native); got != 400_000 {
		t.Fatalf("reserve after withdraw = %d", got)
	}
	if !f.state.ShieldedPool().SpentNote(bobOut.CM) {
		t.Fatal("input note not marked spent")
	}
	if err := f.state.CheckConservation(native); err != nil {
		t.Fatal(err)
	}
}

func TestShieldedRejectsForgedOutput(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	spend := testSpendKey(t, 1)
	note := shielded.Note{Asset: native, Amount: 500, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, spend.IncomingKey().Public(), testRand(2))
	other := note
	other.Amount = 501
	value, err := other.ValueCommitment(testRand(2))
	if err != nil {
		t.Fatal(err)
	}
	out.CV, err = shielded.ParsePoint(value.Commitment)
	if err != nil {
		t.Fatal(err)
	}
	out.Proof = value.Proof

	before := f.state.Balance(f.alice.Address, native)
	r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(500),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0))
	if r.Success || r.Code != CodeInvalidPayload {
		t.Fatalf("forged output = %s %s", r.Code, r.Error)
	}
	// Only the fee is charged; the 500 never leaves the account.
	if got := f.state.Balance(f.alice.Address, native); got != before-r.Fee {
		t.Fatalf("balance = %d, want %d", got, before-r.Fee)
	}
	if got := f.state.ShieldedReserve(native); got != 0 {
		t.Fatal("reserve changed on failure")
	}
}

func TestShieldedDoubleSpend(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	spend := testSpendKey(t, 1)
	note := shielded.Note{Asset: native, Amount: 1_000, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, spend.IncomingKey().Public(), testRand(2))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(1_000),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0)); !r.Success {
		t.Fatalf("shield failed: %s %s", r.Code, r.Error)
	}

	dest := shielded.Note{Asset: native, Amount: 1_000, Owner: testSpendKey(t, 2).Owner(), Rcm: [32]byte{3}}
	destOut := testOutput(t, dest, testSpendKey(t, 2).IncomingKey().Public(), testRand(4))
	cm, nf, proof := makeSpendInput(t, spend, note)
	payload := map[string]any{
		"asset": native, "inputs": []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(destOut)},
		"net_r":   shielded.NetBlinding([]shielded.Note{note}, []shielded.Note{dest}),
	}
	precheck := func(typ string, payload map[string]any, nonce uint64) error {
		return f.state.PrecheckShielded(f.tx(t, f.alice, typ, payload, nonce), 0)
	}
	if err := precheck(protocol.TxShieldedTransfer, payload, 1); err != nil {
		t.Fatalf("precheck of a valid spend: %v", err)
	}
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShieldedTransfer, payload, 1)); !r.Success {
		t.Fatalf("first spend failed: %s %s", r.Code, r.Error)
	}
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShieldedTransfer, payload, 2)); r.Success {
		t.Fatal("replay accepted")
	}
	// The cheap mempool check drops a spent note and an output that exists.
	spent := map[string]any{"asset": native, "amount": uint64(1), "inputs": payload["inputs"]}
	if err := precheck(protocol.TxUnshield, spent, f.state.Nonce(f.alice.Address)); err == nil {
		t.Fatal("precheck passed a spent note")
	}
	taken := map[string]any{"asset": native, "amount": uint64(1), "outputs": payload["outputs"]}
	if err := precheck(protocol.TxShield, taken, f.state.Nonce(f.alice.Address)); err == nil {
		t.Fatal("precheck passed an output that exists")
	}
}

func TestShieldedRejectsWrongAssetAndInflation(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	spend := testSpendKey(t, 1)
	note := shielded.Note{Asset: native, Amount: 1_000, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, spend.IncomingKey().Public(), testRand(2))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(1_000),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0)); !r.Success {
		t.Fatalf("shield failed: %s %s", r.Code, r.Error)
	}
	cm, nf, proof := makeSpendInput(t, spend, note)

	// Wrong asset: the note is not in that asset's reserve.
	other := "usdc:devnet"
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShieldedTransfer, map[string]any{
		"asset": other, "inputs": []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding([]shielded.Note{note}, []shielded.Note{note}),
	}, 1)); r.Success {
		t.Fatal("cross-asset spend accepted")
	}

	// Inflation: outputs exceed inputs.
	big := note
	big.Amount = 2_000
	bigOut := testOutput(t, big, spend.IncomingKey().Public(), testRand(3))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(bigOut)},
		"net_r":   shielded.NetBlinding([]shielded.Note{note}, []shielded.Note{big}),
	}, 2)); r.Success {
		t.Fatal("value inflation accepted")
	}
}

func TestShieldedReservesListing(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	spend := testSpendKey(t, 1)
	note := shielded.Note{Asset: native, Amount: 10, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, spend.IncomingKey().Public(), testRand(2))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(10),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0)); !r.Success {
		t.Fatalf("shield failed: %s %s", r.Code, r.Error)
	}
	reserves := f.state.ShieldedReserves()
	if len(reserves) != 1 || reserves[0].Asset != native || reserves[0].Amount != 10 {
		t.Fatalf("reserves = %+v", reserves)
	}
}

func TestShieldedNotesByOwner(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	spend := testSpendKey(t, 1)
	note := shielded.Note{Asset: native, Amount: 10, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, spend.IncomingKey().Public(), testRand(2))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": uint64(10),
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0)); !r.Success {
		t.Fatalf("shield failed: %s %s", r.Code, r.Error)
	}

	notes, cursor := f.state.ShieldedNotes(spend.Owner(), "", 10)
	if len(notes) != 1 || notes[0].Commitment != out.CM.String() || notes[0].Spent || cursor != "" {
		t.Fatalf("notes = %+v cursor %q", notes, cursor)
	}
	if other, _ := f.state.ShieldedNotes(testSpendKey(t, 2).Owner(), "", 10); len(other) != 0 {
		t.Fatalf("foreign owner sees %+v", other)
	}

	// A page of one returns the commitment as the cursor and nothing after it.
	page, cursor := f.state.ShieldedNotes(spend.Owner(), "", 1)
	if len(page) != 1 || cursor != out.CM.String() {
		t.Fatalf("page = %+v cursor %q", page, cursor)
	}
	if rest, _ := f.state.ShieldedNotes(spend.Owner(), cursor, 1); len(rest) != 0 {
		t.Fatalf("second page = %+v", rest)
	}
}
