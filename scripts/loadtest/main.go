// Command loadtest measures herald against the ROADMAP §7.4 performance
// targets (v1.0, 2 vCPU / 4 GB, Postgres on the same host):
//
//   - POST /v1/emails accept latency           p99 < 50 ms (provider excluded)
//   - sustained outbound throughput            100 messages/s (provider-bounded)
//   - POST /v1/inbound 1 MB message            p99 < 200 ms to 202
//   - webhook fan-out lag event -> first try   p95 < 5 s
//   - dashboard list views on a large emails   < 300 ms (see -list-seed)
//
// It is deliberately NOT part of `go test ./...` / `just check`: a full
// run takes minutes, needs a disposable Postgres, and seeds a large
// emails table. Like scripts/broadcast-load it creates its own scratch
// database (herald_load_<random>), migrates it, runs the production
// paths unchanged, and drops the database afterwards (-keep-db keeps
// it). HERALD_DATABASE_URL is read from the environment and never
// printed. See docs/load-testing.md for design, measured results, and
// limitations (including the seed-scale caveat for the 10M target).
//
// Run it (from the repo root, with the dev database up):
//
//	just db                                      # once, if Postgres is not up
//	set -a; . ./.env; set +a                   # exports HERALD_DATABASE_URL
//	just load-test                               # full run, defaults below
//	go run ./scripts/loadtest -list-seed 1000000 # 1M-row dashboard evidence
//	go run ./scripts/loadtest -only send,inbound -send-requests 200
//	                                           # seconds-long smoke
//
// Phases run against one in-process HTTP server (api.New over httptest,
// i.e. real loopback HTTP) and the production background workers:
//
//  1. send-accept: a short unmeasured warmup (pools/caches), then
//     -send-requests POST /v1/emails at -send-concurrency,
//     outbox workers NOT running, so no provider time is inside the
//     measurement — the sender domain gate, suppression check, and the
//     queued-row commit are. Latency is client-observed request time.
//  2. inbound: POST /v1/inbound (message/rfc822) with -inbound-size
//     byte messages, unique Message-ID and body per request (no dedup
//     shortcut), timed to the 202. Raw MIME is persisted before the
//     202 by the production accept path.
//  3. outbound: the production outbox workers (ClaimEmail SKIP LOCKED
//     claim, suppression recheck, DKIM signing for the seeded verified
//     domain) drain the queued rows to an in-process counting SMTP
//     sink on 127.0.0.1. Sustained rate is (n-1)/(last-first) sink
//     acceptances. -outbox-workers mirrors broadcast-load: production
//     serve runs one loop per process and extra loops (or replicas)
//     are safe by design; the flag states how many this run used.
//  4. webhook: one endpoint (loopback sink, private-allowlist guard)
//     subscribed to email.sent; -webhook-events events are recorded
//     through store.RecordEvent (the production fan-out transaction)
//     while the production webhook dispatcher (one goroutine per
//     -webhook-workers, each pinned to concurrency 1 so the flag counts goroutines exactly) delivers them.
//     Lag per delivery is attempts[0].At minus its duration, minus
//     the delivery's created_at — event commit to first attempt.
//  5. dashboard-list: -list-seed emails (+1 recipient each) are bulk
//     inserted with generate_series, ANALYZE runs, then the real
//     GET /v1/emails handler (list + status_counts) is timed on the
//     first page, a deep cursor page, a status filter, and a q search.
//     EXPLAIN ANALYZE for the underlying list/count queries is printed
//     as query-plan evidence (seq scan vs index walk at this scale).
//
// Every phase prints one stable KEY=VALUE RESULT line with n, errors,
// p50/p95/p99/max and a verdict against its §7.4 bound, plus a final
// SUMMARY. A missed bound is a finding, not a harness failure: the
// process exits non-zero only on harness/infrastructure errors,
// unless -strict is passed.
package main

import (
	"bufio"
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/api"
	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/outbox"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/webhook"
	"github.com/Dvorinka/herald/migrations"
)

type options struct {
	sendRequests       int
	sendConcurrency    int
	inboundRequests    int
	inboundConcurrency int
	inboundSize        int
	outboxWorkers      int
	webhookEvents      int
	webhookWorkers     int
	webhookConcurrency int
	listSeed           int
	listReps           int
	timeout            time.Duration
	keepDB             bool
	strict             bool
	only               string
}

