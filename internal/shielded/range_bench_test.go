package shielded

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func BenchmarkVerifyRangeV3(b *testing.B) {
	v, err := CommitValue(1_000_000, stream("bench"))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		if err := VerifyValueAt(v, RangeVersion); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyRangeV2(b *testing.B) {
	raw, err := os.ReadFile("../../spec/vectors/shielded_range_v2.json")
	if err != nil {
		b.Fatal(err)
	}
	var doc struct {
		Values []struct{ Commitment, Proof string } `json:"values"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		b.Fatal(err)
	}
	cv, _ := hex.DecodeString(doc.Values[1].Commitment)
	proof, _ := hex.DecodeString(doc.Values[1].Proof)
	v := Value{Commitment: cv, Proof: proof}
	b.ResetTimer()
	for range b.N {
		if err := VerifyValueAt(v, Version); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkProveRangeV3(b *testing.B) {
	for range b.N {
		if _, err := CommitValue(1_000_000, stream("bench")); err != nil {
			b.Fatal(err)
		}
	}
}
