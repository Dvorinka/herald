package outbox

import (
	"bufio"
	"context"
	"crypto/rsa"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// fakeCachedProvider is a provider.Provider whose Close the cache tests
// can observe, exercising the generic interface{ Close() } path; real
// SMTP adapters (Close() error) are covered against a fake server in
// TestProviderCacheEvictionClosesSMTPIdleConnection below.
type fakeCachedProvider struct {
	closed atomic.Bool
}

func (f *fakeCachedProvider) Name() string { return "fake" }

func (f *fakeCachedProvider) Send(context.Context, provider.Message) (string, error) {
	return "fake-id", nil
}

func (f *fakeCachedProvider) Close() { f.closed.Store(true) }

func fakeKey(projectID, providerID string, updatedAt time.Time) providerCacheKey {
	return providerCacheKeyFor(store.Provider{ProjectID: projectID, ID: providerID, UpdatedAt: updatedAt})
}

func buildFake(builds *atomic.Int32) func() (provider.Provider, error) {
	return func() (provider.Provider, error) {
		builds.Add(1)
		return &fakeCachedProvider{}, nil
	}
}

func TestProviderCacheReusesInstanceUntilUpdatedAtChanges(t *testing.T) {
	cache := newProviderCache(maxCachedProviders)
	var builds atomic.Int32
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	key := fakeKey("prj1", "pro1", at)

	first, err := cache.getOrBuild(key, buildFake(&builds))
	if err != nil {
		t.Fatal(err)
	}
	second, err := cache.getOrBuild(key, buildFake(&builds))
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("same key built two instances (%p vs %p), want the cached one", first, second)
	}
	if builds.Load() != 1 {
		t.Fatalf("builds = %d, want 1", builds.Load())
	}

	// A provider-row credential update bumps UpdatedAt: the new key must
	// miss and build a fresh adapter with the new credentials.
	updated := fakeKey("prj1", "pro1", at.Add(time.Second))
	third, err := cache.getOrBuild(updated, buildFake(&builds))
	if err != nil {
		t.Fatal(err)
	}
	if third == first {
		t.Fatal("updated UpdatedAt returned the stale adapter")
	}
	if builds.Load() != 2 {
		t.Fatalf("builds = %d after update, want 2", builds.Load())
	}
}

func TestProviderCacheEvictionIsBoundedAndCloses(t *testing.T) {
	cache := newProviderCache(3)
	var builds atomic.Int32
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	built := make([]provider.Provider, 5)
	for i := range 5 {
		p, err := cache.getOrBuild(fakeKey("prj1", fmt.Sprint(i), base), buildFake(&builds))
		if err != nil {
			t.Fatal(err)
		}
		built[i] = p
	}
	if cache.len() != 3 {
		t.Fatalf("cache len = %d, want max 3", cache.len())
	}
	for i := 0; i < 2; i++ {
		if !built[i].(*fakeCachedProvider).closed.Load() {
			t.Fatalf("evicted entry %d was not closed", i)
		}
	}
	for i := 2; i < 5; i++ {
		if built[i].(*fakeCachedProvider).closed.Load() {
			t.Fatalf("live entry %d was closed early", i)
		}
	}
	cache.close()
	if cache.len() != 0 {
		t.Fatalf("cache len after close = %d, want 0", cache.len())
	}
	for i := 2; i < 5; i++ {
		if !built[i].(*fakeCachedProvider).closed.Load() {
			t.Fatalf("entry %d not closed by cache.close()", i)
		}
	}
	// Close is idempotent.
	cache.close()
}