func main() {
	var o options
	flag.IntVar(&o.sendRequests, "send-requests", 1500, "POST /v1/emails requests in the send-accept phase (also the default outbound drain size)")
	flag.IntVar(&o.sendConcurrency, "send-concurrency", 16, "concurrent send-accept requests")
	flag.IntVar(&o.inboundRequests, "inbound-requests", 200, "POST /v1/inbound requests")
	flag.IntVar(&o.inboundConcurrency, "inbound-concurrency", 8, "concurrent inbound requests")
	flag.IntVar(&o.inboundSize, "inbound-size", 1<<20, "inbound message size in bytes (ROADMAP target: 1 MB)")
	flag.IntVar(&o.outboxWorkers, "outbox-workers", 4, "concurrent outbox worker goroutines (production serve runs 1 per process; see docs/load-testing.md)")
	flag.IntVar(&o.webhookEvents, "webhook-events", 200, "events fanned out in the webhook phase")
	flag.IntVar(&o.webhookWorkers, "webhook-workers", 1, "concurrent webhook dispatcher goroutines (production default 8 per dispatcher)")
	flag.IntVar(&o.webhookConcurrency, "webhook-concurrency", 16, "concurrent event records in the webhook phase")
	flag.IntVar(&o.listSeed, "list-seed", 200000, "emails bulk-seeded for the dashboard-list phase (10M is the ROADMAP scale; see docs/load-testing.md)")
	flag.IntVar(&o.listReps, "list-reps", 20, "timed repetitions per dashboard-list subpath (after 3 warmups)")
	flag.DurationVar(&o.timeout, "timeout", 30*time.Minute, "overall deadline")
	flag.BoolVar(&o.keepDB, "keep-db", false, "keep the scratch database after the run")
	flag.BoolVar(&o.strict, "strict", false, "exit non-zero if any §7.4 target misses (default: report only)")
	flag.StringVar(&o.only, "only", "", "comma-separated phases to run: send,inbound,outbound,webhook,list (default: all)")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintf(os.Stderr, "loadtest: %v\n", err)
		os.Exit(1)
	}
}

