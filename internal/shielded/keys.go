package shielded

import (
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/cloudflare/circl/ecc/bls12381"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/protocol"
)

const (
	nkDomain      = "arne-shielded-nk-v1"
	ivkDomain     = "arne-shielded-ivk-v1"
	auditorDomain = "arne-shielded-audit-v1"
)

func deriveKey(domain string, seed []byte) ([32]byte, error) {
	if len(seed) != 32 {
		return [32]byte{}, fmt.Errorf("%w: seed length", ErrNote)
	}
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write(seed)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// SpendKey is the owner's spending authority. It derives the public owner key,
// the nullifier scalar, and the incoming viewing key.
type SpendKey struct {
	seed [32]byte
	nk   *bls12381.Scalar
	ivk  [32]byte
}

// NewSpendKey derives the shielded keys from a wallet seed.
func NewSpendKey(seed []byte) (*SpendKey, error) {
	nkBytes, err := deriveKey(nkDomain, seed)
	if err != nil {
		return nil, err
	}
	nk := scalarFromHash(nkBytes[:])
	if scalarIsZero(nk) {
		return nil, fmt.Errorf("%w: degenerate nullifier key", ErrNote)
	}
	ivk, err := deriveKey(ivkDomain, seed)
	if err != nil {
		return nil, err
	}
	k := &SpendKey{nk: nk, ivk: ivk}
	copy(k.seed[:], seed)
	return k, nil
}

// Owner is the public spend key stored with the note.
func (k *SpendKey) Owner() Point { return pointOf(mulPoint(k.nk, bls12381.G1Generator())) }

// IncomingKey returns the decrypt-only key.
func (k *SpendKey) IncomingKey() IncomingKey { return IncomingKey{seed: k.ivk} }

// FullViewKey returns a key that detects notes and derives nullifiers but
// cannot sign spends.
func (k *SpendKey) FullViewKey() ViewKey {
	return ViewKey{IncomingKey: k.IncomingKey(), nk: k.nk}
}

// Nullifier derives the note's nullifier.
func (k *SpendKey) Nullifier(cm Point) Point { return NullifierFor(k.nk, cm) }

// SignSpend proves the owner may spend this commitment. The proof is a
// non-interactive proof that the same scalar underlies the public owner key and
// the nullifier, so a spend cannot be forged and a note cannot be spent twice
// under a second nullifier.
func (k *SpendKey) SignSpend(cm Point, rnd io.Reader) ([]byte, error) {
	return NullifierProof(k.nk, cm, rnd)
}

// IncomingKey decrypts notes addressed to the owner. It cannot derive
// nullifiers and cannot sign spends.
type IncomingKey struct{ seed [32]byte }

// Public is the key senders encrypt to.
func (k IncomingKey) Public() []byte {
	pub, err := memo.PublicKey(k.seed[:])
	if err != nil {
		return nil
	}
	return pub
}

// LegacyPublic is the X25519-only key shared before hybrid keys existed. Notes
// sealed to it still open.
func (k IncomingKey) LegacyPublic() []byte {
	pub, err := memo.LegacyPublicKey(k.seed[:])
	if err != nil {
		return nil
	}
	return pub
}

// Open decrypts the note part of an envelope.
func (k IncomingKey) Open(envelope []byte) (Note, error) {
	env, err := parseEnvelope(envelope)
	if err != nil {
		return Note{}, err
	}
	plaintext, err := memo.Open(k.seed[:], env.note)
	if err != nil {
		return Note{}, fmt.Errorf("%w: %v", ErrNote, err)
	}
	return decodeNote(plaintext)
}

// ViewKey adds nullifier derivation to note detection. It has no signing
// method, so a leaked view key cannot move funds.
type ViewKey struct {
	IncomingKey
	nk *bls12381.Scalar
}

// Nullifier derives the nullifier for a detected note.
func (v ViewKey) Nullifier(cm Point) Point { return NullifierFor(v.nk, cm) }

// AuditorKey decrypts asset and amount for compliance. It cannot detect notes
// or spend.
type AuditorKey struct{ seed [32]byte }

// NewAuditorKey derives an auditor key from a dedicated seed.
func NewAuditorKey(seed []byte) (*AuditorKey, error) {
	s, err := deriveKey(auditorDomain, seed)
	if err != nil {
		return nil, err
	}
	return &AuditorKey{seed: s}, nil
}

// Public is the key senders attach an audit ciphertext for.
func (a *AuditorKey) Public() []byte {
	pub, err := memo.PublicKey(a.seed[:])
	if err != nil {
		return nil
	}
	return pub
}

// LegacyPublic is the X25519-only auditor key.
func (a *AuditorKey) LegacyPublic() []byte {
	pub, err := memo.LegacyPublicKey(a.seed[:])
	if err != nil {
		return nil
	}
	return pub
}

// Audit is the compliance view of a shielded output.
type Audit struct {
	Asset  string
	Amount uint64
}

// Open decrypts the audit part of an envelope.
func (a *AuditorKey) Open(envelope []byte) (Audit, error) {
	env, err := parseEnvelope(envelope)
	if err != nil {
		return Audit{}, err
	}
	if len(env.audit) == 0 {
		return Audit{}, fmt.Errorf("%w: no audit ciphertext", ErrNote)
	}
	plaintext, err := memo.Open(a.seed[:], env.audit)
	if err != nil {
		return Audit{}, fmt.Errorf("%w: %v", ErrNote, err)
	}
	m, err := protocol.DecodeMap(plaintext)
	if err != nil || len(m) != 2 {
		return Audit{}, fmt.Errorf("%w: audit plaintext", ErrNote)
	}
	asset, ok := m["asset"].(string)
	if !ok {
		return Audit{}, fmt.Errorf("%w: audit asset", ErrNote)
	}
	amount, ok := m["amount"].(uint64)
	if !ok {
		return Audit{}, fmt.Errorf("%w: audit amount", ErrNote)
	}
	return Audit{Asset: asset, Amount: amount}, nil
}

// SealNote encrypts a note to the recipient and, when auditor is non-empty,
// attaches an audit ciphertext. rnd supplies all ephemeral key material.
func SealNote(note Note, recipient, auditor []byte, rnd io.Reader) ([]byte, error) {
	if memo.CheckPublicKey(recipient) != nil {
		return nil, fmt.Errorf("%w: recipient key", ErrNote)
	}
	plaintext, err := protocol.Encode(map[string]any{
		"asset":  note.Asset,
		"amount": note.Amount,
		"rcm":    note.Rcm[:],
	})
	if err != nil {
		return nil, err
	}
	noteCT, err := memo.Seal(recipient, plaintext, rnd)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNote, err)
	}
	var auditCT []byte
	if len(auditor) > 0 {
		if memo.CheckPublicKey(auditor) != nil {
			return nil, fmt.Errorf("%w: auditor key", ErrNote)
		}
		auditPlain, err := protocol.Encode(map[string]any{"asset": note.Asset, "amount": note.Amount})
		if err != nil {
			return nil, err
		}
		auditCT, err = memo.Seal(auditor, auditPlain, rnd)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNote, err)
		}
	}
	return protocol.Encode(map[string]any{
		"v": uint64(Version), "note": noteCT, "audit": auditCT,
	})
}

