package main

import "testing"

func TestTelemetryEnabled(t *testing.T) {
	cases := []struct {
		class, mode string
		want        bool
		bad         bool
	}{
		{"devnet", "auto", true, false},
		{"mainnet", "auto", true, false},
		{"consortium", "auto", false, false},
		{"consortium", "", false, false},
		{"consortium", "on", true, false},
		{"mainnet", "off", false, false},
		{"mainnet", "sometimes", false, true},
	}
	for _, c := range cases {
		got, err := telemetryEnabled(c.class, c.mode)
		if c.bad {
			if err == nil {
				t.Fatalf("%s/%s accepted", c.class, c.mode)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("%s/%s = %v, %v", c.class, c.mode, got, err)
		}
	}
}
