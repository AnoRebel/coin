package main

import (
	"strings"
	"testing"
)

func TestDescribeEntry(t *testing.T) {
	failed := historyEntry{Success: false, Error: "insufficient funds"}
	if got := describeEntry(failed, "me"); got != "failed: insufficient funds (fee charged)" {
		t.Fatalf("failed = %q", got)
	}
	private := historyEntry{Success: true}
	private.Events = append(private.Events, struct {
		Type  string            `json:"type"`
		Attrs map[string]string `json:"attrs"`
	}{Type: "shielded_transfer", Attrs: map[string]string{"asset": "arce:devnet"}})
	if got := describeEntry(private, "me"); got != "sent a private payment" {
		t.Fatalf("private = %q", got)
	}
	private.Events[0].Type = "proposal_vote"
	if got := describeEntry(private, "me"); !strings.HasPrefix(got, "proposal vote") {
		t.Fatalf("fallback = %q", got)
	}
}
