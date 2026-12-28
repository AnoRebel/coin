package shielded

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"slices"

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
//
// The proof is a Borromean ring signature (circuit version 3): each bit is a
// two-member ring over C_i and C_i - 2^i*G with base H, and the rings share
// one challenge e. A proof carries the bit commitments, e, and two responses
// per bit. Randomness is drawn in a fixed order (bit blindings, then a nonce
// and a simulated response per bit) so the Go, Python, and browser provers
// produce identical bytes from the same stream.
func commitValue(amount uint64, blind *bls12381.Scalar, rnd io.Reader) (Value, error) {
	cv, proof, err := proveRings(rangeV3, amount, blind, rnd)
	if err != nil {
		return Value{}, err
	}
	return Value{Commitment: pointBytes(cv), Proof: proof, Blinding: scalarBytes(blind)}, nil
}

// transcript separates the statements the ring prover is used for. The value
// commitment's range proof (circuit v3) has no statement bytes, so its
// challenges are exactly the original ones; a threshold proof binds its
// bound, direction, and context through statement.
type transcript struct {
	domain, ringDomain string
	version            uint64
	statement          []byte
}

var rangeV3 = transcript{domain: rangeV3Domain, ringDomain: rangeV3RingDomain, version: RangeVersion}

// proveRings proves that cv = amount*G + blind*H opens to a value in
// [0, 2^64) and returns cv and the encoded proof.
func proveRings(t transcript, amount uint64, blind *bls12381.Scalar, rnd io.Reader) (*bls12381.G1, []byte, error) {
	bits := RangeBits
	rs := make([]*bls12381.Scalar, bits)
	sum := new(bls12381.Scalar)
	for i := 0; i < bits-1; i++ {
		r, err := randomScalar(rnd)
		if err != nil {
			return nil, nil, err
		}
		rs[i] = r
		sum = addScalars(sum, r)
	}
	rs[bits-1] = subScalars(blind, sum)

	cs := make([]*bls12381.G1, bits)
	cv := new(bls12381.G1)
	cv.SetIdentity()
	for i := 0; i < bits; i++ {
		c := mulPoint(rs[i], hGenerator)
		if (amount>>uint(i))&1 == 1 {
			c = addPoints(c, bitGenerators[i])
		}
		cs[i] = c
		cv = addPoints(cv, c)
	}

	cvRaw, csRaw := pointBytes(cv), make([][]byte, bits)
	for i, c := range cs {
		csRaw[i] = pointBytes(c)
	}
	nonces := make([]*bls12381.Scalar, bits)
	s0s := make([]*bls12381.Scalar, bits)
	s1s := make([]*bls12381.Scalar, bits)
	lasts := make([][]byte, bits)
	for i := 0; i < bits; i++ {
		k, err := randomScalar(rnd)
		if err != nil {
			return nil, nil, err
		}
		fake, err := randomScalar(rnd)
		if err != nil {
			return nil, nil, err
		}
		nonces[i] = k
		if (amount>>uint(i))&1 == 0 {
			// The real key is on member 0; simulate member 1 from member 0's
			// commitment, so the ring's last point is s1*H - e1*(C - 2^i*G).
			e1 := ringChallenge(t, cvRaw, i, csRaw[i], mulPoint(k, hGenerator))
			s1s[i] = fake
			lasts[i] = pointBytes(subPoints(mulPoint(fake, hGenerator), mulPoint(e1, subPoints(cs[i], bitGenerators[i]))))
		} else {
			// The real key is on member 1: its commitment is the ring's last
			// point, and member 0 is simulated once e is known.
			s0s[i] = fake
			lasts[i] = pointBytes(mulPoint(k, hGenerator))
		}
	}

	e := borromeanChallenge(t, cvRaw, csRaw, lasts)
	for i := 0; i < bits; i++ {
		if (amount>>uint(i))&1 == 0 {
			s0s[i] = addScalars(nonces[i], mulScalars(e, rs[i]))
		} else {
			r0 := subPoints(mulPoint(s0s[i], hGenerator), mulPoint(e, cs[i]))
			e1 := ringChallenge(t, cvRaw, i, csRaw[i], r0)
			s1s[i] = addScalars(nonces[i], mulScalars(e1, rs[i]))
		}
	}

	proof, err := protocol.Encode(map[string]any{
		"v":    t.version,
		"bits": uint64(bits),
		"cs":   pointsToAny(cs),
		"e":    scalarBytes(e),
		"s0":   scalarsToAny(s0s),
		"s1":   scalarsToAny(s1s),
	})
	if err != nil {
		return nil, nil, err
	}
	return cv, proof, nil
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

// VerifyValueAt checks a proof against an explicit circuit version. A proof
// made for another version fails, even if its shape is identical.
func VerifyValueAt(v Value, version uint64) error {
	m, err := protocol.DecodeMap(v.Proof)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRange, err)
	}
	claimed, _ := m["v"].(uint64)
	if claimed != version {
		return fmt.Errorf("%w: version", ErrRange)
	}
	cv, err := parsePoint(v.Commitment)
	if err != nil {
		return err
	}
	switch version {
	case Version:
		return verifyRangeV2(m, cv)
	case RangeVersion:
		return verifyRings(rangeV3, m, cv)
	}
	return fmt.Errorf("%w: unsupported version %d", ErrRange, version)
}

func proofBits(m map[string]any, fields int) (int, error) {
	if len(m) != fields {
		return 0, fmt.Errorf("%w: unknown field", ErrRange)
	}
	bits, _ := m["bits"].(uint64)
	if bits == 0 || bits > RangeBits {
		return 0, fmt.Errorf("%w: bit width", ErrRange)
	}
	return int(bits), nil
}

