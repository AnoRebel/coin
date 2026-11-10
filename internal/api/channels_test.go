package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/channel"
	"github.com/anorebel/coin/internal/workspace"
)

func messageStore(t *testing.T) *channel.Store {
	t.Helper()
	store, err := channel.New(channel.Config{Retention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestChannelMessagePublishAndPage(t *testing.T) {
	n, _ := newTestNode(t, 0)
	store := messageStore(t)
	e := New(n, Config{Messages: store})

	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/channels/team/messages", bytes.NewBufferString(body))
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}
	body := `{"sender":"alice","client_id":"m1","text":"hello"}`
	first := post(body)
	if first.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", first.Code, first.Body)
	}
	var published struct {
		Message   channel.Message `json:"message"`
		Duplicate bool            `json:"duplicate"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &published); err != nil {
		t.Fatal(err)
	}
	if published.Message.Seq != 1 || published.Message.ID == "" || published.Duplicate {
		t.Fatalf("published = %+v", published)
	}

	retry := post(body)
	if retry.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", retry.Code, retry.Body)
	}
	if err := json.Unmarshal(retry.Body.Bytes(), &published); err != nil {
		t.Fatal(err)
	}
	if !published.Duplicate || published.Message.ID == "" {
		t.Fatalf("retry = %+v", published)
	}

	read := httptest.NewRequest(http.MethodGet, "/v1/channels/team/messages", nil)
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, read)
	if recorder.Code != http.StatusOK {
		t.Fatalf("read: %d %s", recorder.Code, recorder.Body)
	}
	var page struct {
		Items      []channel.Message `json:"items"`
		NextCursor uint64            `json:"next_cursor"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Text != "hello" || page.NextCursor != 1 {
		t.Fatalf("page = %+v", page)
	}
}

func TestChannelMessageConflictAndBadCursor(t *testing.T) {
	n, _ := newTestNode(t, 0)
	store := messageStore(t)
	e := New(n, Config{Messages: store})

	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/channels/team/messages", bytes.NewBufferString(body))
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}
	if recorder := post(`{"sender":"alice","client_id":"m1","text":"hello"}`); recorder.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", recorder.Code, recorder.Body)
	}
	conflict := post(`{"sender":"alice","client_id":"m1","text":"different"}`)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict: %d %s", conflict.Code, conflict.Body)
	}

	read := httptest.NewRequest(http.MethodGet, "/v1/channels/team/messages?after=oops", nil)
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, read)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d %s", recorder.Code, recorder.Body)
	}
}

func TestChannelMessageSenderCannotBeSpoofed(t *testing.T) {
	n, _ := newTestNode(t, 0)
	store := messageStore(t)
	ws, err := workspace.New(map[string]workspace.Role{"owner": workspace.RoleOwner, "alice": workspace.RoleMember}, map[string]string{"owner-key": "owner", "alice-key": "alice"}, "")
	if err != nil {
		t.Fatal(err)
	}
	e := New(n, Config{Messages: store, Workspace: ws})

	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/channels/team/messages", bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer alice-key")
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}
	if recorder := post(`{"sender":"bob","client_id":"m1","text":"hello"}`); recorder.Code != http.StatusForbidden {
		t.Fatalf("spoof: %d %s", recorder.Code, recorder.Body)
	}
	ok := post(`{"client_id":"m1","text":"hello"}`)
	if ok.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", ok.Code, ok.Body)
	}
	var published struct {
		Message channel.Message `json:"message"`
	}
	if err := json.Unmarshal(ok.Body.Bytes(), &published); err != nil {
		t.Fatal(err)
	}
	if published.Message.Sender != "alice" {
		t.Fatalf("sender = %q", published.Message.Sender)
	}
}
