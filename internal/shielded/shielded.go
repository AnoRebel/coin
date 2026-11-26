// Package shielded implements the confidential pool's cryptographic core:
// algebraic note commitments, value commitments with range proofs, nullifiers
// with a spend proof, viewing keys, and the note store.
//
// Amounts are hidden. The asset is declared per transaction, and the note owner
// is a public BLS key, so the pool can verify spend authority without seeing the
// note. Both the note commitment and the value commitment are Pedersen
// commitments over BLS12-381 G1, and a published blinding difference binds them
// to the same hidden amount:
//
//	cm = amount*G + rcm*H + asset*Ha + owner*Ho
//	cv = amount*G + r*H
//	d  = rcm - r
//
// Anyone can check cm - asset*Ha - owner*Ho - cv == d*H. That proves the two
// commitments hide the same amount without revealing it, which is what makes
// the per-transaction conservation check sound.
package shielded

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/cloudflare/circl/ecc/bls12381"
)

// Version is the shielded-pool format version for notes, envelopes, and
// nullifier proofs.
const Version = 2

// RangeVersion is the circuit version new range proofs are made for. Version 2
// range proofs stay verifiable; see VerifyValueAt.
const RangeVersion = 3

// RangeBits is the width of the amount range proof. Amounts are uint64 base
// units, so every legal amount fits.
const RangeBits = 64

const (
	assetScalarDomain = "arne-asset-scalar-v1"
	ownerScalarDomain = "arne-owner-scalar-v1"
	cvBlindDomain     = "arne-cv-blind-v1"
	nullifierDomain   = "arne-nullifier-v2"
	rangeDomain       = "arne-range-v1"
	rangeV3Domain     = "arne-range-v3"
	rangeV3RingDomain = "arne-range-v3-ring"
	dleqDomain        = "arne-nullifier-proof-v1"
	dst               = "ARNE_SHIELDED_V1"
	hLabel            = "arne-pedersen-h-v1"
	assetLabel        = "arne-pedersen-asset-v1"
	ownerLabel        = "arne-pedersen-owner-v1"
)

var (
	ErrNote      = errors.New("shielded: malformed note")
	ErrRange     = errors.New("shielded: invalid range proof")
	ErrBinding   = errors.New("shielded: commitment does not bind the value commitment")
	ErrBalance   = errors.New("shielded: transaction does not conserve value")
	ErrProof     = errors.New("shielded: malformed proof")
	ErrDoubleUse = errors.New("shielded: nullifier already spent")
	ErrForged    = errors.New("shielded: spend authorization failed")
	ErrUnknown   = errors.New("shielded: unknown note commitment")
)

// Point is a compressed BLS12-381 G1 element. Every point this package accepts
// from the wire is checked to be on the curve and in the prime-order subgroup.
type Point [48]byte

// String returns the lowercase hex form used on the wire and in the API.
func (p Point) String() string { return hex.EncodeToString(p[:]) }

// IsZero reports whether the point is the all-zero value (never a valid point).
func (p Point) IsZero() bool { return p == Point{} }

// ParsePoint validates a compressed G1 point.
func ParsePoint(b []byte) (Point, error) {
	p, err := parsePoint(b)
	if err != nil {
		return Point{}, err
	}
	return pointOf(p), nil
}

// Note is the private content of a shielded output. The pool never sees it in
// plaintext; only the commitment, the owner, and the value commitment are
// public.
type Note struct {
	Asset  string
	Amount uint64
	Owner  Point // spend public key
	Rcm    [32]byte
}

// Commitment is the algebraic note commitment stored in the pool.
func (n Note) Commitment() (Point, error) {
	if n.Asset == "" {
		return Point{}, fmt.Errorf("%w: empty asset", ErrNote)
	}
	if n.Owner.IsZero() {
		return Point{}, fmt.Errorf("%w: owner key", ErrNote)
	}
	cm := new(bls12381.G1)
	cm.SetIdentity()
	cm = addPoints(cm, mulPoint(uintScalar(n.Amount), bls12381.G1Generator()))
	cm = addPoints(cm, mulPoint(scalarFromHash(n.Rcm[:]), hGenerator))
	cm = addPoints(cm, mulPoint(assetScalar(n.Asset), assetGenerator))
	cm = addPoints(cm, mulPoint(ownerScalar(n.Owner), ownerGenerator))
	return pointOf(cm), nil
}

