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

// NullifierFor returns the nullifier of a commitment: nf = nk * H(cm).
//
// The nullifier is a group element rather than a hash, so the spender can prove
// it was derived from the same scalar as the public owner key without revealing
// that scalar. It is deterministic, so a commitment has exactly one nullifier
// and the ledger's spent set cannot be bypassed.
func NullifierFor(nk *bls12381.Scalar, cm Point) Point {
	return pointOf(mulPoint(nk, nullifierBase(cm)))
}

func nullifierBase(cm Point) *bls12381.G1 {
	return hashToG1Parts(nullifierDomain, cm[:])
}

// NullifierBase returns H(cm), the public hash-to-curve base a spender needs.
// It is deterministic and reveals nothing, so a wallet that cannot compute
// hash-to-curve can fetch it with the note.
func NullifierBase(cm Point) Point { return pointOf(nullifierBase(cm)) }

// NullifierProof proves log_G(pk) == log_H(cm)(nf) for the note's owner key and
// nullifier. It is a Chaum-Pedersen proof made non-interactive with
// Fiat-Shamir: two scalars, 64 bytes.
func NullifierProof(nk *bls12381.Scalar, cm Point, rnd io.Reader) ([]byte, error) {
	if scalarIsZero(nk) {
		return nil, fmt.Errorf("%w: zero nullifier key", ErrProof)
	}
	k, err := randomScalar(rnd)
	if err != nil {
		return nil, err
	}
	base := nullifierBase(cm)
	g := bls12381.G1Generator()
	pk := mulPoint(nk, g)
	nf := mulPoint(nk, base)
	e := dleqChallenge(Version, pk, cm, pointOf(nf), mulPoint(k, g), mulPoint(k, base))
	s := addScalars(k, mulScalars(e, nk))
	return protocol.Encode(map[string]any{
		"v": uint64(Version), "e": scalarBytes(e), "s": scalarBytes(s),
	})
}

// VerifyNullifierProof checks a spend authorization against the stored owner
// key and the commitment, using the circuit version the proof claims.
func VerifyNullifierProof(pk, cm, nf Point, proof []byte) error {
	version, err := proofVersion(proof)
	if err != nil {
		return err
	}
	return VerifyNullifierProofAt(pk, cm, nf, proof, version)
}

// VerifyNullifierProofAt checks a spend authorization against an explicit
// circuit version. A proof made for another version fails.
func VerifyNullifierProofAt(pk, cm, nf Point, proof []byte, version uint64) error {
	m, err := protocol.DecodeMap(proof)
	if err != nil || len(m) != 3 {
		return fmt.Errorf("%w: nullifier proof", ErrProof)
	}
	if v, _ := m["v"].(uint64); v != version {
		return fmt.Errorf("%w: nullifier proof version", ErrProof)
	}
	eRaw, ok := m["e"].([]byte)
	if !ok {
		return fmt.Errorf("%w: nullifier challenge", ErrProof)
	}
	sRaw, ok := m["s"].([]byte)
	if !ok {
		return fmt.Errorf("%w: nullifier response", ErrProof)
	}
	e, err := scalarFromBytes(eRaw)
	if err != nil {
		return err
	}
	s, err := scalarFromBytes(sRaw)
	if err != nil {
		return err
	}
	pkPoint, err := parsePoint(pk[:])
	if err != nil {
		return err
	}
	nfPoint, err := parsePoint(nf[:])
	if err != nil {
		return err
	}
	g := bls12381.G1Generator()
	base := nullifierBase(cm)
	r1 := subPoints(mulPoint(s, g), mulPoint(e, pkPoint))
	r2 := subPoints(mulPoint(s, base), mulPoint(e, nfPoint))
	if !bytes.Equal(scalarBytes(dleqChallenge(version, pkPoint, cm, nf, r1, r2)), scalarBytes(e)) {
		return ErrForged
	}
	return nil
}

// proofVersion reads the circuit version a proof claims.
func proofVersion(proof []byte) (uint64, error) {
	m, err := protocol.DecodeMap(proof)
	if err != nil {
		return 0, fmt.Errorf("%w: proof", ErrProof)
	}
	v, _ := m["v"].(uint64)
	if v == 0 {
		return 0, fmt.Errorf("%w: proof version", ErrProof)
	}
	return v, nil
}

func dleqChallenge(version uint64, pk *bls12381.G1, cm, nf Point, r1, r2 *bls12381.G1) *bls12381.Scalar {
	var ver [8]byte
	binary.BigEndian.PutUint64(ver[:], version)
	h := sha256.New()
	h.Write([]byte(dleqDomain))
	h.Write(ver[:])
	h.Write(pointBytes(pk))
	h.Write(cm[:])
	h.Write(nf[:])
	h.Write(pointBytes(r1))
	h.Write(pointBytes(r2))
	return scalarFromHash(h.Sum(nil))
}
