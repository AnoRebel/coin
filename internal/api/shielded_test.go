package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// blsG1Generator is the standard compressed BLS12-381 G1 generator, used here
// as a well-formed commitment that the pool does not know.
const blsG1Generator = "97f1d3a73197d7942695638c4fa9ac0fc3688c4f9774b905a14e3a3f171bac586c55e83ff97a1aeffb3af00adb22c6bb"

func TestShieldedReads(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})

	get := func(path string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	code, body := get("/v1/shielded/reserves")
	if code != http.StatusOK || body != "{\"reserves\":[]}\n" {
		t.Fatalf("reserves = %d %s", code, body)
	}

	code, body = get("/v1/shielded/notes/not-hex")
	if code != http.StatusBadRequest {
		t.Fatalf("bad hex = %d %s", code, body)
	}
	var failure struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &failure); err != nil || failure.Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("bad hex envelope = %s", body)
	}

	code, body = get("/v1/shielded/notes?owner=" + blsG1Generator)
	if code != http.StatusOK || body != "{\"next_cursor\":\"\",\"notes\":[]}\n" {
		t.Fatalf("owner notes = %d %s", code, body)
	}

	code, body = get("/v1/shielded/notes")
	if code != http.StatusBadRequest {
		t.Fatalf("missing owner = %d %s", code, body)
	}

	code, body = get("/v1/shielded/notes?owner=zz")
	if code != http.StatusBadRequest {
		t.Fatalf("bad owner = %d %s", code, body)
	}

	code, body = get("/v1/shielded/notes/" + blsG1Generator)
	if code != http.StatusNotFound {
		t.Fatalf("unknown note = %d %s", code, body)
	}
}
