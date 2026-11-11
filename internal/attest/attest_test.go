package attest

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type attestCase struct {
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	Module          string   `json:"module"`
	TamperSignature bool     `json:"tamper_signature"`
	Verified        bool     `json:"verified"`
	Reasons         []string `json:"reasons"`
}

type attestVector struct {
	Seed      string       `json:"seed"`
	Build     Build        `json:"build"`
	PublicKey string       `json:"public_key"`
	Signature string       `json:"signature"`
	Cases     []attestCase `json:"cases"`
}

func loadAttestVector(t *testing.T) attestVector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "vectors", "attest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v attestVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSignMatchesVector(t *testing.T) {
	v := loadAttestVector(t)
	seed, err := hex.DecodeString(v.Seed)
	if err != nil {
		t.Fatal(err)
	}
	att, err := Sign(seed, v.Build)
	if err != nil {
		t.Fatal(err)
	}
	if att.PublicKey != v.PublicKey || att.Signature != v.Signature {
		t.Fatalf("signature = %s/%s, want %s/%s", att.PublicKey, att.Signature, v.PublicKey, v.Signature)
	}
}

func TestVerifyCases(t *testing.T) {
	v := loadAttestVector(t)
	seed, _ := hex.DecodeString(v.Seed)
	att, err := Sign(seed, v.Build)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			subject := att
			if c.TamperSignature {
				if subject.Signature[0] == '0' {
					subject.Signature = "1" + subject.Signature[1:]
				} else {
					subject.Signature = "0" + subject.Signature[1:]
				}
			}
			rebuilt, err := os.ReadFile(filepath.Join("..", "..", "spec", "wasm", c.Module))
			if err != nil {
				t.Fatal(err)
			}
			report := Verify(subject, c.Source, rebuilt)
			if report.Verified != c.Verified {
				t.Fatalf("verified = %v, want %v (reasons %v)", report.Verified, c.Verified, report.Reasons)
			}
			want := c.Reasons
			if want == nil {
				want = []string{}
			}
			if !reflect.DeepEqual(report.Reasons, want) {
				t.Fatalf("reasons = %v, want %v", report.Reasons, want)
			}
		})
	}
}

func TestSignRejectsBadInput(t *testing.T) {
	if _, err := Sign([]byte("short"), Build{}); err != ErrSeed {
		t.Fatalf("bad seed: %v", err)
	}
	if _, err := Sign(make([]byte, 32), Build{}); err != ErrManifest {
		t.Fatalf("empty build: %v", err)
	}
	if _, err := Sign(make([]byte, 32), Build{Source: "abc"}); err != ErrManifest {
		t.Fatalf("bad hash: %v", err)
	}
}

func TestVerifyMalformedManifest(t *testing.T) {
	report := Verify(Attestation{}, "", nil)
	if report.Verified || len(report.Reasons) == 0 || report.Reasons[0] != ReasonManifest {
		t.Fatalf("report = %+v", report)
	}
}
