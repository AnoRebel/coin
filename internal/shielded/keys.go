package shielded

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/protocol"
)

const (
	nkDomain        = "arne-shielded-nk-v1"
	ivkDomain       = "arne-shielded-ivk-v1"
	auditorDomain   = "arne-shielded-audit-v1"
	spendAuthDomain = "arne-spend-auth-v1"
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

// SpendKey is the owner's spending authority. It derives the owner key, the
// nullifier key, and the incoming viewing key.
type SpendKey struct {
	seed  [32]byte
	owner ed25519.PrivateKey
	nk    [32]byte
	ivk   [32]byte
}

// NewSpendKey derives the shielded keys from a wallet seed.
func NewSpendKey(seed []byte) (*SpendKey, error) {
	nk, err := deriveKey(nkDomain, seed)
	if err != nil {
		return nil, err
	}
	ivk, err := deriveKey(ivkDomain, seed)
	if err != nil {
		return nil, err
	}
	priv := ed25519.NewKeyFromSeed(append([]byte(nil), seed...))
	k := &SpendKey{nk: nk, ivk: ivk, owner: priv}
	copy(k.seed[:], seed)
	return k, nil
}

// Owner is the public spend key stored with the note.
func (k *SpendKey) Owner() []byte {
	return append([]byte(nil), k.owner.Public().(ed25519.PublicKey)...)
}

// IncomingKey returns the decrypt-only key.
func (k *SpendKey) IncomingKey() IncomingKey { return IncomingKey{seed: k.ivk} }

// FullViewKey returns a key that detects notes and derives nullifiers but
// cannot sign spends.
func (k *SpendKey) FullViewKey() ViewKey {
	return ViewKey{IncomingKey: k.IncomingKey(), nk: k.nk}
}

// Nullifier derives the note's nullifier.
func (k *SpendKey) Nullifier(commitment [32]byte) [32]byte {
	return DeriveNullifier(k.nk, commitment)
}

// SignSpend authorizes spending a note.
func (k *SpendKey) SignSpend(nullifier, commitment [32]byte) []byte {
	return ed25519.Sign(k.owner, spendAuthMessage(nullifier, commitment))
}

func spendAuthMessage(nullifier, commitment [32]byte) []byte {
	out := make([]byte, 0, len(spendAuthDomain)+64)
	out = append(out, spendAuthDomain...)
	out = append(out, nullifier[:]...)
	out = append(out, commitment[:]...)
	return out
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
	nk [32]byte
}

// Nullifier derives the nullifier for a detected note.
func (v ViewKey) Nullifier(commitment [32]byte) [32]byte {
	return DeriveNullifier(v.nk, commitment)
}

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
	if len(recipient) != 32 {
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
		if len(auditor) != 32 {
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
