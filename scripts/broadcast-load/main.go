// Command broadcast-load is the executable proof for the v0.3 exit
// criterion "a 50k-contact broadcast completes without blocking
// transactional sends" (ROADMAP.md). It is deliberately NOT part of
// `go test ./...` / `just check`: a full run takes minutes and needs a
// Postgres whose role may CREATE DATABASE.
//
// Run it (from the repo root, with the dev database up):
//
//	just db                                      # once, if Postgres is not up
//	set -a; . ./.env; set +a                   # exports HERALD_DATABASE_URL
//	go run ./scripts/broadcast-load -outbox-workers 4
//	                                           # 50,000 contacts, 50 transactional;
//	                                           # see docs/broadcast-load-proof.md
//	                                           # for why 4 workers (default is 1,
//	                                           # mirroring one `serve` process)
//
// Smaller smoke of the same harness:
//
//	go run ./scripts/broadcast-load -contacts 2000 -transactional 10
//
// What it does, against a throwaway scratch database (created, migrated,
// then dropped; -keep-db keeps it for inspection):
//
//  1. Seeds one project with -contacts contacts (bulk INSERT, every
//     contact carrying a "name" property) in one all-contacts segment,
//     plus a verified sending domain with a real DKIM key.
//  2. Creates a template broadcast to that segment and starts it, then
//     runs the production workers unchanged: broadcast.New (fan-out)
//     and outbox.NewWorker (drain, -outbox-workers goroutines drawing
//     from the same SKIP LOCKED claim).
//  3. Once fan-out has queued at least a tenth of the audience (and the
//     broadcast is still draining), it sends -transactional transactional
//     emails through store.CreateEmail — the shared create path the
//     POST /v1/emails handler uses — and measures each one's
//     queue-to-sent latency (insert commit -> status 'sent' observed).
//  4. The provider is provider.NewSMTP pointed at an in-process counting
//     SMTP sink on 127.0.0.1 (the outbox worker tests' sink pattern, but
//     counting instead of channel-buffered). No real mail leaves the box.
//
// Assertions (non-zero exit on any failure):
//   - the broadcast reaches status 'completed' with recipient_count ==
//     -contacts, 0 suppressed and 0 failed ledger rows (no suppressions
//     are seeded and every contact renders);
//   - every broadcast email reaches status 'sent' and the sink accepted
//     exactly -contacts + -transactional messages;
//   - transactional queue-to-sent p95 is below -max-tx-p95 (default 5s,
//     see docs/broadcast-load-proof.md for the justification).
//
// The secret key used to seal the throwaway DKIM key is the zero key and
// never leaves this process; HERALD_DATABASE_URL is read from the
// environment and never printed.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/broadcast"
	"github.com/Dvorinka/herald/internal/outbox"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
)

type options struct {
	contacts      int
	transactional int
	workers       int
	timeout       time.Duration
	maxTxP95      time.Duration
	keepDB        bool
}

func main() {
	var o options
	flag.IntVar(&o.contacts, "contacts", 50000, "seeded contacts in the segment")
	flag.IntVar(&o.transactional, "transactional", 50, "transactional emails sent mid-drain")
	flag.IntVar(&o.workers, "outbox-workers", 1, "concurrent outbox worker goroutines (production serve runs 1)")
	flag.DurationVar(&o.timeout, "timeout", 20*time.Minute, "overall deadline")
	flag.DurationVar(&o.maxTxP95, "max-tx-p95", 5*time.Second, "assertion bound on transactional queue-to-sent p95")
	flag.BoolVar(&o.keepDB, "keep-db", false, "keep the scratch database after the run")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintf(os.Stderr, "broadcast-load: %v\n", err)
		os.Exit(1)
	}
}

