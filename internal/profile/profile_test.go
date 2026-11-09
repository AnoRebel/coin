package profile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func valid() Profile {
	return Profile{
		Name:    "testnet",
		Network: "arne:testnet",
		Class:   "testnet",
		Chain:   "arne-testnet-1",
		Genesis: goodHash,
		Params:  map[string]string{"max_memo_bytes": "4096"},
		Seeds:   []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb@seed.testnet.arne:26656"},
		Release: ReleaseRC,
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	p, err := Load(write(t, `{
		"name":"testnet","network":"arne:testnet","class":"testnet",
		"chain":"arne-testnet-1","genesis_hash":"`+goodHash+`",
		"params":{"max_memo_bytes":"4096"},
		"seeds":["bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb@seed.testnet.arne:26656"],
		"release":"rc"}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Class != "testnet" || len(p.Seeds) != 1 || p.Release != ReleaseRC {
		t.Fatalf("profile = %+v", p)
	}
}

func TestValidateRejections(t *testing.T) {
	cases := map[string]func(*Profile){
		"class":     func(p *Profile) { p.Class = "mainnet" },
		"chain":     func(p *Profile) { p.Chain = "arne-mainnet-1" },
		"name":      func(p *Profile) { p.Name = "mainnet" },
		"network":   func(p *Profile) { p.Network = "testnet" },
		"release":   func(p *Profile) { p.Release = "beta" },
		"genesis":   func(p *Profile) { p.Genesis = "abc" },
		"uppergen":  func(p *Profile) { p.Genesis = strings.ToUpper(goodHash) },
		"param":     func(p *Profile) { p.Params = map[string]string{" ": "1"} },
		"seed":      func(p *Profile) { p.Seeds = []string{"not-a-peer"} },
		"duplicate": func(p *Profile) { p.Seeds = append(p.Seeds, p.Seeds[0]) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := valid()
			mutate(&p)
			if err := p.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate() = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestLoadRejectsUnknownAndTrailing(t *testing.T) {
	for name, body := range map[string]string{
		"unknown":  `{"name":"devnet","network":"arne:devnet","class":"devnet","chain":"arne-devnet-1","release":"dev","seed_peers":[]}`,
		"trailing": `{"name":"devnet","network":"arne:devnet","class":"devnet","chain":"arne-devnet-1","release":"dev"} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, body)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load() = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	p := valid()
	if err := p.Check(goodHash, "arne:testnet", "arne-testnet-1"); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(goodHash, "arne:mainnet", "arne-mainnet-1"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("network mismatch = %v", err)
	}
	if err := p.Check(strings.Repeat("c", 64), "arne:testnet", "arne-testnet-1"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("genesis mismatch = %v", err)
	}
	unpinned := p
	unpinned.Genesis = ""
	if err := unpinned.Check("", "arne:testnet", "arne-testnet-1"); err != nil {
		t.Fatalf("unpinned profile = %v", err)
	}
}
