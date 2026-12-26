package api

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/logging"
	"github.com/anorebel/coin/internal/workspace"
)

func TestRateLimitFullCredentialIdentity(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{
		RateLimit: 1,
		APIKeys: map[string][]string{
			"abcdef-key-one": {"read"}, "abcdef-key-two": {"read"},
		},
	})
	for i := 0; i < 2; i++ {
		if w := authRequest(t, e, http.MethodGet, "/v1/health", "Bearer abcdef-key-one"); w.Code != http.StatusOK {
			t.Fatalf("key one request %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := authRequest(t, e, http.MethodGet, "/v1/health", "Bearer abcdef-key-one"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("key one over budget: %d %s", w.Code, w.Body)
	}
	if w := authRequest(t, e, http.MethodGet, "/v1/health", "Bearer abcdef-key-two"); w.Code != http.StatusOK {
		t.Fatalf("key two shares key one's budget: %d %s", w.Code, w.Body)
	}
}

func TestIdempotencyScopeFullCredentialIdentity(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{
		Devnet: true,
		APIKeys: map[string][]string{
			"abcdef-key-one": {"admin"}, "abcdef-key-two": {"admin"},
		},
	})
	first := writeRequest(t, e, http.MethodPost, "/v1/blocks/produce", "abcdef-key-one", "shared-key", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body)
	}
	second := writeRequest(t, e, http.MethodPost, "/v1/blocks/produce", "abcdef-key-two", "shared-key", nil)
	if second.Code != http.StatusOK {
		t.Fatalf("second: %d %s", second.Code, second.Body)
	}
	if second.Header().Get("Idempotent-Replay") != "" {
		t.Fatal("second key replayed the first key's request")
	}
	if got := n.Status().Height; got != 2 {
		t.Fatalf("height = %d, want both requests to run", got)
	}
}

func TestRateKeySeparatesCredentialKinds(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwtToken := signJWT(t, key, "k1", claims(map[string]any{"sub": "alice", "scope": "write"}))
	jwtAuth := &authenticator{keys: map[string][]string{}, oidc: oidcFor(t, key)}
	jwtRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	jwtRequest.Header.Set("Authorization", "Bearer "+jwtToken)
	jwtCred, err := jwtAuth.Authenticate(jwtRequest)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(
		map[string]workspace.Role{"alice": workspace.RoleOwner},
		map[string]string{"principal-key": "alice"}, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	wsAuth := &authenticator{keys: map[string][]string{}, workspace: ws}
	wsRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	wsRequest.Header.Set("Authorization", "Bearer principal-key")
	wsCred, err := wsAuth.Authenticate(wsRequest)
	if err != nil {
		t.Fatal(err)
	}
	ctxFor := func(cred *credential) *echo.Context {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set("credential", cred)
		return c
	}
	if jwtKey, wsKey := rateKey(ctxFor(jwtCred)), rateKey(ctxFor(wsCred)); jwtKey == wsKey {
		t.Fatalf("JWT and workspace credentials share rate key %q", jwtKey)
	}
}

func TestFullKeyNeverLogged(t *testing.T) {
	n, _ := newTestNode(t, 0)
	var buf bytes.Buffer
	log, err := logging.New(&buf, "info")
	if err != nil {
		t.Fatal(err)
	}
	const key = "abcdef-key-one"
	e := New(n, Config{Log: log, APIKeys: map[string][]string{key: {"read"}}})
	if w := authRequest(t, e, http.MethodGet, "/v1/health", "Bearer "+key); w.Code != http.StatusOK {
		t.Fatalf("request: %d %s", w.Code, w.Body)
	}
	if strings.Contains(buf.String(), key) {
		t.Fatalf("log leaked the full API key: %s", buf.String())
	}
}

func TestLimiterEvictsIdle(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(10, 10)
	l.now = func() time.Time { return now }
	for i := 0; i < 1000; i++ {
		if !l.allow(fmt.Sprintf("ip-%d", i)) {
			t.Fatalf("initial client %d refused", i)
		}
	}
	now = now.Add(2 * time.Second)
	if !l.allow("ip-500") {
		t.Fatal("known client refused")
	}
	if len(l.buckets) != 1 {
		t.Fatalf("buckets = %d, want 1", len(l.buckets))
	}
}

func TestLimiterCap(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(1, 2)
	l.now = func() time.Time { return now }
	for i := 0; i < 70000; i++ {
		if !l.allow(fmt.Sprintf("ip-%d", i)) {
			t.Fatalf("client %d refused", i)
		}
	}
	if len(l.buckets) > maxLimiterEntries || l.order.Len() > maxLimiterEntries {
		t.Fatalf("limiter holds %d/%d entries", len(l.buckets), l.order.Len())
	}
	if !l.allow("late") {
		t.Fatal("limiter stopped serving")
	}
}

func TestLimiterKeepsActiveClientLimited(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(1, 2)
	l.now = func() time.Time { return now }
	if !l.allow("attacker") || !l.allow("attacker") {
		t.Fatal("initial attacker burst refused")
	}
	if l.allow("attacker") {
		t.Fatal("attacker was not limited")
	}
	for i := 0; i < 100; i++ {
		if !l.allow(fmt.Sprintf("client-%d", i)) {
			t.Fatalf("client %d refused", i)
		}
	}
	if l.allow("attacker") {
		t.Fatal("active attacker escaped the limit")
	}
}

func TestForwardedForDoesNotCreateSeparateBuckets(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{RateLimit: 1})
	send := func(forwarded string) int {
		req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
		req.Header.Set("X-Forwarded-For", forwarded)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, req)
		return w.Code
	}
	if code := send("203.0.113.1"); code != http.StatusOK {
		t.Fatalf("first: %d", code)
	}
	if code := send("203.0.113.2"); code != http.StatusOK {
		t.Fatalf("second: %d", code)
	}
	if code := send("203.0.113.3"); code != http.StatusTooManyRequests {
		t.Fatalf("third: %d, want shared bucket", code)
	}
}
