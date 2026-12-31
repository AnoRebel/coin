package hostcheck

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The same hosts are checked against the Python node in tests/test_api.py.
func TestAllowed(t *testing.T) {
	origins := []string{"https://node.example", "tcp://validator.example:26657", "https://arne.default.svc"}
	for want, hosts := range map[bool][]string{
		true: {"127.0.0.1:8080", "[::1]:8080", "[::1]", "localhost:8080", "localhost.", "app.localhost", "node.localhost:8080",
			"Node.Example", "node.example:8443", "validator.example:26657", "arne.default.svc:8080", ""},
		false: {"node:8080", "evil.local", "other.default.svc", "arne.default.svc.cluster.local.:8080", "host.docker.internal:8080",
			"evil.example:8080", "127.0.0.1.evil.example", "localhost.evil.example", "evil.example.",
			"evil.svc.example", "node.example.evil.test", "arne.default"},
	} {
		for _, host := range hosts {
			for _, ip := range []string{"127.0.0.1", "::1", "10.0.0.5"} {
				r := httptest.NewRequest(http.MethodGet, "/", nil)
				r.Host = host
				r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(ip)}))
				if got := Allowed(r, origins); got != want {
					t.Errorf("host %q on %s: allowed = %v, want %v", host, ip, got, want)
				}
			}
		}
	}
}

func TestHandlerChecksOrigin(t *testing.T) {
	handler := Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), []string{"https://app.example"})
	for origin, want := range map[string]int{
		"":                       http.StatusOK, // not a browser
		"http://127.0.0.1:26657": http.StatusOK,
		"https://app.example":    http.StatusOK,
		"https://evil.example":   http.StatusForbidden,
		"http://127.0.0.1:3000":  http.StatusForbidden,
		"null":                   http.StatusForbidden,
	} {
		r := httptest.NewRequest(http.MethodGet, "/websocket", nil)
		r.Host = "127.0.0.1:26657"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("origin %q: status = %d, want %d", origin, w.Code, want)
		}
	}
}
