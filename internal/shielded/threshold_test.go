package shielded

import (
	"bytes"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

const thresholdNet = "arne:devnet"

func thresholdKey(t *testing.T, fill byte) *SpendKey {
	t.Helper()
	k, err := NewSpendKey(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// thresholdNotes makes notes for key with the given amounts and returns them
// with the value commitments the chain would store.
func thresholdNotes(t *testing.T, key *SpendKey, amounts ...uint64) ([]Note, []Point) {
	t.Helper()
	notes := make([]Note, len(amounts))
	cvs := make([]Point, len(amounts))
	for i, amount := range amounts {
		notes[i] = Note{Asset: "arce:devnet", Amount: amount, Owner: key.Owner()}
		if _, err := rand.Read(notes[i].Rcm[:]); err != nil {
			t.Fatal(err)
		}
		v, err := notes[i].ValueCommitment(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if cvs[i], err = ParsePoint(v.Commitment); err != nil {
			t.Fatal(err)
		}
	}
	return notes, cvs
}

func claim(direction string, bound uint64, context string) ThresholdClaim {
	return ThresholdClaim{Network: thresholdNet, Direction: direction, Bound: bound, Context: []byte(context)}
}

func TestThresholdProofs(t *testing.T) {
	key := thresholdKey(t, 1)
	notes, cvs := thresholdNotes(t, key, 400, 350, 250) // 1,000 in total
	for _, c := range []ThresholdClaim{
		claim(AtLeast, 1_000, "ctx"), // equal counts
		claim(AtLeast, 0, "ctx"),
		claim(AtLeast, 999, "ctx"),
		claim(AtMost, 1_000, "ctx"),
		claim(AtMost, 1<<63, "ctx"),
	} {
		proof, err := ProveThreshold(key, notes, c, rand.Reader)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if err := VerifyThreshold(cvs, key.Owner(), c, proof); err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	// One note on its own.
	proof, err := ProveThreshold(key, notes[:1], claim(AtLeast, 400, "ctx"), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyThreshold(cvs[:1], key.Owner(), claim(AtLeast, 400, "ctx"), proof); err != nil {
		t.Fatal(err)
	}
	// A false claim is refused, not proved.
	for _, c := range []ThresholdClaim{claim(AtLeast, 1_001, "ctx"), claim(AtMost, 999, "ctx")} {
		if _, err := ProveThreshold(key, notes, c, rand.Reader); !errors.Is(err, ErrThreshold) {
			t.Fatalf("%+v: proved a false claim (%v)", c, err)
		}
	}
}

func TestThresholdProofIsBound(t *testing.T) {
	key, stranger := thresholdKey(t, 1), thresholdKey(t, 2)
	notes, cvs := thresholdNotes(t, key, 3_000, 2_000)
	_, others := thresholdNotes(t, key, 3_000, 2_000)
	c := claim(AtLeast, 4_000, "verifier-a")
	proof, err := ProveThreshold(key, notes, c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	with := func(edit func(*ThresholdClaim)) ThresholdClaim {
		out := c
		edit(&out)
		return out
	}
	for name, check := range map[string]func() error{
		"lower bound": func() error {
			return VerifyThreshold(cvs, key.Owner(), with(func(c *ThresholdClaim) { c.Bound = 3_000 }), proof)
		},
		"higher bound": func() error {
			return VerifyThreshold(cvs, key.Owner(), with(func(c *ThresholdClaim) { c.Bound = 6_000 }), proof)
		},
		"other context": func() error {
			return VerifyThreshold(cvs, key.Owner(), with(func(c *ThresholdClaim) { c.Context = []byte("b") }), proof)
		},
		"other direction": func() error {
			return VerifyThreshold(cvs, key.Owner(), with(func(c *ThresholdClaim) { c.Direction = AtMost }), proof)
		},
		"other network": func() error {
			return VerifyThreshold(cvs, key.Owner(), with(func(c *ThresholdClaim) { c.Network = "arne:testnet" }), proof)
		},
		"other notes": func() error { return VerifyThreshold(others, key.Owner(), c, proof) },
		"one note left out": func() error {
			return VerifyThreshold(cvs[:1], key.Owner(), c, proof)
		},
		"notes reordered": func() error {
			return VerifyThreshold([]Point{cvs[1], cvs[0]}, key.Owner(), c, proof)
		},
		"other owner": func() error { return VerifyThreshold(cvs, stranger.Owner(), c, proof) },
		"flipped byte": func() error {
			bad := append([]byte(nil), proof...)
			bad[len(bad)/2] ^= 1
			return VerifyThreshold(cvs, key.Owner(), c, bad)
		},
	} {
		if err := check(); !errors.Is(err, ErrThreshold) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	if err := VerifyThreshold(cvs, key.Owner(), c, proof); err != nil {
		t.Fatal(err)
	}
}

// TestThresholdNeedsTheSpendKey: someone who knows a note's opening but not
// its spend key, such as the sender, cannot prove anything about it.
func TestThresholdNeedsTheSpendKey(t *testing.T) {
	owner, sender := thresholdKey(t, 1), thresholdKey(t, 2)
	notes, _ := thresholdNotes(t, owner, 9_000)
	if _, err := ProveThreshold(sender, notes, claim(AtLeast, 1, "ctx"), rand.Reader); !errors.Is(err, ErrThreshold) {
		t.Fatalf("proved with someone else's key: %v", err)
	}
}

func TestThresholdInputValidation(t *testing.T) {
	key := thresholdKey(t, 1)
	notes, cvs := thresholdNotes(t, key, 10, 20)
	dup := []Note{notes[0], notes[0]}
	if _, err := ProveThreshold(key, dup, claim(AtLeast, 1, "ctx"), rand.Reader); !errors.Is(err, ErrThreshold) {
		t.Fatalf("double-counted note: %v", err)
	}
	if err := VerifyThreshold([]Point{cvs[0], cvs[0]}, key.Owner(), claim(AtLeast, 1, "ctx"), []byte{0xa0}); !errors.Is(err, ErrThreshold) {
		t.Fatalf("verify double-counted note: %v", err)
	}
	mixed := []Note{notes[0], notes[1]}
	mixed[1].Asset = "usd:devnet"
	if _, err := ProveThreshold(key, mixed, claim(AtLeast, 1, "ctx"), rand.Reader); !errors.Is(err, ErrThreshold) {
		t.Fatalf("mixed assets: %v", err)
	}
	for _, c := range []ThresholdClaim{
		{Network: thresholdNet, Direction: "above", Bound: 1, Context: []byte("x")},
		{Network: thresholdNet, Direction: AtLeast, Bound: 1},
		{Network: thresholdNet, Direction: AtLeast, Bound: 1, Context: make([]byte, MaxThresholdContext+1)},
		{Direction: AtLeast, Bound: 1, Context: []byte("x")},
	} {
		if _, err := ProveThreshold(key, notes, c, rand.Reader); !errors.Is(err, ErrThreshold) {
			t.Fatalf("prove %+v: %v", c, err)
		}
		if err := VerifyThreshold(cvs, key.Owner(), c, []byte{0xa0}); !errors.Is(err, ErrThreshold) {
			t.Fatalf("verify %+v: %v", c, err)
		}
	}
}

// TestThresholdOwnerSignatureIsChecked alters only the owner signature, so the
// ring proof still verifies and the signature check alone must refuse it.
func TestThresholdOwnerSignatureIsChecked(t *testing.T) {
	key := thresholdKey(t, 1)
	notes, cvs := thresholdNotes(t, key, 500)
	c := claim(AtLeast, 100, "ctx")
	proof, err := ProveThreshold(key, notes, c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m, err := protocol.DecodeMap(proof)
	if err != nil {
		t.Fatal(err)
	}
	s := append([]byte(nil), m["owner_s"].([]byte)...)
	s[31] ^= 1
	m["owner_s"] = s
	forged, err := protocol.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	err = VerifyThreshold(cvs, key.Owner(), c, forged)
	if !errors.Is(err, ErrThreshold) || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("forged owner signature: %v", err)
	}
}