// ValidateEnvelope checks the shape of a sealed note envelope without
// decrypting it.
func ValidateEnvelope(raw []byte) error {
	_, err := parseEnvelope(raw)
	return err
}

type envelope struct {
	note  []byte
	audit []byte
}

func parseEnvelope(raw []byte) (envelope, error) {
	m, err := protocol.DecodeMap(raw)
	if err != nil || len(m) != 3 {
		return envelope{}, fmt.Errorf("%w: envelope", ErrNote)
	}
	v, _ := m["v"].(uint64)
	if v != Version {
		return envelope{}, fmt.Errorf("%w: envelope version", ErrNote)
	}
	note, ok := m["note"].([]byte)
	if !ok || len(note) == 0 {
		return envelope{}, fmt.Errorf("%w: note ciphertext", ErrNote)
	}
	audit, _ := m["audit"].([]byte)
	return envelope{note: note, audit: audit}, nil
}

func decodeNote(plaintext []byte) (Note, error) {
	m, err := protocol.DecodeMap(plaintext)
	if err != nil || len(m) != 3 {
		return Note{}, fmt.Errorf("%w: note plaintext", ErrNote)
	}
	asset, ok := m["asset"].(string)
	if !ok || asset == "" {
		return Note{}, fmt.Errorf("%w: note asset", ErrNote)
	}
	amount, ok := m["amount"].(uint64)
	if !ok {
		return Note{}, fmt.Errorf("%w: note amount", ErrNote)
	}
	rcm, ok := m["rcm"].([]byte)
	if !ok || len(rcm) != 32 {
		return Note{}, fmt.Errorf("%w: note randomness", ErrNote)
	}
	note := Note{Asset: asset, Amount: amount}
	copy(note.Rcm[:], rcm)
	return note, nil
}
