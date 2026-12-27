package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/connector/settle"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

func TestInboxStopsWhenAFileCannotBeMoved(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.xml"), []byte("<ok/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory in the way makes the rename fail.
	if err := os.MkdirAll(filepath.Join(dir, "done", "a.xml", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err := watchInbox(context.Background(), dir, time.Millisecond, nil,
		func(context.Context, []byte) (settle.Result, error) { calls++; return settle.Result{}, nil },
		func(string, settle.Result, time.Duration, error) {})
	if err == nil || calls != 1 {
		t.Fatalf("err = %v after %d payments", err, calls)
	}
}

func TestInboxKeepsAnOpenPayment(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.xml", "b.xml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("<ok/>"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := watchInbox(ctx, dir, time.Millisecond, nil,
		func(context.Context, []byte) (settle.Result, error) {
			calls++
			cancel()
			return settle.Result{}, settle.ErrPending
		},
		func(string, settle.Result, time.Duration, error) {})
	if err != nil || calls != 1 {
		t.Fatalf("err = %v after %d payments", err, calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.xml")); err != nil {
		t.Fatal("the open payment left the inbox")
	}
}

func TestSignerRefusesArbitraryBytes(t *testing.T) {
	if sig, err := (&rotatingPV{}).SignBytes([]byte("arne-consensus-rotation")); err == nil || sig != nil {
		t.Fatalf("signed: %x", sig)
	}
}

func TestExternalAppRefusesFlagsItWouldIgnore(t *testing.T) {
	cmd := startCmd()
	for _, set := range [][2]string{{"api-key", "a-long-key=read"}, {"home", t.TempDir()}, {"tls-cert", "x.pem"}, {"rate-limit", "5"}} {
		if err := cmd.Flags().Set(set[0], set[1]); err != nil {
			t.Fatal(err)
		}
	}
	err := refuseAppFlags(cmd)
	if err == nil || !strings.Contains(err.Error(), "--rate-limit, --tls-cert:") {
		t.Fatalf("err = %v", err)
	}
	for _, name := range []string{"app-cmd", "p2p-allowlist"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Fatalf("appFlags names an unknown flag %s", name)
		}
	}
	for name := range appFlags {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("appFlags names an unknown flag %s", name)
		}
	}
}

func TestGenesisFieldsAreExact(t *testing.T) {
	kp, _, err := protocol.NewKeyPair("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(node.DevnetGenesis("arne:devnet", 1, kp, kp))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkGenesisKeys(state); err != nil {
		t.Fatalf("a generated genesis was refused: %v", err)
	}
	for _, change := range [][2]string{
		{`"min_fee"`, `"Min_Fee"`}, {`"min_fee":1000,`, ``}, {`"params"`, `"Signature_Suites":[],"params"`},
		{`"amount"`, `"Amount"`},
		{`"max_priority_fee":`, `"max_priority_fee":null,"x":`},
		{`"min_fee":1000`, `"min_fee":null`},
		{`"min_fee":1000`, `"min_fee":1000,"min_fee":1000`},
		{`"time":1,`, ``},
		{`"max_memo_bytes":256`, `"max_memo_bytes":-1`},
	} {
		bad := strings.Replace(string(state), change[0], change[1], 1)
		if bad == string(state) {
			t.Fatalf("%s is not in the genesis: %s", change[0], state)
		}
		if err := checkGenesisKeys([]byte(bad)); err == nil {
			t.Errorf("accepted %s for %s", change[1], change[0])
		}
	}
}
