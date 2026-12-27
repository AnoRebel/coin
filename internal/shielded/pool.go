package shielded

import (
	"encoding/hex"
	"fmt"
	"io"

	"github.com/anorebel/coin/internal/protocol"
)

const (
	notePrefix      = "shielded/note/"
	spentPrefix     = "shielded/spent/"
	nullifierPrefix = "shielded/nullifier/"
	ownerPrefix     = "shielded/owner/"
	maxEnvelope     = 3072 // two hybrid sealed parts at their largest, 2864 bytes
)

// Store is the key/value view the pool writes through. The ledger implements it
// on its journaled state, so a failed transaction rolls the pool back with
// everything else.
type Store interface {
	Get(key string) ([]byte, bool)
	Set(key string, value []byte)
	Keys() []string
}

// Output is the public part of a shielded output, as it arrives on the wire.
type Output struct {
	CM    Point
	CV    Point
	Owner Point
	D     []byte
	Proof []byte
	Enc   []byte
}

// Record is what the pool stores for a note. The asset is kept in the clear: it
// is declared by every transaction anyway, and storing it lets a spend prove it
// belongs to the asset whose reserve it draws from.
type Record struct {
	Asset string
	Owner Point
	CV    Point
	D     []byte
	Enc   []byte
}

// Pool is the on-chain shielded state: unspent notes and spent nullifiers.
type Pool struct{ store Store }

// NewPool returns a pool backed by store.
func NewPool(store Store) *Pool { return &Pool{store: store} }

// BuildOutput assembles a wire output from a note. rnd supplies the range-proof
// and envelope randomness.
func BuildOutput(note Note, recipient, auditor []byte, rnd io.Reader) (Output, error) {
	cm, err := note.Commitment()
	if err != nil {
		return Output{}, err
	}
	value, err := note.ValueCommitment(rnd)
	if err != nil {
		return Output{}, err
	}
	cv, err := ParsePoint(value.Commitment)
	if err != nil {
		return Output{}, err
	}
	d, err := note.BlindingDifference(value)
	if err != nil {
		return Output{}, err
	}
	enc, err := SealNote(note, recipient, auditor, rnd)
	if err != nil {
		return Output{}, err
	}
	return Output{CM: cm, CV: cv, Owner: note.Owner, D: d, Proof: value.Proof, Enc: enc}, nil
}

// Insert verifies an output and records it. The range proof shows the hidden
// amount is in [0, 2^64); the binding check shows the note commitment and the
// value commitment hide the same amount.
func (p *Pool) Insert(asset string, out Output) error {
	if asset == "" {
		return fmt.Errorf("%w: empty asset", ErrNote)
	}
	if out.CM.IsZero() {
		return fmt.Errorf("%w: empty commitment", ErrNote)
	}
	if out.Owner.IsZero() {
		return fmt.Errorf("%w: owner key", ErrNote)
	}
	if len(out.Enc) > maxEnvelope {
		return fmt.Errorf("%w: envelope too large", ErrNote)
	}
	if _, ok := p.store.Get(notePrefix + hex.EncodeToString(out.CM[:])); ok {
		return fmt.Errorf("%w: duplicate commitment", ErrNote)
	}
	if err := VerifyBinding(out.CM, out.CV, asset, out.Owner, out.D); err != nil {
		return err
	}
	version, err := p.circuitVersion(out.Proof)
	if err != nil {
		return err
	}
	if err := verifyOnce(Value{Commitment: out.CV[:], Proof: out.Proof}, version); err != nil {
		return err
	}
	raw, err := protocol.Encode(map[string]any{
		"asset": asset, "owner": out.Owner[:], "cv": out.CV[:], "d": out.D, "enc": out.Enc,
	})
	if err != nil {
		return err
	}
	cmHex := hex.EncodeToString(out.CM[:])
	p.store.Set(notePrefix+cmHex, raw)
	// The owner index lets a wallet find its own notes without scanning the
	// whole pool. It is derived data; the note record above is authoritative.
	p.store.Set(ownerPrefix+hex.EncodeToString(out.Owner[:])+"/"+cmHex, out.CM[:])
	return nil
}

// Note returns the stored record for a commitment.
func (p *Pool) Note(cm Point) (Record, bool) {
	raw, ok := p.store.Get(notePrefix + hex.EncodeToString(cm[:]))
	if !ok {
		return Record{}, false
	}
	m, err := protocol.DecodeMap(raw)
	if err != nil || len(m) != 5 {
		return Record{}, false
	}
	rec := Record{}
	rec.Asset, _ = m["asset"].(string)
	copy(rec.Owner[:], asBytes(m["owner"]))
	copy(rec.CV[:], asBytes(m["cv"]))
	rec.D = asBytes(m["d"])
	rec.Enc = asBytes(m["enc"])
	if rec.Asset == "" || rec.Owner.IsZero() || rec.CV.IsZero() {
		return Record{}, false
	}
	return rec, true
}

// Spend authorizes and records a spend of one note. It returns the stored
// record so the caller can use the value commitment in the conservation check.
func (p *Pool) Spend(asset string, cm, nf Point, proof []byte) (Record, error) {
	rec, ok := p.Note(cm)
	if !ok {
		return Record{}, ErrUnknown
	}
	if rec.Asset != asset {
		return Record{}, fmt.Errorf("%w: note is not in asset %q", ErrForged, asset)
	}
	if nf.IsZero() {
		return Record{}, fmt.Errorf("%w: empty nullifier", ErrForged)
	}
	// Checked before the proof: it is cheap, and a note is spent only once
	// whatever nullifier is presented.
	if p.SpentNote(cm) || p.Spent(nf) {
		return Record{}, ErrDoubleUse
	}
	if err := VerifyBinding(cm, rec.CV, rec.Asset, rec.Owner, rec.D); err != nil {
		return Record{}, err
	}
	version, err := p.circuitVersion(proof)
	if err != nil {
		return Record{}, err
	}
	if err := VerifyNullifierProofAt(rec.Owner, cm, nf, proof, version); err != nil {
		return Record{}, err
	}
	p.store.Set(nullifierPrefix+hex.EncodeToString(nf[:]), cm[:])
	p.store.Set(spentPrefix+hex.EncodeToString(cm[:]), nf[:])
	return rec, nil
}

// Spent reports whether a nullifier is recorded.
func (p *Pool) Spent(nf Point) bool {
	_, ok := p.store.Get(nullifierPrefix + hex.EncodeToString(nf[:]))
	return ok
}

// SpentNote reports whether a commitment has been spent.
func (p *Pool) SpentNote(cm Point) bool {
	_, ok := p.store.Get(spentPrefix + hex.EncodeToString(cm[:]))
	return ok
}

func asBytes(v any) []byte {
	b, _ := v.([]byte)
	return b
}

// circuitVersion reads the version a proof claims and refuses one that has no
// committed circuit.
func (p *Pool) circuitVersion(proof []byte) (uint64, error) {
	version, err := proofVersion(proof)
	if err != nil {
		return 0, err
	}
	if _, ok := p.Circuit(version); !ok {
		return 0, fmt.Errorf("%w: circuit %d is not committed", ErrProof, version)
	}
	return version, nil
}
