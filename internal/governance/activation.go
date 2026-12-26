package governance

import "github.com/anorebel/coin/internal/safemath"

// SuperMajorityBps is the voting-power share that must run the approved
// artifact before a consensus upgrade activates. 6667 basis points is strictly
// more than two thirds.
const SuperMajorityBps uint64 = 6667

// DefaultActivationRetry is how far an under-adopted upgrade is postponed.
const DefaultActivationRetry uint64 = 100

// Adoption is the validator set split between nodes running the approved
// artifact and nodes that are not. Power is voting power by validator ID.
type Adoption struct {
	Power   map[string]uint64 `json:"power"`
	Running map[string]bool   `json:"running"`
}

// RunningBps returns the share of voting power running the approved artifact,
// rounded down. A validator that is not listed as running counts as unready.
func (a Adoption) RunningBps() uint64 {
	running, total := a.power()
	if total == 0 {
		return 0
	}
	bps, ok := safemath.MulDiv(running, 10_000, total)
	if !ok {
		panic("governance: adoption bound broken")
	}
	return bps
}

func (a Adoption) power() (running, total uint64) {
	for id, power := range a.Power {
		total += power
		if a.Running[id] {
			running += power
		}
	}
	return running, total
}

func (a Adoption) supermajority(thresholdBps uint64) bool {
	running, total := a.power()
	return total > 0 && safemath.CmpMul(running, 10_000, total, thresholdBps) >= 0
}

// Activation is the outcome of one activation-height check.
type Activation struct {
	Height       uint64 `json:"height"`
	Due          bool   `json:"due"`
	Postponed    bool   `json:"postponed"`
	AdoptionBps  uint64 `json:"adoption_bps"`
	ThresholdBps uint64 `json:"threshold_bps"`
}

// Activate decides whether an upgrade activates at its declared height. Call it
// once when the chain reaches that height; when adoption is short it reports
// Postponed and the next height to try, so the caller can move the proposal and
// alert operators. A non-zero thresholdBps and retry override the defaults.
func Activate(declared uint64, a Adoption, thresholdBps, retry uint64) Activation {
	if thresholdBps == 0 {
		thresholdBps = SuperMajorityBps
	}
	if retry == 0 {
		retry = DefaultActivationRetry
	}
	out := Activation{
		AdoptionBps:  a.RunningBps(),
		ThresholdBps: thresholdBps,
	}
	if a.supermajority(thresholdBps) {
		out.Height = declared
		out.Due = true
		return out
	}
	out.Height = declared + retry
	out.Postponed = true
	return out
}
