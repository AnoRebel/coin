package shielded

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/smt"
)

// stream returns a deterministic byte stream: SHA-256(prefix || counter).
func stream(prefix string) io.Reader {
	var buf bytes.Buffer
	var ctr [8]byte
	for i := uint64(0); buf.Len() < 64*1024; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		h := sha256.New()
		h.Write([]byte(prefix))
		h.Write(ctr[:])
		buf.Write(h.Sum(nil))
	}
	return &buf
}

func spendKey(t *testing.T, fill byte) *SpendKey {
	t.Helper()
	k, err := NewSpendKey(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestValueRangeProof(t *testing.T) {
	for _, amount := range []uint64{0, 1, 2, 42, 1 << 40, math.MaxUint64} {
		v, err := CommitValue(amount, stream("range"))
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Blinding) != 32 {
			t.Fatalf("amount %d: blinding length %d", amount, len(v.Blinding))
		}
		if err := VerifyValue(v); err != nil {
			t.Fatalf("amount %d: %v", amount, err)
		}
	}
}

func TestRangeProofRejectsTampering(t *testing.T) {
	v, err := CommitValue(1000, stream("tamper"))
	if err != nil {
		t.Fatal(err)
	}
	bad := Value{Commitment: append([]byte(nil), v.Commitment...), Proof: v.Proof}
	bad.Commitment[0] ^= 1
	if err := VerifyValue(bad); err == nil {
		t.Fatal("tampered commitment accepted")
	}
	bad = Value{Commitment: v.Commitment, Proof: append([]byte(nil), v.Proof...)}
	bad.Proof[len(bad.Proof)/2] ^= 1
	if err := VerifyValue(bad); err == nil {
		t.Fatal("tampered proof accepted")
	}
}

func TestNoteCommitmentHidesAssetAndAmount(t *testing.T) {
	owner := spendKey(t, 7).Owner()
	a := Note{Asset: "arce:mainnet", Amount: 100, Owner: owner, Rcm: [32]byte{1}}
	b := Note{Asset: "usdc:mainnet", Amount: 100, Owner: owner, Rcm: [32]byte{1}}
	c := Note{Asset: "arce:mainnet", Amount: 101, Owner: owner, Rcm: [32]byte{1}}
	d := Note{Asset: "arce:mainnet", Amount: 100, Owner: owner, Rcm: [32]byte{2}}
	ca, err := a.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]Note{"asset": b, "amount": c, "randomness": d} {
		cm, err := other.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		if cm == ca {
			t.Fatalf("%s change did not change the commitment", name)
		}
	}
	if _, err := (Note{Asset: "arce:mainnet", Amount: 1}).Commitment(); err == nil {
		t.Fatal("missing owner key accepted")
	}
}