func run(o options) error {
	if err := o.validate(); err != nil {
		return err
	}
	url := os.Getenv("HERALD_DATABASE_URL")
	if url == "" {
		return errors.New("HERALD_DATABASE_URL is not set (run `just db` and source .env; see the header of this file)")
	}
	phaseNames := o.phases()
	phases := make(map[string]bool, len(phaseNames))
	for _, p := range phaseNames {
		phases[p] = true
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()

	fmt.Printf("machine=host=%s goos=%s goarch=%s numcpu=%d gomaxprocs=%d memtotal=%s\n",
		hostname(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0), memTotal())
	fmt.Printf("config send=%d/%d inbound=%d/%dsize=%d outbox_workers=%d webhook=%d/%d list_seed=%d phases=%s\n",
		o.sendRequests, o.sendConcurrency, o.inboundRequests, o.inboundConcurrency, o.inboundSize,
		o.outboxWorkers, o.webhookEvents, o.webhookWorkers, o.listSeed, strings.Join(phaseNames, ","))

	pool, cleanup, err := scratchDB(ctx, url, o.keepDB)
	if err != nil {
		return err
	}
	defer cleanup()
	var pgVersion string
	_ = pool.QueryRow(ctx, `SHOW server_version`).Scan(&pgVersion)
	fmt.Printf("postgres_version=%s\n", pgVersion)

	st := store.New(pool)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	proj, _, key, err := st.CreateProject(ctx, "loadtest", "Load Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		return err
	}
	// Verified sending domain with a real DKIM key, so the outbound
	// phase pays production signing cost (broadcast-load's pattern).
	priv, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	sealed, err := secret.Seal(secret.Key{}, keyPEM)
	if err != nil {
		return err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return err
	}
	pub := base64.StdEncoding.EncodeToString(pubDER)
	dom, err := st.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, sealed, &pub)
	if err != nil {
		return err
	}
	if err := st.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		return err
	}
	if err := st.EnsureEventPartitions(ctx, time.Now()); err != nil {
		return err
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		return err
	}
	engine := api.New(api.Deps{
		Log: log, DB: pool, Store: st, SecretKey: secret.Key{},
		OutboundProvider: "smtp", WebhookGuard: guard,
		// Rate limits left at zero (disabled): the harness measures
		// the accept path itself, not an operator's throttle. A
		// production instance's per-key limit is configurable; see
		// docs/load-testing.md.
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	verdicts := &verdictLog{}
	hc := httpClient(o.sendConcurrency + o.inboundConcurrency)

	sentViaHTTP := 0
	if phases["send"] {
		n, pass, err := phaseSend(ctx, srv.URL, key, o, hc)
		if err != nil {
			return err
		}
		sentViaHTTP = n
		verdicts.add(verdictSend, pass)
	}
	if phases["inbound"] {
		verdicts.add(verdictInbound, phaseInbound(ctx, srv.URL, key, o, hc))
	}
	if phases["outbound"] {
		ok := phaseOutbound(ctx, pool, st, proj.ID, sentViaHTTP, o, log)
		verdicts.add(verdictOutbound, ok)
	}
	if phases["webhook"] {
		ok, err := phaseWebhook(ctx, pool, st, proj.ID, o, log, guard)
		if err != nil {
			return err
		}
		verdicts.add(verdictWebhook, ok)
	}
	if phases["list"] {
		ok, err := phaseList(ctx, pool, srv.URL, key, proj.ID, o, hc)
		if err != nil {
			return err
		}
		verdicts.add(verdictList, ok)
	}

	fmt.Printf("SUMMARY wall=%s strict=%v verdicts=%s\n", time.Since(started).Round(time.Second), o.strict, verdicts.summary())
	if o.strict && !verdicts.allPass() {
		return errors.New("a §7.4 target missed (see RESULT lines above; -strict exits non-zero)")
	}
	return nil
}

func (o options) validate() error {
	if o.sendRequests < 1 || o.sendConcurrency < 1 || o.inboundRequests < 1 || o.inboundConcurrency < 1 ||
		o.outboxWorkers < 1 || o.webhookEvents < 1 || o.webhookWorkers < 1 || o.webhookConcurrency < 1 ||
		o.listSeed < 1000 || o.listReps < 1 || o.inboundSize < 1024 {
		return errors.New("invalid flags: counts and list-seed must be positive (list-seed >= 1000, inbound-size >= 1024)")
	}
	for _, p := range o.phases() {
		switch p {
		case "send", "inbound", "outbound", "webhook", "list":
		default:
			return fmt.Errorf("unknown phase %q in -only (want send,inbound,outbound,webhook,list)", p)
		}
	}
	return nil
}

func (o options) phases() []string {
	if strings.TrimSpace(o.only) == "" {
		return []string{"send", "inbound", "outbound", "webhook", "list"}
	}
	parts := strings.Split(o.only, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// --- verdict bookkeeping ---------------------------------------------------

const (
	verdictSend     = "send-accept-p99<50ms"
	verdictOutbound = "outbound>=100/s"
	verdictInbound  = "inbound1MB-p99<200ms"
	verdictWebhook  = "webhook-p95<5s"
	verdictList     = "dashboard-list<300ms"
)

type verdictLog struct {
	mu sync.Mutex
	m  map[string]bool
}

func (v *verdictLog) add(name string, ok bool) {
	if v.m == nil {
		v.m = map[string]bool{}
	}
	v.mu.Lock()
	v.m[name] = ok
	v.mu.Unlock()
}

func (v *verdictLog) allPass() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, ok := range v.m {
		if !ok {
			return false
		}
	}
	return len(v.m) > 0
}

func (v *verdictLog) summary() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	names := make([]string, 0, len(v.m))
	for n := range v.m {
		names = append(names, n)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, n := range names {
		verdict := "MISS"
		if v.m[n] {
			verdict = "PASS"
		}
		parts = append(parts, n+"="+verdict)
	}
	return strings.Join(parts, " ")
}

// --- percentiles -----------------------------------------------------------

type stats struct {
	n      int
	errors int
	sorted []time.Duration
}

func (s *stats) add(d time.Duration) {
	s.sorted = append(s.sorted, d)
	s.n++
}

func (s *stats) percentile(p float64) time.Duration {
	if len(s.sorted) == 0 {
		return 0
	}
	sorted := append([]time.Duration{}, s.sorted...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	s.sorted = sorted
	i := int(p/100*float64(len(sorted)) + 0.999999) // nearest-rank ceiling
	if i < 1 {
		i = 1
	}
	if i > len(sorted) {
		i = len(sorted)
	}
	return sorted[i-1]
}

func (s *stats) max() time.Duration {
	if len(s.sorted) == 0 {
		return 0
	}
	return s.sorted[len(s.sorted)-1]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond)) }

func resultLine(phase, target string, s *stats, pass bool) {
	verdict := "MISS"
	if pass {
		verdict = "PASS"
	}
	fmt.Printf("RESULT phase=%s target=%q n=%d errors=%d p50=%s p95=%s p99=%s max=%s verdict=%s\n",
		phase, target, s.n, s.errors, ms(s.percentile(50)), ms(s.percentile(95)), ms(s.percentile(99)), ms(s.max()), verdict)
}

// --- shared helpers --------------------------------------------------------

func hostname() string {
	h, _ := os.Hostname()
	return h
}

func memTotal() string {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return "unknown"
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			return strings.Join(strings.Fields(line)[1:3], " ")
		}
	}
	return "unknown"
}

