package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStory plays the whole month against a node built from this checkout.
func TestStory(t *testing.T) {
	arned := filepath.Join(t.TempDir(), "arned")
	if out, err := exec.Command("go", "build", "-o", arned, "../../cmd/arned").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := run(ctx, "127.0.0.1:0", arned, true); err != nil {
		t.Fatal(err)
	}
}

func TestUnsignedWebhookIsRefused(t *testing.T) {
	a := newApp(nil, nil, make([]byte, 32))
	body := strings.NewReader(`{"type":"transaction","data":{"receipt":{"hash":"forged","success":true}}}`)
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://evil.example/", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign host: status %d", w.Code)
	}
	w = httptest.NewRecorder()
	a.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/hooks/arne", body))
	if w.Code != http.StatusUnauthorized || len(a.seen) != 0 {
		t.Fatalf("status %d, %d booked", w.Code, len(a.seen))
	}
}

func TestParseCents(t *testing.T) {
	for text, want := range map[string]uint64{"12": 1200, "1,250.5": 125050, "0.01": 1} {
		if got, err := parseCents(text); err != nil || got != want {
			t.Errorf("%q: %d %v", text, got, err)
		}
	}
	for _, text := range []string{"", "0", "-1", "1.234", "1e3", ".5", "1.2.3", "99999999999999999999"} {
		if got, err := parseCents(text); err == nil {
			t.Errorf("%q gave %d", text, got)
		}
	}
}
