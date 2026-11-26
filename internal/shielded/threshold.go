package shielded

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/cloudflare/circl/ecc/bls12381"

	"github.com/anorebel/coin/internal/protocol"
)

// Threshold proofs let a note owner show a verifier that the total held in one
// or more notes is at least, or at most, a bound, without revealing the total.
//
// Each note's value commitment is cv_i = v_i*G + r_i*H, and the owner knows
// v_i and r_i. Summing gives cv = V*G + R*H for the total V. For "at least t"
// the owner proves that cv - t*G = (V-t)*G + R*H opens to a value in
// [0, 2^64), which is only possible when V >= t; for "at most t" the proof is
// over t*G - cv. Every on-chain cv_i already carries its own 64-bit range
// proof and at most MaxThresholdNotes notes are summed, so V stays far below
// the group order and the subtraction cannot wrap.
//
// The ring proof is the circuit v3 Borromean construction with its own
// domains. A Schnorr signature by the spend key over the same statement shows
// the prover owns the notes rather than merely knowing their openings (a
// sender knows those too). It is checked against the owner key the chain
// stores with each note, and it reveals no nullifier, so the verifier cannot
// later tell when the notes are spent.
//
// The statement hashes the network, direction, bound, the verifier's context,
// the owner, and every cv_i, so a proof cannot be replayed against another
// bound, note set, network, or verifier.

// ThresholdVersion is the proof format version.
const ThresholdVersion = 1

const (
	thresholdDomain      = "arne-threshold-v1"
	thresholdRingDomain  = "arne-threshold-v1-ring"
	thresholdStatement   = "arne-threshold-v1-statement"
	thresholdOwnerDomain = "arne-threshold-v1-owner"
)

// AtLeast and AtMost are the two directions a threshold proof can show.
const (
	AtLeast = "at_least"
	AtMost  = "at_most"
)

// MaxThresholdContext bounds the verifier-chosen context, and
// MaxThresholdNotes the notes one proof may sum.
const (
	MaxThresholdContext = 256
	MaxThresholdNotes   = 16
)

// ErrThreshold is returned for every threshold proof that does not verify.
var ErrThreshold = errors.New("shielded: threshold proof")

// ThresholdClaim is what a threshold proof shows about a set of notes.
type ThresholdClaim struct {
	Network   string
	Direction string // AtLeast or AtMost
	Bound     uint64
	// Context names the verifier and the occasion, for example
	// "acme-audit:4821". The verifier checks it is the one it asked for.
	Context []byte
}

func (c ThresholdClaim) validate() error {
	if c.Network == "" {
		return fmt.Errorf("%w: network is required", ErrThreshold)
	}
	if c.Direction != AtLeast && c.Direction != AtMost {
		return fmt.Errorf("%w: direction must be %s or %s", ErrThreshold, AtLeast, AtMost)
	}
	if len(c.Context) == 0 || len(c.Context) > MaxThresholdContext {
		return fmt.Errorf("%w: context must be 1 to %d bytes", ErrThreshold, MaxThresholdContext)
	}
	return nil
}

func thresholdStatementHash(c ThresholdClaim, owner Point, cvs []Point) ([]byte, error) {
	list := make([]any, len(cvs))
	for i, cv := range cvs {
		list[i] = append([]byte(nil), cv[:]...)
	}
	enc, err := protocol.Encode(map[string]any{
		"network": c.Network, "direction": c.Direction, "bound": c.Bound,
		"context": c.Context, "owner": owner[:], "cvs": list,
	})
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write([]byte(thresholdStatement))
	h.Write(enc)
	return h.Sum(nil), nil
}

func ownerChallenge(statement []byte, owner Point, r *bls12381.G1) *bls12381.Scalar {
	h := sha256.New()
	h.Write([]byte(thresholdOwnerDomain))
	h.Write(statement)
	h.Write(owner[:])
	h.Write(pointBytes(r))
	return scalarFromHash(h.Sum(nil))
}

// shifted returns the commitment the ring proof is over.
func shifted(c ThresholdClaim, cv *bls12381.G1) *bls12381.G1 {
	tG := mulPoint(uintScalar(c.Bound), bls12381.G1Generator())
	if c.Direction == AtLeast {
		return subPoints(cv, tG)
	}
	return subPoints(tG, cv)
}

func checkNoteSet(n int, cvs []Point) error {
	if n == 0 || n > MaxThresholdNotes {
		return fmt.Errorf("%w: 1 to %d notes", ErrThreshold, MaxThresholdNotes)
	}
	for i := range cvs {
		for j := i + 1; j < len(cvs); j++ {
			if cvs[i] == cvs[j] {
				return fmt.Errorf("%w: a note is listed twice", ErrThreshold)
			}
		}
	}
	return nil
}

