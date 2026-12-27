package memo

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

const mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

func testKey(t *testing.T, index uint32) *protocol.KeyPair {
	t.Helper()
	kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, index, "arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	return kp
}

func TestSealOpen(t *testing.T) {
	alice, bob, carol := testKey(t, 0), testKey(t, 1), testKey(t, 2)
	pub, err := PublicKey(bob.Private.Seed())
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := RandomSeal(pub, []byte("invoice 42"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("invoice")) {
		t.Fatal("plaintext visible in sealed memo")
	}
	if err := Validate(sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := Open(bob.Private.Seed(), sealed)
	if err != nil || string(plain) != "invoice 42" {
		t.Fatalf("open = %q %v", plain, err)
	}
	if _, err := Open(alice.Private.Seed(), sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong recipient opened memo: %v", err)
	}
	if _, err := Open(carol.Private.Seed(), sealed); !errors.Is(err, ErrOpen) {
		t.Fatal("third party opened memo")
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	if _, err := Open(bob.Private.Seed(), tampered); err == nil {
		t.Fatal("tampered memo opened")
	}
}

func TestSealLimits(t *testing.T) {
	bob := testKey(t, 1)
	pub, err := PublicKey(bob.Private.Seed())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RandomSeal(pub, make([]byte, maxPlaintext+1)); err == nil {
		t.Fatal("oversize memo sealed")
	}
	sealed, err := RandomSeal(pub, make([]byte, maxPlaintext))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(sealed); err != nil {
		t.Fatalf("max-size memo rejected: %v", err)
	}
	if err := Validate([]byte("not cbor")); err == nil {
		t.Fatal("garbage accepted")
	}
	short, err := protocol.Encode(map[string]any{
		"v": uint64(VersionX25519), "epk": make([]byte, 32), "nonce": make([]byte, 12), "ct": []byte{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(short); err == nil {
		t.Fatal("short ciphertext accepted")
	}
}

func TestErrorsDoNotLeakKeyOrPlaintext(t *testing.T) {
	recipient, err := PublicKey(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := RandomSeal(recipient, []byte("top-secret-memo"))
	if err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{0x22}, 32)
	_, err = Open(seed, sealed)
	if !errors.Is(err, ErrOpen) {
		t.Fatalf("open = %v", err)
	}
	if strings.Contains(err.Error(), string(seed)) || strings.Contains(err.Error(), "top-secret") {
		t.Fatalf("error leaked key or plaintext: %v", err)
	}
	if err := Validate([]byte("malformed-memo")); err == nil || strings.Contains(err.Error(), "malformed-memo") {
		t.Fatalf("validate = %v", err)
	}
}

func TestHybridRejectsTampering(t *testing.T) {
	bob := testKey(t, 1).Private.Seed()
	pub, err := PublicKey(bob)
	if err != nil || len(pub) != PublicKeySize {
		t.Fatalf("public key: %d bytes, %v", len(pub), err)
	}
	sealed, err := RandomSeal(pub, []byte("invoice 42"))
	if err != nil {
		t.Fatal(err)
	}
	env, err := parse(sealed)
	if err != nil || env.v != VersionHybrid {
		t.Fatalf("envelope version %d, %v", env.v, err)
	}
	// One flipped bit in the ML-KEM part, the X25519 part, and the payload.
	for _, at := range []int{0, 1088, 1120, len(env.ct) - 1} {
		ct := bytes.Clone(env.ct)
		ct[at] ^= 1
		raw, err := protocol.Encode(map[string]any{"v": uint64(VersionHybrid), "ct": ct})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Open(bob, raw); !errors.Is(err, ErrOpen) {
			t.Fatalf("flipped byte %d: %v", at, err)
		}
	}
	for name, m := range map[string]map[string]any{
		"short":         {"v": uint64(2), "ct": env.ct[:hybridOverhead-1]},
		"long":          {"v": uint64(2), "ct": append(bytes.Clone(env.ct), make([]byte, maxPlaintext)...)},
		"extra field":   {"v": uint64(2), "ct": env.ct, "epk": make([]byte, 32)},
		"wrong version": {"v": uint64(1), "ct": env.ct},
		"unknown":       {"v": uint64(3), "ct": env.ct},
	} {
		raw, err := protocol.Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(raw); !errors.Is(err, ErrSealed) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestLegacyKeysStillWork(t *testing.T) {
	bob := testKey(t, 1).Private.Seed()
	old, err := LegacyPublicKey(bob)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := PublicKey(bob)
	if !Matches(bob, old) || !Matches(bob, pub) || Matches(testKey(t, 0).Private.Seed(), old) {
		t.Fatal("Matches does not follow the seed")
	}
	sealed, err := RandomSeal(old, []byte("older"))
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := Open(bob, sealed); err != nil || string(plain) != "older" {
		t.Fatalf("version 1 memo: %q, %v", plain, err)
	}
	for _, bad := range [][]byte{nil, make([]byte, 31), make([]byte, PublicKeySize-1), bytes.Repeat([]byte{0xff}, PublicKeySize)} {
		if CheckPublicKey(bad) == nil {
			t.Fatalf("accepted a bad %d-byte key", len(bad))
		}
	}
}
