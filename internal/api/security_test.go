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

// testDevnet is an open devnet that accepts example.com, the host that httptest
// puts on every request.
var testDevnet = Config{Devnet: true, AllowedOrigins: []string{"https://example.com"}}

// TestHostCheck checks that a website cannot reach a node on this computer by
// pointing its own name at it, and that ordinary addresses keep working.
func TestHostCheck(t *testing.T) {
	n, _ := newTestNode(t, 0)
	refused := func(cfg Config, loopback bool, host string) bool {
		request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		request.Host = host
		ip := net.IPv4(10, 0, 0, 5)
		if loopback {
			ip = net.IPv4(127, 0, 0, 1)
		}
		request = request.WithContext(context.WithValue(request.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: ip, Port: 8080}))
		w := httptest.NewRecorder()
		New(n, cfg).ServeHTTP(w, request)
		return errorCode(w.Body.Bytes()) == "HOST_REJECTED"
	}
	allowed := Config{Devnet: true, AllowedOrigins: []string{"https://node.example"}}
	for _, host := range []string{"127.0.0.1:8080", "[::1]:8080", "[::1]", "localhost:8080", "node:8080",
		"arne.default.svc.cluster.local:8080", "arne.default.svc", "arne.default.svc.cluster.local.", "host.docker.internal:8080", "Node.Example", "node.example:8443", ""} {
		if refused(allowed, true, host) {
			t.Errorf("host %q was refused", host)
		}
	}
	for _, host := range []string{"evil.example:8080", "127.0.0.1.evil.example", "localhost.evil.example", "evil.example.", "node.example.evil.test"} {
		if !refused(allowed, true, host) {
			t.Errorf("host %q was accepted", host)
		}
	}
	keys := map[string][]string{"operator-key": {"admin"}}
	for _, c := range []struct {
		name     string
		cfg      Config
		loopback bool
		want     bool
	}{
		{"devnet in a container", Config{Devnet: true}, false, true},
		{"open node on loopback", Config{}, true, true},
		{"open public node", Config{}, false, false},
		{"node with a key", Config{Devnet: true, APIKeys: keys}, true, false},
	} {
		if got := refused(c.cfg, c.loopback, "evil.example"); got != c.want {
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
