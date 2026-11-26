package shielded

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"os"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

// TestRangeV2VectorsStillVerify keeps notes made before version 3 spendable:
// the frozen proofs must verify byte for byte.
func TestRangeV2VectorsStillVerify(t *testing.T) {
	raw, err := os.ReadFile("../../spec/vectors/shielded_range_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Values []struct {
			Amount     uint64 `json:"amount"`
			Commitment string `json:"commitment"`
			Proof      string `json:"proof"`
		} `json:"values"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Values) == 0 {
		t.Fatal("no frozen vectors")
	}
	for _, v := range doc.Values {
		cv, _ := hex.DecodeString(v.Commitment)
		proof, _ := hex.DecodeString(v.Proof)
		value := Value{Commitment: cv, Proof: proof}
		if err := VerifyValueAt(value, Version); err != nil {
			t.Fatalf("amount %d: %v", v.Amount, err)
		}
		if err := VerifyValueAt(value, RangeVersion); !errors.Is(err, ErrRange) {
			t.Fatalf("v2 proof accepted as v3: %v", err)
		}
	}
}

func TestRangeV3RoundTripAndSize(t *testing.T) {
	for _, amount := range []uint64{0, 1, 1_000_000, math.MaxUint64} {
		v, err := CommitValue(amount, stream("v3-size"))
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyValueAt(v, RangeVersion); err != nil {
			t.Fatalf("amount %d: %v", amount, err)
		}
		// 64 commitments, 128 responses, one challenge, plus CBOR framing:
		// 7614 bytes against 11940 for version 2.
		if len(v.Proof) > 7700 {
			t.Fatalf("proof is %d bytes", len(v.Proof))
		}
	}
}

func TestRangeV3RejectsTampering(t *testing.T) {
	v, err := CommitValue(12345, stream("v3-tamper"))
	if err != nil {
		t.Fatal(err)
	}
	encode := func(mutate func(map[string]any)) []byte {
		copied, _ := protocol.DecodeMap(v.Proof)
		mutate(copied)
		out, err := protocol.Encode(copied)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	flip := func(b []byte) []byte {
		c := append([]byte(nil), b...)
		c[len(c)-1] ^= 1
		return c
	}
	cases := map[string][]byte{
		"challenge": encode(func(m map[string]any) { m["e"] = flip(m["e"].([]byte)) }),
		"response":  encode(func(m map[string]any) { m["s1"].([]any)[5] = flip(m["s1"].([]any)[5].([]byte)) }),
		"swap bits": encode(func(m map[string]any) {
			cs := m["cs"].([]any)
			cs[0], cs[1] = cs[1], cs[0]
		}),
		"extra field": encode(func(m map[string]any) { m["x"] = uint64(1) }),
		"non-canonical": encode(func(m map[string]any) {
			// The group order plus the real scalar reduces to the same value.
			m["e"] = bytesOfBig(t, addOrder(m["e"].([]byte)))
		}),
	}
	for name, proof := range cases {
		if err := VerifyValueAt(Value{Commitment: v.Commitment, Proof: proof}, RangeVersion); err == nil {
			t.Fatalf("%s: tampered proof verified", name)
		}
	}
	other, err := CommitValue(12346, stream("v3-other"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyValueAt(Value{Commitment: other.Commitment, Proof: v.Proof}, RangeVersion); err == nil {
		t.Fatal("proof verified against another commitment")
	}
}

// groupOrder is the BLS12-381 scalar field order.
var groupOrder, _ = new(big.Int).SetString("73eda753299d7d483339d80809a1d80553bda402fffe5bfeffffffff00000001", 16)

func addOrder(b []byte) *big.Int {
	return new(big.Int).Add(new(big.Int).SetBytes(b), groupOrder)
}

func bytesOfBig(t *testing.T, n *big.Int) []byte {
	t.Helper()
	out := make([]byte, 32)
	if n.BitLen() > 256 {
		t.Fatal("scalar overflow")
	}
	return n.FillBytes(out)
}
