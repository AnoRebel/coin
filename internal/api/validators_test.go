package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidatorsUnavailable(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/validators", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", w.Code)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "UNAVAILABLE" {
		t.Fatalf("code = %q", body.Error.Code)
	}
}

func TestValidatorsFromSource(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Validators: func(ctx context.Context) (ValidatorsPage, error) {
		return ValidatorsPage{
			Height: 12, Total: 1,
			Items: []Validator{{
				Address: "ABC", PubKeyType: "tendermint/PubKeyEd25519", PubKey: "a2V5",
				VotingPower: 10, ProposerPriority: 3,
			}},
		}, nil
	}})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/validators", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	var page ValidatorsPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Height != 12 || page.Total != 1 || len(page.Items) != 1 || page.Items[0].VotingPower != 10 {
		t.Fatalf("page = %+v", page)
	}
}

func TestValidatorsSourceError(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Validators: func(ctx context.Context) (ValidatorsPage, error) {
		return ValidatorsPage{}, errors.New("cometbft unreachable")
	}})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/validators", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", w.Code)
	}
}
