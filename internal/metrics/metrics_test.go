package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func scrape(t *testing.T, r *Registry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("scrape status %d", rec.Code)
	}
	return rec.Body.String()
}

func TestScrapeReportsGaugesAndStableRouteLabels(t *testing.T) {
	r := New(Options{
		Height:         func() uint64 { return 7 },
		LastBlockTime:  func() uint64 { return 1700000000 },
		Mempool:        func() int { return 2 },
		Peers:          func() int { return 1 },
		RetainedBlocks: func() int { return 5 },
	})
	r.ObserveRequest("GET", "/v1/accounts/:address", 200, 10*time.Millisecond)
	r.ObserveRequest("EVIL", "", 404, time.Millisecond)
	r.Rejected("INSUFFICIENT_FUNDS")
	r.ObserveStorage("save_commit", 2*time.Millisecond)

	body := scrape(t, r)
	for _, want := range []string{
		"arne_consensus_height 7",
		"arne_consensus_last_block_time_seconds 1.7e+09",
		"arne_mempool_transactions 2",
		"arne_p2p_peers 1",
		"arne_storage_retained_blocks 5",
		`arne_api_requests_total{method="GET",route="/v1/accounts/:address",status="200"} 1`,
		`arne_api_requests_total{method="OTHER",route="unmatched",status="404"} 1`,
		`arne_api_request_duration_seconds_count{method="GET",route="/v1/accounts/:address"} 1`,
		`arne_mempool_rejected_total{reason="INSUFFICIENT_FUNDS"} 1`,
		`arne_storage_operation_duration_seconds_count{op="save_commit"} 1`,
		"go_goroutines",
		"process_resident_memory_bytes",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("scrape missing %q:\n%s", want, body)
		}
	}
}

func TestNilGaugesAreNotRegistered(t *testing.T) {
	body := scrape(t, New(Options{}))
	for _, absent := range []string{"arne_consensus_height", "arne_consensus_last_block_time_seconds", "arne_mempool_transactions", "arne_p2p_peers", "arne_storage_retained_blocks"} {
		if strings.Contains(body, absent) {
			t.Fatalf("unexpected metric %q", absent)
		}
	}
}

func TestCometMetricsAreMergedAndOthersAreNot(t *testing.T) {
	comet := prometheus.NewRegistry()
	comet.MustRegister(prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: cometNamespace, Subsystem: "consensus", Name: "height", Help: "test",
	}))
	comet.MustRegister(prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "go_goroutines", Help: "test",
	}))
	body := scrape(t, New(Options{}))
	if strings.Contains(body, "cometbft_") {
		t.Fatalf("no CometBFT metrics are registered in this process yet")
	}
	gathered, err := prefixed{prometheus.Gatherers{comet}, cometNamespace + "_"}.Gather()
	if err != nil {
		t.Fatal(err)
	}
	if len(gathered) != 1 || gathered[0].GetName() != "cometbft_consensus_height" {
		t.Fatalf("gathered %v", gathered)
	}
}