func run(o options) error {
	if o.contacts < 1 || o.transactional < 0 || o.workers < 1 {
		return errors.New("-contacts must be >= 1, -transactional >= 0, -outbox-workers >= 1")
	}
	url := os.Getenv("HERALD_DATABASE_URL")
	if url == "" {
		return errors.New("HERALD_DATABASE_URL is not set (run `just db` and source .env; see the header of this file)")
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()

	pool, cleanup, err := scratchDB(ctx, url, o.keepDB)
	if err != nil {
		return err
	}
	defer cleanup()

	st := store.New(pool)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	fail := func(format string, args ...any) error {
		return fmt.Errorf(format+"\nFAIL after %s", append(args, time.Since(started).Round(time.Second))...)
	}

	// --- seed: project, verified domain with a real DKIM key, template,
	// segment, and the audience, bulk-inserted in one statement.
	proj, _, _, err := st.CreateProject(ctx, "loadproof", "Load Proof", []apikey.Scope{apikey.Admin})
	if err != nil {
		return err
	}
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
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
	body := "Hello {{name}}, this is the broadcast load proof."
	tpl, err := st.CreateTemplate(ctx, proj.ID, "load", "Hello {{name}}", nil, &body, nil)
	if err != nil {
		return err
	}
	seg, err := st.CreateSegment(ctx, proj.ID, "all", store.SegmentDefinition{})
	if err != nil {
		return err
	}
	seedStart := time.Now()
	if _, err := pool.Exec(ctx, `
		INSERT INTO contacts (id, project_id, email_address, properties)
		SELECT 'ct_load_' || lpad(g::text, 6, '0'), $1,
		       'user' || g || '@example.com',
		       jsonb_build_object('name', 'User ' || g)
		FROM generate_series(1, $2) AS g`, proj.ID, o.contacts); err != nil {
		return fmt.Errorf("seed contacts: %w", err)
	}
	seedDur := time.Since(seedStart)
	fmt.Printf("seeded %d contacts in %s\n", o.contacts, seedDur.Round(time.Millisecond))

	// --- broadcast: create + start through the store (the same calls the
	// API handlers make after their validation).
	bc, err := st.CreateBroadcast(ctx, proj.ID, "Load proof", tpl.ID, "news@example.com", &seg.ID, nil, nil, "")
	if err != nil {
		return err
	}
	if _, _, err := st.TransitionBroadcast(ctx, proj.ID, bc.ID, "start", store.EventActor{}); err != nil {
		return err
	}

	// --- sink + production workers.
	sink, err := startSink()
	if err != nil {
		return err
	}
	defer sink.close()
	smtp, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		return err
	}
	workersCtx, workersCancel := context.WithCancel(ctx)
	defer workersCancel()
	go broadcast.New(st, log, store.FanOutOptions{}).Run(workersCtx)
	for range o.workers {
		go outbox.NewWorker(st, smtp, log, secret.Key{}, "", "").Run(workersCtx)
	}
	fanStart := time.Now()
	fmt.Printf("broadcast %s started; fan-out + %d outbox worker(s) draining to local SMTP sink 127.0.0.1:%d\n",
		bc.ID, o.workers, sink.port)

	// --- inject transactional sends once a real backlog exists.
	threshold := o.contacts / 10
	if threshold < 1 {
		threshold = 1
	}
	if threshold > o.contacts {
		threshold = o.contacts
	}
	backlogAtInject, err := waitForQueued(ctx, pool, bc.ID, threshold)
	if err != nil {
		return err
	}
	var txs []txRecord
	injectStart := time.Now()
	for i := range o.transactional {
		text := "transactional probe"
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: proj.ID, Sender: "tx@example.com", Subject: fmt.Sprintf("tx probe %d", i),
			Text: &text, To: []string{fmt.Sprintf("tx-user%d@example.net", i)},
			Tags: map[string]string{"load-proof": "transactional"},
		})
		if err != nil {
			return fmt.Errorf("transactional send %d: %w", i, err)
		}
		txs = append(txs, txRecord{id: e.ID})
	}
	injectDur := time.Since(injectStart)
	fmt.Printf("injected %d transactional sends in %s with %d broadcast sends already queued (broadcast not complete yet if still running)\n",
		len(txs), injectDur.Round(time.Millisecond), backlogAtInject)

	// --- wait for everything: broadcast completed, tx all sent, all
	// broadcast emails sent. Progress line every 10s.
	var fanDoneAt, allSentAt time.Time
	var lastLog time.Time
	for {
		status, recipients, suppressed, failed, err := broadcastState(ctx, pool, bc.ID)
		if err != nil {
			return err
		}
		if status == "completed" && fanDoneAt.IsZero() {
			fanDoneAt = time.Now()
			fmt.Printf("broadcast completed after %s of fan-out (recipients=%d suppressed=%d failed=%d)\n",
				fanDoneAt.Sub(fanStart).Round(time.Second), recipients, suppressed, failed)
		}
		bSent, err := countSentBroadcast(ctx, pool, bc.ID)
		if err != nil {
			return err
		}
		lat, txDone, err := txLatenciesFor(ctx, pool, txs)
		if err != nil {
			return err
		}
		if now := time.Now(); now.Sub(lastLog) >= 10*time.Second || (status == "completed" && bSent == o.contacts && txDone) {
			lastLog = now
			fmt.Printf("  t+%s broadcast queued=%d sent=%d sink=%d tx_sent=%d/%d\n",
				time.Since(started).Round(time.Second), recipients, bSent, sink.count.Load(), len(lat), len(txs))
		}
		if status == "completed" && bSent == o.contacts && txDone && len(txs) == o.transactional {
			allSentAt = time.Now()
			break
		}
		if ctx.Err() != nil {
			return fail("timed out waiting for completion (broadcast status=%s recipients=%d broadcast_sent=%d sink=%d tx_done=%v)",
				status, recipients, bSent, sink.count.Load(), txDone)
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}

	// --- assertions.
	_, recipients, suppressed, failed, err := broadcastState(ctx, pool, bc.ID)
	if err != nil {
		return err
	}
	problems := []string{}
	if recipients != o.contacts {
		problems = append(problems, fmt.Sprintf("recipient_count=%d want %d", recipients, o.contacts))
	}
	if suppressed != 0 || failed != 0 {
		problems = append(problems, fmt.Sprintf("suppressed=%d failed=%d want 0/0 (none seeded, all contacts render)", suppressed, failed))
	}
	wantSink := int64(o.contacts + o.transactional)
	if got := sink.count.Load(); got != wantSink {
		problems = append(problems, fmt.Sprintf("sink accepted %d messages want %d", got, wantSink))
	}
	lat, _, err := txLatenciesFor(ctx, pool, txs)
	if err != nil {
		return err
	}
	if o.transactional > 0 && len(lat) != o.transactional {
		problems = append(problems, fmt.Sprintf("measured %d transactional latencies want %d", len(lat), o.transactional))
	}
	p50, p95, max := percentiles(lat)
	if o.transactional > 0 && p95 > o.maxTxP95 {
		problems = append(problems, fmt.Sprintf("transactional p95 %s exceeds bound %s", p95.Round(time.Millisecond), o.maxTxP95))
	}
	if len(problems) > 0 {
		return fail("assertions failed: %s", strings.Join(problems, "; "))
	}

	total := allSentAt.Sub(fanStart)
	fmt.Printf("PASS contacts=%d transactional=%d workers=%d\n", o.contacts, o.transactional, o.workers)
	fmt.Printf("  seed: %s | fan-out to completed: %s (%s queued/s)\n",
		seedDur.Round(time.Millisecond), fanDoneAt.Sub(fanStart).Round(time.Second),
		rate(o.contacts, fanDoneAt.Sub(fanStart)))
	fmt.Printf("  full drain (fan-out+drain to all sent): %s (%s sent/s incl. sink)\n",
		total.Round(time.Second), rate(o.contacts+o.transactional, total))
	fmt.Printf("  transactional queue-to-sent: n=%d p50=%s p95=%s max=%s (bound p95 < %s)\n",
		len(lat), p50.Round(time.Millisecond), p95.Round(time.Millisecond), max.Round(time.Millisecond), o.maxTxP95)
	fmt.Printf("  backlog at injection: %d broadcast sends queued; sink accepted %d\n", backlogAtInject, sink.count.Load())
	fmt.Printf("  wall time: %s\n", time.Since(started).Round(time.Second))
	return nil
}

