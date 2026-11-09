package memo

import "testing"

// FuzzOpen checks that arbitrary sealed envelopes fail cleanly instead of
// panicking, and that accepted ones decrypt to bounded plaintext.
func FuzzOpen(f *testing.F) {
	seed := make([]byte, 32)
	f.Add([]byte{})
	f.Add([]byte{0xa0})
	f.Fuzz(func(t *testing.T, sealed []byte) {
		if len(sealed) > 1<<16 {
			return
		}
		plaintext, err := Open(seed, sealed)
		if err == nil && len(plaintext) > 256 {
			t.Fatalf("plaintext %d exceeds cap", len(plaintext))
		}
		_ = Validate(sealed)
	})
}
