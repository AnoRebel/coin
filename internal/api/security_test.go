package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPagesCarryNonceCSP checks that every served page gets its own nonce, that
// the policy allows exactly that script, and that the placeholder is gone.
func TestPagesCarryNonceCSP(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	nonces := map[string]string{}
	for _, path := range []string{"/explorer", "/wallet", "/workspace"} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, w.Code)
		}
		csp := w.Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'self'"} {
			if !strings.Contains(csp, want) {
				t.Fatalf("%s policy is missing %q: %q", path, want, csp)
			}
		}
		body := w.Body.String()
		if strings.Contains(body, "{{nonce}}") {
			t.Fatalf("%s still has the nonce placeholder", path)
		}
		start := strings.Index(body, `<script type="module" nonce="`)
		if start < 0 {
			t.Fatalf("%s has no nonce on its inline module", path)
		}
		rest := body[start+len(`<script type="module" nonce="`):]
		nonce := rest[:strings.Index(rest, `"`)]
		if nonce == "" {
			t.Fatalf("%s got an empty nonce", path)
		}
		if !strings.Contains(csp, "'nonce-"+nonce+"'") {
			t.Fatalf("%s policy does not allow the nonce it sent: %q", path, csp)
		}
		if other, ok := nonces[nonce]; ok {
			t.Fatalf("%s reused the nonce of %s", path, other)
		}
		nonces[nonce] = path
	}
}

// TestOriginCheckRejectsForeignWrites checks that a browser on another origin
// cannot make the node act, while a same-origin page, an allowed origin, and a
// client with no Origin header still reach the handler.
func TestOriginCheckRejectsForeignWrites(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{AllowedOrigins: []string{"https://app.example"}})

	post := func(origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/transactions", strings.NewReader("{}"))
		request.Header.Set("Content-Type", "application/json")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, request)
		return w
	}

	if w := post("https://evil.example"); w.Code != http.StatusForbidden || errorCode(w.Body.Bytes()) != "ORIGIN_REJECTED" {
		t.Fatalf("foreign origin: status = %d body = %s", w.Code, w.Body.String())
	}
	for _, origin := range []string{"", "https://app.example", "http://example.com"} {
		w := post(origin)
		if w.Code == http.StatusForbidden && errorCode(w.Body.Bytes()) == "ORIGIN_REJECTED" {
			t.Fatalf("origin %q was rejected", origin)
		}
	}

	// A read from another origin is not a write; CORS decides what it may see.
	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, request)
	if w.Code != http.StatusOK {
		t.Fatalf("foreign read: status = %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("foreign read got an allow-origin header %q", got)
	}
}

// TestHostCheck checks when a node applies hostcheck, whose own test covers the
// names.
func TestHostCheck(t *testing.T) {
	n, _ := newTestNode(t, 0)
	for _, c := range []struct {
		name string
		cfg  Config
		want bool
	}{
		{"devnet", Config{Devnet: true}, true},
		{"open node", Config{}, true},
		{"open node with this public name", Config{AllowedOrigins: []string{"https://evil.example"}}, false},
		{"node with a key", Config{Devnet: true, APIKeys: map[string][]string{"operator-key": {"admin"}}}, false},
	} {
		request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		request.Host = "evil.example"
		request = request.WithContext(context.WithValue(request.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(10, 0, 0, 5)}))
		w := httptest.NewRecorder()
		New(n, c.cfg).ServeHTTP(w, request)
		if got := errorCode(w.Body.Bytes()) == "HOST_REJECTED"; got != c.want {
			t.Errorf("%s: refused = %v, want %v", c.name, got, c.want)
		}
	}
}

func errorCode(body []byte) string {
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return ""
	}
	return envelope.Error.Code
}