func TestProviderCacheConcurrentLoadStaysBounded(t *testing.T) {
	cache := newProviderCache(16)
	var builds atomic.Int32
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for g := range 32 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 200 {
				key := fakeKey("prj1", fmt.Sprint((g+i)%64), base)
				p, err := cache.getOrBuild(key, buildFake(&builds))
				if err != nil {
					t.Errorf("getOrBuild: %v", err)
					return
				}
				if _, err := p.Send(context.Background(), provider.Message{}); err != nil {
					t.Errorf("send: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if cache.len() > 16 {
		t.Fatalf("cache len = %d after concurrent load, want <= 16", cache.len())
	}
	cache.close()
}

func TestDKIMSignerCacheHitsAndInvalidatesOnKeyChange(t *testing.T) {
	key := secret.Key{}
	w := NewWorker(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "")
	sealed1, _ := sealedTestDKIM(t, key)
	sealed2, _ := sealedTestDKIM(t, key)
	domain1 := &store.Domain{ID: "dom1", Name: "example.com", DKIMSelector: "herald", DKIMPrivateEncrypted: sealed1}

	signer1, err := w.dkimSigner(domain1)
	if err != nil {
		t.Fatal(err)
	}
	signerAgain, err := w.dkimSigner(domain1)
	if err != nil {
		t.Fatal(err)
	}
	if signer1 != signerAgain {
		t.Fatalf("repeat sign returned a re-parsed signer (%p vs %p), want the cached one", signer1, signerAgain)
	}

	// Rotation: different sealed blob under the same domain/selector must
	// produce that key's signer, not the cached one.
	domain2 := &store.Domain{ID: "dom1", Name: "example.com", DKIMSelector: "herald", DKIMPrivateEncrypted: sealed2}
	signer2, err := w.dkimSigner(domain2)
	if err != nil {
		t.Fatal(err)
	}
	if signer2 == signer1 {
		t.Fatal("key rotation returned the previous domain's signer")
	}
	rsa1, ok1 := signer1.(*rsa.PrivateKey)
	rsa2, ok2 := signer2.(*rsa.PrivateKey)
	if !ok1 || !ok2 {
		t.Fatalf("signers are %T/%T, want *rsa.PrivateKey", signer1, signer2)
	}
	if rsa1.PublicKey.N.Cmp(rsa2.PublicKey.N) == 0 {
		t.Fatal("rotated signer has the old key material")
	}

	// Re-sealing the same sealed blob's key material is impossible to
	// observe here (sealedTestDKIM mints a fresh key each call), so the
	// hash-miss property is asserted via dkimCacheKeyFor directly.
	if dkimCacheKeyFor("dom1", "herald", sealed1) == dkimCacheKeyFor("dom1", "herald", sealed2) {
		t.Fatal("dkim cache keys collide across different sealed keys")
	}
	if dkimCacheKeyFor("dom1", "herald", sealed1) != dkimCacheKeyFor("dom1", "herald", sealed1) {
		t.Fatal("dkim cache key not stable for the same sealed bytes")
	}
}

func TestBuildProviderReusesSMTPInstanceUntilRowUpdates(t *testing.T) {
	key := secret.Key{}
	w := NewWorker(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "")
	host, security := "127.0.0.1", "none"
	port := 9
	row := store.Provider{
		ProjectID: "prj1", ID: "pro1", Type: "smtp", Host: &host, Port: &port, Security: &security,
		UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	seal := func(password string) []byte {
		plain, err := store.ProviderCredentials{Username: "relayuser", Password: password}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := secret.Seal(key, plain)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	row.CredentialsEncrypted = seal("pass-one")

	first, err := w.buildProvider(row)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := first.(*provider.SMTP); !ok {
		t.Fatalf("built %T, want *provider.SMTP", first)
	}
	second, err := w.buildProvider(row)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("unchanged provider row built a second SMTP adapter (pool discarded per send)")
	}

	updatedRow := row
	updatedRow.UpdatedAt = row.UpdatedAt.Add(time.Second)
	updatedRow.CredentialsEncrypted = seal("pass-two")
	third, err := w.buildProvider(updatedRow)
	if err != nil {
		t.Fatal(err)
	}
	if third == first {
		t.Fatal("credential update (UpdatedAt bump) returned the stale SMTP adapter")
	}
	if w.providerCache.len() != 2 {
		t.Fatalf("provider cache len = %d, want stale + fresh entries", w.providerCache.len())
	}
	w.Close()
	if w.providerCache.len() != 0 {
		t.Fatalf("provider cache len after Worker.Close = %d, want 0", w.providerCache.len())
	}
}

// countingSMTPSink is a minimal SMTP server recording how many
// connections performed EHLO/AUTH, which is how pool reuse is observed:
// N sends through one cached adapter reuse one pooled connection (1
// EHLO/AUTH); N sends through per-email adapters pay N.
type countingSMTPSink struct {
	host  string
	port  int
	raw   chan string
	ehlo  atomic.Int32
	auth  atomic.Int32
	conns atomic.Int32
	quits atomic.Int32
}

func startCountingSMTPSink(t *testing.T) *countingSMTPSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &countingSMTPSink{raw: make(chan string, 16), host: "127.0.0.1"}
	fmt.Sscanf(ln.Addr().String(), "127.0.0.1:%d", &s.port)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.conns.Add(1)
			go func(conn net.Conn) {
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
						s.ehlo.Add(1)
						write("250-sink.test\r\n250 OK")
					case strings.HasPrefix(upper, "AUTH"):
						s.auth.Add(1)
						write("235 OK")
					case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
						write("250 OK")
					case upper == "DATA":
						write("354 End data with <CR><LF>.<CR><LF>")
						var b strings.Builder
						for {
							l, err := r.ReadString('\n')
							if err != nil {
								return
							}
							if l == ".\r\n" {
								break
							}
							b.WriteString(l)
						}
						s.raw <- b.String()
						write("250 2.0.0 Ok: queued as sink-message-1")
					case upper == "QUIT":
						s.quits.Add(1)
						write("221 Bye")
						return
					default:
						write("502 unsupported")
					}
				}
			}(conn)
		}
	}()
	return s
}

