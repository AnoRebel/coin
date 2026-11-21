package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type groupBody struct {
	Group   string `json:"group"`
	Epoch   uint64 `json:"epoch"`
	Members []struct {
		ID       string `json:"id"`
		Identity string `json:"identity"`
	} `json:"members"`
}

func groupRequest(t *testing.T, e http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, request)
	return recorder
}

func TestChannelGroupLifecycle(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Messages: messageStore(t)})

	created := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", map[string]any{"members": []string{"alice", "bob"}})
	if created.Code != http.StatusOK {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	var view groupBody
	if err := json.Unmarshal(created.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Group != "team" || view.Epoch != 0 || len(view.Members) != 2 {
		t.Fatalf("created = %+v", view)
	}
	if view.Members[0].ID != "alice" || view.Members[0].Identity == "" {
		t.Fatalf("members = %+v", view.Members)
	}

	again := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", map[string]any{"members": []string{"alice"}})
	if again.Code != http.StatusConflict {
		t.Fatalf("duplicate create: %d %s", again.Code, again.Body)
	}

	sealed := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/seal", map[string]any{"plaintext": []byte("hello team")})
	if sealed.Code != http.StatusOK {
		t.Fatalf("seal: %d %s", sealed.Code, sealed.Body)
	}
	var envelope struct {
		Ciphertext []byte `json:"ciphertext"`
		Epoch      uint64 `json:"epoch"`
	}
	if err := json.Unmarshal(sealed.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Ciphertext) == 0 || envelope.Epoch != 0 {
		t.Fatalf("sealed = %+v", envelope)
	}

	opened := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/open", map[string]any{"ciphertext": envelope.Ciphertext})
	if opened.Code != http.StatusOK {
		t.Fatalf("open: %d %s", opened.Code, opened.Body)
	}
	var plain struct {
		Plaintext []byte `json:"plaintext"`
	}
	if err := json.Unmarshal(opened.Body.Bytes(), &plain); err != nil {
		t.Fatal(err)
	}
	if string(plain.Plaintext) != "hello team" {
		t.Fatalf("plaintext = %q", plain.Plaintext)
	}

	added := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{
		"action": "add", "member": "carol", "signer": "alice",
	})
	if added.Code != http.StatusOK {
		t.Fatalf("add: %d %s", added.Code, added.Body)
	}
	if err := json.Unmarshal(added.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 1 || len(view.Members) != 3 {
		t.Fatalf("after add = %+v", view)
	}

	// Messages sealed before the rotation stay readable.
	old := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/open", map[string]any{"ciphertext": envelope.Ciphertext})
	if old.Code != http.StatusOK {
		t.Fatalf("open old epoch: %d %s", old.Code, old.Body)
	}

	removed := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{
		"action": "remove", "member": "carol", "signer": "bob",
	})
	if removed.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", removed.Code, removed.Body)
	}
	if err := json.Unmarshal(removed.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 2 || len(view.Members) != 2 {
		t.Fatalf("after remove = %+v", view)
	}

	read := groupRequest(t, e, http.MethodGet, "/v1/channels/team/group", nil)
	if read.Code != http.StatusOK {
		t.Fatalf("get: %d %s", read.Code, read.Body)
	}
}

func TestChannelGroupRejectsBadInput(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Messages: messageStore(t)})

	missing := groupRequest(t, e, http.MethodGet, "/v1/channels/team/group", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing group: %d %s", missing.Code, missing.Body)
	}
	empty := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", map[string]any{"members": []string{}})
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("empty members: %d %s", empty.Code, empty.Body)
	}
	badID := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", map[string]any{"members": []string{"not a member"}})
	if badID.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d %s", badID.Code, badID.Body)
	}

	created := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", map[string]any{"members": []string{"alice", "bob"}})
	if created.Code != http.StatusOK {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	outsider := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{
		"action": "add", "member": "carol", "signer": "mallory",
	})
	if outsider.Code != http.StatusForbidden {
		t.Fatalf("outsider: %d %s", outsider.Code, outsider.Body)
	}
	badAction := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{
		"action": "rename", "member": "carol", "signer": "alice",
	})
	if badAction.Code != http.StatusBadRequest {
		t.Fatalf("bad action: %d %s", badAction.Code, badAction.Body)
	}
	duplicate := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{
		"action": "add", "member": "bob", "signer": "alice",
	})
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate member: %d %s", duplicate.Code, duplicate.Body)
	}
	garbage := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/open", map[string]any{"ciphertext": []byte("nope")})
	if garbage.Code != http.StatusBadRequest {
		t.Fatalf("garbage: %d %s", garbage.Code, garbage.Body)
	}
}
