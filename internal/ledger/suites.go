package ledger

import (
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

// SignatureSuites lists the suites this network accepts, Ed25519 first.
func (s *State) SignatureSuites() []string {
	out := []string{protocol.SuiteEd25519}
	if s.suiteEnabled(protocol.SuiteHybrid) {
		out = append(out, protocol.SuiteHybrid)
	}
	return out
}

func (s *State) suiteEnabled(id string) bool {
	if id == protocol.SuiteEd25519 {
		return true
	}
	_, ok := s.get(suiteKey(id))
	return ok
}

// suiteKey marks a suite accounts may use besides Ed25519, which is always
// accepted. The value is the height it was enabled at.
func suiteKey(id string) string { return "suite/" + id }

func (s *State) enableSuite(id string) error {
	if id != protocol.SuiteHybrid {
		return txErr(CodeInvalidPayload, "suite %q is not supported by this node", id)
	}
	if s.suiteEnabled(id) {
		return txErr(CodeInvalidPayload, "suite %q is already enabled", id)
	}
	s.setUint(suiteKey(id), s.Height())
	return nil
}

// checkSuites refuses a signature suite the network has not enabled.
func (s *State) checkSuites(tx protocol.Tx) error {
	for _, sig := range tx.Signatures {
		if sig.Suite == protocol.SuiteHybrid && !s.suiteEnabled(sig.Suite) {
			return txErr(CodeBadSignature, "suite %q is not enabled on this network", sig.Suite)
		}
	}
	return nil
}

// actionEnableSuite lets accounts use a new signature suite from the block that
// executes the proposal.
func (s *State) actionEnableSuite(action governance.Action, proposal *governance.Proposal) (func(), error) {
	if proposal.Kind != governance.SuiteChange {
		return nil, txErr(CodeUnauthorized, "signature suites require a suite_change proposal")
	}
	id, err := payloadString(action.Params, "suite")
	if err != nil {
		return nil, err
	}
	if err := s.enableSuite(id); err != nil {
		return nil, err
	}
	return func() { s.del(suiteKey(id)) }, nil
}