func (s *countingSMTPSink) nextRaw(t *testing.T) string {
	t.Helper()
	select {
	case raw := <-s.raw:
		return raw
	case <-time.After(5 * time.Second):
		t.Fatal("counting sink received no message")
		return ""
	}
}

func TestDBSMTPProviderReusesPooledConnectionAcrossSends(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}
	sink := startCountingSMTPSink(t)

	sealCreds := func(password string) []byte {
		plain, err := store.ProviderCredentials{Username: "relayuser", Password: password}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := secret.Seal(key, plain)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "local relay", Type: "smtp",
		Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealCreds("relaypass"),
	})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}

	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithDeliveryConcurrency(1), WithGuard(allowLocalGuard(t)))
	defer w.Close()

	send := func(subject string) {
		t.Helper()
		text := "via cached provider"
		e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: subject, Text: &text, To: []string{"to@example.net"},
		})
		if err != nil {
			t.Fatal(err)
		}
		processed, err := w.ProcessOnce(ctx)
		if err != nil || !processed {
			t.Fatalf("ProcessOnce(%s) processed=%v err=%v", subject, processed, err)
		}
		if raw := sink.nextRaw(t); !strings.Contains(raw, "Subject: "+subject) || !strings.HasPrefix(raw, "DKIM-Signature:") {
			t.Fatalf("unexpected message for %s:\n%s", subject, raw)
		}
		got, err := st.GetEmail(ctx, projectID, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "sent" {
			t.Fatalf("email %s status=%s, want sent", subject, got.Status)
		}
	}

	send("one")
	send("two")
	send("three")
	if got := sink.ehlo.Load(); got != 1 {
		t.Fatalf("EHLO count = %d across 3 sends, want 1 (one cached adapter, pooled connection)", got)
	}
	if got := sink.auth.Load(); got != 1 {
		t.Fatalf("AUTH count = %d across 3 sends, want 1", got)
	}

	// Credential update: UpdatedAt bumps, the next send builds a fresh
	// adapter (new connection, new EHLO/AUTH) and still delivers.
	updated := row
	updated.CredentialsEncrypted = sealCreds("newpass")
	time.Sleep(5 * time.Millisecond)
	updatedRow, err := st.UpdateProvider(ctx, projectID, updated, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if !updatedRow.UpdatedAt.After(row.UpdatedAt) {
		t.Fatalf("UpdateProvider did not bump UpdatedAt (%v -> %v)", row.UpdatedAt, updatedRow.UpdatedAt)
	}
	send("four")
	if got := sink.ehlo.Load(); got != 2 {
		t.Fatalf("EHLO count = %d after credential update, want 2 (fresh adapter)", got)
	}
}