// ProveThreshold proves the claim about notes the spend key owns. The notes
// must share one asset. It refuses a claim that is false rather than producing
// a proof that cannot verify. Randomness is drawn for the ring proof first,
// then one nonce for the owner signature, so Go and Python produce identical
// bytes from the same stream.
func ProveThreshold(spend *SpendKey, notes []Note, c ThresholdClaim, rnd io.Reader) ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	owner := spend.Owner()
	cvs := make([]Point, len(notes))
	cv := new(bls12381.G1)
	cv.SetIdentity()
	blind := new(bls12381.Scalar)
	var total uint64
	for i, n := range notes {
		if n.Owner != owner {
			return nil, fmt.Errorf("%w: note %d belongs to another key", ErrThreshold, i)
		}
		if n.Asset != notes[0].Asset {
			return nil, fmt.Errorf("%w: notes must share one asset", ErrThreshold)
		}
		if total > math.MaxUint64-n.Amount {
			return nil, fmt.Errorf("%w: total does not fit in 64 bits", ErrThreshold)
		}
		total += n.Amount
		r := scalarFromHash(cvBlind(n.Rcm))
		one := addPoints(mulPoint(uintScalar(n.Amount), bls12381.G1Generator()), mulPoint(r, hGenerator))
		cvs[i] = pointOf(one)
		cv = addPoints(cv, one)
		blind = addScalars(blind, r)
	}
	if err := checkNoteSet(len(notes), cvs); err != nil {
		return nil, err
	}
	var gap uint64
	switch {
	case c.Direction == AtLeast && total >= c.Bound:
		gap = total - c.Bound
	case c.Direction == AtMost && total <= c.Bound:
		gap = c.Bound - total
		blind = subScalars(new(bls12381.Scalar), blind)
	default:
		return nil, fmt.Errorf("%w: the notes do not satisfy the claim", ErrThreshold)
	}
	statement, err := thresholdStatementHash(c, owner, cvs)
	if err != nil {
		return nil, err
	}
	t := transcript{domain: thresholdDomain, ringDomain: thresholdRingDomain, version: ThresholdVersion, statement: statement}
	d, ring, err := proveRings(t, gap, blind, rnd)
	if err != nil {
		return nil, err
	}
	if !d.IsEqual(shifted(c, cv)) {
		return nil, fmt.Errorf("%w: internal commitment mismatch", ErrThreshold)
	}
	k, err := randomScalar(rnd)
	if err != nil {
		return nil, err
	}
	r := mulPoint(k, bls12381.G1Generator())
	s := addScalars(k, mulScalars(ownerChallenge(statement, owner, r), spend.nk))
	m, err := protocol.DecodeMap(ring)
	if err != nil {
		return nil, err
	}
	m["owner_r"] = pointBytes(r)
	m["owner_s"] = scalarBytes(s)
	return protocol.Encode(m)
}

// VerifyThreshold checks a proof against the value commitments and owner key
// the chain stores for the notes (`cv` and `owner` of
// /v1/shielded/notes/{commitment}), never values the prover supplies.
func VerifyThreshold(cvs []Point, owner Point, c ThresholdClaim, proof []byte) error {
	if err := c.validate(); err != nil {
		return err
	}
	if err := checkNoteSet(len(cvs), cvs); err != nil {
		return err
	}
	cv := new(bls12381.G1)
	cv.SetIdentity()
	for _, p := range cvs {
		point, err := parsePoint(p[:])
		if err != nil {
			return fmt.Errorf("%w: %v", ErrThreshold, err)
		}
		cv = addPoints(cv, point)
	}
	ownerPoint, err := parsePoint(owner[:])
	if err != nil {
		return fmt.Errorf("%w: owner: %v", ErrThreshold, err)
	}
	m, err := protocol.DecodeMap(proof)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrThreshold, err)
	}
	if len(m) != 8 {
		return fmt.Errorf("%w: fields", ErrThreshold)
	}
	if v, _ := m["v"].(uint64); v != ThresholdVersion {
		return fmt.Errorf("%w: version", ErrThreshold)
	}
	if bits, _ := m["bits"].(uint64); bits != RangeBits {
		return fmt.Errorf("%w: bit width", ErrThreshold)
	}
	rRaw, _ := m["owner_r"].([]byte)
	r, err := parsePoint(rRaw)
	if err != nil {
		return fmt.Errorf("%w: owner signature", ErrThreshold)
	}
	s, err := canonicalScalar(m["owner_s"])
	if err != nil {
		return fmt.Errorf("%w: owner signature", ErrThreshold)
	}
	statement, err := thresholdStatementHash(c, owner, cvs)
	if err != nil {
		return err
	}
	// Any change to the claim, the notes, or the network changes the
	// statement, so the ring fails first with one plain reason.
	ring := map[string]any{}
	for _, key := range []string{"v", "bits", "cs", "e", "s0", "s1"} {
		ring[key] = m[key]
	}
	t := transcript{domain: thresholdDomain, ringDomain: thresholdRingDomain, version: ThresholdVersion, statement: statement}
	if err := verifyRings(t, ring, shifted(c, cv)); err != nil {
		return fmt.Errorf("%w: it does not show this claim for these notes on this network", ErrThreshold)
	}
	// s*G == R + c*owner shows the prover holds the spend key.
	left := mulPoint(s, bls12381.G1Generator())
	right := addPoints(r, mulPoint(ownerChallenge(statement, owner, r), ownerPoint))
	if !bytes.Equal(pointBytes(left), pointBytes(right)) {
		return fmt.Errorf("%w: not signed by the notes' owner", ErrThreshold)
	}
	return nil
}