func rate(n int, d time.Duration) string {
	if d <= 0 {
		return "?"
	}
	return fmt.Sprintf("%.0f", float64(n)/d.Seconds())
}

func percentiles(ds []time.Duration) (p50, p95, max time.Duration) {
	if len(ds) == 0 {
		return 0, 0, 0
	}
	sorted := append([]time.Duration{}, ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(p float64) time.Duration {
		i := int(p * float64(len(sorted))) // nearest-rank ceiling below
		if i >= len(sorted) {
			i = len(sorted) - 1
		}
		if i < 0 {
			i = 0
		}
		return sorted[i]
	}
	return at(0.50), at(0.95), sorted[len(sorted)-1]
}

// scratchDB creates a migrated database named herald_load_<12 hex> on the
// same server HERALD_DATABASE_URL points at (testdb's pattern, minus the
// *testing.T).
func scratchDB(ctx context.Context, url string, keep bool) (*pgxpool.Pool, func(), error) {
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to HERALD_DATABASE_URL: %w", err)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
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
			fmt.Fprintf(os.Stderr, "broadcast-load: drop scratch database %s: %v\n", name, err)
		}
		_ = admin.Close(ctx)
	}
	return pool, cleanup, nil
}

func broadcastState(ctx context.Context, pool *pgxpool.Pool, id string) (status string, recipients, suppressed, failed int, err error) {
	err = pool.QueryRow(ctx, `
		SELECT b.status, count(bs.contact_id),
		       count(*) FILTER (WHERE bs.status = 'suppressed'),
		       count(*) FILTER (WHERE bs.status = 'failed')
		FROM broadcasts b LEFT JOIN broadcast_sends bs ON bs.broadcast_id = b.id
		WHERE b.id = $1 GROUP BY b.status`, id,
	).Scan(&status, &recipients, &suppressed, &failed)
	return status, recipients, suppressed, failed, err
}

