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
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
)

// Options supplies live gauges. A nil callback leaves that gauge unregistered.
type Options struct {
	Height         func() uint64
	LastBlockTime  func() uint64
	Mempool        func() int
	Peers          func() int
	RetainedBlocks func() int
	// ClockSkewSeconds reports the measured clock skew and whether a sample
	// exists. ClockDegraded reports an unreachable or unsynchronised source.
	ClockSkewSeconds func() (float64, bool)
	ClockDegraded    func() bool
	ClockThresholds  func() (warn, unsafe float64)
}

// Registry owns the metrics for one node process.
type Registry struct {
	reg        *prometheus.Registry
	requests   *prometheus.CounterVec
	duration   *prometheus.HistogramVec
	rejections *prometheus.CounterVec
	storage    *prometheus.HistogramVec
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
		rejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "arne_mempool_rejected_total",
			Help: "Transactions rejected before entering the mempool, by stable reason code.",
		}, []string{"reason"}),
		storage: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "arne_storage_operation_duration_seconds",
			Help:    "Storage operation latency by operation name.",
			Buckets: prometheus.DefBuckets,
		}, []string{"op"}),
	}
	reg.MustRegister(r.requests, r.duration, r.rejections, r.storage)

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
	if opts.ClockSkewSeconds != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_clock_skew_seconds",
			Help: "Measured clock skew against the configured time source; 0 until a sample succeeds.",
		}, func() float64 {
			seconds, ok := opts.ClockSkewSeconds()
			if !ok {
				return 0
			}
			return seconds
		}))
	}
	if opts.ClockDegraded != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_clock_sync_degraded",
			Help: "1 when the time source is unreachable or unsynchronised, 0 otherwise.",
		}, func() float64 {
			if opts.ClockDegraded() {
				return 1
			}
			return 0
		}))
	}
	if opts.ClockThresholds != nil {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_clock_warn_seconds",
			Help: "Configured clock skew that logs a warning.",
		}, func() float64 {
			warn, _ := opts.ClockThresholds()
			return warn
		}))
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "arne_clock_unsafe_seconds",
			Help: "Configured clock skew that stops validator signing.",
		}, func() float64 {
			_, unsafe := opts.ClockThresholds()
			return unsafe
		}))
	}
	return r
}

// Handler serves the Prometheus text exposition. CometBFT registers its own
// metrics in the default registry, so the scrape merges that namespace in.
// Only the cometbft_ prefix is taken: the default registry also holds Go and
// process collectors that this registry already provides.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(prometheus.Gatherers{
		r.reg,
		prefixed{prometheus.DefaultGatherer, cometNamespace + "_"},
	}, promhttp.HandlerOpts{})
}

// cometNamespace is the namespace CometBFT's metrics are registered under.
const cometNamespace = "cometbft"

// prefixed keeps the families whose name starts with prefix.
type prefixed struct {
	g      prometheus.Gatherer
	prefix string
}

func (p prefixed) Gather() ([]*dto.MetricFamily, error) {
	families, err := p.g.Gather()
	kept := families[:0]
	for _, family := range families {
		if strings.HasPrefix(family.GetName(), p.prefix) {
			kept = append(kept, family)
		}
	}
	return kept, err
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

// Rejected counts a transaction refused before the mempool, by reason code.
func (r *Registry) Rejected(reason string) {
	if reason == "" {
		reason = "REJECTED"
	}
	r.rejections.WithLabelValues(reason).Inc()
}

// ObserveStorage records one storage operation's latency.
func (r *Registry) ObserveStorage(op string, d time.Duration) {
	if op == "" {
		op = "unknown"
	}
	r.storage.WithLabelValues(op).Observe(d.Seconds())
}
