package shielded

import (
	"encoding/hex"
	"testing"

	"github.com/anorebel/coin/internal/smt"
)

func digestHex(version uint64) string {
	d := CircuitDigest(version)
	return hex.EncodeToString(d[:])
}

func TestCircuitCommitment(t *testing.T) {
	p := NewPool(smt.New())
	genesis := GenesisCircuits()
	if len(genesis) != 1 || genesis[0].Version != Version {
		t.Fatalf("genesis circuits = %+v", genesis)
	}
	if got := genesis[0].Digest; got != digestHex(Version) {
		t.Fatalf("digest = %s", got)
	}
	for _, c := range genesis {
		if err := p.InstallCircuit(c); err != nil {
			t.Fatal(err)
		}
		// Installing the same descriptor twice is harmless.
		if err := p.InstallCircuit(c); err != nil {
			t.Fatal(err)
		}
	}
	if c, ok := p.Circuit(Version); !ok || c != genesis[0] {
		t.Fatalf("circuit = %+v, %v", c, ok)
	}
	if got, ok := p.CircuitAt(0); !ok || got.Version != Version {
		t.Fatalf("circuit at 0 = %+v, %v", got, ok)
	}
	if _, ok := p.CircuitAt(-1); ok {
		t.Fatal("circuit active before genesis")
	}

	bad := genesis[0]
	bad.Digest = digestHex(Version + 1)
	if err := p.InstallCircuit(bad); err == nil {
		t.Fatal("mismatched digest accepted")
	}
	if _, ok := p.Circuit(Version + 1); ok {
		t.Fatal("unknown circuit returned")
	}
}

func TestCircuitAtHeightAndDeprecation(t *testing.T) {
	p := NewPool(smt.New())
	v2 := GenesisCircuits()[0]
	v2.DeprecatedAt = 100
	if err := p.InstallCircuit(v2); err != nil {
		t.Fatal(err)
	}
	v3 := Circuit{
		Version: Version + 1, Digest: digestHex(Version + 1),
		ActivatedAt: 100,
	}
	if err := p.InstallCircuit(v3); err != nil {
		t.Fatal(err)
	}

	if got, _ := p.CircuitAt(99); got.Version != Version {
		t.Fatalf("circuit at 99 = %d", got.Version)
	}
	if got, _ := p.CircuitAt(100); got.Version != Version+1 {
		t.Fatalf("circuit at 100 = %d", got.Version)
	}
	// Deprecation does not delete the historical commitment.
	if _, ok := p.Circuit(Version); !ok {
		t.Fatal("deprecated circuit is no longer retrievable")
	}
	if got := p.Circuits(); len(got) != 2 || got[0].Version != Version || got[1].Version != Version+1 {
		t.Fatalf("circuits = %+v", got)
	}
}
