package api

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/store"
)

// metricKey is one HTTP route series. A struct key (not a concatenated
// string) keeps label values unambiguous whatever route templates do.
type metricKey struct {
	method string
	route  string
	status int
}

type providerKey struct {
	provider string
	outcome  string
}

// providerOutcomes is the bounded outcome label set for
// herald_provider_attempts_total (see outbox.ProviderObserver).
var providerOutcomes = map[string]bool{
	"sent":            true,
	"transient_error": true,
	"permanent_error": true,
	"suppressed":      true,
}

const queueCacheTTL = 5 * time.Second

// Metrics is a dependency-free Prometheus registry: per-route request
// counts and latency histograms, provider attempt counters/durations,
// queue depth/age gauges and DB pool gauges, plus Go runtime gauges.
// Labels use the route template (never the raw path) and bounded label
// sets only, so cardinality stays bounded and no ids leak into series.
// Bounded security metric label sets so cardinality stays strictly fixed.
var authFailureReasons = map[string]bool{
	"missing_credentials":    true,
	"invalid_key":            true,
	"expired_key":            true,
	"cidr_denied":            true,
	"invalid_session":        true,
	"invalid_csrf":           true,
	"invalid_login":          true,
	"invalid_operator_token": true,
	"invalid_callback_auth":  true,
}

var rateLimitSurfaces = map[string]bool{
	"api_key":        true,
	"project":        true,
	"session":        true,
	"callback":       true,
	"login":          true,
	"bootstrap":      true,
	"account":        true,
	"invite":         true,
	"operator_audit": true,
}

type Metrics struct {
	mu                  sync.Mutex
	counts              map[metricKey]int64
	buckets             []float64
	hist                map[metricKey][]int64
	sums                map[metricKey]float64
	providerAttempts    map[providerKey]int64
	providerHist        map[string][]int64
	providerSums        map[string]float64
	providerCounts      map[string]int64
	authFailures        map[string]int64
	rateLimitRejections map[string]int64

	st *store.Store

	queueMu    sync.Mutex
	queueCache []store.QueueMetric
	queueAt    time.Time
}

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// NewMetrics builds an empty registry. cmd/herald shares one between
// the HTTP /metrics handler and the outbox worker's provider observer.
func NewMetrics() *Metrics {
	return &Metrics{
		counts:              map[metricKey]int64{},
		buckets:             durationBuckets,
		hist:                map[metricKey][]int64{},
		sums:                map[metricKey]float64{},
		providerAttempts:    map[providerKey]int64{},
		providerHist:        map[string][]int64{},
		providerSums:        map[string]float64{},
		providerCounts:      map[string]int64{},
		authFailures:        map[string]int64{},
		rateLimitRejections: map[string]int64{},
	}
}

// RecordAuthFailure increments herald_auth_failures_total for a bounded reason label.
func (m *Metrics) RecordAuthFailure(reason string) {
	if m == nil || !authFailureReasons[reason] {
		return
	}
	m.mu.Lock()
	m.authFailures[reason]++
	m.mu.Unlock()
}

// RecordRateLimitRejection increments herald_rate_limit_rejections_total for a bounded surface label.
func (m *Metrics) RecordRateLimitRejection(surface string) {
	if m == nil || !rateLimitSurfaces[surface] {
		return
	}
	m.mu.Lock()
	m.rateLimitRejections[surface]++
	m.mu.Unlock()
}

func newMetrics() *Metrics { return NewMetrics() }

// setStore attaches the store queue/pool gauges read from. Called by
// New before the registry serves; a nil store renders zero gauges.
func (m *Metrics) setStore(st *store.Store) { m.st = st }

// observe records one HTTP request. The histogram stores per-bucket
// (non-cumulative) counts; render cumulates them.
func (m *Metrics) observe(method, route string, status int, d time.Duration) {
	key := metricKey{method: method, route: route, status: status}
	secs := d.Seconds()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[key]++
	b := m.hist[key]
	if b == nil {
		b = make([]int64, len(m.buckets)+1)
		m.hist[key] = b
	}
	b[bucketFor(m.buckets, secs)]++
	m.sums[key] += secs
}

// bucketFor returns the slot index for secs: the first finite bucket
// whose bound is >= secs, else the trailing +Inf slot.
func bucketFor(bounds []float64, secs float64) int {
	for i, bound := range bounds {
		if secs <= bound {
			return i
		}
	}
	return len(bounds)
}

