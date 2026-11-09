// Package metrics exposes the node's Prometheus scrape surface.
//
// Gauges are callbacks evaluated at scrape time so the registry never holds a
// stale copy of consensus or storage state. Request labels use the matched
// route template, never the raw path, so paths with addresses cannot grow the
// series set without bound.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Options supplies live gauges. A nil callback leaves that gauge unregistered.
type Options struct {
	Height         func() uint64
	LastBlockTime  func() uint64
	Mempool        func() int
	Peers          func() int
	RetainedBlocks func() int
}

// Registry owns the metrics for one node process.
type Registry struct {
	reg      *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// New builds a registry with Go runtime, process, and node metrics.
func New(opts Options) *Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	r := &Registry{
		reg: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "arne_api_requests_total",
			Help: "Completed HTTP API requests by method, matched route, and status.",
		}, []string{"method", "route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "arne_api_request_duration_seconds",
			Help:    "HTTP API request duration by method and matched route.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
	}
	reg.MustRegister(r.requests, r.duration)

	if opts.Height != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_consensus_height",
			Help: "Committed chain height.",
		}, func() float64 { return float64(opts.Height()) }))
	}
	if opts.LastBlockTime != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_consensus_last_block_time_seconds",
			Help: "Unix time of the last committed block, for finality lag.",
		}, func() float64 { return float64(opts.LastBlockTime()) }))
	}
	if opts.Mempool != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_mempool_transactions",
			Help: "Transactions waiting in the mempool.",
		}, func() float64 { return float64(opts.Mempool()) }))
	}
	if opts.Peers != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_p2p_peers",
			Help: "Connected P2P peers.",
		}, func() float64 { return float64(opts.Peers()) }))
	}
	if opts.RetainedBlocks != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_storage_retained_blocks",
			Help: "Blocks retained in node storage before pruning.",
		}, func() float64 { return float64(opts.RetainedBlocks()) }))
	}
	return r
}

// Handler serves the Prometheus text exposition.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}

// ObserveRequest counts one completed API request. An empty route is labelled
// "unmatched" so 404s share one series.
func (r *Registry) ObserveRequest(method, route string, status int, elapsed time.Duration) {
	if route == "" {
		route = "unmatched"
	}
	switch method {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
	default:
		method = "OTHER"
	}
	r.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	r.duration.WithLabelValues(method, route).Observe(elapsed.Seconds())
}
