package governance

import "testing"

func power(weights map[string]uint64, running ...string) Adoption {
	ready := make(map[string]bool, len(running))
	for _, id := range running {
		ready[id] = true
	}
	return Adoption{Power: weights, Running: ready}
}

func TestActivateRequiresSupermajority(t *testing.T) {
	// Equal power: two of three is 6666 bps, which is not strictly more than
	// two thirds, so activation is postponed.
	equal := map[string]uint64{"a": 1, "b": 1, "c": 1}
	got := Activate(500, power(equal, "a", "b"), 0, 0)
	if !got.Postponed || got.Due {
		t.Fatalf("two of three activated: %+v", got)
	}
	if got.Height != 500+DefaultActivationRetry || got.AdoptionBps != 6666 || got.ThresholdBps != SuperMajorityBps {
		t.Fatalf("postponed = %+v", got)
	}

	ready := Activate(500, power(equal, "a", "b", "c"), 0, 0)
	if !ready.Due || ready.Postponed || ready.Height != 500 || ready.AdoptionBps != 10_000 {
		t.Fatalf("all ready = %+v", ready)
	}

	weighted := Activate(700, power(map[string]uint64{"a": 3, "b": 1}, "a"), 0, 0)
	if !weighted.Due || weighted.Height != 700 {
		t.Fatalf("weighted majority = %+v", weighted)
	}
}

func TestActivateOverridesAndEmptySet(t *testing.T) {
	empty := Activate(10, Adoption{}, 0, 0)
	if !empty.Postponed || empty.Height != 10+DefaultActivationRetry {
		t.Fatalf("empty adoption = %+v", empty)
	}

	half := power(map[string]uint64{"a": 1, "b": 1}, "a")
	if got := Activate(10, half, 5000, 7); !got.Due || got.Height != 10 {
		t.Fatalf("custom threshold = %+v", got)
	}
	if got := Activate(10, half, 5001, 7); got.Due || got.Height != 17 {
		t.Fatalf("custom postponement = %+v", got)
	}
}

func TestRunningBpsIgnoresUnknownValidators(t *testing.T) {
	a := Adoption{
		Power:   map[string]uint64{"a": 3, "b": 1},
		Running: map[string]bool{"a": true, "ghost": true},
	}
	if got := a.RunningBps(); got != 7500 {
		t.Fatalf("RunningBps() = %d", got)
	}
}
