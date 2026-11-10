package main

import (
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
)

func TestVersionJSONReportsCompatibilityIdentifiers(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = write
	defer func() { os.Stdout = original }()

	cmd := versionCmd()
	if err := cmd.Flags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	write.Close()
	os.Stdout = original

	raw, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	if got["protocol"] != protocol.ProtocolVersion {
		t.Fatalf("protocol = %v", got["protocol"])
	}
	if got["tx_version"] != float64(protocol.CurrentTxVersion) {
		t.Fatalf("tx_version = %v", got["tx_version"])
	}
	if got["schema_version"] != float64(storage.SchemaVersion) {
		t.Fatalf("schema_version = %v", got["schema_version"])
	}
	if got["version"] == "" || got["commit"] == "" {
		t.Fatalf("version/commit missing: %v", got)
	}
}
