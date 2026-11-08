package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anorebel/anorebelcoin/internal/metrics"
)

func TestMetricsEndpointUsesRouteTemplates(t *testing.T) {
	n, _ := newTestNode(t, 0)
	reg := metrics.New(metrics.Options{Height: func() uint64 { return n.Status().Height }})
	e := New(n, Config{Metrics: reg})

	address := "arce:devnet:abcdefghijklmnopqrstuvwxyz"
	request := httptest.NewRequest(http.MethodGet, "/v1/accounts/"+address, nil)
	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("account lookup: %d %s", recorder.Code, recorder.Body)
	}
	recorder = httptest.NewRecorder()
	e.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/status?memo=private-memo", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status: %d %s", recorder.Code, recorder.Body)
	}

	recorder = httptest.NewRecorder()
	e.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("metrics: %d", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `arne_api_requests_total{method="GET",route="/v1/accounts/:address",status="200"} 1`) {
		t.Fatalf("missing templated route label:\n%s", body)
	}
	if strings.Contains(body, address) {
		t.Fatal("raw path leaked into labels")
	}
	if strings.Contains(body, "private-memo") {
		t.Fatal("query string leaked into metrics")
	}
}

func TestMetricsDisabledByDefault(t *testing.T) {
	n, _ := newTestNode(t, 0)
	recorder := httptest.NewRecorder()
	New(n, Config{}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("metrics without registry: %d", recorder.Code)
	}
}
