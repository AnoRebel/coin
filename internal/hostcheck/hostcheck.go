// Package hostcheck stops a website from pointing its own name at a listener it
// could not otherwise reach, such as one on the visitor's computer. The browser
// would treat the listener as part of that site, so no origin rule would apply.
// The name stays in the Host header, which is what this package checks.
package hostcheck

import (
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Allowed reports whether the request's Host is an IP address, localhost, or the
// host of one of the origins. Away from loopback it also accepts names that no
// website on the internet can own, because containers and clusters use them: a
// name without dots, or one with a suffix that is not public.
func Allowed(r *http.Request, origins []string) bool {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		return true // a unix socket, or a call from inside this process
	}
	name := strings.TrimSuffix(strings.ToLower((&url.URL{Host: r.Host}).Hostname()), ".")
	if name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost") || net.ParseIP(name) != nil {
		return true
	}
	if !addr.IP.IsLoopback() {
		if !strings.Contains(name, ".") {
			return true
		}
		for _, suffix := range []string{".local", ".internal", ".svc"} {
			if strings.HasSuffix(name, suffix) {
				return true
			}
		}
	}
	for _, allowed := range origins {
		if origin, err := url.Parse(allowed); err == nil && strings.EqualFold(origin.Hostname(), name) {
			return true
		}
	}
	return false
}

// Handler refuses requests that Allowed does not accept, and requests that a
// browser sends for a website that is neither this address nor one of the
// origins. Browsers do not apply CORS to WebSockets, so the server has to.
func Handler(next http.Handler, origins []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Allowed(r, origins) {
			http.Error(w, "HOST_REJECTED: this address does not answer to that host name; use its IP address or localhost", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !slices.Contains(origins, origin) {
			if site, err := url.Parse(origin); err != nil || !strings.EqualFold(site.Host, r.Host) {
				http.Error(w, "ORIGIN_REJECTED: this address does not accept requests from that website", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
