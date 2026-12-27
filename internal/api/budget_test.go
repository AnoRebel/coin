package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"
)

// The pages are served from wherever a node runs, often over a phone link, and
// they have no build step to strip dead code. These ceilings turn a release
// that doubles a stylesheet or page into a failing test instead of a slow
// page. They are gzip sizes, which is what crosses the wire.
func TestPageWeightBudget(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})

	get := func(path string) []byte {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, w.Code)
		}
		return w.Body.Bytes()
	}
	weigh := func(body []byte) int {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Len()
	}

	for path, budget := range map[string]int{
		"/explorer/theme.css":   16 << 10,
		"/explorer/app.css":     8 << 10,
		"/explorer/live.js":     2 << 10,
		"/wallet/wallet.js":     10 << 10,
		"/wallet/bls.js":        4 << 10,
		"/wallet/memo.js":       5 << 10,
		"/wallet/mlkem.js":      12 << 10,
		"/wallet/shielded.js":   5 << 10,
		"/workspace/channel.js": 3 << 10,
		"/wallet/wordlist.txt":  16 << 10,
	} {
		if size := weigh(get(path)); size > budget {
			t.Errorf("%s is %d bytes gzipped, budget %d", path, size, budget)
		} else {
			t.Logf("%s %d bytes gzipped", path, size)
		}
	}

	// Initial load is the page plus every asset it references, compressed.
	references := regexp.MustCompile(`(?:href|src)="(/[^"]+\.(?:css|js))"|from "(/[^"]+\.js)"`)
	for path, budget := range map[string]int{
		"/explorer":  36 << 10,
		"/wallet":    40 << 10,
		"/workspace": 48 << 10,
	} {
		body := get(path)
		total := weigh(body)
		for _, match := range references.FindAllSubmatch(body, -1) {
			ref := string(match[1])
			if ref == "" {
				ref = string(match[2])
			}
			total += weigh(get(ref))
		}
		if total > budget {
			t.Errorf("%s initial load is %d bytes gzipped, budget %d", path, total, budget)
		} else {
			t.Logf("%s initial load %d bytes gzipped", path, total)
		}
	}
}

// TestGzipCompressesAssets checks that a browser that asks for gzip gets it,
// and that the bytes decompress back to the same stylesheet.
func TestGzipCompressesAssets(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	request := httptest.NewRequest(http.MethodGet, "/explorer/theme.css", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, request)
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("content encoding = %q", got)
	}
	if w.Header().Get("Content-Length") != "" {
		t.Fatal("a compressed response kept a content length")
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, explorerTheme) {
		t.Fatal("decompressed stylesheet differs from the embedded one")
	}
	if w.Body.Len() >= len(explorerTheme) {
		t.Fatalf("compressed stylesheet is %d bytes, raw is %d", w.Body.Len(), len(explorerTheme))
	}
}

// TestGzipSkipsEventStream keeps a stream from being buffered behind a
// compressor: the client must see events as they happen.
func TestGzipSkipsEventStream(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/v1/events?stream=blocks", nil).WithContext(ctx)
	request.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		e.ServeHTTP(w, request)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("event stream was compressed: %q", got)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("event stream content type = %q", ct)
	}
}