// verifyRings recomputes each ring from the shared challenge and checks that
// the rings close on it, then that the bit commitments sum to cv. Scalars must
// be canonical so a proof has exactly one encoding.
func verifyRings(t transcript, m map[string]any, cv *bls12381.G1) error {
	bits, err := proofBits(m, 6)
	if err != nil {
		return err
	}
	cs, err := anyToPoints(m["cs"], bits)
	if err != nil {
		return err
	}
	e, err := canonicalScalar(m["e"])
	if err != nil {
		return err
	}
	s0s, err := anyToCanonicalScalars(m["s0"], bits)
	if err != nil {
		return err
	}
	s1s, err := anyToCanonicalScalars(m["s1"], bits)
	if err != nil {
		return err
	}
	if !sumPoints(cs).IsEqual(cv) {
		return fmt.Errorf("%w: commitment mismatch", ErrRange)
	}
	cvRaw := pointBytes(cv)
	csRaw, lasts := make([][]byte, bits), make([][]byte, bits)
	inParallel(bits, func(i int) {
		csRaw[i] = pointBytes(cs[i])
		r0 := subPoints(mulH(s0s[i]), mulPoint(e, cs[i]))
		e1 := ringChallenge(t, cvRaw, i, csRaw[i], r0)
		lasts[i] = pointBytes(subPoints(mulH(s1s[i]), mulPoint(e1, subPoints(cs[i], bitGenerators[i]))))
	})
	if !bytes.Equal(scalarBytes(borromeanChallenge(t, cvRaw, csRaw, lasts)), scalarBytes(e)) {
		return fmt.Errorf("%w: challenge mismatch", ErrRange)
	}
	return nil
}

// verifyRangeV2 checks the original per-bit OR proofs. New proofs are not made
// in this format, but notes created with it stay valid.
func verifyRangeV2(m map[string]any, cv *bls12381.G1) error {
	bits, err := proofBits(m, 7)
	if err != nil {
		return err
	}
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
	if !sumPoints(cs).IsEqual(cv) {
		return fmt.Errorf("%w: commitment mismatch", ErrRange)
	}
	cvRaw := pointBytes(cv)
	ok := make([]bool, bits)
	inParallel(bits, func(i int) {
		c := cs[i]
		a0 := subPoints(mulH(s0s[i]), mulPoint(e0s[i], c))
		a1 := subPoints(mulH(s1s[i]), mulPoint(e1s[i], subPoints(c, bitGenerators[i])))
		e := rangeChallenge(Version, cvRaw, i, c, a0, a1)
		ok[i] = bytes.Equal(scalarBytes(addScalars(e0s[i], e1s[i])), scalarBytes(e))
	})
	if slices.Contains(ok, false) {
		return fmt.Errorf("%w: challenge mismatch", ErrRange)
	}
	return nil
}

// borromeanChallenge is the shared ring challenge. It binds the value
// commitment and every bit commitment, so no bit can be swapped afterwards.
func borromeanChallenge(t transcript, cv []byte, cs, lasts [][]byte) *bls12381.Scalar {
	var ver, n [8]byte
	binary.BigEndian.PutUint64(ver[:], t.version)
	binary.BigEndian.PutUint64(n[:], uint64(len(cs)))
	h := sha256.New()
	h.Write([]byte(t.domain))
	h.Write(ver[:])
	h.Write(t.statement)
	h.Write(cv)
	h.Write(n[:])
	for _, c := range cs {
		h.Write(c)
	}
	for _, p := range lasts {
		h.Write(p)
	}
	return scalarFromHash(h.Sum(nil))
}

// ringChallenge links member 0 of ring index to member 1.
func ringChallenge(t transcript, cv []byte, index int, c []byte, r0 *bls12381.G1) *bls12381.Scalar {
	var ver, idx [8]byte
	binary.BigEndian.PutUint64(ver[:], t.version)
	binary.BigEndian.PutUint64(idx[:], uint64(index))
	h := sha256.New()
	h.Write([]byte(t.ringDomain))
	h.Write(ver[:])
	h.Write(t.statement)
	h.Write(cv)
	h.Write(idx[:])
	h.Write(c)
	h.Write(pointBytes(r0))
	return scalarFromHash(h.Sum(nil))
}

func canonicalScalar(v any) (*bls12381.Scalar, error) {
	b, ok := v.([]byte)
	if !ok || len(b) != 32 {
		return nil, fmt.Errorf("%w: scalar encoding", ErrRange)
	}
	s := scalarFromHash(b)
	if !bytes.Equal(scalarBytes(s), b) {
		return nil, fmt.Errorf("%w: non-canonical scalar", ErrRange)
	}
	return s, nil
}

func anyToCanonicalScalars(v any, want int) ([]*bls12381.Scalar, error) {
	list, ok := v.([]any)
	if !ok || len(list) != want {
		return nil, fmt.Errorf("%w: scalar list", ErrRange)
	}
	out := make([]*bls12381.Scalar, want)
	for i, item := range list {
		s, err := canonicalScalar(item)
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func rangeChallenge(version uint64, cv []byte, index int, c, a0, a1 *bls12381.G1) *bls12381.Scalar {
	var idx [8]byte
	binary.BigEndian.PutUint64(idx[:], uint64(index))
	var ver [8]byte
	binary.BigEndian.PutUint64(ver[:], version)
	h := sha256.New()
	h.Write([]byte(rangeDomain))
	h.Write(ver[:])
	h.Write(cv)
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
	out, errs := make([]*bls12381.G1, want), make([]error, want)
	inParallel(want, func(i int) {
		b, ok := list[i].([]byte)
		if !ok {
			errs[i] = fmt.Errorf("%w: commitment encoding", ErrRange)
			return
		}
		out[i], errs[i] = parsePoint(b)
	})
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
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
