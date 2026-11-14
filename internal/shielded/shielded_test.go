package shielded

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"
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

func TestValueRangeProof(t *testing.T) {
	for _, amount := range []uint64{0, 1, 2, 42, 1 << 40, math.MaxUint64} {
		v, err := CommitValue(amount, stream("range"))
		if err != nil {
			t.Fatal(err)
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
	owner := bytes.Repeat([]byte{7}, 32)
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
	if _, err := (Note{Asset: "arce:mainnet", Amount: 1, Owner: []byte{1}}).Commitment(); err == nil {
		t.Fatal("short owner key accepted")
	}
}

func TestNullifierBindsKeyAndCommitment(t *testing.T) {
	var k1, k2, cm [32]byte
	k1[0], k2[0], cm[0] = 1, 2, 3
	if DeriveNullifier(k1, cm) == DeriveNullifier(k2, cm) {
		t.Fatal("nullifier ignores the nullifier key")
	}
	cm2 := cm
	cm2[1] = 9
	if DeriveNullifier(k1, cm) == DeriveNullifier(k1, cm2) {
		t.Fatal("nullifier ignores the commitment")
	}
}

func TestSpendAuthorization(t *testing.T) {
	spend, err := NewSpendKey(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewSpendKey(bytes.Repeat([]byte{6}, 32))
	if err != nil {
		t.Fatal(err)
	}
	note := Note{Asset: "arce:devnet", Amount: 9, Owner: spend.Owner(), Rcm: [32]byte{4}}
	pool := NewPool()
	cm, err := pool.Insert(note)
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	if pool.Spent(nf) {
		t.Fatal("fresh nullifier reported spent")
	}
	if err := pool.Spend(cm, nf, spend.SignSpend(nf, cm)); err != nil {
		t.Fatalf("owner spend: %v", err)
	}
	if !pool.Spent(nf) {
		t.Fatal("spend not recorded")
	}
	if err := pool.Spend(cm, nf, spend.SignSpend(nf, cm)); !errors.Is(err, ErrDoubleUse) {
		t.Fatalf("replay = %v", err)
	}
	note2 := Note{Asset: "arce:devnet", Amount: 8, Owner: spend.Owner(), Rcm: [32]byte{9}}
	cm2, err := pool.Insert(note2)
	if err != nil {
		t.Fatal(err)
	}
	nf2 := spend.Nullifier(cm2)
	if err := pool.Spend(cm2, nf2, other.SignSpend(nf2, cm2)); !errors.Is(err, ErrForged) {
		t.Fatalf("forged authorization = %v", err)
	}
	// Signing a different nullifier does not authorize this one.
	if err := pool.Spend(cm2, nf2, spend.SignSpend(nf, cm2)); !errors.Is(err, ErrForged) {
		t.Fatalf("mismatched nullifier signature = %v", err)
	}
	var unknown [32]byte
	if err := pool.Spend(unknown, nf2, spend.SignSpend(nf2, unknown)); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown note = %v", err)
	}
	if _, err := pool.Insert(note); err == nil {
		t.Fatal("duplicate commitment accepted")
	}
}

func TestViewKeys(t *testing.T) {
	spend, err := NewSpendKey(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	auditor, err := NewAuditorKey(bytes.Repeat([]byte{9}, 32))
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
	stranger, err := NewSpendKey(bytes.Repeat([]byte{10}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.IncomingKey().Open(env); err == nil {
		t.Fatal("stranger decrypted the note")
	}
	otherAuditor, err := NewAuditorKey(bytes.Repeat([]byte{11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherAuditor.Open(env); err == nil {
		t.Fatal("wrong auditor decrypted the note")
	}
}

func TestPoolRootCoversNotesAndNullifiers(t *testing.T) {
	spend, err := NewSpendKey(bytes.Repeat([]byte{12}, 32))
	if err != nil {
		t.Fatal(err)
	}
	pool := NewPool()
	empty := pool.Root()
	note := Note{Asset: "arce:devnet", Amount: 1, Owner: spend.Owner(), Rcm: [32]byte{3}}
	cm, err := pool.Insert(note)
	if err != nil {
		t.Fatal(err)
	}
	afterInsert := pool.Root()
	if afterInsert == empty {
		t.Fatal("insert did not change the root")
	}
	nf := spend.Nullifier(cm)
	if err := pool.Spend(cm, nf, spend.SignSpend(nf, cm)); err != nil {
		t.Fatal(err)
	}
	if pool.Root() == afterInsert {
		t.Fatal("spend did not change the root")
	}
	owner, ok := pool.Owner(cm)
	if !ok || !bytes.Equal(owner, spend.Owner()) {
		t.Fatal("owner lookup failed")
	}
}
