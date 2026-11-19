package shielded

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/anorebel/coin/internal/protocol"
)

// AttestationPrefix marks a policy requirement that the ledger can verify. The
// rest of the ID is the issuer's Ed25519 public key in lowercase hex.
const AttestationPrefix = "attestation:"

const attestationDomain = "arne-shielded-attestation-v1"

// AttestationKey returns the issuer key encoded in a requirement ID.
func AttestationKey(requirement string) ([]byte, bool) {
	if !strings.HasPrefix(requirement, AttestationPrefix) {
		return nil, false
	}
	raw := strings.TrimPrefix(requirement, AttestationPrefix)
	if len(raw) != 64 {
		return nil, false
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		return nil, false
	}
	return key, true
}

// AttestationMessage is the digest an issuer signs. Binding the network, asset,
// requirement, policy version, and signer means an attestation cannot be
// replayed on another network, asset, policy, or account.
func AttestationMessage(network, asset, requirement string, policyVersion uint64, signer string) []byte {
	encoded, err := protocol.Encode(map[string]any{
		"domain":         attestationDomain,
		"network":        network,
		"asset":          asset,
		"requirement":    requirement,
		"policy_version": policyVersion,
		"signer":         signer,
	})
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(encoded)
	return sum[:]
}

// VerifyAttestation checks one issuer signature over the policy predicate.
func VerifyAttestation(requirement, network, asset, signer string, policyVersion uint64, signature []byte) bool {
	key, ok := AttestationKey(requirement)
	if !ok || len(signature) != 64 {
		return false
	}
	return protocol.VerifyEd25519(key, AttestationMessage(network, asset, requirement, policyVersion, signer), signature)
}
