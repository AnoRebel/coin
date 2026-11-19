package shielded

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"
)

func TestAttestationBindsPolicyContext(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	requirement := AttestationPrefix + hex.EncodeToString(pub)
	if _, ok := AttestationKey(requirement); !ok {
		t.Fatal("attestation key not parsed")
	}
	for _, bad := range []string{"allowlist", "attestation:xyz", "attestation:" + hex.EncodeToString(pub)[:62]} {
		if _, ok := AttestationKey(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}

	msg := AttestationMessage("arce:devnet", "usdc:devnet", requirement, 3, "arce:devnet:alice")
	sig := ed25519.Sign(priv, msg)
	if !VerifyAttestation(requirement, "arce:devnet", "usdc:devnet", "arce:devnet:alice", 3, sig) {
		t.Fatal("valid attestation rejected")
	}
	if VerifyAttestation(requirement, "arce:devnet", "usdc:devnet", "arce:devnet:bob", 3, sig) {
		t.Fatal("attestation accepted for another signer")
	}
	if VerifyAttestation(requirement, "arce:devnet", "usdc:devnet", "arce:devnet:alice", 4, sig) {
		t.Fatal("attestation accepted for another policy version")
	}
	if VerifyAttestation(requirement, "arce:devnet", "tzs:devnet", "arce:devnet:alice", 3, sig) {
		t.Fatal("attestation accepted for another asset")
	}
	if VerifyAttestation("allowlist", "arce:devnet", "usdc:devnet", "arce:devnet:alice", 3, sig) {
		t.Fatal("unverifiable requirement accepted")
	}
}
