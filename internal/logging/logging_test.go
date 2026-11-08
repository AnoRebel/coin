package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestRecordsAreRedactedAndLevelsChange(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "info")
	if err != nil {
		t.Fatal(err)
	}
	log.Debug("hidden")
	log.Info("request",
		"api_key", "supersecret",
		"authorization", "Bearer abc",
		"route", "/v1/status",
		"group", slog.GroupValue(slog.String("secret", "nested-secret")),
	)
	out := buf.String()
	if strings.Contains(out, "hidden") {
		t.Fatal("info level emitted a debug record")
	}
	for _, leaked := range []string{"supersecret", "Bearer abc", "nested-secret"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("log leaked %q: %s", leaked, out)
		}
	}
	for _, want := range []string{`"api_key":"[REDACTED]"`, `"route":"/v1/status"`, `"secret":"[REDACTED]"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q: %s", want, out)
		}
	}

	if err := log.SetLevel("debug"); err != nil {
		t.Fatal(err)
	}
	if log.Level() != "debug" {
		t.Fatalf("level = %q", log.Level())
	}
	log.Debug("visible")
	if !strings.Contains(buf.String(), "visible") {
		t.Fatal("debug record missing after level change")
	}
}

func TestLevelParsing(t *testing.T) {
	for name, want := range map[string]slog.Level{
		"debug": slog.LevelDebug, "INFO": slog.LevelInfo,
		" warn ": slog.LevelWarn, "warning": slog.LevelWarn, "error": slog.LevelError,
	} {
		got, err := ParseLevel(name)
		if err != nil || got != want {
			t.Fatalf("%q = %v, %v", name, got, err)
		}
	}
	if _, err := New(&bytes.Buffer{}, "verbose"); err == nil {
		t.Fatal("unknown level accepted")
	}
}
