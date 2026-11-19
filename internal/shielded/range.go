package shielded

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/cloudflare/circl/ecc/bls12381"

	"github.com/anorebel/coin/internal/protocol"
)

// Value is a Pedersen commitment to an amount plus a proof that the committed
// amount lies in [0, 2^64). The commitment hides the amount; the proof reveals
// nothing but its range.
type Value struct {
	Commitment []byte // 48-byte compressed G1 point
	Proof      []byte // canonical CBOR range proof
	Blinding   []byte // 32-byte scalar, the commitment's H coefficient
}

func randomScalar(rnd io.Reader) (*bls12381.Scalar, error) {
	var b [32]byte
	if _, err := io.ReadFull(rnd, b[:]); err != nil {
		return nil, err
	}
	return scalarFromHash(b[:]), nil
}

// bitGenerators[i] is 2^i * G, so summing bit commitments reproduces the
// amount rather than its popcount.
var bitGenerators = func() []*bls12381.G1 {
	out := make([]*bls12381.G1, RangeBits)
	p := bls12381.G1Generator()
	for i := range out {
		out[i] = p
		p = addPoints(p, p)
	}
	return out
}()

// CommitValue commits to amount with fresh randomness and proves the range.
//
// Each bit gets a commitment C_i = b_i*(2^i*G) + r_i*H and a two-branch
// Chaum-Pedersen proof that C_i opens to 0 or to 2^i*G. The value commitment is
// the sum of the bit commitments, so the same proof shows the total is in
// range and the sum is exactly amount*G + r*H.
func CommitValue(amount uint64, rnd io.Reader) (Value, error) {
	blind, err := randomScalar(rnd)
	if err != nil {
		return Value{}, err
	}
	return commitValue(amount, blind, rnd)
}

// commitValue proves a range for a value commitment with a caller-chosen
// blinding. The last bit's blinding absorbs the difference so the sum is
// exactly blind; that lets a note derive its blinding from its randomness.
func commitValue(amount uint64, blind *bls12381.Scalar, rnd io.Reader) (Value, error) {
	bits := RangeBits
	cs := make([]*bls12381.G1, bits)
	rs := make([]*bls12381.Scalar, bits)
	nonces := make([]*bls12381.Scalar, bits)
	a0s := make([]*bls12381.G1, bits)
	a1s := make([]*bls12381.G1, bits)
	e0s := make([]*bls12381.Scalar, bits)
	e1s := make([]*bls12381.Scalar, bits)
	s0s := make([]*bls12381.Scalar, bits)
	s1s := make([]*bls12381.Scalar, bits)

	sum := new(bls12381.Scalar)
	for i := 0; i < bits-1; i++ {
		r, err := randomScalar(rnd)
		if err != nil {
			return Value{}, err
		}
		rs[i] = r
		sum = addScalars(sum, r)
	}
	rs[bits-1] = subScalars(blind, sum)

	for i := 0; i < bits; i++ {
		r := rs[i]
		c := mulPoint(r, hGenerator)
		bit := (amount >> uint(i)) & 1
		if bit == 1 {
			c = addPoints(c, bitGenerators[i])
		}
		cs[i] = c
		k, err := randomScalar(rnd)
		if err != nil {
			return Value{}, err
		}
		nonces[i] = k
		if bit == 0 {
			// Prove knowledge of r for C; simulate the branch C - 2^i*G.
			a0s[i] = mulPoint(k, hGenerator)
			e1, err := randomScalar(rnd)
			if err != nil {
				return Value{}, err
			}
			e1s[i] = e1
			s1, err := randomScalar(rnd)
			if err != nil {
				return Value{}, err
			}
			s1s[i] = s1
			a1s[i] = subPoints(mulPoint(s1, hGenerator),
				mulPoint(e1, subPoints(c, bitGenerators[i])))
		} else {
			// Prove knowledge of r for C - 2^i*G; simulate the branch C.
			a1s[i] = mulPoint(k, hGenerator)
			e0, err := randomScalar(rnd)
			if err != nil {
				return Value{}, err
			}
			e0s[i] = e0
			s0, err := randomScalar(rnd)
			if err != nil {
				return Value{}, err
			}
			s0s[i] = s0
			a0s[i] = subPoints(mulPoint(s0, hGenerator),
				mulPoint(e0, c))
		}
	}

	cv := new(bls12381.G1)
	cv.SetIdentity()
	for _, c := range cs {
		cv = addPoints(cv, c)
	}

	for i := 0; i < bits; i++ {
		e := rangeChallenge(Version, cv, i, cs[i], a0s[i], a1s[i])
		bit := (amount >> uint(i)) & 1
		if bit == 0 {
			e0 := subScalars(e, e1s[i])
			e0s[i] = e0
			s0s[i] = addScalars(nonces[i], mulScalars(e0, rs[i]))
		} else {
			e1 := subScalars(e, e0s[i])
			e1s[i] = e1
			s1s[i] = addScalars(nonces[i], mulScalars(e1, rs[i]))
		}
	}

	proof, err := protocol.Encode(map[string]any{
		"v":    uint64(Version),
		"bits": uint64(bits),
		"cs":   pointsToAny(cs),
		"e0":   scalarsToAny(e0s),
		"e1":   scalarsToAny(e1s),
		"s0":   scalarsToAny(s0s),
		"s1":   scalarsToAny(s1s),
	})
	if err != nil {
		return Value{}, err
	}
	return Value{Commitment: pointBytes(cv), Proof: proof, Blinding: scalarBytes(blind)}, nil
}