func waitForSinkQuits(t *testing.T, s *countingSMTPSink, want int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.quits.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("sink QUIT count = %d, want >= %d (pooled connection not closed)", s.quits.Load(), want)
}

// Evicting a real SMTP adapter from the provider cache must close its
// idle pooled socket (QUIT at the server), not leak it until the
// server reaps it. This pins closeProvider's Close() error path,
// which fakeCachedProvider (Close() with no error) cannot reach.
func TestProviderCacheEvictionClosesSMTPIdleConnection(t *testing.T) {
	ctx := context.Background()
	sink := startCountingSMTPSink(t)
	cache := newProviderCache(1)
	defer cache.close()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	buildSMTP := func() (provider.Provider, error) {
		return provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	}
	msg := provider.Message{
		From: "sender@example.com", To: []string{"to@example.net"},
		Raw: []byte("Subject: evict\r\n\r\nbody\r\n"),
	}

	first, err := cache.getOrBuild(fakeKey("prj1", "pro1", base), buildSMTP)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	sink.nextRaw(t) // drained; the connection now sits idle in first's pool
	if got := sink.quits.Load(); got != 0 {
		t.Fatalf("QUIT count = %d before eviction, want 0 (connection pooled)", got)
	}

	// A second distinct provider in a size-1 cache evicts the first.
	second, err := cache.getOrBuild(fakeKey("prj1", "pro2", base), buildSMTP)
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatal("second build returned the first adapter")
	}
	waitForSinkQuits(t, sink, 1)

	// The replacement adapter is unaffected and delivers on a fresh
	// connection; closing the cache then closes its idle socket too.
	if _, err := second.Send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	sink.nextRaw(t)
	if got := sink.quits.Load(); got != 1 {
		t.Fatalf("QUIT count = %d after second send, want 1 (only the evicted adapter closed)", got)
	}
	cache.close()
	waitForSinkQuits(t, sink, 2)
}

// Worker.Run must drain the provider cache on exit (defer w.Close()),
// closing idle SMTP sockets of cached DB providers instead of
// leaving them pooled for the server to reap.
func TestWorkerRunExitClosesCachedSMTPIdleConnection(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}
	sink := startCountingSMTPSink(t)

	plain, err := store.ProviderCredentials{Username: "relayuser", Password: "relaypass"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	row, err := st.CreateProvider(ctx, store.Provider{
		ProjectID: projectID, Name: "local relay", Type: "smtp",
		Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealedCreds,
	})
	if err != nil {
		t.Fatal(err)
	}
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	if _, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &row.ID, nil, sealedDKIM, &publicKey); err != nil {
		t.Fatal(err)
	}

	dead, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: "127.0.0.1", Port: 9, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, dead, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "", WithDeliveryConcurrency(1), WithGuard(allowLocalGuard(t)))
	defer w.Close() // backstop for early failure; idempotent after Run

	text := "via cached provider"
	if _, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "run drain", Text: &text, To: []string{"to@example.net"},
	}); err != nil {
		t.Fatal(err)
	}
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	if raw := sink.nextRaw(t); !strings.Contains(raw, "Subject: run drain") {
		t.Fatalf("unexpected message:\n%s", raw)
	}
	if got := sink.quits.Load(); got != 0 {
		t.Fatalf("QUIT count = %d before Run exit, want 0 (connection pooled in cache)", got)
	}
	if w.providerCache.len() != 1 {
		t.Fatalf("provider cache len = %d, want 1 cached SMTP adapter", w.providerCache.len())
	}

	runCtx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		w.Run(runCtx)
		close(runDone)
	}()
	cancel()
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Worker.Run did not exit after cancellation")
	}
	waitForSinkQuits(t, sink, 1)
	if w.providerCache.len() != 0 {
		t.Fatalf("provider cache len after Run exit = %d, want 0 (drained by defer w.Close())", w.providerCache.len())
	}
}
