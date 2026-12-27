// Package memo implements opt-in sealed memos: the recipient's key decrypts
// them, while everyone else sees only ciphertext.
//
// Version 2 is HPKE (RFC 9180) with the X25519 + ML-KEM-768 hybrid KEM, so a
// memo recorded today stays sealed unless both algorithms are broken. Version 1
// used X25519 alone; it still opens, and a 32-byte recipient key still seals to
// it, so keys shared before version 2 keep working.
package memo

import (
	"bytes"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"

	"github.com/anorebel/coin/internal/protocol"
)

// Envelope versions. The recipient key's length selects the one Seal writes.
const (
	VersionX25519 = 1
	VersionHybrid = 2
)

const (
	// PublicKeySize is the length of a hybrid memo public key.
	PublicKeySize = 1216
	// LegacyPublicKeySize is the length of an X25519-only memo public key.
	LegacyPublicKeySize = curve25519.PointSize

	hybridOverhead = 1120 + chacha20poly1305.Overhead // encapsulated key and tag
)

// maxPlaintext is the largest memo the ledger accepts, matching the plaintext
// memo limit in ledger.DefaultParams.
const maxPlaintext = 256

const (
	info       = "arne-memo-v1"
	hybridInfo = "arne-memo-v2"
)

var (
	ErrSealed = errors.New("memo: malformed sealed memo")
	ErrOpen   = errors.New("memo: cannot decrypt")
)

// derive turns an Ed25519 seed into a deterministic X25519 key pair. The scalar
// is clamped explicitly so Go and Python produce identical keys.
func derive(seed []byte) (priv [32]byte, pub []byte, err error) {
	if len(seed) != 32 {
		return priv, nil, fmt.Errorf("%w: seed length", ErrSealed)
	}
	h := sha256.New()
	h.Write([]byte(info))
	h.Write(seed)
	copy(priv[:], h.Sum(nil))
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64
	pub, err = curve25519.X25519(priv[:], curve25519.Basepoint)
	return priv, pub, err
}

// hybridKey derives the hybrid private key from the same wallet seed, under its
// own label so it shares nothing with the X25519-only key.
func hybridKey(seed []byte) (hpke.PrivateKey, error) {
	if len(seed) != 32 {
		return nil, fmt.Errorf("%w: seed length", ErrSealed)
	}
	h := sha256.New()
	h.Write([]byte(hybridInfo))
	h.Write(seed)
	return hpke.MLKEM768X25519().NewPrivateKey(h.Sum(nil))
}

// PublicKey returns the hybrid memo public key for a wallet seed. Share it with
// senders who want to encrypt a memo to you.
func PublicKey(seed []byte) ([]byte, error) {
	k, err := hybridKey(seed)
	if err != nil {
		return nil, err
	}
	return k.PublicKey().Bytes(), nil
}

// LegacyPublicKey returns the X25519-only key for a wallet seed. It is not
// post-quantum: use it only to recognise a key shared before version 2.
func LegacyPublicKey(seed []byte) ([]byte, error) {
	_, pub, err := derive(seed)
	return pub, err
}

// Matches reports whether key is one of the seed's memo public keys.
func Matches(seed, key []byte) bool {
	public := PublicKey
	if len(key) == LegacyPublicKeySize {
		public = LegacyPublicKey
	}
	want, err := public(seed)
	return err == nil && bytes.Equal(want, key)
}