// VerifyValue checks a proof against the circuit version it claims. Callers
// that accept proofs from the wire should use VerifyValueAt after checking that
// version is committed.
func VerifyValue(v Value) error {
	version, err := proofVersion(v.Proof)
	if err != nil {
		return err
	}
	return VerifyValueAt(v, version)
}

// VerifyValueAt checks every branch proof against an explicit circuit version.
// A proof made for another version fails, even if its shape is identical.
func VerifyValueAt(v Value, version uint64) error {
	m, err := protocol.DecodeMap(v.Proof)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRange, err)
	}
	if len(m) != 7 {
		return fmt.Errorf("%w: unknown field", ErrRange)
	}
	claimed, _ := m["v"].(uint64)
	if claimed != version {
		return fmt.Errorf("%w: version", ErrRange)
	}
	bits64, _ := m["bits"].(uint64)
	if bits64 == 0 || bits64 > RangeBits {
		return fmt.Errorf("%w: bit width", ErrRange)
	}
	bits := int(bits64)
	cs, err := anyToPoints(m["cs"], bits)
	if err != nil {
		return err
	}
	e0s, err := anyToScalars(m["e0"], bits)
	if err != nil {
		return err
	}
	e1s, err := anyToScalars(m["e1"], bits)
	if err != nil {
		return err
	}
	s0s, err := anyToScalars(m["s0"], bits)
	if err != nil {
		return err
	}
	s1s, err := anyToScalars(m["s1"], bits)
	if err != nil {
		return err
	}
	cv, err := parsePoint(v.Commitment)
	if err != nil {
		return err
	}
	sum := new(bls12381.G1)
	sum.SetIdentity()
	for i := 0; i < bits; i++ {
		c := cs[i]
		a0 := subPoints(mulPoint(s0s[i], hGenerator),
			mulPoint(e0s[i], c))
		p1 := subPoints(c, bitGenerators[i])
		a1 := subPoints(mulPoint(s1s[i], hGenerator),
			mulPoint(e1s[i], p1))
		e := rangeChallenge(version, cv, i, c, a0, a1)
		if !bytes.Equal(scalarBytes(addScalars(e0s[i], e1s[i])), scalarBytes(e)) {
			return fmt.Errorf("%w: challenge mismatch", ErrRange)
		}
		sum = addPoints(sum, c)
	}
	if !sum.IsEqual(cv) {
		return fmt.Errorf("%w: commitment mismatch", ErrRange)
	}
	return nil
}

func rangeChallenge(version uint64, cv *bls12381.G1, index int, c, a0, a1 *bls12381.G1) *bls12381.Scalar {
	var idx [8]byte
	binary.BigEndian.PutUint64(idx[:], uint64(index))
	var ver [8]byte
	binary.BigEndian.PutUint64(ver[:], version)
	h := sha256.New()
	h.Write([]byte(rangeDomain))
	h.Write(ver[:])
	h.Write(pointBytes(cv))
	h.Write(idx[:])
	h.Write(pointBytes(c))
	h.Write(pointBytes(a0))
	h.Write(pointBytes(a1))
	return scalarFromHash(h.Sum(nil))
}

func pointsToAny(points []*bls12381.G1) []any {
	out := make([]any, len(points))
	for i, p := range points {
		out[i] = pointBytes(p)
	}
	return out
}

func scalarsToAny(scalars []*bls12381.Scalar) []any {
	out := make([]any, len(scalars))
	for i, s := range scalars {
		out[i] = scalarBytes(s)
	}
	return out
}

func anyToPoints(v any, want int) ([]*bls12381.G1, error) {
	list, ok := v.([]any)
	if !ok || len(list) != want {
		return nil, fmt.Errorf("%w: commitment list", ErrRange)
	}
	out := make([]*bls12381.G1, want)
	for i, item := range list {
		b, ok := item.([]byte)
		if !ok {
			return nil, fmt.Errorf("%w: commitment encoding", ErrRange)
		}
		p, err := parsePoint(b)
		if err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}

func anyToScalars(v any, want int) ([]*bls12381.Scalar, error) {
	list, ok := v.([]any)
	if !ok || len(list) != want {
		return nil, fmt.Errorf("%w: scalar list", ErrRange)
	}
	out := make([]*bls12381.Scalar, want)
	for i, item := range list {
		b, ok := item.([]byte)
		if !ok || len(b) != 32 {
			return nil, fmt.Errorf("%w: scalar encoding", ErrRange)
		}
		out[i] = scalarFromHash(b)
	}
	return out, nil
}
