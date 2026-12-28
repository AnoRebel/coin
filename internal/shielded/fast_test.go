package shielded

import (
	"bytes"
	"testing"

	"github.com/cloudflare/circl/ecc/bls12381"
)

// The verifier's shortcut must give exactly what the plain method gives, or
// nodes would disagree about a proof.
func TestMulHMatchesScalarMult(t *testing.T) {
	scalars := []*bls12381.Scalar{uintScalar(0), uintScalar(1), uintScalar(255), uintScalar(256), subScalars(uintScalar(0), uintScalar(1))}
	rnd := stream("mulH")
	for range 200 {
		s, err := randomScalar(rnd)
		if err != nil {
			t.Fatal(err)
		}
		scalars = append(scalars, s)
	}
	for _, s := range scalars {
		if got, want := mulH(s), mulPoint(s, hGenerator); !got.IsEqual(want) || !bytes.Equal(pointBytes(got), pointBytes(want)) {
			t.Fatalf("scalar %x: got %x, want %x", scalarBytes(s), pointBytes(got), pointBytes(want))
		}
	}
}
