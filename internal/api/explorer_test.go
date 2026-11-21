package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
)

// TestExplorerServesReadOnlyPage checks the explorer is served as HTML and
// that it only calls endpoints this server actually registers, so the page
// cannot rot into a list of 404s.
func TestExplorerServesReadOnlyPage(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})

	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/explorer", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache control = %q", got)
	}
	body := w.Body.String()
	for _, want := range []string{
		"ARNE explorer", "/v1/blocks?limit=20", "/v1/transactions/", "/v1/accounts/",
		"/v1/validators", "/v1/shielded/reserves", "/v1/shielded/circuits", "/v1/shielded/policy",
		"/v1/governance/params", "/v1/governance/proposals?limit=100",
		"#/validators", "#/shielded", "#/governance",
		`<link rel="stylesheet" href="/explorer/theme.css">`,
		`<link rel="stylesheet" href="/explorer/app.css">`,
		`<script type="module" nonce="`, `from "/explorer/live.js"`, `/v1/events?stream=blocks`,
		`data-material="folio"`, `data-theme="dark"`, `data-density="comfortable"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("explorer is missing %q", want)
		}
	}

	referenced := map[string]bool{}
	for _, match := range regexp.MustCompile(`"/v1/[a-z/]+`).FindAllString(body, -1) {
		referenced[strings.TrimSuffix(strings.Trim(match, `"`), "/")] = true
	}
	registered := registeredPrefixes(e)
	var missing []string
	for path := range referenced {
		if !registered[path] {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("explorer calls unregistered endpoints: %v", missing)
	}
}

// registeredPrefixes maps each route to its literal prefix before the first
// parameter, which is the form the HTML pages reference.
func registeredPrefixes(e *echo.Echo) map[string]bool {
	out := map[string]bool{}
	for _, route := range e.Router().Routes() {
		path := route.Path
		if index := strings.Index(path, ":"); index >= 0 {
			path = path[:index]
		}
		out[strings.TrimSuffix(path, "/")] = true
	}
	return out
}

func TestExplorerThemeStylesheet(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/explorer/theme.css", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("content type = %q", ct)
	}
	// The vendored crystal-neuo sheet must carry the semantic tokens and the
	// material axis, or the page falls back to unstyled defaults.
	for _, want := range []string{"--surface-app:", "--content-primary:", `[data-material="signal"]`, `[data-theme="dark"]`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("theme.css is missing %q", want)
		}
	}
}

func TestExplorerAppStylesheet(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/explorer/app.css", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("content type = %q", ct)
	}
	// The app layer must stay token-driven: no hard-coded palette, and the
	// shared shell classes every page uses.
	body := w.Body.String()
	for _, want := range []string{".site-header", ".panel", "table.data", ".status-pill", "var(--accent-primary-base)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("app.css is missing %q", want)
		}
	}
	for _, avoid := range []string{"#000000", "#ffffff", "#FFFFFF"} {
		if strings.Contains(body, avoid) {
			t.Fatalf("app.css hard-codes %q; use a semantic token", avoid)
		}
	}
}

func TestExplorerLiveScript(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/explorer/live.js", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("content type = %q", ct)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("cache control = %q", got)
	}
	body := w.Body.String()
	for _, want := range []string{"export function follow", "EventSource", "reconnecting", "stale", "Last-Event-ID"} {
		if !strings.Contains(body, want) {
			t.Fatalf("live.js is missing %q", want)
		}
	}
	if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Fatal("live.js references an absolute URL")
	}
}

func TestRootRedirectsToExplorer(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/explorer" {
		t.Fatalf("status = %d location = %q", w.Code, w.Header().Get("Location"))
	}
}