func countSentBroadcast(ctx context.Context, pool *pgxpool.Pool, broadcastID string) (int, error) {
	var n int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FROM broadcast_sends bs JOIN emails e ON e.id = bs.email_id
		WHERE bs.broadcast_id = $1 AND e.status = 'sent'`, broadcastID).Scan(&n)
	return n, err
}

// waitForQueued polls until fan-out has queued at least threshold sends
// (or the broadcast completes first, e.g. for tiny contact counts) and
// reports how many were queued at that moment.
func waitForQueued(ctx context.Context, pool *pgxpool.Pool, broadcastID string, threshold int) (int, error) {
	for {
		status, recipients, _, _, err := broadcastState(ctx, pool, broadcastID)
		if err != nil {
			return 0, err
		}
		if recipients >= threshold || status == "completed" {
			return recipients, nil
		}
		if ctx.Err() != nil {
			return 0, fmt.Errorf("timed out waiting for %d queued broadcast sends (have %d): %w", threshold, recipients, ctx.Err())
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// txLatenciesFor returns one duration per transactional send already in
// 'sent', measured from its local insert-commit time to the DB sent_at
// (polling at 200ms cadence bounds observation error well below the
// assertion bound), plus whether all are sent. Sends whose sent_at is
// somehow unset are skipped rather than measured as zero.
type txRecord struct {
	id string
}

func txLatenciesFor(ctx context.Context, pool *pgxpool.Pool, txs []txRecord) ([]time.Duration, bool, error) {
	if len(txs) == 0 {
		return nil, true, nil
	}
	ids := make([]string, len(txs))
	for i, t := range txs {
		ids[i] = t.id
	}
	rows, err := pool.Query(ctx, `SELECT id, status, sent_at, created_at FROM emails WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []time.Duration
	done := true
	for rows.Next() {
		var id, status string
		var sentAt *time.Time
		var createdAt time.Time
		if err := rows.Scan(&id, &status, &sentAt, &createdAt); err != nil {
			return nil, false, err
		}
		_ = id
		if status != "sent" || sentAt == nil {
			done = false
			continue
		}
		// DB-clock queue-to-sent; avoids local/DB clock skew entirely.
		out = append(out, sentAt.Sub(createdAt))
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) != len(txs) {
		done = false
	}
	return out, done, nil
}

// --- counting SMTP sink (outbox worker_test pattern, counting DATA
// completions instead of buffering raw messages).

type sink struct {
	host  string
	port  int
	ln    net.Listener
	count atomic.Int64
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
			n := s.count.Add(1)
			write("250 2.0.0 Ok: queued as sink-%d", n)
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("502 unsupported")
		}
	}
}