// TestBinding ties a note commitment to its value commitment. This is the check
// that makes amount hiding sound: without it a note could claim one amount and
// its value commitment another.
func TestBinding(t *testing.T) {
	owner := spendKey(t, 21).Owner()
	note := Note{Asset: "arce:mainnet", Amount: 1_000_000, Owner: owner, Rcm: [32]byte{9}}
	cm, err := note.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	value, err := note.ValueCommitment(stream("bind"))
	if err != nil {
		t.Fatal(err)
	}
	cv, err := ParsePoint(value.Commitment)
	if err != nil {
		t.Fatal(err)
	}
	d, err := note.BlindingDifference(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyBinding(cm, cv, note.Asset, owner, d); err != nil {
		t.Fatalf("valid binding: %v", err)
	}

	if err := VerifyBinding(cm, cv, "usdc:mainnet", owner, d); !errors.Is(err, ErrBinding) {
		t.Fatalf("wrong asset = %v", err)
	}
	if err := VerifyBinding(cm, cv, note.Asset, spendKey(t, 22).Owner(), d); !errors.Is(err, ErrBinding) {
		t.Fatalf("wrong owner = %v", err)
	}
	bad := append([]byte(nil), d...)
	bad[0] ^= 1
	if err := VerifyBinding(cm, cv, note.Asset, owner, bad); !errors.Is(err, ErrBinding) {
		t.Fatalf("tampered blinding difference = %v", err)
	}

	// A value commitment for a different amount must not bind.
	other := note
	other.Amount = 1_000_001
	otherValue, err := other.ValueCommitment(stream("bind"))
	if err != nil {
		t.Fatal(err)
	}
	otherCV, err := ParsePoint(otherValue.Commitment)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyBinding(cm, otherCV, note.Asset, owner, d); !errors.Is(err, ErrBinding) {
		t.Fatalf("wrong amount = %v", err)
	}
}

func TestNullifierIsDeterministicAndKeyed(t *testing.T) {
	spend := spendKey(t, 1)
	other := spendKey(t, 2)
	cm, err := (Note{Asset: "arce:devnet", Amount: 5, Owner: spend.Owner(), Rcm: [32]byte{1}}).Commitment()
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	if nf != spend.Nullifier(cm) {
		t.Fatal("nullifier is not deterministic")
	}
	if nf == other.Nullifier(cm) {
		t.Fatal("nullifier ignores the key")
	}
	cm2 := cm
	cm2[47] ^= 1
	if nf == spend.Nullifier(cm2) {
		t.Fatal("nullifier ignores the commitment")
	}
}

func TestNullifierBaseRebuildsTheNullifier(t *testing.T) {
	spend := spendKey(t, 6)
	cm, err := (Note{Asset: "arce:devnet", Amount: 9, Owner: spend.Owner(), Rcm: [32]byte{4}}).Commitment()
	if err != nil {
		t.Fatal(err)
	}
	basePoint := NullifierBase(cm)
	base, err := parsePoint(basePoint[:])
	if err != nil {
		t.Fatalf("exported base is not a point: %v", err)
	}
	if got := pointOf(mulPoint(spend.nk, base)); got != spend.Nullifier(cm) {
		t.Fatal("a client using the exported base computes a different nullifier")
	}
}

func TestNullifierProof(t *testing.T) {
	spend := spendKey(t, 3)
	other := spendKey(t, 4)
	cm, err := (Note{Asset: "arce:devnet", Amount: 5, Owner: spend.Owner(), Rcm: [32]byte{7}}).Commitment()
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	proof, err := spend.SignSpend(cm, stream("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNullifierProof(spend.Owner(), cm, nf, proof); err != nil {
		t.Fatalf("valid proof: %v", err)
	}
	// Another key cannot authorize this note.
	bad, err := other.SignSpend(cm, stream("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNullifierProof(spend.Owner(), cm, nf, bad); !errors.Is(err, ErrForged) {
		t.Fatalf("forged proof = %v", err)
	}
	// The proof does not authorize a different nullifier.
	if err := VerifyNullifierProof(spend.Owner(), cm, other.Nullifier(cm), proof); !errors.Is(err, ErrForged) {
		t.Fatalf("wrong nullifier = %v", err)
	}
	// Nor a different commitment.
	cm2, err := (Note{Asset: "arce:devnet", Amount: 6, Owner: spend.Owner(), Rcm: [32]byte{7}}).Commitment()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNullifierProof(spend.Owner(), cm2, nf, proof); !errors.Is(err, ErrForged) {
		t.Fatalf("wrong commitment = %v", err)
	}
}

func TestBalanceCheck(t *testing.T) {
	owner := spendKey(t, 5).Owner()
	a := Note{Asset: "arce:devnet", Amount: 700, Owner: owner, Rcm: [32]byte{1}}
	b := Note{Asset: "arce:devnet", Amount: 300, Owner: owner, Rcm: [32]byte{2}}
	cv := func(n Note) Point {
		t.Helper()
		v, err := n.ValueCommitment(stream("balance"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := ParsePoint(v.Commitment)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ca, cb := cv(a), cv(b)

	// Shield: 1000 public in, two hidden outputs.
	if err := VerifyBalance(nil, []Point{ca, cb}, 1000, 0, NetBlinding(nil, []Note{a, b})); err != nil {
		t.Fatalf("shield balance: %v", err)
	}
	if err := VerifyBalance(nil, []Point{ca, cb}, 999, 0, NetBlinding(nil, []Note{a, b})); !errors.Is(err, ErrBalance) {
		t.Fatalf("under-shield = %v", err)
	}
	// Unshield: two hidden inputs, 1000 public out.
	if err := VerifyBalance([]Point{ca, cb}, nil, 0, 1000, NetBlinding([]Note{a, b}, nil)); err != nil {
		t.Fatalf("unshield balance: %v", err)
	}
	// Transfer: inputs equal outputs.
	if err := VerifyBalance([]Point{ca, cb}, []Point{ca, cb}, 0, 0, NetBlinding([]Note{a, b}, []Note{a, b})); err != nil {
		t.Fatalf("transfer balance: %v", err)
	}
	// A transfer that creates value fails.
	if err := VerifyBalance([]Point{ca}, []Point{cb}, 0, 0, NetBlinding([]Note{a}, []Note{b})); !errors.Is(err, ErrBalance) {
		t.Fatalf("value creation = %v", err)
	}
}

func newTestPool() *Pool {
	p := NewPool(smt.New())
	for _, c := range GenesisCircuits() {
		if err := p.InstallCircuit(c); err != nil {
			panic(err)
		}
	}
	return p
}

func TestPoolInsertAndSpend(t *testing.T) {
	spend := spendKey(t, 8)
	other := spendKey(t, 9)
	pool := newTestPool()
	note := Note{Asset: "arce:devnet", Amount: 9, Owner: spend.Owner(), Rcm: [32]byte{4}}
	out, err := BuildOutput(note, spend.IncomingKey().Public(), nil, stream("out"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Insert(note.Asset, out); err != nil {
		t.Fatal(err)
	}
	if err := pool.Insert(note.Asset, out); !errors.Is(err, ErrNote) {
		t.Fatalf("duplicate = %v", err)
	}
	rec, ok := pool.Note(out.CM)
	if !ok || rec.Asset != note.Asset || rec.Owner != spend.Owner() {
		t.Fatalf("note record = %+v, %v", rec, ok)
	}
	nf := spend.Nullifier(out.CM)
	if pool.Spent(nf) {
		t.Fatal("fresh nullifier reported spent")
	}
	proof, err := spend.SignSpend(out.CM, stream("spend"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Spend(note.Asset, out.CM, nf, proof); err != nil {
		t.Fatalf("owner spend: %v", err)
	}
	if !pool.Spent(nf) || !pool.SpentNote(out.CM) {
		t.Fatal("spend not recorded")
	}
	if _, err := pool.Spend(note.Asset, out.CM, nf, proof); !errors.Is(err, ErrDoubleUse) {
		t.Fatalf("replay = %v", err)
	}

	note2 := Note{Asset: "arce:devnet", Amount: 8, Owner: spend.Owner(), Rcm: [32]byte{9}}
	out2, err := BuildOutput(note2, spend.IncomingKey().Public(), nil, stream("out2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Insert(note2.Asset, out2); err != nil {
		t.Fatal(err)
	}
	nf2 := spend.Nullifier(out2.CM)
	forged, err := other.SignSpend(out2.CM, stream("spend"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Spend(note2.Asset, out2.CM, nf2, forged); !errors.Is(err, ErrForged) {
		t.Fatalf("forged spend = %v", err)
	}
	if _, err := pool.Spend("usdc:devnet", out2.CM, nf2, proof); !errors.Is(err, ErrForged) {
		t.Fatalf("cross-asset spend = %v", err)
	}
	var unknown Point
	unknown[0] = 1
	if _, err := pool.Spend(note2.Asset, unknown, nf2, proof); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown note = %v", err)
	}
}

// TestPoolRejectsUnboundOutput checks that an output whose value commitment
// hides a different amount than its note commitment is refused at insert, so a
// forged note never reaches the tree.
func TestProofVersionIsBound(t *testing.T) {
	note := Note{Asset: "arce:devnet", Amount: 42, Owner: spendKey(t, 21).Owner(), Rcm: [32]byte{5}}
	value, err := note.ValueCommitment(stream("version"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyValueAt(value, RangeVersion); err != nil {
		t.Fatalf("current version: %v", err)
	}
	if err := VerifyValueAt(value, Version); !errors.Is(err, ErrRange) {
		t.Fatalf("mismatched version: %v", err)
	}
	// Rewriting the claimed version is not enough: the proof shape and the
	// challenges bind it.
	rewritten := rewriteVersion(t, value.Proof, Version)
	if err := VerifyValueAt(Value{Commitment: value.Commitment, Proof: rewritten}, Version); err == nil {
		t.Fatal("rewritten range proof verified under another version")
	}

	spend := spendKey(t, 22)
	cm, err := Note{Asset: note.Asset, Amount: note.Amount, Owner: spend.Owner(), Rcm: note.Rcm}.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	proof, err := spend.SignSpend(cm, stream("nullifier-version"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNullifierProofAt(spend.Owner(), cm, nf, proof, Version); err != nil {
		t.Fatalf("current version: %v", err)
	}
	if err := VerifyNullifierProofAt(spend.Owner(), cm, nf, proof, Version+1); !errors.Is(err, ErrProof) {
		t.Fatalf("mismatched version: %v", err)
	}
	rewrittenNF := rewriteVersion(t, proof, Version+1)
	if err := VerifyNullifierProofAt(spend.Owner(), cm, nf, rewrittenNF, Version+1); !errors.Is(err, ErrForged) {
		t.Fatalf("rewritten nullifier proof: %v", err)
	}
}

func rewriteVersion(t *testing.T, proof []byte, version uint64) []byte {
	t.Helper()
	m, err := protocol.DecodeMap(proof)
	if err != nil {
		t.Fatal(err)
	}
	m["v"] = version
	out, err := protocol.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPoolRejectsUncommittedCircuit(t *testing.T) {
	pool := newTestPool()
	note := Note{Asset: "arce:devnet", Amount: 7, Owner: spendKey(t, 23).Owner(), Rcm: [32]byte{6}}
	out, err := BuildOutput(note, spendKey(t, 23).IncomingKey().Public(), nil, stream("uncommitted"))
	if err != nil {
		t.Fatal(err)
	}
	out.Proof = rewriteVersion(t, out.Proof, RangeVersion+1)
	if err := pool.Insert(note.Asset, out); !errors.Is(err, ErrProof) {
		t.Fatalf("uncommitted circuit: %v", err)
	}

	// A chain that only committed the base circuit refuses version 3 proofs
	// until governance installs it.
	base := NewPool(smt.New())
	for _, c := range BaseCircuits() {
		if err := base.InstallCircuit(c); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := BuildOutput(note, spendKey(t, 23).IncomingKey().Public(), nil, stream("uncommitted-2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := base.Insert(note.Asset, fresh); !errors.Is(err, ErrProof) {
		t.Fatalf("version 3 on a base-only pool: %v", err)
	}
	if err := base.InstallCircuit(NewCircuit(RangeVersion, 0)); err != nil {
		t.Fatal(err)
	}
	if err := base.Insert(note.Asset, fresh); err != nil {
		t.Fatalf("after install: %v", err)
	}
}

func TestPoolRejectsUnboundOutput(t *testing.T) {
	spend := spendKey(t, 11)
	pool := newTestPool()
	note := Note{Asset: "arce:devnet", Amount: 500, Owner: spend.Owner(), Rcm: [32]byte{2}}
	out, err := BuildOutput(note, spend.IncomingKey().Public(), nil, stream("unbound"))
	if err != nil {
		t.Fatal(err)
	}
	other := note
	other.Amount = 501
	value, err := other.ValueCommitment(stream("unbound"))
	if err != nil {
		t.Fatal(err)
	}
	cv, err := ParsePoint(value.Commitment)
	if err != nil {
		t.Fatal(err)
	}
	out.CV = cv
	out.Proof = value.Proof
	if err := pool.Insert(note.Asset, out); !errors.Is(err, ErrBinding) {
		t.Fatalf("unbound output = %v", err)
	}
	// A range proof over a different commitment is refused too.
	if err := pool.Insert(note.Asset, Output{CM: out.CM, CV: cv, Owner: out.Owner, D: out.D, Proof: []byte{0xff}}); err == nil {
		t.Fatal("garbage range proof accepted")
	}
}

func TestViewKeys(t *testing.T) {
	spend := spendKey(t, 12)
	auditor, err := NewAuditorKey(bytes.Repeat([]byte{13}, 32))
	if err != nil {
		t.Fatal(err)
	}
	note := Note{Asset: "arce:devnet", Amount: 250, Owner: spend.Owner(), Rcm: [32]byte{2}}
	env, err := SealNote(note, spend.IncomingKey().Public(), auditor.Public(), stream("seal"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := spend.IncomingKey().Open(env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Asset != note.Asset || got.Amount != note.Amount || got.Rcm != note.Rcm {
		t.Fatalf("opened note = %+v", got)
	}
	cm, err := note.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	view := spend.FullViewKey()
	if view.Nullifier(cm) != spend.Nullifier(cm) {
		t.Fatal("view key derives a different nullifier")
	}
	audit, err := auditor.Open(env)
	if err != nil {
		t.Fatal(err)
	}
	if audit.Asset != note.Asset || audit.Amount != note.Amount {
		t.Fatalf("audit = %+v", audit)
	}
	stranger := spendKey(t, 14)
	if _, err := stranger.IncomingKey().Open(env); err == nil {
		t.Fatal("stranger decrypted the note")
	}
	otherAuditor, err := NewAuditorKey(bytes.Repeat([]byte{15}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherAuditor.Open(env); err == nil {
		t.Fatal("wrong auditor decrypted the note")
	}
}