// ObserveProviderAttempt implements outbox.ProviderObserver: one call
// per provider handoff attempt. Unknown outcomes are dropped so the
// label set stays bounded.
func (m *Metrics) ObserveProviderAttempt(providerName, outcome string, d time.Duration) {
	if !providerOutcomes[outcome] {
		return
	}
	secs := d.Seconds()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providerAttempts[providerKey{provider: providerName, outcome: outcome}]++
	m.providerCounts[providerName]++
	b := m.providerHist[providerName]
	if b == nil {
		b = make([]int64, len(m.buckets)+1)
		m.providerHist[providerName] = b
	}
	b[bucketFor(m.buckets, secs)]++
	m.providerSums[providerName] += secs
}

func (m *Metrics) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if c.FullPath() == "/metrics" {
			return
		}
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		m.observe(c.Request.Method, route, c.Writer.Status(), time.Since(start))
	}
}

func esc(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(s)
}

// queueMetrics returns the cached queue snapshot, refreshing it when
// the cache is older than queueCacheTTL. The queue lock is separate
// from mu and held across the refresh so concurrent scrapes coalesce
// into one query instead of stampeding.
func (m *Metrics) queueMetrics(ctx context.Context) []store.QueueMetric {
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	if m.queueCache != nil && time.Since(m.queueAt) < queueCacheTTL {
		return append([]store.QueueMetric(nil), m.queueCache...)
	}
	if m.st == nil {
		return zeroQueueMetrics()
	}
	got, err := m.st.QueueMetrics(ctx)
	if err != nil {
		// Serve the last good snapshot (or zeroes) and retry next TTL.
		m.queueAt = time.Now()
		if m.queueCache != nil {
			return append([]store.QueueMetric(nil), m.queueCache...)
		}
		m.queueCache = zeroQueueMetrics()
		return append([]store.QueueMetric(nil), m.queueCache...)
	}
	m.queueCache = got
	m.queueAt = time.Now()
	return append([]store.QueueMetric(nil), got...)
}

func zeroQueueMetrics() []store.QueueMetric {
	return []store.QueueMetric{
		{Channel: "email"},
		{Channel: "webhook"},
		{Channel: "sms"},
		{Channel: "push"},
		{Channel: "voice"},
	}
}

// snapshot is the render-time copy of every in-memory series, taken
// under mu so formatting never holds the lock.
type metricsSnapshot struct {
	counts              map[metricKey]int64
	hist                map[metricKey][]int64
	sums                map[metricKey]float64
	providerAttempts    map[providerKey]int64
	providerHist        map[string][]int64
	providerSums        map[string]float64
	providerCounts      map[string]int64
	authFailures        map[string]int64
	rateLimitRejections map[string]int64
}

func (m *Metrics) snapshot() metricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := metricsSnapshot{
		counts:              make(map[metricKey]int64, len(m.counts)),
		hist:                make(map[metricKey][]int64, len(m.hist)),
		sums:                make(map[metricKey]float64, len(m.sums)),
		providerAttempts:    make(map[providerKey]int64, len(m.providerAttempts)),
		providerHist:        make(map[string][]int64, len(m.providerHist)),
		providerSums:        make(map[string]float64, len(m.providerSums)),
		providerCounts:      make(map[string]int64, len(m.providerCounts)),
		authFailures:        make(map[string]int64, len(m.authFailures)),
		rateLimitRejections: make(map[string]int64, len(m.rateLimitRejections)),
	}
	for k, v := range m.counts {
		snap.counts[k] = v
	}
	for k, v := range m.hist {
		snap.hist[k] = append([]int64(nil), v...)
	}
	for k, v := range m.sums {
		snap.sums[k] = v
	}
	for k, v := range m.providerAttempts {
		snap.providerAttempts[k] = v
	}
	for k, v := range m.providerHist {
		snap.providerHist[k] = append([]int64(nil), v...)
	}
	for k, v := range m.providerSums {
		snap.providerSums[k] = v
	}
	for k, v := range m.providerCounts {
		snap.providerCounts[k] = v
	}
	for k, v := range m.authFailures {
		snap.authFailures[k] = v
	}
	for k, v := range m.rateLimitRejections {
		snap.rateLimitRejections[k] = v
	}
	return snap
}

