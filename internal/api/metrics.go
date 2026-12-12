package api

import (
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// metrics is a dependency-free Prometheus registry: per-route request
// counts and latency histograms, plus Go runtime gauges. Labels use the
// route template (never the raw path) so cardinality stays bounded and no
// ids leak into series names.
type metrics struct {
	mu      sync.Mutex
	counts  map[string]int64
	buckets []float64
	hist    map[string][]int64
	sums    map[string]float64
}

var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func newMetrics() *metrics {
	return &metrics{counts: map[string]int64{}, buckets: durationBuckets, hist: map[string][]int64{}, sums: map[string]float64{}}
}

func (m *metrics) observe(method, route, status string, d time.Duration) {
	key := method + "|" + route + "|" + status
	secs := d.Seconds()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[key]++
	b := m.hist[key]
	if b == nil {
		b = make([]int64, len(m.buckets)+1)
		m.hist[key] = b
	}
	for i, bound := range m.buckets {
		if secs <= bound {
			b[i]++
		}
	}
	b[len(m.buckets)]++
	m.sums[key] += secs
}

func (m *metrics) middleware() gin.HandlerFunc {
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
		m.observe(c.Request.Method, route, strconv.Itoa(c.Writer.Status()), time.Since(start))
	}
}

func esc(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(s)
}

func (m *metrics) render() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	b.WriteString("# HELP herald_http_requests_total Total HTTP requests by route.\n# TYPE herald_http_requests_total counter\n")
	keys := make([]string, 0, len(m.counts))
	for k := range m.counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts := strings.Split(k, "|")
		fmt.Fprintf(&b, "herald_http_requests_total{method=%q,route=%q,status=%q} %d\n", esc(parts[0]), esc(parts[1]), esc(parts[2]), m.counts[k])
	}
	b.WriteString("# HELP herald_http_request_duration_seconds HTTP request latency.\n# TYPE herald_http_request_duration_seconds histogram\n")
	for _, k := range keys {
		parts := strings.Split(k, "|")
		labels := fmt.Sprintf("method=%q,route=%q,status=%q", esc(parts[0]), esc(parts[1]), esc(parts[2]))
		h := m.hist[k]
		cum := int64(0)
		for i, bound := range m.buckets {
			cum += h[i]
			fmt.Fprintf(&b, "herald_http_request_duration_seconds_bucket{%s,le=%q} %d\n", labels, strconv.FormatFloat(bound, 'g', -1, 64), cum)
		}
		fmt.Fprintf(&b, "herald_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, m.counts[k])
		fmt.Fprintf(&b, "herald_http_request_duration_seconds_sum{%s} %v\n", labels, m.sums[k])
		fmt.Fprintf(&b, "herald_http_request_duration_seconds_count{%s} %d\n", labels, m.counts[k])
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	fmt.Fprintf(&b, "# HELP go_goroutines Current goroutines.\n# TYPE go_goroutines gauge\ngo_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&b, "# HELP go_memstats_alloc_bytes Allocated heap bytes.\n# TYPE go_memstats_alloc_bytes gauge\ngo_memstats_alloc_bytes %d\n", mem.Alloc)
	return b.String()
}

func (m *metrics) handler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(m.render()))
	}
}
