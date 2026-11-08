package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anorebel/anorebelcoin/internal/workspace"
)

func TestValidateAcceptsSecureConfig(t *testing.T) {
	ws, err := workspace.New(
		map[string]workspace.Role{"alice": workspace.RoleOwner},
		map[string]string{"operator-key": "alice"},
		filepath.Join(t.TempDir(), "audit.jsonl"),
	)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{
		AllowedOrigins: []string{"https://coin.anorebel.net", "http://localhost:3000"},
		APIKeys:        map[string][]string{"operator-key": {"read", "write", "admin"}},
		Workspace:      ws,
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsWildcardAndInsecureOrigins(t *testing.T) {
	for _, origin := range []string{
		"*",
		"https://*.coin.anorebel.net",
		"https://coin.anorebel.net/app",
		"https://user:pass@coin.anorebel.net",
		"null",
		"ftp://coin.anorebel.net",
		"http://coin.anorebel.net",
		"https://",
	} {
		config := Config{
			AllowedOrigins: []string{origin},
			APIKeys:        map[string][]string{"operator-key": {"read"}},
		}
		if err := config.Validate(); err == nil {
			t.Fatalf("%q accepted", origin)
		}
	}
}

func TestValidateRejectsWeakCredentials(t *testing.T) {
	for _, key := range []string{
		"", "short", "admin", "Admin", " password ", "changeme", "secret",
		"default", "devnet", "test1234", "letmein1", "with space",
	} {
		config := Config{APIKeys: map[string][]string{key: {"read"}}}
		err := config.Validate()
		if err == nil {
			t.Fatalf("%q accepted", key)
		}
		if strings.Contains(err.Error(), key) && key != "" {
			t.Fatalf("error leaks the credential: %v", err)
		}
	}
}

func TestValidateRejectsBadScopes(t *testing.T) {
	for _, scopes := range [][]string{
		nil,
		{},
		{"Read"},
		{"read", "read"},
		{"read", "superuser"},
	} {
		config := Config{APIKeys: map[string][]string{"operator-key": scopes}}
		if err := config.Validate(); err == nil {
			t.Fatalf("scopes %v accepted", scopes)
		}
	}
}

func TestValidateRejectsWeakWorkspacePrincipals(t *testing.T) {
	ws, err := workspace.New(
		map[string]workspace.Role{"alice": workspace.RoleOwner},
		map[string]string{"admin": "alice"},
		filepath.Join(t.TempDir(), "audit.jsonl"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := (Config{Workspace: ws}).Validate(); err == nil {
		t.Fatal("workspace principal default accepted")
	}
}

func TestAdminRoutesRequireAuthOutsideDevnet(t *testing.T) {
	n, _ := newTestNode(t, 0)
	produce := httptest.NewRequest(http.MethodPost, "/v1/blocks/produce", nil)
	recorder := httptest.NewRecorder()
	New(n, Config{}).ServeHTTP(recorder, produce)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("non-devnet produce: %d %s", recorder.Code, recorder.Body)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Error.Code != "AUTH_REQUIRED" {
		t.Fatalf("code = %q (%v)", body.Error.Code, err)
	}

	n, _ = newTestNode(t, 0)
	produce = httptest.NewRequest(http.MethodPost, "/v1/blocks/produce", nil)
	recorder = httptest.NewRecorder()
	New(n, Config{Devnet: true}).ServeHTTP(recorder, produce)
	if recorder.Code != http.StatusOK {
		t.Fatalf("devnet produce: %d %s", recorder.Code, recorder.Body)
	}
}