func (m *Metrics) render(ctx context.Context) string {
	// Queue depths (cached, DB-backed) and the pool stat are fetched
	// outside mu; the in-memory series are snapshotted under mu and
	// formatted after it is released.
	queue := m.queueMetrics(ctx)
	var pool store.PoolStat
	if m.st != nil {
		pool = m.st.PoolStat()
	}
	snap := m.snapshot()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	goroutines := runtime.NumGoroutine()

	var b strings.Builder
	b.WriteString("# HELP herald_http_requests_total Total HTTP requests by route.\n# TYPE herald_http_requests_total counter\n")
	keys := make([]metricKey, 0, len(snap.counts))
	for k := range snap.counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].method != keys[j].method {
			return keys[i].method < keys[j].method
		}
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		return keys[i].status < keys[j].status
	})
	for _, k := range keys {
		fmt.Fprintf(&b, "herald_http_requests_total{method=%q,route=%q,status=%q} %d\n", esc(k.method), esc(k.route), strconv.Itoa(k.status), snap.counts[k])
	}
	b.WriteString("# HELP herald_http_request_duration_seconds HTTP request latency.\n# TYPE herald_http_request_duration_seconds histogram\n")
	for _, k := range keys {
		labels := fmt.Sprintf("method=%q,route=%q,status=%q", esc(k.method), esc(k.route), strconv.Itoa(k.status))
		writeHistogram(&b, "herald_http_request_duration_seconds", labels, snap.hist[k], m.buckets, snap.counts[k], snap.sums[k])
	}

	b.WriteString("# HELP herald_queue_depth Pending rows per channel queue.\n# TYPE herald_queue_depth gauge\n")
	for _, q := range queue {
		fmt.Fprintf(&b, "herald_queue_depth{channel=%q} %d\n", esc(q.Channel), q.Depth)
	}
	b.WriteString("# HELP herald_queue_oldest_age_seconds Age of the oldest pending row per channel queue.\n# TYPE herald_queue_oldest_age_seconds gauge\n")
	for _, q := range queue {
		fmt.Fprintf(&b, "herald_queue_oldest_age_seconds{channel=%q} %v\n", esc(q.Channel), q.OldestAgeSeconds)
	}

	b.WriteString("# HELP herald_provider_attempts_total Provider handoff attempts by outcome.\n# TYPE herald_provider_attempts_total counter\n")
	pkeys := make([]providerKey, 0, len(snap.providerAttempts))
	for k := range snap.providerAttempts {
		pkeys = append(pkeys, k)
	}
	sort.Slice(pkeys, func(i, j int) bool {
		if pkeys[i].provider != pkeys[j].provider {
			return pkeys[i].provider < pkeys[j].provider
		}
		return pkeys[i].outcome < pkeys[j].outcome
	})
	for _, k := range pkeys {
		fmt.Fprintf(&b, "herald_provider_attempts_total{provider=%q,outcome=%q} %d\n", esc(k.provider), esc(k.outcome), snap.providerAttempts[k])
	}
	b.WriteString("# HELP herald_provider_send_duration_seconds Provider handoff latency.\n# TYPE herald_provider_send_duration_seconds histogram\n")
	pnames := make([]string, 0, len(snap.providerCounts))
	for name := range snap.providerCounts {
		pnames = append(pnames, name)
	}
	sort.Strings(pnames)
	for _, name := range pnames {
		labels := fmt.Sprintf("provider=%q", esc(name))
		writeHistogram(&b, "herald_provider_send_duration_seconds", labels, snap.providerHist[name], m.buckets, snap.providerCounts[name], snap.providerSums[name])
	}

	b.WriteString("# HELP herald_db_pool_conns pgxpool connections by state.\n# TYPE herald_db_pool_conns gauge\n")
	fmt.Fprintf(&b, "herald_db_pool_conns{state=\"total\"} %d\n", pool.TotalConns)
	fmt.Fprintf(&b, "herald_db_pool_conns{state=\"idle\"} %d\n", pool.IdleConns)
	fmt.Fprintf(&b, "herald_db_pool_conns{state=\"acquired\"} %d\n", pool.AcquiredConns)
	b.WriteString("# HELP herald_db_pool_max_conns pgxpool maximum connections.\n# TYPE herald_db_pool_max_conns gauge\n")
	fmt.Fprintf(&b, "herald_db_pool_max_conns %d\n", pool.MaxConns)
	b.WriteString("# HELP herald_db_pool_empty_acquire_total pgxpool acquires that found no idle connection.\n# TYPE herald_db_pool_empty_acquire_total counter\n")
	fmt.Fprintf(&b, "herald_db_pool_empty_acquire_total %d\n", pool.EmptyAcquireCount)

	// Egress telemetry is aggregate-only: no host or project labels, so
	// cardinality stays bounded regardless of tenant activity.
	eg := egress.SnapshotStats()
	b.WriteString("# HELP herald_egress_host_requests_total Total guarded outbound requests observed (aggregate, no host labels).\n# TYPE herald_egress_host_requests_total counter\n")
	fmt.Fprintf(&b, "herald_egress_host_requests_total %d\n", eg.Requests)
	b.WriteString("# HELP herald_egress_observed_hosts Bounded distinct external hostnames tracked across scopes.\n# TYPE herald_egress_observed_hosts gauge\n")
	fmt.Fprintf(&b, "herald_egress_observed_hosts %d\n", eg.Hosts)
	b.WriteString("# HELP herald_egress_scopes Number of tenant/instance egress scopes tracked.\n# TYPE herald_egress_scopes gauge\n")
	fmt.Fprintf(&b, "herald_egress_scopes %d\n", eg.Scopes)

	b.WriteString("# HELP herald_auth_failures_total Authentication and authorization failures by bounded reason.\n# TYPE herald_auth_failures_total counter\n")
	afKeys := make([]string, 0, len(snap.authFailures))
	for k := range snap.authFailures {
		afKeys = append(afKeys, k)
	}
	sort.Strings(afKeys)
	for _, k := range afKeys {
		fmt.Fprintf(&b, "herald_auth_failures_total{reason=%q} %d\n", esc(k), snap.authFailures[k])
	}
	b.WriteString("# HELP herald_rate_limit_rejections_total Rate limit rejections by bounded surface.\n# TYPE herald_rate_limit_rejections_total counter\n")
	rlKeys := make([]string, 0, len(snap.rateLimitRejections))
	for k := range snap.rateLimitRejections {
		rlKeys = append(rlKeys, k)
	}
	sort.Strings(rlKeys)
	for _, k := range rlKeys {
		fmt.Fprintf(&b, "herald_rate_limit_rejections_total{surface=%q} %d\n", esc(k), snap.rateLimitRejections[k])
	}
	b.WriteString("# HELP herald_ssrf_blocked_total Outbound destinations or redirects rejected by netguard.\n# TYPE herald_ssrf_blocked_total counter\n")
	fmt.Fprintf(&b, "herald_ssrf_blocked_total %d\n", netguard.BlockedCount())
	b.WriteString("# HELP herald_tls_handshakes_total TLS handshakes by post-quantum flag and negotiated key-exchange group.\n# TYPE herald_tls_handshakes_total counter\n")
	for _, hc := range pqc.HandshakeStats() {
		pqLabel := "false"
		if hc.PQ {
			pqLabel = "true"
		}
		fmt.Fprintf(&b, "herald_tls_handshakes_total{pq=%q,group=%q} %d\n", pqLabel, hc.Group, hc.Count)
	}

	fmt.Fprintf(&b, "# HELP go_goroutines Current goroutines.\n# TYPE go_goroutines gauge\ngo_goroutines %d\n", goroutines)
	fmt.Fprintf(&b, "# HELP go_memstats_alloc_bytes Allocated heap bytes.\n# TYPE go_memstats_alloc_bytes gauge\ngo_memstats_alloc_bytes %d\n", mem.Alloc)
	return b.String()
}

// writeHistogram renders per-bucket storage as cumulative Prometheus
// buckets: each finite bucket is the running sum up to that bound, so
// values are monotonically non-decreasing and never exceed count.
func writeHistogram(b *strings.Builder, name, labels string, hist []int64, bounds []float64, count int64, sum float64) {
	var cum int64
	for i, bound := range bounds {
		if i < len(hist) {
			cum += hist[i]
		}
		fmt.Fprintf(b, "%s_bucket{%s,le=%q} %d\n", name, labels, strconv.FormatFloat(bound, 'g', -1, 64), cum)
	}
	fmt.Fprintf(b, "%s_bucket{%s,le=\"+Inf\"} %d\n", name, labels, count)
	fmt.Fprintf(b, "%s_sum{%s} %v\n", name, labels, sum)
	fmt.Fprintf(b, "%s_count{%s} %d\n", name, labels, count)
}

func (m *Metrics) handler() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(m.render(ctx)))
	}
}
