package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"

	"github.com/anorebel/coin/internal/connector"
	"github.com/anorebel/coin/internal/connector/limits"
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
	report := func(_ string, _ settle.Result, _ time.Duration, err error) {
		if err != nil {
			failures++
		}
		if len(settled) == 2 {
			cancel()
		}
	}
	if err := watchInbox(ctx, dir, time.Millisecond, nil, settleFn, report); err != nil {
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

func TestConnectorReleaseFreesExposure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limits.json")
	book := limits.New()
	if _, err := book.Govern(limits.Policy{
		Asset: "arce:devnet", MaxExposure: 100, MaxCounterpartyExposure: 100,
		MaxTransfer: 100, RateCount: 10, RateWindow: 60,
	}, "ops", "test", 0); err != nil {
		t.Fatal(err)
	}
	r, err := book.Submit("arce:devnet", "peer", 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLimits(book, path); err != nil {
		t.Fatal(err)
	}

	cmd := releaseCmd()
	cmd.SetArgs([]string{"--state", path, "--id", r.ID})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	restored := limits.New()
	if err := loadLimits(restored, path); err != nil {
		t.Fatal(err)
	}
	if got := restored.Exposure("arce:devnet"); got != 0 {
		t.Fatalf("exposure after release = %d", got)
	}

	// While a connector holds the lock, release queues the ID instead, and the
	// connector applies it on its next pass.
	if _, err := restored.Govern(limits.Policy{
		Asset: "arce:devnet", MaxExposure: 100, MaxCounterpartyExposure: 100,
		MaxTransfer: 100, RateCount: 10, RateWindow: 60,
	}, "ops", "test", 0); err != nil {
		t.Fatal(err)
	}
	second, err := restored.Submit("arce:devnet", "peer", 30, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLimits(restored, path); err != nil {
		t.Fatal(err)
	}
	lock, err := vfs.Default.Lock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	queued := releaseCmd()
	queued.SetArgs([]string{"--state", path, "--id", second.ID})
	if err := queued.Execute(); err != nil {
		t.Fatal(err)
	}
	running := limits.New()
	if err := loadLimits(running, path); err != nil {
		t.Fatal(err)
	}
	if !applyReleases(running, path) || running.Exposure("arce:devnet") != 0 {
		t.Fatalf("queued release not applied: exposure %d", running.Exposure("arce:devnet"))
	}
	if entries, _ := os.ReadDir(path + ".release"); len(entries) != 0 {
		t.Fatalf("%d release requests left behind", len(entries))
	}
	saved := limits.New()
	if err := loadLimits(saved, path); err != nil || saved.Exposure("arce:devnet") != 0 {
		t.Fatalf("applied release was not saved: %v", err)
	}

	bad := releaseCmd()
	bad.SetArgs([]string{"--state", path, "--id", "../etc"})
	bad.SilenceUsage, bad.SilenceErrors = true, true
	if err := bad.Execute(); err == nil {
		t.Fatal("accepted a path as a reservation ID")
	}
}

func TestConnectorEnqueue(t *testing.T) {
	inbox := t.TempDir()
	raw, err := os.ReadFile("../../spec/vectors/iso20022/pacs008.xml")
	if err != nil {
		t.Fatal(err)
	}
	run := func(stdin []byte) error {
		cmd := enqueueCmd()
		cmd.SetArgs([]string{"--inbox", inbox})
		cmd.SetIn(bytes.NewReader(stdin))
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		return cmd.Execute()
	}
	if err := run(raw); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(inbox)
	if len(entries) != 1 || filepath.Ext(entries[0].Name()) != ".xml" {
		t.Fatalf("inbox = %v", entries)
	}
	name := entries[0].Name()
	if err := run(raw); err == nil || !strings.Contains(err.Error(), "already queued") {
		t.Fatalf("second enqueue: %v", err)
	}
	// Once settled, the same message is still recognised.
	if err := os.MkdirAll(filepath.Join(inbox, "done"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(inbox, name), filepath.Join(inbox, "done", name)); err != nil {
		t.Fatal(err)
	}
	if err := run(raw); err == nil || !strings.Contains(err.Error(), "in done/") {
		t.Fatalf("after settlement: %v", err)
	}
	if err := run([]byte("<not-a-payment/>")); err == nil || !strings.Contains(err.Error(), "not a valid pacs.008") {
		t.Fatalf("garbage: %v", err)
	}
	entries, _ = os.ReadDir(inbox)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// Both connector commands use one journal by default, except where an earlier
// version already keeps payments next to the state file.
func TestRunJournal(t *testing.T) {
	dir := t.TempDir()
	config, state := filepath.Join(dir, "config.json"), filepath.Join(dir, "limits.json")
	if got, err := runJournal(config, state); err != nil || got != settle.JournalDir(config) {
		t.Fatalf("new connector: %s %v", got, err)
	}
	journal, err := settle.OpenJournal(settle.JournalDir(state))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := runJournal(config, state); err != nil || got != settle.JournalDir(state) {
		t.Fatalf("existing connector: %s %v", got, err)
	}
	if _, err := settle.OpenJournal(settle.JournalDir(config)); err != nil {
		t.Fatal(err)
	}
	if got, err := runJournal(config, state); err == nil {
		t.Fatalf("two journals: chose %s", got)
	}
	owner, err := journal.Own()
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if second, err := journal.Own(); err == nil {
		second.Close()
		t.Fatal("two connectors own one journal")
	}
}
