package shielded

import (
	"bytes"
	"testing"
)

// pointFrom pads or truncates arbitrary bytes into a Point. Parsers reject
// points that are not on the curve, so this only feeds the decoders.
func pointFrom(raw []byte) Point {
	var p Point
	copy(p[:], raw)
	return p
}

func FuzzParsePoint(f *testing.F) {
	f.Add([]byte{})
	f.Add(make([]byte, 48))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 96 {
			return
		}
		_, _ = ParsePoint(raw)
	})
}

func FuzzEnvelope(f *testing.F) {
	key, err := NewSpendKey(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		f.Fatal(err)
	}
	note := Note{Asset: "arce:devnet", Amount: 42, Owner: key.Owner(), Rcm: [32]byte{2}}
	sealed, err := SealNote(note, key.IncomingKey().Public(), nil, bytes.NewReader(bytes.Repeat([]byte{3}, 4096)))
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte{})
	f.Add([]byte{0xa0})
	f.Add(sealed)
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 1<<16 {
			return
		}
		_ = ValidateEnvelope(raw)
		note, err := key.IncomingKey().Open(raw)
		if err == nil && len(note.Asset) > 1024 {
			t.Fatalf("asset %d bytes", len(note.Asset))
		}
	})
}

func FuzzNullifierProof(f *testing.F) {
	key, err := NewSpendKey(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		f.Fatal(err)
	}
	note := Note{Asset: "arce:devnet", Amount: 7, Owner: key.Owner(), Rcm: [32]byte{5}}
	cm, err := note.Commitment()
	if err != nil {
		f.Fatal(err)
	}
	nf := key.Nullifier(cm)
	proof, err := key.SignSpend(cm, bytes.NewReader(bytes.Repeat([]byte{6}, 4096)))
	if err != nil {
		f.Fatal(err)
	}
	owner := key.Owner()
	f.Add(owner[:], cm[:], nf[:], proof)
	f.Add([]byte{}, []byte{}, []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, pk, cm, nf, proof []byte) {
		if len(pk) > 96 || len(cm) > 96 || len(nf) > 96 || len(proof) > 1<<16 {
			return
		}
		_ = VerifyNullifierProof(pointFrom(pk), pointFrom(cm), pointFrom(nf), proof)
	})
}

func FuzzValueProof(f *testing.F) {
	key, err := NewSpendKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		f.Fatal(err)
	}
	note := Note{Asset: "arce:devnet", Amount: 99, Owner: key.Owner(), Rcm: [32]byte{8}}
	value, err := note.ValueCommitment(bytes.NewReader(bytes.Repeat([]byte{9}, 1<<16)))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(value.Commitment, value.Proof, value.Blinding)
	f.Add([]byte{}, []byte{}, []byte{})
	f.Fuzz(func(t *testing.T, commitment, proof, blinding []byte) {
		if len(commitment) > 96 || len(proof) > 1<<16 || len(blinding) > 64 {
			return
		}
		_ = VerifyValue(Value{Commitment: commitment, Proof: proof, Blinding: blinding})
	})
}
