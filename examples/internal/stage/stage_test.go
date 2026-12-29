package stage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anorebel/coin/sdk/go/arne"
)

type fakePlay struct{ booked int }

func (*fakePlay) SetUp(context.Context) error       { return nil }
func (*fakePlay) Routes(*http.ServeMux)             {}
func (*fakePlay) View(context.Context) (any, error) { return nil, nil }
func (f *fakePlay) Book(arne.Receipt, string)       { f.booked++ }
func (*fakePlay) Story(context.Context) error       { return errors.New("not a story") }

func TestResultsAreBookedOnceAndOnlyWhenFinal(t *testing.T) {
	play := &fakePlay{}
	s := &Stage{play: play, seen: map[string]bool{}, waiting: map[string]bool{}}
	s.deliver(arne.Receipt{Hash: "a"}, "") // refused without a fee: it can still go through
	s.deliver(arne.Receipt{Hash: "a", Success: true}, "")
	s.deliver(arne.Receipt{Hash: "a", Success: true}, "")
	if play.booked != 1 {
		t.Fatalf("booked %d times", play.booked)
	}
}

func TestForgedRequestsAreRefused(t *testing.T) {
	play := &fakePlay{}
	s := &Stage{play: play, seen: map[string]bool{}, waiting: map[string]bool{}, hookKey: strings.Repeat("00", 32)}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hook",
		strings.NewReader(`{"type":"transaction","data":{"receipt":{"hash":"forged","success":true}}}`)))
	if w.Code != http.StatusUnauthorized || play.booked != 0 {
		t.Errorf("unsigned webhook: status %d, %d booked", w.Code, play.booked)
	}
	scene := Scene{ID: "x", Title: "X"}
	h := &house{ctx: t.Context(), arned: "missing-arned", scenes: map[string]*slot{"x": {scene: scene}}}
	pages := h.routes([]Scene{scene})
	for _, c := range []struct {
		method, url, kind string
		status            int
	}{
		{"GET", "http://evil.example/x/", "", http.StatusForbidden},
		{"POST", "http://127.0.0.1/x/start", "text/plain", http.StatusUnsupportedMediaType},
		{"POST", "http://127.0.0.1/x/start", "application/json", http.StatusBadRequest}, // no such binary
		{"GET", "http://127.0.0.1/x/api/state", "", http.StatusBadRequest},              // not started
		{"GET", "http://127.0.0.1/x/", "", http.StatusOK},
		{"GET", "http://localhost/", "", http.StatusFound}, // the only scene opens at once
	} {
		r := httptest.NewRequest(c.method, c.url, strings.NewReader("{}"))
		r.Header.Set("Content-Type", c.kind)
		w := httptest.NewRecorder()
		pages.ServeHTTP(w, r)
		if w.Code != c.status {
			t.Errorf("%s %s: status %d, want %d", c.method, c.url, w.Code, c.status)
		}
	}
}

func TestCents(t *testing.T) {
	for text, want := range map[string]uint64{"12": 1200, "1,250.5": 125050, "0.01": 1} {
		if got, err := Cents(text); err != nil || got != want {
			t.Errorf("%q: %d %v", text, got, err)
		}
	}
	for _, text := range []string{"", "0", "-1", "1.234", "1e3", ".5", "1.2.3", "99999999999999999999"} {
		if got, err := Cents(text); err == nil {
			t.Errorf("%q gave %d", text, got)
		}
	}
}
