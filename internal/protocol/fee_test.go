package protocol

import (
	"math"
	"testing"
)

func TestShieldedOutputsAddBaseFees(t *testing.T) {
	two := map[string]any{"outputs": []any{1, 2}}
	for _, tc := range []struct {
		typ     string
		payload map[string]any
		want    uint64
	}{
		{TxTransfer, two, 1_005},
		{TxShield, two, 201_005},
		{TxShieldedTransfer, two, 201_005},
		{TxUnshield, map[string]any{}, 1_005},
		{TxShield, map[string]any{"outputs": "x"}, 1_005},
	} {
		if fee, ok := Fee(1_000, 5, tc.typ, tc.payload); !ok || fee != tc.want {
			t.Errorf("%s: fee = %d %v, want %d", tc.typ, fee, ok, tc.want)
		}
	}
	if _, ok := Fee(math.MaxUint64/2, 0, TxShield, two); ok {
		t.Error("overflowing fee accepted")
	}
}
