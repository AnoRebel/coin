package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/connector"
	"github.com/anorebel/coin/internal/connector/settle"
)

func handshakeFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "handshake.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNegotiateConnector(t *testing.T) {
	session, err := negotiateConnector(handshakeFile(t, `{
		"adapter": {"name": "evm", "versions": [1, 2], "assets": ["arce:devnet", "usd:devnet"], "health": "degraded"},
		"request": {"versions": [1, 2], "assets": ["usd:devnet"], "network": "arne:devnet"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if session.Connector != "evm" || session.Version != 2 || len(session.Assets) != 1 ||
		session.Assets[0] != "usd:devnet" || session.Network != "arne:devnet" {
		t.Fatalf("session: %+v", session)
	}
}

func TestNegotiateConnectorRejects(t *testing.T) {
	cases := map[string]struct {
		body string
		want error
	}{
		"unhealthy": {`{"adapter":{"name":"evm","versions":[1],"assets":["arce:devnet"],"health":"unhealthy"},"request":{"versions":[1],"assets":["arce:devnet"]}}`, connector.ErrUnhealthy},
		"version":   {`{"adapter":{"name":"evm","versions":[1],"assets":["arce:devnet"]},"request":{"versions":[2],"assets":["arce:devnet"]}}`, connector.ErrVersion},
		"asset":     {`{"adapter":{"name":"evm","versions":[1],"assets":["arce:devnet"]},"request":{"versions":[1],"assets":["usd:devnet"]}}`, connector.ErrAsset},
		"duplicate": {`{"adapter":{"name":"evm","versions":[1,1],"assets":["arce:devnet"]},"request":{"versions":[1],"assets":["arce:devnet"]}}`, connector.ErrDuplicate},
	}
	for name, test := range cases {
		if _, err := negotiateConnector(handshakeFile(t, test.body)); !errors.Is(err, test.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestWatchInboxSettlesOnceAndFilesByOutcome(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"a.xml": "<ok/>", "b.xml": "<bad/>"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var settled []string
	failures := 0
	settleFn := func(_ context.Context, raw []byte) (settle.Result, error) {
		settled = append(settled, string(raw))
		if string(raw) == "<bad/>" {
			return settle.Result{}, errors.New("rejected")
		}
		return settle.Result{Hash: "ab"}, nil
	}
	report := func(_ string, _ time.Duration, err error) {
		if err != nil {
			failures++
		}
		if len(settled) == 2 {
			cancel()
		}
	}
	if err := watchInbox(ctx, dir, time.Millisecond, settleFn, report); err != nil {
		t.Fatal(err)
	}
	if len(settled) != 2 || failures != 1 {
		t.Fatalf("settled %v, failures %d", settled, failures)
	}
	for _, want := range [][2]string{{"done", "a.xml"}, {"failed", "b.xml"}} {
		if _, err := os.Stat(filepath.Join(dir, want[0], want[1])); err != nil {
			t.Fatalf("%s/%s: %v", want[0], want[1], err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("inbox still holds %d entries", len(entries))
	}
}

func TestConnectorMnemonic(t *testing.T) {
	t.Setenv("ARNE_MNEMONIC", "")
	if _, err := connectorMnemonic(""); err == nil {
		t.Fatal("missing mnemonic accepted")
	}
	t.Setenv("ARNE_MNEMONIC", "from-env")
	if got, err := connectorMnemonic(""); err != nil || got != "from-env" {
		t.Fatalf("env = %q err=%v", got, err)
	}
	if got, err := connectorMnemonic("from-flag"); err != nil || got != "from-flag" {
		t.Fatalf("flag = %q err=%v", got, err)
	}
}
