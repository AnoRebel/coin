package idem

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"
)

func TestParseURL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		address string
		user    string
		pass    string
		db      int
		tls     bool
		wantErr bool
	}{
		{name: "bare", raw: "127.0.0.1:6379", address: "127.0.0.1:6379"},
		{name: "valkey", raw: "valkey://cache:6379", address: "cache:6379"},
		{name: "auth and database", raw: "redis://arne:secret@cache:6379/2", address: "cache:6379", user: "arne", pass: "secret", db: 2},
		{name: "tls", raw: "rediss://cache.example:6380", address: "cache.example:6380", tls: true},
		{name: "empty", raw: " ", wantErr: true},
		{name: "scheme", raw: "http://cache:6379", wantErr: true},
		{name: "missing host", raw: "valkey://", wantErr: true},
		{name: "bad database", raw: "valkey://cache:6379/x", wantErr: true},
		{name: "negative database", raw: "valkey://cache:6379/-1", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opt, err := parseURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseURL(%q) = %+v, want error", tc.raw, opt)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(opt.InitAddress) != 1 || opt.InitAddress[0] != tc.address {
				t.Fatalf("address = %v", opt.InitAddress)
			}
			if opt.Username != tc.user || opt.Password != tc.pass || opt.SelectDB != tc.db {
				t.Fatalf("auth/db = %q %q %d", opt.Username, opt.Password, opt.SelectDB)
			}
			if (opt.TLSConfig != nil) != tc.tls {
				t.Fatalf("tls = %v", opt.TLSConfig)
			}
		})
	}
}

// openTest skips unless ARNE_VALKEY_URL points at a disposable instance.
func openTest(t *testing.T) *Shared {
	t.Helper()
	url := os.Getenv("ARNE_VALKEY_URL")
	if url == "" {
		t.Skip("ARNE_VALKEY_URL not set")
	}
	shared, err := Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(shared.Close)
	return shared
}

func testScope(t *testing.T) [32]byte {
	t.Helper()
	var scope [32]byte
	if _, err := rand.Read(scope[:]); err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestSharedClaimCommitDrop(t *testing.T) {
	shared := openTest(t)
	ctx := context.Background()
	scope := testScope(t)
	fingerprint := [32]byte{7}

	if _, seen, err := shared.Claim(ctx, scope, fingerprint, time.Minute); err != nil || seen {
		t.Fatalf("first claim = seen %v, %v", seen, err)
	}
	previous, seen, err := shared.Claim(ctx, scope, [32]byte{9}, time.Minute)
	if err != nil || !seen || previous.Fingerprint != fingerprint {
		t.Fatalf("pending claim = %+v, seen %v, %v", previous, seen, err)
	}
	if err := shared.Commit(ctx, scope, Record{Fingerprint: fingerprint, Hash: "abc"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	previous, seen, err = shared.Claim(ctx, scope, fingerprint, time.Minute)
	if err != nil || !seen || previous.Hash != "abc" {
		t.Fatalf("committed claim = %+v, seen %v, %v", previous, seen, err)
	}
	if err := shared.Drop(ctx, scope); err != nil {
		t.Fatal(err)
	}
	if _, seen, err := shared.Claim(ctx, scope, fingerprint, time.Minute); err != nil || seen {
		t.Fatalf("dropped claim = seen %v, %v", seen, err)
	}
}

func TestSharedClaimExpires(t *testing.T) {
	shared := openTest(t)
	ctx := context.Background()
	scope := testScope(t)

	if _, seen, err := shared.Claim(ctx, scope, [32]byte{1}, 50*time.Millisecond); err != nil || seen {
		t.Fatalf("first claim = seen %v, %v", seen, err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, seen, err := shared.Claim(ctx, scope, [32]byte{2}, time.Minute); err != nil || seen {
		t.Fatalf("expired claim = seen %v, %v", seen, err)
	}
}
