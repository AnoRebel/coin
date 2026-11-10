package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/logging"
)

func TestRequestLogIsCorrelatedAndRedacted(t *testing.T) {
	n, _ := newTestNode(t, 0)
	var buf bytes.Buffer
	log, err := logging.New(&buf, "info")
	if err != nil {
		t.Fatal(err)
	}
	e := New(n, Config{Log: log})

	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set("X-Request-ID", "req-1")
	request.Header.Set("Authorization", "Bearer super-secret")
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status: %d", recorder.Code)
	}
	if recorder.Header().Get("X-Request-ID") != "req-1" {
		t.Fatalf("request id header = %q", recorder.Header().Get("X-Request-ID"))
	}
	out := buf.String()
	for _, want := range []string{`"request_id":"req-1"`, `"route":"/v1/status"`, `"status":200`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q: %s", want, out)
		}
	}
	for _, leaked := range []string{"super-secret", "authorization"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("log leaked %q: %s", leaked, out)
		}
	}
}

func TestInvalidRequestIDIsReplaced(t *testing.T) {
	n, _ := newTestNode(t, 0)
	log, _ := logging.New(&bytes.Buffer{}, "info")
	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set("X-Request-ID", "not a valid id")
	recorder := httptest.NewRecorder()
	New(n, Config{Log: log}).ServeHTTP(recorder, request)
	id := recorder.Header().Get("X-Request-ID")
	if len(id) != 32 || strings.Contains(id, " ") {
		t.Fatalf("request id = %q", id)
	}
}

func TestLogLevelRouteIsAdminOnly(t *testing.T) {
	n, _ := newTestNode(t, 0)
	log, _ := logging.New(&bytes.Buffer{}, "info")
	keys := map[string][]string{"operator-key": {"read", "admin"}, "reader-key": {"read"}}
	e := New(n, Config{Log: log, APIKeys: keys})

	set := func(key, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/v1/admin/log-level", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+key)
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}

	if recorder := set("reader-key", `{"level":"debug"}`); recorder.Code != http.StatusForbidden {
		t.Fatalf("read scope: %d", recorder.Code)
	}
	recorder := set("operator-key", `{"level":"debug"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("set level: %d %s", recorder.Code, recorder.Body)
	}
	if !log.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("debug level not applied")
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body["level"] != "debug" {
		t.Fatalf("response = %v (%v)", body, err)
	}
	if recorder := set("operator-key", `{"level":"verbose"}`); recorder.Code != http.StatusBadRequest {
		t.Fatalf("unknown level: %d", recorder.Code)
	}
}

func TestRequestLogCarriesTraceContext(t *testing.T) {
	n, _ := newTestNode(t, 0)
	var buf bytes.Buffer
	log, err := logging.New(&buf, "info")
	if err != nil {
		t.Fatal(err)
	}
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set("traceparent", parent)
	recorder := httptest.NewRecorder()
	New(n, Config{Log: log}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status: %d", recorder.Code)
	}

	const parentTrace, parentSpan = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	traceID, spanID := parseTraceparent(t, recorder.Header().Get("traceparent"))
	if traceID != parentTrace || spanID == parentSpan {
		t.Fatalf("response traceparent = %s-%s", traceID, spanID)
	}
	out := buf.String()
	for _, want := range []string{`"trace_id":"` + parentTrace + `"`, `"span_id":"` + spanID + `"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q: %s", want, out)
		}
	}
}

func TestInvalidTraceparentIsReplacedAndNotLogged(t *testing.T) {
	n, _ := newTestNode(t, 0)
	var buf bytes.Buffer
	log, _ := logging.New(&buf, "info")
	const hostile = "not-a-trace\\r\\nX-Evil: secret"

	request := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	request.Header.Set("traceparent", hostile)
	recorder := httptest.NewRecorder()
	New(n, Config{Log: log}).ServeHTTP(recorder, request)

	parseTraceparent(t, recorder.Header().Get("traceparent"))
	if strings.Contains(buf.String(), "secret") || strings.Contains(buf.String(), "X-Evil") {
		t.Fatalf("log echoed the invalid header: %s", buf.String())
	}
}

// parseTraceparent asserts a version 00 traceparent and returns its IDs.
func parseTraceparent(t *testing.T, header string) (traceID, spanID string) {
	t.Helper()
	parts := strings.Split(header, "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		t.Fatalf("response traceparent = %q", header)
	}
	for _, field := range parts[1:] {
		if _, err := hex.DecodeString(field); err != nil {
			t.Fatalf("response traceparent = %q", header)
		}
	}
	return parts[1], parts[2]
}