// CheckPublicKey rejects a recipient key that Seal could not use.
func CheckPublicKey(key []byte) error {
	switch len(key) {
	case LegacyPublicKeySize:
		return nil
	case PublicKeySize:
		if _, err := hpke.MLKEM768X25519().NewPublicKey(key); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: recipient key", ErrSealed)
}

func key(shared []byte) ([]byte, error) {
	out := make([]byte, chacha20poly1305.KeySize)
	k := hkdf.New(sha256.New, shared, nil, []byte(info))
	if _, err := io.ReadFull(k, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Seal encrypts plaintext to a recipient memo public key: a hybrid key gives a
// version 2 envelope, a 32-byte key a version 1 envelope. rnd supplies the
// version 1 ephemeral seed and nonce; pass crypto/rand.Reader in production.
// Version 2 always uses the system's secure randomness.
func Seal(recipient, plaintext []byte, rnd io.Reader) ([]byte, error) {
	if len(plaintext) > maxPlaintext {
		return nil, fmt.Errorf("%w: memo above %d bytes", ErrSealed, maxPlaintext)
	}
	switch len(recipient) {
	case PublicKeySize:
		return sealHybrid(recipient, plaintext)
	case LegacyPublicKeySize:
		return sealX25519(recipient, plaintext, rnd)
	}
	return nil, fmt.Errorf("%w: recipient key", ErrSealed)
}

func sealHybrid(recipient, plaintext []byte) ([]byte, error) {
	pub, err := hpke.MLKEM768X25519().NewPublicKey(recipient)
	if err != nil {
		return nil, fmt.Errorf("%w: recipient key", ErrSealed)
	}
	ct, err := hpke.Seal(pub, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(hybridInfo), plaintext)
	if err != nil {
		return nil, fmt.Errorf("%w: recipient key", ErrSealed)
	}
	return protocol.Encode(map[string]any{"v": uint64(VersionHybrid), "ct": ct})
}

func sealX25519(recipient, plaintext []byte, rnd io.Reader) ([]byte, error) {
	ephSeed := make([]byte, 32)
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := io.ReadFull(rnd, ephSeed); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return nil, err
	}
	ephPriv, ephPub, err := derive(ephSeed)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(ephPriv[:], recipient)
	if err != nil {
		return nil, fmt.Errorf("%w: recipient key", ErrSealed)
	}
	k, err := key(shared)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(k)
	if err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, plaintext, nil)
	return protocol.Encode(map[string]any{
		"v": uint64(VersionX25519), "epk": ephPub, "nonce": nonce, "ct": ct,
	})
}

// Open decrypts a sealed memo with the recipient's wallet seed.
func Open(seed, sealed []byte) ([]byte, error) {
	env, err := parse(sealed)
	if err != nil {
		return nil, err
	}
	if env.v == VersionHybrid {
		k, err := hybridKey(seed)
		if err != nil {
			return nil, err
		}
		plaintext, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(hybridInfo), env.ct)
		if err != nil {
			return nil, ErrOpen
		}
		return plaintext, nil
	}
	priv, _, err := derive(seed)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(priv[:], env.epk)
	if err != nil {
		return nil, ErrOpen
	}
	k, err := key(shared)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(k)
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, env.nonce, env.ct, nil)
	if err != nil {
		return nil, ErrOpen
	}
	return plaintext, nil
}

// Validate checks a sealed memo before it enters a transaction. The ledger
// cannot decrypt it; this bounds size and shape only.
func Validate(sealed []byte) error {
	env, err := parse(sealed)
	if err != nil {
		return err
	}
	overhead := chacha20poly1305.Overhead
	if env.v == VersionHybrid {
		overhead = hybridOverhead
	}
	if len(env.ct) < overhead || len(env.ct) > maxPlaintext+overhead {
		return fmt.Errorf("%w: ciphertext length", ErrSealed)
	}
	return nil
}

type envelope struct {
	v     uint64
	epk   []byte
	nonce []byte
	ct    []byte
}

func parse(raw []byte) (envelope, error) {
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return envelope{}, fmt.Errorf("%w: %v", ErrSealed, err)
	}
	env := envelope{}
	v, _ := m["v"].(uint64)
	fields := map[string]*[]byte{"ct": &env.ct}
	switch v {
	case VersionHybrid:
	case VersionX25519:
		fields["epk"], fields["nonce"] = &env.epk, &env.nonce
	default:
		return envelope{}, fmt.Errorf("%w: version", ErrSealed)
	}
	env.v = v
	if len(m) != len(fields)+1 {
		return envelope{}, fmt.Errorf("%w: unknown field", ErrSealed)
	}
	for key, dst := range fields {
		b, ok := m[key].([]byte)
		if !ok {
			return envelope{}, fmt.Errorf("%w: %s", ErrSealed, key)
		}
		*dst = b
	}
	if v == VersionX25519 && (len(env.epk) != curve25519.PointSize || len(env.nonce) != chacha20poly1305.NonceSize) {
		return envelope{}, fmt.Errorf("%w: key or nonce length", ErrSealed)
	}
	return env, nil
}

// RandomSeal seals to recipient with crypto/rand.
func RandomSeal(recipient, plaintext []byte) ([]byte, error) {
	return Seal(recipient, plaintext, rand.Reader)
}
