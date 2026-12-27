package ledger

import (
	"crypto/ed25519"
	"fmt"
	"strings"

	"github.com/anorebel/coin/internal/compliance/policy"
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// kShieldedPolicy holds the network's versioned shielded-transfer policy as the
// exact JSON document committed by governance.
const kShieldedPolicy = "shielded/compliance/policy"

// ShieldedPolicy returns the committed policy document, or nil when the network
// has not set one.
func (s *State) ShieldedPolicy() (*policy.PolicySet, error) {
	raw, ok := s.get(kShieldedPolicy)
	if !ok {
		return nil, nil
	}
	return policy.Parse(raw)
}

// ShieldedPolicyDocument returns the committed policy JSON byte-for-byte, as
// governance stored it.
func (s *State) ShieldedPolicyDocument() ([]byte, bool) {
	return s.get(kShieldedPolicy)
}

// actionShieldedPolicy commits a new shielded-transfer policy. The document is
// stored byte-for-byte so every node hashes the same state.
func (s *State) actionShieldedPolicy(action governance.Action, proposal *governance.Proposal) (func(), error) {
	if proposal.Kind != governance.CompliancePolicy {
		return nil, txErr(CodeUnauthorized, "policy changes require a compliance_policy proposal")
	}
	doc, err := payloadString(action.Params, "policy")
	if err != nil {
		return nil, err
	}
	ps, err := policy.ParseStrict([]byte(doc))
	if err != nil {
		return nil, txErr(CodeInvalidPayload, "invalid policy document")
	}
	if ps.Network != s.Network {
		return nil, txErr(CodeInvalidPayload, "policy network %s does not match %s", ps.Network, s.Network)
	}
	if err := validateShieldedPolicy(ps); err != nil {
		return nil, txErr(CodeInvalidPayload, "%v", err)
	}
	previous, had := s.get(kShieldedPolicy)
	s.set(kShieldedPolicy, []byte(doc))
	return func() {
		if had {
			s.set(kShieldedPolicy, previous)
		} else {
			s.del(kShieldedPolicy)
		}
	}, nil
}

// validateShieldedPolicy refuses a requirement the ledger cannot verify. A
// policy that names an opaque predicate would otherwise deny every transfer.
func validateShieldedPolicy(ps *policy.PolicySet) error {
	check := func(requirements []string) error {
		for _, requirement := range requirements {
			if _, ok := shielded.AttestationKey(requirement); !ok {
				return fmt.Errorf("requirement %s must be %s<64 hex>", requirement, shielded.AttestationPrefix)
			}
		}
		return nil
	}
	for _, version := range ps.Versions {
		if err := check(version.Default.Requirements); err != nil {
			return err
		}
		for _, rule := range version.Rules {
			if err := check(rule.Requirements); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkShieldedPolicy applies the policy active at height. No policy, or none
// active yet, means no predicate is required; an explicit policy is the only
// thing that restricts a transfer.
func (s *State) checkShieldedPolicy(tx protocol.Tx, height uint64, asset string, amount uint64, transferType string) error {
	ps, err := s.ShieldedPolicy()
	if err != nil {
		return txErr(CodeInvariant, "stored shielded policy: %v", err)
	}
	if ps == nil {
		return nil
	}
	if _, active := ps.At(height); !active {
		return nil
	}
	originator, err := payloadOptionalString(tx.Payload, "originator_jurisdiction")
	if err != nil {
		return err
	}
	beneficiary, err := payloadOptionalString(tx.Payload, "beneficiary_jurisdiction")
	if err != nil {
		return err
	}
	outcome := ps.Evaluate(height, policy.Context{
		Asset: asset, Amount: amount, TransferType: transferType,
		OriginatorJurisdiction: originator, BeneficiaryJurisdiction: beneficiary,
	})
	reason := strings.Join(outcome.Reasons, "; ")
	switch outcome.Decision {
	case policy.Allow:
	case policy.Hold:
		return txErr(CodePolicyHold, "policy %d rule %s: %s", outcome.PolicyVersion, outcome.RuleID, reason)
	default:
		return txErr(CodePolicyDenied, "policy %d rule %s: %s", outcome.PolicyVersion, outcome.RuleID, reason)
	}
	proofs, err := payloadCompliance(tx.Payload)
	if err != nil {
		return err
	}
	for _, requirement := range outcome.Requirements {
		signature, ok := proofs[requirement]
		if !ok {
			return txErr(CodeComplianceRequired, "requirement %q under policy %d", requirement, outcome.PolicyVersion)
		}
		if !shielded.VerifyAttestation(requirement, s.Network, asset, tx.Signer, outcome.PolicyVersion, signature) {
			return txErr(CodeInvalidAttestation, "requirement %q under policy %d", requirement, outcome.PolicyVersion)
		}
	}
	return nil
}

func payloadOptionalString(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", nil
	}
	text, ok := v.(string)
	if !ok {
		return "", txErr(CodeInvalidPayload, "%s must be text", key)
	}
	return text, nil
}

// payloadCompliance reads the optional issuer signatures. A requirement appears
// at most once; unknown fields inside an entry are rejected.
func payloadCompliance(m map[string]any) (map[string][]byte, error) {
	raw, ok := m["compliance"]
	if !ok {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) > MaxShieldedItems {
		return nil, txErr(CodeInvalidPayload, "compliance must be at most %d items", MaxShieldedItems)
	}
	out := make(map[string][]byte, len(list))
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok || len(entry) != 2 {
			return nil, txErr(CodeInvalidPayload, "compliance[%d] must be a requirement/signature object", i)
		}
		requirement, ok := entry["requirement"].(string)
		if !ok || requirement == "" {
			return nil, txErr(CodeInvalidPayload, "compliance[%d].requirement must be text", i)
		}
		signature, ok := entry["signature"].([]byte)
		if !ok || len(signature) != ed25519.SignatureSize {
			return nil, txErr(CodeInvalidPayload, "compliance[%d].signature must be %d bytes", i, ed25519.SignatureSize)
		}
		if _, duplicate := out[requirement]; duplicate {
			return nil, txErr(CodeInvalidPayload, "duplicate compliance requirement %q", requirement)
		}
		out[requirement] = signature
	}
	return out, nil
}
