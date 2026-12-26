package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failReader struct {
	read bool
}

func (r *failReader) Read([]byte) (int, error) {
	r.read = true
	return 0, io.ErrUnexpectedEOF
}

func TestBodyLimitEarlyRefusal(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{Devnet: true})

	for _, path := range []string{"/v1/transactions", "/v1/faucet", "/rpc"} {
		reader := &failReader{}
		request := httptest.NewRequest(http.MethodPost, path, reader)
		request.ContentLength = maxBody + 1
		if path == "/v1/faucet" {
			request.Header.Set("Idempotency-Key", "oversize-declared")
		}
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status = %d %s", path, recorder.Code, recorder.Body)
		}
		if !strings.Contains(recorder.Body.String(), "BODY_TOO_LARGE") {
			t.Fatalf("%s: body = %s", path, recorder.Body)
		}
		if reader.read {
			t.Fatalf("%s: body was read despite declared oversize length", path)
		}
	}

	for _, path := range []string{"/v1/transactions", "/v1/faucet"} {
		request := httptest.NewRequest(http.MethodPost, path,
			bytes.NewReader(bytes.Repeat([]byte("x"), maxBody+1)))
		request.ContentLength = -1 // chunked
		if path == "/v1/faucet" {
			request.Header.Set("Idempotency-Key", "oversize-chunked")
		}
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s chunked: status = %d %s", path, recorder.Code, recorder.Body)
		}
		if !strings.Contains(recorder.Body.String(), "BODY_TOO_LARGE") {
			t.Fatalf("%s chunked: body = %s", path, recorder.Body)
		}
	}
}
