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
	origins := []string{"https://node.example"}
	for _, c := range []struct {
		loopback, network bool // expected over loopback, and over any other address
		hosts             []string
	}{
		{true, true, []string{"127.0.0.1:8080", "[::1]:8080", "[::1]", "localhost:8080", "localhost.", "app.localhost",
			"Node.Example", "node.example:8443", ""}},
		{false, true, []string{"node:8080", "evil.local", "arne.default.svc", "arne.default.svc.cluster.local.:8080", "host.docker.internal:8080"}},
		{false, false, []string{"evil.example:8080", "127.0.0.1.evil.example", "localhost.evil.example", "evil.example.",
			"evil.svc.example", "node.example.evil.test", "arne.default"}},
	} {
		for _, host := range c.hosts {
			for ip, want := range map[string]bool{"127.0.0.1": c.loopback, "::1": c.loopback, "10.0.0.5": c.network} {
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
