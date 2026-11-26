package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/mls"
)

type groupBody struct {
	Group   string `json:"group"`
	Epoch   uint64 `json:"epoch"`
	Members []struct {
		ID       string `json:"id"`
		Identity string `json:"identity"`
	} `json:"members"`
	Wrapped map[string]string `json:"wrapped"`
}

type groupActor struct {
	id     string
	seed   []byte
	key    ed25519.PrivateKey
	member mls.Member
}

func newGroupActor(t *testing.T, id string) groupActor {
	t.Helper()
	seed := sha256.Sum256([]byte("api-group-" + id))
	key := ed25519.NewKeyFromSeed(seed[:])
	public, err := memo.PublicKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	return groupActor{
		id: id, seed: seed[:], key: key,
		member: mls.Member{ID: id, Identity: key.Public().(ed25519.PublicKey), Key: public},
	}
}

func (a groupActor) signer() mls.Signer { return mls.Signer{ID: a.id, Key: a.key} }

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

	alice, bob, carol := newGroupActor(t, "alice"), newGroupActor(t, "bob"), newGroupActor(t, "carol")
	group, err := mls.New("team", []mls.Member{alice.member, bob.member}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := group.Document()
	if len(doc.Wrapped) != 2 {
		t.Fatalf("wrapped = %d", len(doc.Wrapped))
	}

	created := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", doc)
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
	if len(view.Wrapped) != 2 {
		t.Fatalf("the node did not keep the sealed epoch secrets: %+v", view.Wrapped)
	}

	again := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", doc)
	if again.Code != http.StatusConflict {
		t.Fatalf("duplicate create: %d %s", again.Code, again.Body)
	}

	// A member adds carol by posting a signed commit; the node only verifies it.
	add, err := group.Commit(mls.Add, carol.member, alice.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	added := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": add})
	if added.Code != http.StatusOK {
		t.Fatalf("add: %d %s", added.Code, added.Body)
	}
	if err := json.Unmarshal(added.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 1 || len(view.Members) != 3 {
		t.Fatalf("after add = %+v", view)
	}
	if err := group.Apply(add, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}

	// Replaying the same commit is stale.
	stale := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": add})
	if stale.Code != http.StatusConflict {
		t.Fatalf("replayed commit: %d %s", stale.Code, stale.Body)
	}

	remove, err := group.Commit(mls.Remove, mls.Member{ID: carol.id}, bob.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	removed := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": remove})
	if removed.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", removed.Code, removed.Body)
	}
	if err := json.Unmarshal(removed.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 2 || len(view.Members) != 2 {
		t.Fatalf("after remove = %+v", view)
	}
	if err := group.Apply(remove, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}

	read := groupRequest(t, e, http.MethodGet, "/v1/channels/team/group", nil)
	if read.Code != http.StatusOK {
		t.Fatalf("get: %d %s", read.Code, read.Body)
	}
	var fetched mls.Document
	if err := json.Unmarshal(read.Body.Bytes(), &fetched); err != nil {
		t.Fatal(err)
	}
	if err := mls.ValidateDocument(fetched); err != nil {
		t.Fatalf("stored document is not valid: %v", err)
	}

	// A member recovers the epoch key from the document alone.
	bobView, err := mls.Restore(mls.State{Doc: fetched}, bob.id, bob.seed)
	if err != nil {
		t.Fatalf("bob cannot restore: %v", err)
	}
	msg, err := group.Seal([]byte("only members can read this"), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := bobView.Open(msg); err != nil || string(got) != "only members can read this" {
		t.Fatalf("bob open = %q, %v", got, err)
	}
}

func TestChannelGroupRejectsBadInput(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Messages: messageStore(t)})

	missing := groupRequest(t, e, http.MethodGet, "/v1/channels/team/group", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing group: %d %s", missing.Code, missing.Body)
	}

	alice, bob := newGroupActor(t, "alice"), newGroupActor(t, "bob")
	group, err := mls.New("team", []mls.Member{alice.member, bob.member}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := group.Document()

	mismatch := groupRequest(t, e, http.MethodPost, "/v1/channels/other/group", doc)
	if mismatch.Code != http.StatusBadRequest {
		t.Fatalf("group id mismatch: %d %s", mismatch.Code, mismatch.Body)
	}
	empty := doc
	empty.Members = nil
	if rec := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", empty); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty members: %d %s", rec.Code, rec.Body)
	}
	unwrapped := doc
	unwrapped.Wrapped = map[string][]byte{}
	if rec := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", unwrapped); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing wrapped secrets: %d %s", rec.Code, rec.Body)
	}

	created := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", doc)
	if created.Code != http.StatusOK {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}

	// An outsider's commit is refused before signature verification.
	add, err := group.Commit(mls.Add, newGroupActor(t, "mallory").member, alice.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	add.Signer = "mallory"
	outsider := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": add})
	if outsider.Code != http.StatusForbidden {
		t.Fatalf("outsider: %d %s", outsider.Code, outsider.Body)
	}

	// A commit for another channel is refused.
	other := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": mls.Commit{Group: "other"}})
	if other.Code != http.StatusBadRequest {
		t.Fatalf("commit group mismatch: %d %s", other.Code, other.Body)
	}

	// A tampered member list no longer matches the signature.
	good, err := group.Commit(mls.Add, newGroupActor(t, "carol").member, alice.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tampered := good
	tampered.Members = append([]mls.Member(nil), good.Members...)
	tampered.Members[0].Key = append([]byte(nil), good.Members[0].Key...)
	tampered.Members[0].Key[0] ^= 1
	bad := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": tampered})
	if bad.Code != http.StatusForbidden {
		t.Fatalf("tampered commit: %d %s", bad.Code, bad.Body)
	}
}

func TestChannelGroupSurvivesRestart(t *testing.T) {
	n, _ := newTestNode(t, 0)
	cfg := Config{GroupDir: t.TempDir()}
	e := New(n, cfg)

	alice, bob := newGroupActor(t, "alice"), newGroupActor(t, "bob")
	group, err := mls.New("team", []mls.Member{alice.member, bob.member}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if created := groupRequest(t, e, http.MethodPost, "/v1/channels/team/group", group.Document()); created.Code != http.StatusOK {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}

	restarted := New(n, cfg)
	fetched := groupRequest(t, restarted, http.MethodGet, "/v1/channels/team/group", nil)
	if fetched.Code != http.StatusOK {
		t.Fatalf("get after restart: %d %s", fetched.Code, fetched.Body)
	}
	var view groupBody
	if err := json.Unmarshal(fetched.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 0 || len(view.Wrapped) != 2 {
		t.Fatalf("reloaded = %+v", view)
	}

	add, err := group.Commit(mls.Add, newGroupActor(t, "carol").member, alice.signer(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	committed := groupRequest(t, restarted, http.MethodPost, "/v1/channels/team/group/commits", map[string]any{"commit": add})
	if committed.Code != http.StatusOK {
		t.Fatalf("commit: %d %s", committed.Code, committed.Body)
	}

	again := New(n, cfg)
	page := groupRequest(t, again, http.MethodGet, "/v1/channels/team/group", nil)
	if page.Code != http.StatusOK {
		t.Fatalf("get after second restart: %d %s", page.Code, page.Body)
	}
	if err := json.Unmarshal(page.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Epoch != 1 || len(view.Members) != 3 {
		t.Fatalf("after restart = %+v", view)
	}

	// A group still starts from an empty registry.
	missing := groupRequest(t, again, http.MethodGet, "/v1/channels/other/group", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing: %d %s", missing.Code, missing.Body)
	}
}

func TestChannelGroupStoreRefusesCorruptState(t *testing.T) {
	n, _ := newTestNode(t, 0)
	dir := t.TempDir()
	if err := os.WriteFile(groupFile(dir, "team"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := New(n, Config{GroupDir: dir})
	if got := groupRequest(t, e, http.MethodGet, "/v1/channels/team/group", nil); got.Code != http.StatusInternalServerError {
		t.Fatalf("corrupt state: %d %s", got.Code, got.Body)
	}
}
