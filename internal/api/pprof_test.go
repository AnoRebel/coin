package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
)

func TestPProfIsOptInAndAdminOnly(t *testing.T) {
	n, _ := newTestNode(t, 0)
	get := func(e *echo.Echo, key string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)
		if key != "" {
			request.Header.Set("Authorization", "Bearer "+key)
		}
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}

	if recorder := get(New(n, Config{}), ""); recorder.Code != http.StatusNotFound {
		t.Fatalf("default profile route: %d", recorder.Code)
	}
	disabled := New(n, Config{PProf: true})
	recorder := get(disabled, "")
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("non-devnet profile route: %d %s", recorder.Code, recorder.Body)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Error.Code != "AUTH_REQUIRED" {
		t.Fatalf("code = %q (%v)", body.Error.Code, err)
	}

	if recorder := get(New(n, Config{PProf: true, Devnet: true, AllowedOrigins: testDevnet.AllowedOrigins}), ""); recorder.Code != http.StatusOK ||
		!strings.Contains(recorder.Body.String(), "goroutine") {
		t.Fatalf("devnet profile route: %d", recorder.Code)
	}

	admin := New(n, Config{PProf: true, APIKeys: map[string][]string{"operator-key": {"admin"}}})
	if recorder := get(admin, "operator-key"); recorder.Code != http.StatusOK {
		t.Fatalf("admin profile route: %d %s", recorder.Code, recorder.Body)
	}
	readOnly := New(n, Config{PProf: true, APIKeys: map[string][]string{"operator-key": {"read"}}})
	if recorder := get(readOnly, "operator-key"); recorder.Code != http.StatusForbidden {
		t.Fatalf("read-only profile route: %d", recorder.Code)
	}
}
