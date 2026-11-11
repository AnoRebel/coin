// Package attest verifies reproducible contract builds and builder
// attestations.
//
// A builder publishes a manifest (source digest, compiler, version, flags, and
// the deployed code hash) signed with Ed25519. A verifier rebuilds the source,
// checks the signature, confirms it fetched the same source archive, and
// compares the rebuilt artifact with the deployed hash. Every mismatch is
// reported, so a failed verification says why.
package attest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// Domain separates attestation signatures from other uses of the builder key.
const Domain = "arne-attest-v1"

var (
	// ErrSeed means the signing seed is not 32 bytes.
	ErrSeed = errors.New("attest: seed must be 32 bytes")
	// ErrManifest means a required manifest field is missing or malformed.
	ErrManifest = errors.New("attest: manifest incomplete")
)

// Stable report reasons.
const (
	ReasonManifest  = "invalid_manifest"
	ReasonSignature = "invalid_signature"
	ReasonSource    = "source_mismatch"
	ReasonHash      = "hash_mismatch"
)

// Build describes how an artifact was produced.
type Build struct {
	Source   string   `json:"source"`
	Compiler string   `json:"compiler"`
	Version  string   `json:"version"`
	Flags    []string `json:"flags"`
	CodeHash string   `json:"code_hash"`
}

// Attestation is a signed build manifest.
type Attestation struct {
	Build     Build  `json:"build"`
	PublicKey string `json:"public_key"`
	Signature string `json:"signature"`
}

// Report is a verification result. Reasons is empty when Verified is true.
type Report struct {
	Verified     bool     `json:"verified"`
	DeployedHash string   `json:"deployed_hash"`
	RebuiltHash  string   `json:"rebuilt_hash"`
	Reasons      []string `json:"reasons"`
}

// Bytes is the canonical message a builder signs. Field order and separators
// are fixed so Go and Python sign the same bytes.
func (b Build) Bytes() []byte {
	return []byte(Domain + "\n" + b.Source + "\n" + b.Compiler + "\n" + b.Version + "\n" +
		strings.Join(b.Flags, ",") + "\n" + b.CodeHash)
}

// Validate checks that the manifest is complete and canonical.
func (b Build) Validate() error {
	if !isHash(b.Source) || !isHash(b.CodeHash) || b.Compiler == "" || b.Version == "" {
		return ErrManifest
	}
	for _, flag := range b.Flags {
		if flag == "" || strings.ContainsAny(flag, ",\n") {
			return ErrManifest
		}
	}
	return nil
}

func isHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Sign validates the manifest and signs it with a 32-byte Ed25519 seed.
func Sign(seed []byte, build Build) (Attestation, error) {
	if len(seed) != ed25519.SeedSize {
		return Attestation{}, ErrSeed
	}
	if err := build.Validate(); err != nil {
		return Attestation{}, err
	}
	key := ed25519.NewKeyFromSeed(seed)
	signature := ed25519.Sign(key, build.Bytes())
	return Attestation{
		Build:     build,
		PublicKey: hex.EncodeToString(key.Public().(ed25519.PublicKey)),
		Signature: hex.EncodeToString(signature),
	}, nil
}

// Verify checks the signature, the source archive digest, and the rebuilt
// artifact against the deployed code hash.
func Verify(attestation Attestation, source string, rebuilt []byte) Report {
	report := Report{DeployedHash: attestation.Build.CodeHash, Reasons: []string{}}
	if err := attestation.Build.Validate(); err != nil {
		report.Reasons = append(report.Reasons, ReasonManifest)
		return report
	}
	publicKey, err := hex.DecodeString(attestation.PublicKey)
	if err != nil || len(publicKey) != ed25519.PublicKeySize {
		report.Reasons = append(report.Reasons, ReasonSignature)
	} else if signature, err := hex.DecodeString(attestation.Signature); err != nil ||
		len(signature) != ed25519.SignatureSize ||
		!ed25519.Verify(publicKey, attestation.Build.Bytes(), signature) {
		report.Reasons = append(report.Reasons, ReasonSignature)
	}
	if !isHash(source) || source != attestation.Build.Source {
		report.Reasons = append(report.Reasons, ReasonSource)
	}
	if sum := sha256.Sum256(rebuilt); hex.EncodeToString(sum[:]) != attestation.Build.CodeHash {
		report.RebuiltHash = hex.EncodeToString(sum[:])
		report.Reasons = append(report.Reasons, ReasonHash)
	} else {
		report.RebuiltHash = attestation.Build.CodeHash
	}
	report.Verified = len(report.Reasons) == 0
	return report
}