// ValueCommitment returns the value commitment and range proof for the note.
// The blinding is derived from the note randomness, so a note has exactly one
// value commitment and the wallet can compute the binding scalar once.
func (n Note) ValueCommitment(rnd io.Reader) (Value, error) {
	return commitValue(n.Amount, scalarFromHash(cvBlind(n.Rcm)), rnd)
}

// BlindingDifference returns d = rcm - r for a note and its value commitment.
func (n Note) BlindingDifference(v Value) ([]byte, error) {
	r, err := scalarFromBytes(v.Blinding)
	if err != nil {
		return nil, err
	}
	return scalarBytes(subScalars(scalarFromHash(n.Rcm[:]), r)), nil
}

// Blinding returns the value commitment's blinding factor, which the wallet
// needs to compute a transaction's net blinding.
func (n Note) Blinding() []byte { return scalarBytes(scalarFromHash(cvBlind(n.Rcm))) }

// NetBlinding returns net_r for a transaction whose hidden inputs are in and
// whose hidden outputs are out:
//
//	sum(cv_in) + public*G - sum(cv_out) == net_r*H
//
// Only the H coefficients matter here; the public amount is on the G side.
func NetBlinding(in, out []Note) []byte {
	sum := new(bls12381.Scalar)
	for _, n := range in {
		sum = addScalars(sum, scalarFromHash(cvBlind(n.Rcm)))
	}
	for _, n := range out {
		sum = subScalars(sum, scalarFromHash(cvBlind(n.Rcm)))
	}
	return scalarBytes(sum)
}

// VerifyBinding checks that a note commitment and a value commitment hide the
// same amount: cm - asset*Ha - owner*Ho - cv == d*H.
func VerifyBinding(cm, cv Point, asset string, owner Point, d []byte) error {
	dScalar, err := scalarFromBytes(d)
	if err != nil {
		return err
	}
	left, err := parsePoint(cm[:])
	if err != nil {
		return err
	}
	value, err := parsePoint(cv[:])
	if err != nil {
		return err
	}
	left = subPoints(left, mulPoint(assetScalar(asset), assetGenerator))
	left = subPoints(left, mulPoint(ownerScalar(owner), ownerGenerator))
	left = subPoints(left, value)
	if !left.IsEqual(mulPoint(dScalar, hGenerator)) {
		return ErrBinding
	}
	return nil
}

// VerifyBalance checks that hidden inputs plus any public inflow equal hidden
// outputs plus any public outflow:
//
//	sum(cv_in) + publicIn*G == sum(cv_out) + publicOut*G + netR*H
//
// The G coefficient carries the amounts, so no netR can satisfy the equation
// unless the amounts balance. The H coefficient is free, so netR only needs to
// be whatever the wallet computed.
func VerifyBalance(in, out []Point, publicIn, publicOut uint64, netR []byte) error {
	r, err := scalarFromBytes(netR)
	if err != nil {
		return err
	}
	left := new(bls12381.G1)
	left.SetIdentity()
	for _, p := range in {
		point, err := parsePoint(p[:])
		if err != nil {
			return err
		}
		left = addPoints(left, point)
	}
	left = addPoints(left, mulPoint(uintScalar(publicIn), bls12381.G1Generator()))
	right := new(bls12381.G1)
	right.SetIdentity()
	for _, p := range out {
		point, err := parsePoint(p[:])
		if err != nil {
			return err
		}
		right = addPoints(right, point)
	}
	right = addPoints(right, mulPoint(uintScalar(publicOut), bls12381.G1Generator()))
	right = addPoints(right, mulPoint(r, hGenerator))
	if !left.IsEqual(right) {
		return ErrBalance
	}
	return nil
}

