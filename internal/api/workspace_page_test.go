package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// TestWorkspacePageServesShell checks the team workspace page loads, uses only
// same-origin modules, and calls endpoints this server registers, so the page
// cannot rot into a list of 404s.
func TestWorkspacePageServesShell(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	code, body := get(t, e, "/workspace")
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	page := string(body)
	for _, want := range []string{
		`<script type="module" nonce="`, `from "/wallet/wallet.js"`, `from "/workspace/channel.js"`,
		`id="session-panel"`, `id="composer"`, `id="invoice-form"`, `id="payroll-form"`,
		`id="members"`, `id="audit"`, `id="channel-pass"`,
		`<link rel="stylesheet" href="/explorer/app.css">`,
		`data-material="folio"`, `data-theme="dark"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// The page must not reach another origin or post a form.
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Error("workspace page references an absolute URL")
	}
	if regexp.MustCompile(`<form[^>]*action=`).MatchString(page) {
		t.Error("workspace page posts a form")
	}

	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/workspace/channel.js", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("channel.js status = %d", recorder.Code)
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("channel.js content type = %q", ct)
	}
	script := recorder.Body.String()
	for _, want := range []string{"export async function channelKey", "export async function sealMessage", "export async function openMessage", "AES-GCM", "PBKDF2"} {
		if !strings.Contains(script, want) {
			t.Errorf("channel.js is missing %q", want)
		}
	}
	if strings.Contains(script, "http://") || strings.Contains(script, "https://") {
		t.Error("channel.js references an absolute URL")
	}

	registered := registeredPrefixes(e)
	for _, match := range regexp.MustCompile(`"/v1/[a-z/]+`).FindAllString(page+script, -1) {
		path := strings.TrimSuffix(strings.Trim(match, `"`), "/")
		if !registered[path] {
			t.Errorf("workspace calls %s, which is not a registered route", path)
		}
	}
}
