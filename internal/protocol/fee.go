package protocol

import "github.com/anorebel/coin/internal/safemath"

// ShieldedOutputFee is how many base fees each shielded output adds, because a
// node must verify a range proof for it. It scales with base_fee, so governance
// adjusts both together.
const ShieldedOutputFee = 100

// MaxBlockShieldedOutputs and MaxBlockShieldedInputs bound the proof checking one
// block can demand. A proposer leaves the rest for later blocks, and a proposal
// above either is refused.
const (
	MaxBlockShieldedOutputs = 16
	MaxBlockShieldedInputs  = 128
)

// ShieldedLoad counts the shielded outputs and inputs of a block.
type ShieldedLoad struct{ outputs, inputs int }

// Add counts a transaction and reports whether the block is still within bounds.
func (l *ShieldedLoad) Add(typ string, payload map[string]any) bool {
	l.outputs += ShieldedOutputs(typ, payload)
	if IsShielded(typ) {
		inputs, _ := payload["inputs"].([]any)
		l.inputs += len(inputs)
	}
	return l.outputs <= MaxBlockShieldedOutputs && l.inputs <= MaxBlockShieldedInputs
}

// IsShielded reports whether a transaction type carries shielded proofs.
func IsShielded(typ string) bool {
	return typ == TxShield || typ == TxShieldedTransfer || typ == TxUnshield
}

// ShieldedOutputs counts the range proofs a node must verify for a transaction.
func ShieldedOutputs(typ string, payload map[string]any) int {
	if !IsShielded(typ) {
		return 0
	}
	outputs, _ := payload["outputs"].([]any)
	return len(outputs)
}

// BaseFeeUnits is how many base fees a transaction owes before any priority fee.
func BaseFeeUnits(typ string, payload map[string]any) uint64 {
	return 1 + ShieldedOutputFee*uint64(ShieldedOutputs(typ, payload))
}

// DefaultMaxFee is the fee cap clients sign when the user sets none: ten times
// the default base fee for the transaction.
func DefaultMaxFee(typ string, payload map[string]any) uint64 {
	return 10_000 * BaseFeeUnits(typ, payload)
}

// Fee is the total owed. ok is false when it does not fit in 64 bits.
func Fee(base, priority uint64, typ string, payload map[string]any) (fee uint64, ok bool) {
	fee, ok = safemath.MulDiv(base, BaseFeeUnits(typ, payload), 1)
	if !ok {
		return 0, false
	}
	return safemath.Add(fee, priority)
}
