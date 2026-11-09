package paymenturi

import "testing"

// FuzzParseAt checks that a payment URI never panics and that an accepted URI
// can be rendered again.
func FuzzParseAt(f *testing.F) {
	f.Add("arce:devnet:abcdefghijklmnopqrstuvwxyz?asset=arce%3Adevnet&amount=1")
	f.Add("arce:devnet:abcdefghijklmnopqrstuvwxyz?amount=0&amount=1")
	f.Add("")
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 4096 {
			return
		}
		payment, err := ParseAt(raw, 1000)
		if err != nil {
			return
		}
		if payment.Network == "" || payment.To == "" {
			t.Fatalf("accepted URI without network or recipient: %+v", payment)
		}
		_ = payment.String()
	})
}
