package protocol

import "testing"

// FuzzDecode checks that any accepted CBOR value can be re-encoded and decoded
// again. A decode-only acceptance would leave callers with unencodable data.
func FuzzDecode(f *testing.F) {
	f.Add([]byte{0xa0})
	f.Add([]byte{0xa1, 0x61, 0x61, 0x01})
	f.Add([]byte{0xbf, 0xff})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 1<<16 {
			return
		}
		value, err := Decode(raw)
		if err != nil {
			return
		}
		encoded, err := Encode(value)
		if err != nil {
			t.Fatalf("decoded value does not encode: %v", err)
		}
		if _, err := Decode(encoded); err != nil {
			t.Fatalf("re-encoded value does not decode: %v", err)
		}
	})
}
