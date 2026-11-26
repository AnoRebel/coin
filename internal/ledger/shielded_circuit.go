package ledger

import (
	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/shielded"
)

// actionInstallCircuit commits a newer shielded proof circuit on a chain that
// started before it existed. The circuit is active from the block that
// executes the proposal; older circuits stay verifiable.
func (s *State) actionInstallCircuit(action governance.Action, proposal *governance.Proposal) (func(), error) {
	if proposal.Kind != governance.SuiteChange {
		return nil, txErr(CodeUnauthorized, "circuit installs require a suite_change proposal")
	}
	version, err := payloadUint(action.Params, "version")
	if err != nil {
		return nil, err
	}
	if !shielded.SupportedCircuit(version) {
		return nil, txErr(CodeInvalidPayload, "circuit %d is not supported by this node", version)
	}
	pool := s.ShieldedPool()
	if _, ok := pool.Circuit(version); ok {
		return nil, txErr(CodeInvalidPayload, "circuit %d is already committed", version)
	}
	if err := pool.InstallCircuit(shielded.NewCircuit(version, int64(s.Height()))); err != nil {
		return nil, txErr(CodeInvalidPayload, "%v", err)
	}
	return func() { s.del(shielded.CircuitKey(version)) }, nil
}