func httpClient(concurrency int) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = concurrency * 2
	tr.MaxIdleConnsPerHost = concurrency * 2
	tr.MaxConnsPerHost = concurrency * 2
	return &http.Client{Transport: tr}
}

// scratchDB mirrors scripts/broadcast-load: a migrated database named
// herald_load_<12 hex> on the same server HERALD_DATABASE_URL points at.
func scratchDB(ctx context.Context, url string, keep bool) (*pgxpool.Pool, func(), error) {
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to HERALD_DATABASE_URL: %w", err)
	}
	b := make([]byte, 6)
	if _, err := cryptorand.Read(b); err != nil {
		return nil, nil, err
	}
	name := "herald_load_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		_ = admin.Close(ctx)
		return nil, nil, fmt.Errorf("create scratch database: %w", err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, nil, err
	}
	cfg.ConnConfig.Database = name
	cfg.MaxConns = 64
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	prov, err := migrations.Provider(pool)
	if err != nil {
		return nil, nil, err
	}
	if _, err := prov.Up(ctx); err != nil {
		return nil, nil, fmt.Errorf("migrate up: %w", err)
	}
	_ = prov.Close()
	cleanup := func() {
		pool.Close()
		if keep {
			fmt.Printf("scratch database kept: %s (drop with: DROP DATABASE %q WITH (FORCE))\n", name, name)
			_ = admin.Close(ctx)
			return
		}
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			fmt.Fprintf(os.Stderr, "loadtest: drop scratch database %s: %v\n", name, err)
		}
		_ = admin.Close(ctx)
	}
	return pool, cleanup, nil
}

// --- phase 1: send-accept --------------------------------------------------

