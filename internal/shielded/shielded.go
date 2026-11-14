// Package shielded implements the confidential pool's cryptographic core:
// note commitments, hidden asset tags, value commitments with range proofs,
// nullifiers, viewing keys, and the commitment tree.
//
// Amounts and assets are hidden. The note owner is public at this layer so the
// pool can verify spend authorization; a zero-knowledge spend proof that binds
// the nullifier to the note arrives with the shield/transfer/unshield flows.
package shielded

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/cloudflare/circl/ecc/bls12381"
)

// Version is the shielded-pool format version.
const Version = 1

// RangeBits is the width of the amount range proof. Amounts are uint64 base
// units, so every legal amount fits.
const RangeBits = 64

const (
	noteDomain      = "arne-note-commit-v1"
	assetDomain     = "arne-asset-tag-v1"
	nullifierDomain = "arne-nullifier-v1"
	rangeDomain     = "arne-range-v1"
	dst             = "ARNE_SHIELDED_V1"
	hLabel          = "arne-pedersen-h-v1"
	assetLabel      = "arne-pedersen-asset-v1"
)

var (
	ErrNote      = errors.New("shielded: malformed note")
	ErrRange     = errors.New("shielded: invalid range proof")
	ErrDoubleUse = errors.New("shielded: nullifier already spent")
	ErrForged    = errors.New("shielded: spend authorization failed")
	ErrUnknown   = errors.New("shielded: unknown note commitment")
)

// AssetTag is the hidden, fixed-size tag of an asset inside a note commitment.
type AssetTag [32]byte

// TagAsset derives the asset tag from an asset identifier.
func TagAsset(asset string) AssetTag {
	h := sha256.New()
	h.Write([]byte(assetDomain))
	h.Write([]byte(asset))
	var tag AssetTag
	copy(tag[:], h.Sum(nil))
	return tag
}

// Note is the private content of a shielded output. The pool never sees it in
// plaintext; only the commitment and the owner are public.
type Note struct {
	Asset  string
	Amount uint64
	Owner  []byte // 32-byte Ed25519 public key
	Rcm    [32]byte
}

// Commitment binds asset, amount, owner, and randomness. It hides all four,
// and it is what the commitment tree stores.
func (n Note) Commitment() ([32]byte, error) {
	if n.Asset == "" {
		return [32]byte{}, fmt.Errorf("%w: empty asset", ErrNote)
	}
	if len(n.Owner) != 32 {
		return [32]byte{}, fmt.Errorf("%w: owner key length", ErrNote)
	}
	tag := TagAsset(n.Asset)
	var amount [8]byte
	binary.BigEndian.PutUint64(amount[:], n.Amount)
	h := sha256.New()
	h.Write([]byte(noteDomain))
	h.Write(tag[:])
	h.Write(amount[:])
	h.Write(n.Owner)
	h.Write(n.Rcm[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// DeriveNullifier binds a note commitment to the owner's nullifier key.
func DeriveNullifier(nullifierKey [32]byte, commitment [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(nullifierDomain))
	h.Write(nullifierKey[:])
	h.Write(commitment[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func hashToG1(label string) *bls12381.G1 {
	g := new(bls12381.G1)
	g.Hash([]byte(label), []byte(dst))
	return g
}

var (
	hGenerator     = hashToG1(hLabel)
	assetGenerator = hashToG1(assetLabel)
)

func scalarFromHash(b []byte) *bls12381.Scalar {
	s := new(bls12381.Scalar)
	s.SetBytes(b) // reduces modulo the group order
	return s
}

func scalarBytes(s *bls12381.Scalar) []byte {
	b, _ := s.MarshalBinary()
	return b
}

func pointBytes(p *bls12381.G1) []byte { return p.BytesCompressed() }

func parsePoint(b []byte) (*bls12381.G1, error) {
	if len(b) != 48 {
		return nil, fmt.Errorf("%w: point length", ErrRange)
	}
	p := new(bls12381.G1)
	if err := p.SetBytes(b); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRange, err)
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

// Generator returns the two fixed generators so vectors can pin them.
func Generators() (h, asset []byte) { return pointBytes(hGenerator), pointBytes(assetGenerator) }
