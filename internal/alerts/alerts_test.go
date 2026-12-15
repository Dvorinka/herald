package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type webhookCapture struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (c *webhookCapture) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.bodies = append(c.bodies, body)
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (c *webhookCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func (c *webhookCapture) payload(t *testing.T, i int) map[string]any {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if i >= len(c.bodies) {
		t.Fatalf("webhook payload %d: only %d posts", i, len(c.bodies))
	}
	var m map[string]any
	if err := json.Unmarshal(c.bodies[i], &m); err != nil {
		t.Fatalf("webhook payload %d: %v (%s)", i, err, c.bodies[i])
	}
	return m
}

func TestThresholdAlertFiresOnceClearsAndRefires(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	if _, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey); err != nil {
		t.Fatal(err)
	}

	capture := &webhookCapture{}
	srv := httptest.NewServer(http.HandlerFunc(capture.handler))
	t.Cleanup(srv.Close)

	if _, err := st.SetAlertThresholds(ctx, p.ID, store.AlertThresholds{
		BounceRate: 0.02, ComplaintRate: 0.001,
		AlertEmails: []string{"ops@example.com"}, AlertWebhookURL: srv.URL,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), guard, "")

	// seed inserts `sent` email.sent events and `bounced` email.bounced
	// events at `at`, mirroring how EmailStats counts distinct subjects.
	seed := func(at time.Time, sent, bounced int) {
		t.Helper()
		for i := 0; i < sent; i++ {
			subject := fmt.Sprintf("seed_%d_%d", at.Unix(), i)
			if _, err := pool.Exec(ctx, `
				INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at)
				VALUES ($1, $2, 'email.sent', 'email', $3, $4)`,
				id.New("ev"), p.ID, subject, at); err != nil {
				t.Fatal(err)
			}
			if i < bounced {
				if _, err := pool.Exec(ctx, `
					INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at)
					VALUES ($1, $2, 'email.bounced', 'email', $3, $4)`,
					id.New("ev"), p.ID, subject, at); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	alertEmails := func() (count int, sender, subject, text string) {
		t.Helper()
		err := pool.QueryRow(ctx, `
			SELECT count(*), coalesce(max(sender), ''), coalesce(max(subject), ''), coalesce(max(text), '')
			FROM emails WHERE project_id = $1 AND tags ->> 'alert' = 'bounce_rate'`, p.ID).
			Scan(&count, &sender, &subject, &text)
		if err != nil {
			t.Fatal(err)
		}
		return count, sender, subject, text
	}

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)
	seed(now.Add(-time.Hour), 10, 1) // bounce rate 1/10 = 10% > 2%

	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	state, err := st.GetAlertState(ctx, p.ID, KindBounceRate)
	if err != nil {
		t.Fatalf("bounce alert state: %v", err)
	}
	if state.ClearedAt != nil || state.LastRate != 0.1 {
		t.Fatalf("state after breach: %+v, want active at rate 0.1", state)
	}
	if _, err := st.GetAlertState(ctx, p.ID, KindComplaintRate); err == nil {
		t.Fatal("complaint state exists, want none (0 complaints seeded)")
	}
	n, sender, subject, text := alertEmails()
	if n != 1 {
		t.Fatalf("alert emails queued: %d, want 1", n)
	}
	if sender != "Herald Alerts <alerts@mail.acme.test>" {
		t.Fatalf("alert sender %q, want alerts@ on the sending domain", sender)
	}
	if !strings.Contains(subject, "Bounce rate alert") || !strings.Contains(text, "10.00%") || !strings.Contains(text, "Acme Inc") {
		t.Fatalf("alert mail:\nsubject: %s\nbody:\n%s", subject, text)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts: %d, want 1", capture.count())
	}
	got := capture.payload(t, 0)
	if got["kind"] != KindBounceRate || got["project_id"] != p.ID || got["threshold"] != 0.02 {
		t.Fatalf("webhook payload: %v, want bounce_rate/%s/0.02", got, p.ID)
	}
	if rate, _ := got["rate"].(float64); rate != 0.1 {
		t.Fatalf("webhook rate %v, want 0.1", got["rate"])
	}
	if got["fired_at"] == "" {
		t.Fatalf("webhook payload missing fired_at: %v", got)
	}

	// Still breaching: no duplicate firing, no second notice on either leg.
	if err := e.EvaluateOnce(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, _, _, _ := alertEmails(); n != 1 {
		t.Fatalf("alert emails after second pass: %d, want 1 (no duplicate)", n)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts after second pass: %d, want 1 (no duplicate)", capture.count())
	}

	// 25h later the seeded events fall out of the 24h window: the episode
	// clears with one recovery notice.
	later := now.Add(25 * time.Hour)
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	state, err = st.GetAlertState(ctx, p.ID, KindBounceRate)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt == nil {
		t.Fatalf("state after window passed: %+v, want cleared", state)
	}
	if n, _, _, _ := alertEmails(); n != 2 {
		t.Fatalf("alert emails after clear: %d, want 2 (firing + recovery notice)", n)
	}
	if capture.count() != 2 {
		t.Fatalf("webhook posts after clear: %d, want 2 (firing + recovery notice)", capture.count())
	}
	if txt, _ := capture.payload(t, 1)["text"].(string); !strings.HasPrefix(txt, "[RESOLVED]") {
		t.Fatalf("recovery webhook text %q, want [RESOLVED] prefix", txt)
	}

	// A fresh breach after clearing fires again.
	seed(later, 10, 2) // bounce rate 2/10 = 20%
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	state, err = st.GetAlertState(ctx, p.ID, KindBounceRate)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt != nil || state.LastRate != 0.2 {
		t.Fatalf("state after re-breach: %+v, want active at rate 0.2", state)
	}
	if n, _, _, _ := alertEmails(); n != 3 {
		t.Fatalf("alert emails after re-breach: %d, want 3 (firing + recovery + refire)", n)
	}
	if capture.count() != 3 {
		t.Fatalf("webhook posts after re-breach: %d, want 3 (firing + recovery + refire)", capture.count())
	}
	if rate, _ := capture.payload(t, 2)["rate"].(float64); rate != 0.2 {
		t.Fatalf("refire webhook rate %v, want 0.2", capture.payload(t, 2)["rate"])
	}
}

func TestDNSDriftAlertFiresOnceClearsAndRefires(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	capture := &webhookCapture{}
	srv := httptest.NewServer(http.HandlerFunc(capture.handler))
	t.Cleanup(srv.Close)

	if _, err := st.SetAlertThresholds(ctx, p.ID, store.AlertThresholds{
		BounceRate: 0.02, ComplaintRate: 0.001,
		AlertEmails: []string{"ops@example.com"}, AlertWebhookURL: srv.URL,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), guard, "")

	alertEmails := func() (count int, subject, text string) {
		t.Helper()
		err := pool.QueryRow(ctx, `
			SELECT count(*), coalesce(max(subject), ''), coalesce(max(text), '')
			FROM emails WHERE project_id = $1 AND tags ->> 'alert' = 'dns_drift'`, p.ID).
			Scan(&count, &subject, &text)
		if err != nil {
			t.Fatal(err)
		}
		return count, subject, text
	}

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)

	// No drift yet: no state, no notices.
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAlertState(ctx, p.ID, KindDNSDrift); err == nil {
		t.Fatal("dns_drift state exists before any drift")
	}
	if capture.count() != 0 {
		t.Fatalf("webhook posts before drift: %d, want 0", capture.count())
	}

	// The health checker flags the domain: one notice per episode.
	if err := st.SetDomainHealth(ctx, d.ID, true, now); err != nil {
		t.Fatal(err)
	}
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	state, err := st.GetAlertState(ctx, p.ID, KindDNSDrift)
	if err != nil {
		t.Fatalf("dns_drift state: %v", err)
	}
	if state.ClearedAt != nil {
		t.Fatalf("state after drift: %+v, want active", state)
	}
	if n, subject, text := alertEmails(); n != 1 {
		t.Fatalf("drift alert emails: %d, want 1", n)
	} else if !strings.Contains(subject, "DNS drift") || !strings.Contains(text, "mail.acme.test") {
		t.Fatalf("drift alert mail:\nsubject: %s\nbody:\n%s", subject, text)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts: %d, want 1", capture.count())
	}
	got := capture.payload(t, 0)
	if got["kind"] != KindDNSDrift || got["project_id"] != p.ID {
		t.Fatalf("webhook payload: %v, want dns_drift/%s", got, p.ID)
	}
	domains, _ := got["domains"].([]any)
	if len(domains) != 1 || domains[0] != "mail.acme.test" {
		t.Fatalf("webhook domains %v, want [mail.acme.test]", got["domains"])
	}
	if _, err := st.GetAlertState(ctx, p.ID, KindBounceRate); err == nil {
		t.Fatal("bounce state exists, want none (drift only)")
	}

	// Still drifting: no duplicate firing.
	if err := e.EvaluateOnce(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := alertEmails(); n != 1 {
		t.Fatalf("alert emails after second pass: %d, want 1 (no duplicate)", n)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts after second pass: %d, want 1 (no duplicate)", capture.count())
	}

	// Records restored: episode clears with one recovery notice.
	if err := st.SetDomainHealth(ctx, d.ID, false, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	state, err = st.GetAlertState(ctx, p.ID, KindDNSDrift)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt == nil {
		t.Fatalf("state after restore: %+v, want cleared", state)
	}
	if n, _, _ := alertEmails(); n != 2 {
		t.Fatalf("alert emails after clear: %d, want 2 (firing + recovery notice)", n)
	}
	if capture.count() != 2 {
		t.Fatalf("webhook posts after clear: %d, want 2 (firing + recovery notice)", capture.count())
	}

	// A fresh drift episode fires again.
	if err := st.SetDomainHealth(ctx, d.ID, true, later); err != nil {
		t.Fatal(err)
	}
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := alertEmails(); n != 3 {
		t.Fatalf("alert emails after re-drift: %d, want 3 (firing + recovery + refire)", n)
	}
	if capture.count() != 3 {
		t.Fatalf("webhook posts after re-drift: %d, want 3 (firing + recovery + refire)", capture.count())
	}
}

func TestDomainBlocklistedAlertFiresOnceClearsAndRefires(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	capture := &webhookCapture{}
	srv := httptest.NewServer(http.HandlerFunc(capture.handler))
	t.Cleanup(srv.Close)

	if _, err := st.SetAlertThresholds(ctx, p.ID, store.AlertThresholds{
		BounceRate: 0.02, ComplaintRate: 0.001,
		AlertEmails: []string{"ops@example.com"}, AlertWebhookURL: srv.URL,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), guard, "")

	alertEmails := func() (count int, subject, text string) {
		t.Helper()
		err := pool.QueryRow(ctx, `
			SELECT count(*), coalesce(max(subject), ''), coalesce(max(text), '')
			FROM emails WHERE project_id = $1 AND tags ->> 'alert' = 'domain_blocklisted'`, p.ID).
			Scan(&count, &subject, &text)
		if err != nil {
			t.Fatal(err)
		}
		return count, subject, text
	}

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)

	// Clean: no state, no notices.
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAlertState(ctx, p.ID, KindDomainBlocklisted); err == nil {
		t.Fatal("domain_blocklisted state exists before any listing")
	}
	if capture.count() != 0 {
		t.Fatalf("webhook posts before listing: %d, want 0", capture.count())
	}

	// The blocklist checker lists the domain: one notice per episode.
	if err := st.SetDomainBlocklist(ctx, d.ID, []string{"zen.spamhaus.org"}, now); err != nil {
		t.Fatal(err)
	}
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	state, err := st.GetAlertState(ctx, p.ID, KindDomainBlocklisted)
	if err != nil {
		t.Fatalf("domain_blocklisted state: %v", err)
	}
	if state.ClearedAt != nil {
		t.Fatalf("state after listing: %+v, want active", state)
	}
	if n, subject, text := alertEmails(); n != 1 {
		t.Fatalf("blocklisted alert emails: %d, want 1", n)
	} else if !strings.Contains(subject, "Domain blocklisted") || !strings.Contains(text, "mail.acme.test") {
		t.Fatalf("blocklisted alert mail:\nsubject: %s\nbody:\n%s", subject, text)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts: %d, want 1", capture.count())
	}
	got := capture.payload(t, 0)
	if got["kind"] != KindDomainBlocklisted || got["project_id"] != p.ID {
		t.Fatalf("webhook payload: %v, want domain_blocklisted/%s", got, p.ID)
	}
	domains, _ := got["domains"].([]any)
	if len(domains) != 1 || domains[0] != "mail.acme.test" {
		t.Fatalf("webhook domains %v, want [mail.acme.test]", got["domains"])
	}
	if _, err := st.GetAlertState(ctx, p.ID, KindDNSDrift); err == nil {
		t.Fatal("dns_drift state exists, want none (blocklist only)")
	}

	// Still listed: no duplicate firing.
	if err := e.EvaluateOnce(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := alertEmails(); n != 1 {
		t.Fatalf("alert emails after second pass: %d, want 1 (no duplicate)", n)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts after second pass: %d, want 1 (no duplicate)", capture.count())
	}

	// Delisted: episode clears with one recovery notice.
	if err := st.SetDomainBlocklist(ctx, d.ID, []string{}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	state, err = st.GetAlertState(ctx, p.ID, KindDomainBlocklisted)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt == nil {
		t.Fatalf("state after delisting: %+v, want cleared", state)
	}
	if n, _, _ := alertEmails(); n != 2 {
		t.Fatalf("alert emails after clear: %d, want 2 (firing + recovery notice)", n)
	}
	if capture.count() != 2 {
		t.Fatalf("webhook posts after clear: %d, want 2 (firing + recovery notice)", capture.count())
	}

	// A fresh listing episode fires again.
	if err := st.SetDomainBlocklist(ctx, d.ID, []string{"bl.spamhaus.org"}, later); err != nil {
		t.Fatal(err)
	}
	if err := e.EvaluateOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := alertEmails(); n != 3 {
		t.Fatalf("alert emails after re-listing: %d, want 3 (firing + recovery + refire)", n)
	}
	if capture.count() != 3 {
		t.Fatalf("webhook posts after re-listing: %d, want 3 (firing + recovery + refire)", capture.count())
	}
}

// Concurrent passes racing to clear one episode produce exactly one
// [RESOLVED] notice: only the pass whose ClearAlertState matched the
// episode's fired_at (RowsAffected == 1) delivers; the losers see
// cleared=false (or an already-cleared row) and stay silent.
func TestResolvedNoticeOnceUnderConcurrentClears(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	capture := &webhookCapture{}
	srv := httptest.NewServer(http.HandlerFunc(capture.handler))
	t.Cleanup(srv.Close)

	if _, err := st.SetAlertThresholds(ctx, p.ID, store.AlertThresholds{
		BounceRate: 0.02, ComplaintRate: 0.001, AlertWebhookURL: srv.URL,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), guard, "")

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)
	at := now.Add(-time.Hour)
	for i := range 10 {
		subject := fmt.Sprintf("seed_%d", i)
		if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at) VALUES ($1,$2,'email.sent','email',$3,$4)`, id.New("ev"), p.ID, subject, at); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at) VALUES ($1,$2,'email.bounced','email',$3,$4)`, id.New("ev"), p.ID, subject, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if capture.count() != 1 {
		t.Fatalf("webhook posts after breach: %d, want 1 (the firing)", capture.count())
	}

	// Eight passes race the clear at a time when the seeded events have
	// left the 24h window.
	later := now.Add(25 * time.Hour)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.EvaluateOnce(ctx, later)
		}()
	}
	wg.Wait()

	resolved := 0
	for i := 0; i < capture.count(); i++ {
		if txt, _ := capture.payload(t, i)["text"].(string); strings.HasPrefix(txt, "[RESOLVED]") {
			resolved++
		}
	}
	if resolved != 1 {
		t.Fatalf("[RESOLVED] notices = %d, want exactly 1 (webhook posts=%d)", resolved, capture.count())
	}
	state, err := st.GetAlertState(ctx, p.ID, KindBounceRate)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt == nil {
		t.Fatalf("state after concurrent clears: %+v, want cleared", state)
	}
}

func TestNoTargetsNoEvaluation(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "quiet", "Quiet", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	targets, err := st.ListAlertTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.ProjectID == p.ID {
			t.Fatal("project without targets listed as an alert target")
		}
	}
}

func TestEvaluateOnceConcurrentProjects(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	var inflight, maxInflight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inflight.Add(1)
		for {
			m := maxInflight.Load()
			if cur <= m || maxInflight.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
		inflight.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)
	at := now.Add(-time.Hour)
	for i := range 4 {
		slug := fmt.Sprintf("conc%d", i)
		p, _, _, err := st.CreateProject(ctx, slug, slug, []apikey.Scope{apikey.Admin})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetAlertThresholds(ctx, p.ID, store.AlertThresholds{
			BounceRate: 0.02, ComplaintRate: 0.001, AlertWebhookURL: srv.URL,
		}, store.EventActor{}); err != nil {
			t.Fatal(err)
		}
		for j := range 10 {
			subject := fmt.Sprintf("seed_%s_%d", slug, j)
			if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at) VALUES ($1,$2,'email.sent','email',$3,$4)`, id.New("ev"), p.ID, subject, at); err != nil {
				t.Fatal(err)
			}
			if j == 0 {
				if _, err := pool.Exec(ctx, `INSERT INTO events (id, project_id, type, subject_type, subject_id, created_at) VALUES ($1,$2,'email.bounced','email',$3,$4)`, id.New("ev"), p.ID, subject, at); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), guard, "", WithConcurrency(4))
	start := time.Now()
	if err := e.EvaluateOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if got := maxInflight.Load(); got < 3 {
		t.Fatalf("max concurrent webhook deliveries = %d, want >=3", got)
	}
	if elapsed := time.Since(start); elapsed >= 550*time.Millisecond {
		t.Fatalf("EvaluateOnce elapsed = %v, want <550ms (sequential would be >=600ms)", elapsed)
	}
}

// A failed webhook POST surfaces a *url.Error embedding the full
// target URL — Slack/Discord token paths and Telegram bot tokens must
// never reach a returned error or a log line.
func TestDeliverWebhookErrorRedactsURLSecrets(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	secretURL := srv.URL + "/services/TSECRETTEAM/BSECRETCHAN/supersecrettoken"
	srv.Close() // connection refused from here on; the path still rides the url.Error

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	e := New(nil, slog.New(slog.NewTextHandler(&logBuf, nil)), guard, "")
	f := firing{
		target: store.AlertTarget{
			ProjectID: "pr_1",
			Thresholds: store.AlertThresholds{
				BounceRate: 0.02, ComplaintRate: 0.001, AlertWebhookURL: secretURL,
			},
		},
		kind: KindBounceRate, rate: 0.1, threshold: 0.02, firedAt: time.Now(),
	}
	err = e.deliverWebhook(ctx, f)
	if err == nil {
		t.Fatal("deliverWebhook to a closed server: err=nil, want a failure")
	}
	for _, secret := range []string{"supersecrettoken", "TSECRETTEAM", "BSECRETCHAN", "/services/"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("deliverWebhook error leaked %q: %v", secret, err)
		}
	}
	// The delivery log line carries the sanitized error too.
	e.deliver(ctx, f)
	logged := logBuf.String()
	if !strings.Contains(logged, "alert webhook delivery") {
		t.Fatalf("expected a webhook delivery log line, got:\n%s", logged)
	}
	for _, secret := range []string{"supersecrettoken", "TSECRETTEAM", "BSECRETCHAN", "/services/"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("webhook delivery log leaked %q:\n%s", secret, logged)
		}
	}
}

func TestSanitizeWebhookErrorStripsURL(t *testing.T) {
	for _, raw := range []string{
		"https://api.telegram.org/bot123456:SECRET-BOT-TOKEN/sendMessage?chat_id=42",
		"https://discord.com/api/webhooks/123456/SECRET-DISCORD-TOKEN",
		"https://hooks.slack.com/services/T1/B1/SECRET-SLACK-TOKEN",
	} {
		ue := &url.Error{Op: "Post", URL: raw, Err: errors.New("dial tcp: connection refused")}
		got := sanitizeWebhookError(ue)
		if got == nil || strings.Contains(got.Error(), "SECRET") || strings.Contains(got.Error(), "bot123456") || strings.Contains(got.Error(), raw) {
			t.Fatalf("sanitize(%q) = %v, want the bare inner error", raw, got)
		}
		if !strings.Contains(got.Error(), "connection refused") {
			t.Fatalf("sanitize(%q) = %v, want the inner diagnosis kept", raw, got)
		}
		// Wrapped the same way a caller might wrap it.
		if wrapped := sanitizeWebhookError(fmt.Errorf("post alert: %w", ue)); strings.Contains(wrapped.Error(), "SECRET") {
			t.Fatalf("sanitize(wrapped %q) leaked the URL: %v", raw, wrapped)
		}
	}
	if err := sanitizeWebhookError(nil); err != nil {
		t.Fatalf("sanitize(nil) = %v, want nil", err)
	}
	plain := errors.New("plain failure")
	if got := sanitizeWebhookError(plain); !errors.Is(got, plain) {
		t.Fatalf("sanitize(plain) = %v, want passthrough", got)
	}
}

func TestAlertWebhookFormats(t *testing.T) {
	base := webhookPayload{
		Kind: KindBounceRate, ProjectID: "pr_1", Rate: 0.1, Threshold: 0.02,
		FiredAt: "2026-12-15T10:00:00Z", Text: "[herald] Bounce rate alert", Alert: KindBounceRate,
	}
	decode := func(t *testing.T, raw string, payload webhookPayload) map[string]any {
		t.Helper()
		body, err := marshalAlertWebhook(raw, payload)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("marshal %s: %v (%s)", raw, err, body)
		}
		return m
	}
	t.Run("slack default keeps text and alert", func(t *testing.T) {
		m := decode(t, "https://hooks.slack.com/services/T1/B1/xyz", base)
		if m["text"] != base.Text || m["alert"] != KindBounceRate || m["kind"] != KindBounceRate {
			t.Fatalf("slack payload=%v", m)
		}
	})
	t.Run("generic default keeps text and alert", func(t *testing.T) {
		m := decode(t, "https://example.com/alerts", base)
		if m["text"] != base.Text || m["alert"] != KindBounceRate {
			t.Fatalf("generic payload=%v", m)
		}
	})
	t.Run("discord content", func(t *testing.T) {
		m := decode(t, "https://discord.com/api/webhooks/123/abc", base)
		if m["content"] != base.Text {
			t.Fatalf("discord payload=%v, want content=%q", m, base.Text)
		}
		if _, ok := m["text"]; ok {
			t.Fatalf("discord payload carries text key: %v", m)
		}
		m = decode(t, "https://discordapp.com/api/webhooks/123/abc", base)
		if m["content"] != base.Text {
			t.Fatalf("discordapp payload=%v", m)
		}
	})
	t.Run("teams adaptive card", func(t *testing.T) {
		for _, raw := range []string{
			"https://example.webhook.office.com/webhookb2/abc",
			"https://prod-00.logic.azure.com/workflows/abc",
			"https://example.powerplatform.com/flows/abc",
		} {
			m := decode(t, raw, base)
			atts, _ := m["attachments"].([]any)
			if m["type"] != "message" || len(atts) != 1 {
				t.Fatalf("teams %s payload=%v", raw, m)
			}
			att := atts[0].(map[string]any)
			content := att["content"].(map[string]any)
			body := content["body"].([]any)
			block := body[0].(map[string]any)
			if att["contentType"] != "application/vnd.microsoft.card.adaptive" || block["text"] != base.Text {
				t.Fatalf("teams %s card=%v", raw, att)
			}
		}
	})
	t.Run("telegram text preserving chat_id query", func(t *testing.T) {
		m := decode(t, "https://api.telegram.org/botTOKEN/sendMessage?chat_id=42", base)
		if m["text"] != base.Text || m["chat_id"] != "42" {
			t.Fatalf("telegram payload=%v, want text + chat_id=42", m)
		}
	})
	t.Run("resolved notice text", func(t *testing.T) {
		f := firing{
			target: store.AlertTarget{ProjectID: "pr_1", Name: "Acme", Slug: "acme"},
			kind:   KindBounceRate, rate: 0.005, threshold: 0.02, count: 1, sent: 200, resolved: true,
		}
		if txt := f.noticeText(); !strings.HasPrefix(txt, "[RESOLVED]") {
			t.Fatalf("resolved notice=%q, want [RESOLVED] prefix", txt)
		}
		m := decode(t, "https://discord.com/api/webhooks/1/a", webhookPayload{Text: f.noticeText(), Alert: f.kind})
		if content, _ := m["content"].(string); !strings.HasPrefix(content, "[RESOLVED]") {
			t.Fatalf("resolved discord content=%q", content)
		}
	})
}