// phaseSend posts -send-requests emails over real HTTP with the outbox
// workers stopped, so provider time cannot enter the measurement. The
// returned count is how many rows were accepted (the outbound phase's
// default drain size).
func phaseSend(ctx context.Context, base, key string, o options, hc *http.Client) (int, bool, error) {
	// Unmeasured warmup (25 posts): connection pools, planner caches,
	// and Postgres buffer warm-up are not the steady-state accept path
	// §7.4 budgets. Warmup rows are real queued emails; they are not
	// counted in the phase total (the outbound phase recounts queued
	// rows in the database).
	for i := -25; i < 0; i++ {
		body, _ := json.Marshal(map[string]any{
			"from": "Load Test <sender@example.com>", "to": []string{fmt.Sprintf("warmup%d@example.net", i)},
			"subject": "loadtest warmup", "text": "warmup",
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/emails", bytes.NewReader(body))
		if err != nil {
			break
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		if resp, err := hc.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	start := time.Now()
	var ticket atomic.Int64
	var mu sync.Mutex
	s := &stats{}
	statuses := map[int]int{}
	var wg sync.WaitGroup
	for range o.sendConcurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(ticket.Add(1) - 1)
				if i >= o.sendRequests {
					return
				}
				body, _ := json.Marshal(map[string]any{
					"from":    "Load Test <sender@example.com>",
					"to":      []string{fmt.Sprintf("user%d@example.net", i)},
					"subject": fmt.Sprintf("loadtest send %d", i),
					"text":    "loadtest accept-path probe",
				})
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/emails", bytes.NewReader(body))
				if err != nil {
					mu.Lock()
					s.errors++
					mu.Unlock()
					continue
				}
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "application/json")
				t0 := time.Now()
				resp, err := hc.Do(req)
				d := time.Since(t0)
				mu.Lock()
				if err != nil {
					s.errors++
				} else {
					statuses[resp.StatusCode]++
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
						s.add(d)
					} else {
						s.errors++
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	pass := s.errors == 0 && s.percentile(99) < 50*time.Millisecond
	resultLine("send-accept", "p99<50ms", s, pass)
	fmt.Printf("DETAIL phase=send-accept statuses=%v wall=%s rate=%.0f/s\n", statuses, time.Since(start).Round(time.Millisecond), rate(s.n, time.Since(start)))
	return s.n, pass, nil
}

// --- phase 2: inbound ------------------------------------------------------

func inboundMessage(i, size int) []byte {
	head := fmt.Sprintf("From: Sender %d <sender%d@example.com>\r\nTo: inbox@example.net\r\nSubject: loadtest inbound %d\r\nMessage-ID: <loadtest-%d@loadtest.local>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n", i, i, i, i)
	line := fmt.Sprintf("loadtest inbound body line for message %d %s\r\n", i, strings.Repeat("x", 40))
	var b strings.Builder
	b.WriteString(head)
	for b.Len() < size-len(line) {
		b.WriteString(line)
	}
	for b.Len() < size {
		b.WriteByte('x')
	}
	return []byte(b.String()[:size])
}

func phaseInbound(ctx context.Context, base, key string, o options, hc *http.Client) bool {
	for i := -5; i < 0; i++ { // unmeasured warmup, as in phaseSend
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/inbound", bytes.NewReader(inboundMessage(1000000+i, o.inboundSize)))
		if err != nil {
			break
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", "inbox@example.net")
		if resp, err := hc.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	start := time.Now()
	var ticket atomic.Int64
	var mu sync.Mutex
	s := &stats{}
	statuses := map[int]int{}
	var wg sync.WaitGroup
	for range o.inboundConcurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(ticket.Add(1) - 1)
				if i >= o.inboundRequests {
					return
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/inbound", bytes.NewReader(inboundMessage(i, o.inboundSize)))
				if err != nil {
					mu.Lock()
					s.errors++
					mu.Unlock()
					continue
				}
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "message/rfc822")
				req.Header.Set("X-Herald-Rcpt-To", "inbox@example.net")
				t0 := time.Now()
				resp, err := hc.Do(req)
				d := time.Since(t0)
				mu.Lock()
				if err != nil {
					s.errors++
				} else {
					statuses[resp.StatusCode]++
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusAccepted {
						s.add(d)
					} else {
						s.errors++
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	pass := s.errors == 0 && s.percentile(99) < 200*time.Millisecond
	resultLine("inbound", "1MB p99<200ms to 202", s, pass)
	fmt.Printf("DETAIL phase=inbound statuses=%v wall=%s bytes_each=%d\n", statuses, time.Since(start).Round(time.Millisecond), o.inboundSize)
	return pass
}

// --- phase 3: outbound throughput ------------------------------------------

type sink struct {
	host string
	port int
	ln   net.Listener
	mu   sync.Mutex
	at   []time.Time
}

func (s *sink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.at)
}

func (s *sink) times() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time{}, s.at...)
}

func startSink() (*sink, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &sink{ln: ln}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	fmt.Sscanf(portStr, "%d", &s.port)
	s.host = "127.0.0.1"
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s, nil
}

func (s *sink) close() { _ = s.ln.Close() }

func (s *sink) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	write := func(format string, args ...any) { _, _ = fmt.Fprintf(conn, format+"\r\n", args...) }
	write("220 sink.test ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			write("250-sink.test\r\n250 OK")
		case strings.HasPrefix(upper, "AUTH"):
			write("235 OK")
		case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"), upper == "RSET":
			write("250 OK")
		case upper == "DATA":
			write("354 End data with <CR><LF>.<CR><LF>")
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
			}
			s.mu.Lock()
			s.at = append(s.at, time.Now())
			n := len(s.at)
			s.mu.Unlock()
			write("250 2.0.0 Ok: queued as sink-%d", n)
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("502 unsupported")
		}
	}
}

func phaseOutbound(ctx context.Context, pool *pgxpool.Pool, st *store.Store, projectID string, sentViaHTTP int, o options, log *slog.Logger) bool {
	queued := sentViaHTTP
	if queued == 0 {
		// No HTTP send phase ran (e.g. -only outbound): seed the drain
		// through the same store create path, unmeasured.
		text := "loadtest drain probe"
		for i := range o.sendRequests {
			if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
				ProjectID: projectID, Sender: "sender@example.com", Subject: fmt.Sprintf("loadtest drain %d", i),
				Text: &text, To: []string{fmt.Sprintf("drain-user%d@example.net", i)},
			}); err != nil {
				fmt.Printf("RESULT phase=outbound error=%q verdict=MISS\n", err.Error())
				return false
			}
		}
		queued = o.sendRequests
	}
	var inDB int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status IN ('queued','scheduled')`, projectID).Scan(&inDB); err != nil {
		fmt.Printf("RESULT phase=outbound error=%q verdict=MISS\n", err.Error())
		return false
	}
	if inDB > queued {
		queued = inDB
	}

	sink, err := startSink()
	if err != nil {
		fmt.Printf("RESULT phase=outbound error=%q verdict=MISS\n", err.Error())
		return false
	}
	defer sink.close()
	smtp, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		fmt.Printf("RESULT phase=outbound error=%q verdict=MISS\n", err.Error())
		return false
	}
	workersCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	for range o.outboxWorkers {
		go outbox.NewWorker(st, smtp, log, secret.Key{}, "", "").Run(workersCtx)
	}
	start := time.Now()
	deadline := time.NewTimer(10 * time.Minute)
	defer deadline.Stop()
loop:
	for {
		if sink.count() >= queued {
			break
		}
		select {
		case <-ctx.Done():
			break loop
		case <-deadline.C:
			break loop
		case <-time.After(200 * time.Millisecond):
		}
	}
	cancel() // stop workers before later phases read the tables
	wall := time.Since(start)
	at := sink.times()
	sustained := 0.0
	span := time.Duration(0)
	if len(at) >= 2 {
		span = at[len(at)-1].Sub(at[0])
		if span > 0 {
			sustained = float64(len(at)-1) / span.Seconds()
		}
	}
	// Steady window: discard the first 10% (claim ramp) when the run
	// is long enough to have one.
	steady := sustained
	if len(at) >= 100 {
		k := len(at) / 10
		span = at[len(at)-1].Sub(at[k])
		if span > 0 {
			steady = float64(len(at)-1-k) / span.Seconds()
		}
	}
	pass := len(at) >= queued && steady >= 100
	verdict := "MISS"
	if pass {
		verdict = "PASS"
	}
	fmt.Printf("RESULT phase=outbound target=\">=100/s\" queued=%d sink=%d workers=%d sustained=%.1f/s steady=%.1f/s drain=%s verdict=%s\n",
		queued, len(at), o.outboxWorkers, sustained, steady, wall.Round(time.Millisecond), verdict)
	// Errors inside the drain (failed rows) count against the verdict.
	var failed int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1 AND status IN ('failed','suppressed') AND created_at >= $2`, projectID, start.Add(-time.Minute)).Scan(&failed)
	fmt.Printf("DETAIL phase=outbound failed_or_suppressed_since_start=%d first_to_last_span=%s\n", failed, span.Round(time.Millisecond))
	return pass && failed == 0
}