func hashToG1(msg []byte) *bls12381.G1 {
	g := new(bls12381.G1)
	g.Hash(msg, []byte(dst))
	return g
}

func hashToG1Parts(prefix string, tail []byte) *bls12381.G1 {
	msg := make([]byte, 0, len(prefix)+len(tail))
	msg = append(msg, prefix...)
	msg = append(msg, tail...)
	return hashToG1(msg)
}

var (
	hGenerator     = hashToG1([]byte(hLabel))
	assetGenerator = hashToG1([]byte(assetLabel))
	ownerGenerator = hashToG1([]byte(ownerLabel))
)

// assetScalar and ownerScalar bind a commitment to the public asset and owner
// without revealing anything else.
func assetScalar(asset string) *bls12381.Scalar {
	h := sha256.New()
	h.Write([]byte(assetScalarDomain))
	h.Write([]byte(asset))
	return scalarFromHash(h.Sum(nil))
}

func ownerScalar(owner Point) *bls12381.Scalar {
	h := sha256.New()
	h.Write([]byte(ownerScalarDomain))
	h.Write(owner[:])
	return scalarFromHash(h.Sum(nil))
}

// cvBlind derives the value-commitment blinding from the note randomness.
func cvBlind(rcm [32]byte) []byte {
	h := sha256.New()
	h.Write([]byte(cvBlindDomain))
	h.Write(rcm[:])
	return h.Sum(nil)
}

func scalarFromHash(b []byte) *bls12381.Scalar {
	s := new(bls12381.Scalar)
	s.SetBytes(b) // reduces modulo the group order
	return s
}

func scalarFromBytes(b []byte) (*bls12381.Scalar, error) {
	if len(b) != 32 {
		return nil, fmt.Errorf("%w: scalar length", ErrProof)
	}
	return scalarFromHash(b), nil
}

func uintScalar(v uint64) *bls12381.Scalar {
	s := new(bls12381.Scalar)
	s.SetUint64(v)
	return s
}

func scalarBytes(s *bls12381.Scalar) []byte {
	b, _ := s.MarshalBinary()
	return b
}

func scalarIsZero(s *bls12381.Scalar) bool {
	b, _ := s.MarshalBinary()
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func pointBytes(p *bls12381.G1) []byte { return p.BytesCompressed() }

func pointOf(p *bls12381.G1) Point {
	var out Point
	copy(out[:], p.BytesCompressed())
	return out
}

func parsePoint(b []byte) (*bls12381.G1, error) {
	if len(b) != 48 {
		return nil, fmt.Errorf("%w: point length", ErrProof)
	}
	p := new(bls12381.G1)
	if err := p.SetBytes(b); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProof, err)
	}
	return p, nil
}

func negPoint(p *bls12381.G1) *bls12381.G1 {
	out := *p
	out.Neg()
	return &out
}

func addPoints(a, b *bls12381.G1) *bls12381.G1 {
	out := new(bls12381.G1)
	out.Add(a, b)
	return out
}

func subPoints(a, b *bls12381.G1) *bls12381.G1 {
	return addPoints(a, negPoint(b))
}

func mulPoint(s *bls12381.Scalar, p *bls12381.G1) *bls12381.G1 {
	out := new(bls12381.G1)
	out.ScalarMult(s, p)
	return out
}

func addScalars(a, b *bls12381.Scalar) *bls12381.Scalar {
	out := new(bls12381.Scalar)
	out.Add(a, b)
	return out
}

func subScalars(a, b *bls12381.Scalar) *bls12381.Scalar {
	out := new(bls12381.Scalar)
	out.Sub(a, b)
	return out
}

func mulScalars(a, b *bls12381.Scalar) *bls12381.Scalar {
	out := new(bls12381.Scalar)
	out.Mul(a, b)
	return out
}

// Generators returns the three fixed generators so vectors can pin them.
func Generators() (h, asset, owner []byte) {
	return pointBytes(hGenerator), pointBytes(assetGenerator), pointBytes(ownerGenerator)
}