// --- phase 4: webhook fan-out lag ------------------------------------------

type landing struct {
	At  time.Time `json:"at"`
	Dur int64     `json:"duration_ms"`
}

func phaseWebhook(ctx context.Context, pool *pgxpool.Pool, st *store.Store, projectID string, o options, log *slog.Logger, guard *netguard.Guard) (bool, error) {
	var sinkMu sync.Mutex
	sinkHits := map[string]time.Time{}
	sinkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		sinkMu.Lock()
		if _, seen := sinkHits[r.Header.Get("webhook-id")]; !seen {
			sinkHits[r.Header.Get("webhook-id")] = time.Now()
		}
		sinkMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer sinkSrv.Close()

	sec := "whsec_" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	sealed, err := secret.Seal(secret.Key{}, []byte(sec))
	if err != nil {
		return false, err
	}
	ep, err := st.CreateWebhookEndpoint(ctx, projectID, sinkSrv.URL, "loadtest", []string{"email.sent"}, nil, sealed)
	if err != nil {
		return false, err
	}
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for range o.webhookWorkers {
		go webhook.NewDispatcher(st, log, secret.Key{}, guard, webhook.WithConcurrency(1)).Run(dctx)
	}

	var ticket atomic.Int64
	var mu sync.Mutex
	fireErrors := 0
	var wg sync.WaitGroup
	for range o.webhookConcurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(ticket.Add(1) - 1)
				if i >= o.webhookEvents {
					return
				}
				if _, err := st.RecordEvent(ctx, projectID, "email.sent", "email", fmt.Sprintf("em_loadtest_%d", i), map[string]any{"loadtest": i}); err != nil {
					mu.Lock()
					fireErrors++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	deadline := time.Now().Add(2 * time.Minute)
	for {
		var delivered int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND status = 'delivered'`, ep.ID).Scan(&delivered); err != nil {
			return false, err
		}
		if delivered >= o.webhookEvents || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	cancel()

	rows, err := pool.Query(ctx, `SELECT attempts, created_at FROM webhook_deliveries WHERE endpoint_id = $1 AND event_type = 'email.sent' ORDER BY created_at`, ep.ID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	s := &stats{errors: fireErrors}
	for rows.Next() {
		var raw []byte
		var created time.Time
		if err := rows.Scan(&raw, &created); err != nil {
			return false, err
		}
		var attempts []landing
		if err := json.Unmarshal(raw, &attempts); err != nil || len(attempts) == 0 {
			s.errors++
			continue
		}
		firstAttempt := attempts[0].At.Add(-time.Duration(attempts[0].Dur) * time.Millisecond)
		s.add(firstAttempt.Sub(created))
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	pass := s.errors == 0 && s.n == o.webhookEvents && s.percentile(95) < 5*time.Second
	resultLine("webhook", "event->first-attempt p95<5s", s, pass)
	sinkMu.Lock()
	hits := len(sinkHits)
	sinkMu.Unlock()
	fmt.Printf("DETAIL phase=webhook endpoint=%s sink_first_hits=%d dispatcher_workers=%d\n", ep.ID, hits, o.webhookWorkers)
	return pass, nil
}

// --- phase 5: dashboard list at seed scale ---------------------------------

const seedID = `'em_seed_' || lpad(g::text, 10, '0')`

func phaseList(ctx context.Context, pool *pgxpool.Pool, base, key, projectID string, o options, hc *http.Client) (bool, error) {
	start := time.Now()
	const chunk = 100000
	for lo := 1; lo <= o.listSeed; lo += chunk {
		hi := lo + chunk - 1
		if hi > o.listSeed {
			hi = o.listSeed
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO emails (id, message_id, project_id, status, mode, sender, subject, text, headers, tags, attachments, attempts, created_at, updated_at, sent_at)
			SELECT `+seedID+`,
			       '<seed-' || g || '@loadtest.local>',
			       $1,
			       CASE WHEN g % 20 = 0 THEN 'bounced' WHEN g % 20 = 1 THEN 'delivered' ELSE 'sent' END,
			       'live',
			       'Sender <sender@example.com>',
			       'seed-' || g || ' loadtest subject',
			       'seed body ' || g,
			       '{}'::jsonb,
			       jsonb_build_object('campaign', 'seed-' || (g % 10)),
			       '[]'::jsonb,
			       1,
			       now() - (g % 31536000) * interval '1 second',
			       now() - (g % 31536000) * interval '1 second',
			       CASE WHEN g % 20 = 0 THEN NULL ELSE now() - (g % 31536000) * interval '1 second' + interval '5 seconds' END
			FROM generate_series($2::int, $3::int) AS g`, projectID, lo, hi); err != nil {
			return false, fmt.Errorf("seed emails %d-%d: %w", lo, hi, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO email_recipients (email_id, kind, address, status)
			SELECT `+seedID+`, 'to', 'user' || g || '@example.net',
			       CASE WHEN g % 20 = 0 THEN 'bounced' ELSE 'sent' END
			FROM generate_series($1::int, $2::int) AS g`, lo, hi); err != nil {
			return false, fmt.Errorf("seed recipients %d-%d: %w", lo, hi, err)
		}
	}
	if _, err := pool.Exec(ctx, `ANALYZE emails`); err != nil {
		return false, err
	}
	if _, err := pool.Exec(ctx, `ANALYZE email_recipients`); err != nil {
		return false, err
	}
	fmt.Printf("DETAIL phase=list seeded=%d in %s\n", o.listSeed, time.Since(start).Round(time.Millisecond))
	var total, idxSize string
	_ = pool.QueryRow(ctx, `SELECT pg_size_pretty(pg_total_relation_size('emails'))`).Scan(&total)
	_ = pool.QueryRow(ctx, `SELECT pg_size_pretty(pg_indexes_size('emails'))`).Scan(&idxSize)
	fmt.Printf("DETAIL phase=list emails_total_size=%s emails_indexes_size=%s\n", total, idxSize)

	// Deep-cursor id: the seeded row about 90% through DESC id order.
	deepG := o.listSeed / 10
	deepCursor := fmt.Sprintf("em_seed_%010d", deepG)
	target := o.listSeed / 2
	subs := []struct{ name, path string }{
		{"first-page", "/v1/emails?limit=50"},
		{"deep-cursor", "/v1/emails?limit=50&cursor=" + deepCursor},
		{"status-sent", "/v1/emails?limit=50&status=sent"},
		{"search-q", fmt.Sprintf("/v1/emails?limit=50&q=seed-%d", target)},
	}
	allPass := true
	for _, sub := range subs {
		lat, errs := timeList(ctx, hc, base+sub.path, key, o.listReps)
		s := &stats{n: len(lat), errors: errs}
		for _, d := range lat {
			s.add(d)
		}
		s.n = len(lat) // add() already counts; keep n honest after error-only runs
		pass := errs == 0 && len(lat) > 0 && s.percentile(95) < 300*time.Millisecond
		allPass = allPass && pass
		// n in the RESULT line is successful samples; errors separate.
		fmt.Printf("RESULT phase=list-%s target=\"p95<300ms at seed=%d\" n=%d errors=%d p50=%s p95=%s p99=%s max=%s verdict=%s\n",
			sub.name, o.listSeed, s.n, errs, ms(s.percentile(50)), ms(s.percentile(95)), ms(s.percentile(99)), ms(s.max()), verdict(pass))
	}
	// The roadmap verdict for the tick requires every subpath at this
	// seed; extrapolation to 10M is argued in docs/load-testing.md.
	printPlans(ctx, pool, projectID, deepCursor)
	return allPass, nil
}

func verdict(ok bool) string {
	if ok {
		return "PASS"
	}
	return "MISS"
}

func timeList(ctx context.Context, hc *http.Client, url, key string, reps int) ([]time.Duration, int) {
	do := func(warm bool) (time.Duration, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		t0 := time.Now()
		resp, err := hc.Do(req)
		d := time.Since(t0)
		if err != nil {
			return d, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return d, fmt.Errorf("status %d", resp.StatusCode)
		}
		return d, nil
	}
	for range 3 {
		_, _ = do(true)
	}
	var out []time.Duration
	errs := 0
	for range reps {
		d, err := do(false)
		if err != nil {
			errs++
			continue
		}
		out = append(out, d)
	}
	return out, errs
}

// printPlans runs EXPLAIN ANALYZE on the queries behind ListEmails /
// CountEmailsByStatus and prints the scan shape + execution time. A Seq
// Scan here is the scale risk: its cost grows with the table.
func printPlans(ctx context.Context, pool *pgxpool.Pool, projectID, deepCursor string) {
	plans := []struct{ name, q string }{
		{"first-page", `SELECT id FROM emails WHERE project_id = $1 AND mode = 'live' ORDER BY id DESC LIMIT 51`},
		{"deep-cursor", `SELECT id FROM emails WHERE project_id = $1 AND mode = 'live' AND id < $2 ORDER BY id DESC LIMIT 51`},
		// The production unfiltered facet is one capped probe per status
		// (CountEmailsByStatus); show the 'sent' probe as the shape.
		{"status-counts", `SELECT 'sent' AS status, count(*) FROM (SELECT 1 FROM emails WHERE project_id = $1 AND mode = 'live' AND status = 'sent' LIMIT 10001) capped`},
		{"search-q", `SELECT id FROM emails WHERE project_id = $1 AND mode = 'live' AND (subject ILIKE $2 OR sender ILIKE $2) ORDER BY id DESC LIMIT 51`},
	}
	for _, p := range plans {
		arg2 := any(deepCursor)
		if p.name == "search-q" {
			arg2 = "%seed-500000%"
		}
		var rows pgx.Rows
		var err error
		if p.name == "status-counts" || p.name == "first-page" {
			rows, err = pool.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF) "+p.q, projectID)
		} else {
			rows, err = pool.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF) "+p.q, projectID, arg2)
		}
		if err != nil {
			fmt.Printf("PLAN name=%s error=%q\n", p.name, err.Error())
			continue
		}
		var lines []string
		seqScan := false
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				break
			}
			t := strings.TrimSpace(line)
			if strings.Contains(t, "Seq Scan") {
				seqScan = true
			}
			if strings.Contains(t, "Scan") || strings.Contains(t, "Sort") || strings.Contains(t, "Execution Time") || strings.Contains(t, "Limit") || strings.Contains(t, "Aggregate") {
				lines = append(lines, t)
			}
		}
		_ = rows.Err()
		rows.Close()
		fmt.Printf("PLAN name=%s seq_scan_on_emails=%v lines=%q\n", p.name, seqScan, strings.Join(lines, " | "))
	}
}

func rate(n int, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return float64(n) / d.Seconds()
}
