package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
)

const campaignBase = "https://mail.example.com"

// campaignEnv is a project that can send broadcasts, its real API and the
// fan-out worker's step.
type campaignEnv struct {
	t       *testing.T
	d       Deps
	r       http.Handler
	project string
	key     string
	seg     store.Segment
	topic   store.Topic
	opts    store.FanOutOptions
}

func newCampaignEnv(t *testing.T) *campaignEnv {
	t.Helper()
	d, proj, key, seg, topic := broadcastSetup(t)
	sk := testSecretKey()
	d.SecretKey, d.PublicURL = sk, campaignBase
	return &campaignEnv{t: t, d: d, r: New(d), project: proj.ID, key: key, seg: seg, topic: topic,
		opts: store.FanOutOptions{PublicURL: campaignBase, TokenKey: sk[:]}}
}

func (e *campaignEnv) call(method, path string, body any, want int) map[string]any {
	e.t.Helper()
	rec := jsonRequest(e.t, e.r, method, path, e.key, body, nil)
	if rec.Code != want {
		e.t.Fatalf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return out
}

func (e *campaignEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.d.DB.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("exec: %v", err)
	}
}

func (e *campaignEnv) contact(email string) string {
	e.t.Helper()
	c, err := e.d.Store.CreateContact(context.Background(), e.project, email, json.RawMessage(`{}`), store.EventActor{})
	if err != nil {
		e.t.Fatal(err)
	}
	return c.ID
}

func (e *campaignEnv) template(html, text string) string {
	e.t.Helper()
	tpl, err := e.d.Store.CreateTemplate(context.Background(), e.project, "t"+fmt.Sprint(time.Now().UnixNano()), "Autumn news", &html, &text, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return tpl.ID
}

func (e *campaignEnv) broadcast(extra map[string]any) string {
	e.t.Helper()
	body := map[string]any{"name": "Autumn", "from": "news@example.com", "segment_id": e.seg.ID}
	for k, v := range extra {
		body[k] = v
	}
	if body["template_id"] == nil {
		body["template_id"] = e.template(`<p>Hello</p><a href="https://acme.test/x">Read</a>`, "Hello")
	}
	return e.call("POST", "/v1/broadcasts", body, http.StatusCreated)["id"].(string)
}

func (e *campaignEnv) fanOut() bool {
	e.t.Helper()
	ok, err := e.d.Store.FanOutBroadcastOnce(context.Background(), e.opts)
	if err != nil {
		e.t.Fatalf("fan-out: %v", err)
	}
	return ok
}

func (e *campaignEnv) send(id string) map[string]any {
	e.t.Helper()
	e.call("POST", "/v1/broadcasts/"+id+"/start", nil, http.StatusOK)
	for i := 0; i < 5 && e.fanOut(); i++ {
	}
	return e.call("GET", "/v1/broadcasts/"+id, nil, http.StatusOK)
}

// mail returns the bodies and headers queued for one address by a broadcast.
func (e *campaignEnv) mail(broadcast, email string) (html, text, headers string) {
	e.t.Helper()
	if err := e.d.DB.QueryRow(context.Background(), `
		SELECT coalesce(m.html, ''), coalesce(m.text, ''), m.headers::text FROM broadcast_sends bs
		JOIN emails m ON m.id = bs.email_id JOIN contacts c ON c.id = bs.contact_id
		WHERE bs.broadcast_id = $1 AND c.email_address = $2`, broadcast, email).Scan(&html, &text, &headers); err != nil {
		e.t.Fatalf("queued mail for %s: %v", email, err)
	}
	return html, text, headers
}

func wantCounts(t *testing.T, b map[string]any, pending, suppressed float64) {
	t.Helper()
	if b["pending_count"] != pending || b["suppressed_count"] != suppressed {
		t.Fatalf("pending %v suppressed %v, want %v and %v", b["pending_count"], b["suppressed_count"], pending, suppressed)
	}
}

// One click must stop the next segment-only broadcast, with or without topics.
func TestOneClickUnsubscribeStopsBroadcasts(t *testing.T) {
	for _, topics := range []bool{false, true} {
		t.Run(fmt.Sprintf("topics=%v", topics), func(t *testing.T) {
			e := newCampaignEnv(t)
			if !topics {
				e.exec(`DELETE FROM topics WHERE project_id = $1`, e.project)
			}
			e.contact("ada@example.com")
			e.contact("bea@example.com")
			first := e.broadcast(nil)
			wantCounts(t, e.send(first), 2, 0)

			_, text, headers := e.mail(first, "ada@example.com")
			_, rest, ok := strings.Cut(text, campaignBase+"/unsubscribe/")
			if !ok || !strings.Contains(headers, "List-Unsubscribe=One-Click") {
				t.Fatalf("no unsubscribe link or header: %s %s", text, headers)
			}
			token := strings.Fields(rest)[0]
			rec := httptest.NewRecorder()
			e.r.ServeHTTP(rec, httptest.NewRequest("POST", "/unsubscribe/"+token, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("one-click: %d %s", rec.Code, rec.Body)
			}

			wantCounts(t, e.send(e.broadcast(nil)), 1, 1)
			if got := e.call("GET", "/v1/broadcasts/"+first, nil, http.StatusOK); got["unsubscribed_count"] != float64(1) {
				t.Fatalf("the opt-out was not attributed: %v", got["unsubscribed_count"])
			}
		})
	}
}

func TestContactUnsubscribedFlagIsHonored(t *testing.T) {
	e := newCampaignEnv(t)
	id := e.contact("ada@example.com")
	e.contact("bea@example.com")

	if got := e.call("PATCH", "/v1/contacts/"+id, map[string]any{"unsubscribed": true}, http.StatusOK); got["unsubscribed"] != true {
		t.Fatalf("contact: %v", got)
	}
	wantCounts(t, e.send(e.broadcast(nil)), 1, 1)
	e.call("PATCH", "/v1/contacts/"+id, map[string]any{"unsubscribed": false}, http.StatusOK)
	wantCounts(t, e.send(e.broadcast(nil)), 2, 0)

	// The same flag through the Resend-compatible API.
	e.call("PATCH", "/resend/contacts/"+id, map[string]any{"unsubscribed": true}, http.StatusOK)
	wantCounts(t, e.send(e.broadcast(nil)), 1, 1)
}

func TestCampaignFooterAndUTM(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"legal_name": "Acme s.r.o.", "postal_address": "Main 1, Prague"}, http.StatusOK)
	id := e.broadcast(map[string]any{"utm": map[string]any{"source": "herald", "campaign": "autumn"}})
	e.send(id)
	html, text, _ := e.mail(id, "ada@example.com")
	for _, want := range []string{"Acme s.r.o.", "Main 1, Prague", campaignBase + "/unsubscribe/"} {
		if !strings.Contains(html, want) || !strings.Contains(text, want) {
			t.Errorf("the footer lacks %q:\n%s\n%s", want, html, text)
		}
	}
	if !strings.Contains(html, "utm_source=herald") || strings.Contains(html[strings.Index(html, "/unsubscribe/"):], "utm_source") {
		t.Errorf("utm must tag content links only: %s", html)
	}

	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"auto_footer": false}, http.StatusOK)
	plain := e.broadcast(nil)
	e.send(plain)
	if html, _, _ := e.mail(plain, "ada@example.com"); strings.Contains(html, "Acme s.r.o.") {
		t.Errorf("footer added although it is off: %s", html)
	}
}

func TestCampaignSettingsValidation(t *testing.T) {
	e := newCampaignEnv(t)
	got := e.call("GET", "/v1/settings/campaigns", nil, http.StatusOK)
	if got["auto_footer"] != true || got["reputation_guard"] != true || got["require_checks"] != false {
		t.Fatalf("new project defaults: %v", got)
	}
	for _, bad := range []map[string]any{
		{}, {"locale": "xx"}, {"privacy_url": "javascript:alert(1)"}, {"frequency_cap": -1}, {"frequency_days": 0},
		{"legal_name": "a\nb"}, {"postal_address": strings.Repeat("x", 501)},
	} {
		e.call("PATCH", "/v1/settings/campaigns", bad, http.StatusBadRequest)
	}
}

func TestCampaignFrequencyCap(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"frequency_cap": 1, "frequency_days": 7}, http.StatusOK)
	first := e.broadcast(nil)
	wantCounts(t, e.send(first), 1, 0)
	second := e.broadcast(nil)
	wantCounts(t, e.send(second), 0, 1)
	skipped := e.call("GET", "/v1/broadcasts/"+second+"/insights", nil, http.StatusOK)["skipped"].([]any)
	if len(skipped) != 1 || skipped[0].(map[string]any)["reason"] != "frequency_cap" {
		t.Fatalf("skipped: %v", skipped)
	}
	// Outside the window the contact is reachable again.
	e.exec(`UPDATE broadcast_sends SET created_at = now() - interval '8 days'`)
	wantCounts(t, e.send(e.broadcast(nil)), 1, 0)
}

func TestCampaignThrottle(t *testing.T) {
	e := newCampaignEnv(t)
	for i := range 3 {
		e.contact(fmt.Sprintf("c%d@example.com", i))
	}
	id := e.broadcast(map[string]any{"throttle_per_hour": 60})
	b := e.send(id)
	if b["status"] != "sending" || b["pending_count"] != float64(1) {
		t.Fatalf("one a minute expected after the first pass: %v", b)
	}
	e.exec(`UPDATE broadcasts SET next_batch_at = now() - interval '1 second' WHERE id = $1`, id)
	e.fanOut()
	if b := e.call("GET", "/v1/broadcasts/"+id, nil, http.StatusOK); b["pending_count"] != float64(2) {
		t.Fatalf("second batch: %v", b)
	}
	e.call("POST", "/v1/broadcasts", map[string]any{"name": "x", "from": "news@example.com", "segment_id": e.seg.ID, "template_id": e.template("<p>x</p>", "x"), "throttle_per_hour": 0}, http.StatusBadRequest)
}

func TestReputationGuardPausesAndResumes(t *testing.T) {
	e := newCampaignEnv(t)
	for i := range 130 {
		e.contact(fmt.Sprintf("c%03d@example.com", i))
	}
	// 6000 an hour is batches of 100, so 30 people are left when it trips.
	id := e.broadcast(map[string]any{"throttle_per_hour": 6000})
	e.call("POST", "/v1/broadcasts/"+id+"/start", nil, http.StatusOK)
	e.fanOut()
	e.exec(`UPDATE emails SET status = 'delivered' WHERE project_id = $1`, e.project)
	e.exec(`UPDATE emails SET status = 'complained' WHERE id IN (SELECT id FROM emails WHERE project_id = $1 ORDER BY id LIMIT 5)`, e.project)
	due := func() {
		e.exec(`UPDATE broadcasts SET next_batch_at = NULL, guard_checked_at = NULL WHERE id = $1`, id)
	}
	due()
	e.fanOut()
	b := e.call("GET", "/v1/broadcasts/"+id, nil, http.StatusOK)
	if b["status"] != "paused" || b["pause_reason"] != "complaint_rate" {
		t.Fatalf("guard: %v", b)
	}
	if events, _, err := e.d.Store.ListEvents(context.Background(), e.project, id, "broadcast.paused", "", 10); err != nil || len(events) != 1 {
		t.Fatalf("paused events: %d %v", len(events), err)
	}

	// Resuming is the operator's decision; the guard does not trip twice.
	if b := e.call("POST", "/v1/broadcasts/"+id+"/resume", nil, http.StatusOK); b["pause_reason"] != nil {
		t.Fatalf("resume kept the reason: %v", b)
	}
	due()
	e.fanOut()
	if b := e.call("GET", "/v1/broadcasts/"+id, nil, http.StatusOK); b["status"] == "paused" || b["recipient_count"] != float64(130) {
		t.Fatalf("after resume: %v", b)
	}
}

func TestRequiredChecksGateEveryWayToStart(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"require_checks": true}, http.StatusOK)

	id := e.broadcast(nil)
	pre := e.call("GET", "/v1/broadcasts/"+id+"/preflight", nil, http.StatusOK)
	if pre["ready"] != false {
		t.Fatalf("no sender identity must not be ready: %v", pre)
	}
	got := e.call("POST", "/v1/broadcasts/"+id+"/start", nil, http.StatusUnprocessableEntity)
	if got["error"].(map[string]any)["code"] != "campaign_checks_failed" {
		t.Fatalf("start: %v", got)
	}
	rec := jsonRequest(t, e.r, "POST", "/resend/broadcasts/"+id+"/send", e.key, map[string]any{}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("resend send: %d %s", rec.Code, rec.Body)
	}

	// A schedule that comes due pauses instead of sending.
	sched := e.broadcast(map[string]any{"scheduled_at": time.Now().Add(time.Hour)})
	e.exec(`UPDATE broadcasts SET scheduled_at = now() - interval '1 second' WHERE id = $1`, sched)
	e.fanOut()
	if b := e.call("GET", "/v1/broadcasts/"+sched, nil, http.StatusOK); b["status"] != "paused" || b["pause_reason"] != "checks_failed" || b["recipient_count"] != float64(0) {
		t.Fatalf("scheduled: %v", b)
	}

	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"legal_name": "Acme", "postal_address": "Main 1"}, http.StatusOK)
	pre = e.call("GET", "/v1/broadcasts/"+id+"/preflight", nil, http.StatusOK)
	if pre["ready"] != true || pre["audience"].(map[string]any)["deliverable"] != float64(1) || pre["sample"] == nil {
		t.Fatalf("preflight: %v", pre)
	}
	wantCounts(t, e.send(id), 1, 0)
}

func TestUpdateBroadcast(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	id := e.broadcast(map[string]any{"topic_id": e.topic.ID, "throttle_per_hour": 100})
	path := "/v1/broadcasts/" + id
	got := e.call("PATCH", path, map[string]any{"name": "Winter", "topic_id": nil, "throttle_per_hour": nil, "utm": map[string]any{"source": "x"}}, http.StatusOK)
	if got["name"] != "Winter" || got["topic_id"] != nil || got["throttle_per_hour"] != nil || got["segment_id"] != e.seg.ID || got["utm"] == nil {
		t.Fatalf("patched: %v", got)
	}
	for _, bad := range []map[string]any{
		{}, {"segment_id": nil}, {"template_id": "tp_nope"}, {"topic_id": "to_nope"}, {"throttle_per_hour": 0},
		{"scheduled_at": "2020-01-01T00:00:00Z"}, {"utm": map[string]any{"source": strings.Repeat("x", 101)}},
	} {
		e.call("PATCH", path, bad, http.StatusBadRequest)
	}
	if got := e.call("PATCH", path, map[string]any{"scheduled_at": time.Now().Add(time.Hour)}, http.StatusOK); got["status"] != "scheduled" {
		t.Fatalf("schedule: %v", got)
	}
	if got := e.call("PATCH", path, map[string]any{"scheduled_at": nil}, http.StatusOK); got["status"] != "draft" {
		t.Fatalf("unschedule: %v", got)
	}
	e.send(id)
	e.call("PATCH", path, map[string]any{"name": "Late"}, http.StatusConflict)
	e.call("PATCH", "/v1/broadcasts/bc_nope", map[string]any{"name": "x"}, http.StatusNotFound)
}

func TestBroadcastTestSend(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	id := e.broadcast(nil)
	got := e.call("POST", "/v1/broadcasts/"+id+"/test", map[string]any{"to": []string{"me@example.com"}}, http.StatusAccepted)
	sent := got["data"].([]any)
	if len(sent) != 1 {
		t.Fatalf("test send: %v", got)
	}
	var subject, text string
	if err := e.d.DB.QueryRow(context.Background(), `SELECT subject, text FROM emails WHERE id = $1`, sent[0].(map[string]any)["email_id"]).Scan(&subject, &text); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(subject, "[Test] ") || !strings.Contains(text, campaignBase+"/unsubscribe/test") {
		t.Fatalf("test mail %q %q", subject, text)
	}
	if b := e.call("GET", "/v1/broadcasts/"+id, nil, http.StatusOK); b["status"] != "draft" || b["recipient_count"] != float64(0) {
		t.Fatalf("a test must not start the broadcast: %v", b)
	}
	e.call("POST", "/v1/broadcasts/"+id+"/test", map[string]any{"to": []string{}}, http.StatusBadRequest)
	e.call("POST", "/v1/broadcasts/"+id+"/test", map[string]any{"to": []string{"nope"}}, http.StatusBadRequest)
}

func TestBroadcastInsights(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	id := e.broadcast(nil)
	e.send(id)
	var email string
	if err := e.d.DB.QueryRow(context.Background(), `SELECT email_id FROM broadcast_sends WHERE broadcast_id = $1`, id).Scan(&email); err != nil {
		t.Fatal(err)
	}
	for i, data := range []string{`{"url":"https://acme.test/x"}`, `{"url":"https://acme.test/x"}`, `{"url":"https://acme.test/x","bot":true}`} {
		e.exec(`INSERT INTO events (id, project_id, type, subject_type, subject_id, data) VALUES ($1, $2, 'email.clicked', 'email', $3, $4)`,
			fmt.Sprintf("ev_click_%d", i), e.project, email, data)
	}
	got := e.call("GET", "/v1/broadcasts/"+id+"/insights", nil, http.StatusOK)
	links := got["links"].([]any)
	if len(links) != 1 {
		t.Fatalf("links: %v", got)
	}
	if l := links[0].(map[string]any); l["clicks"] != float64(2) || l["unique_clicks"] != float64(1) || got["bot_events"] != float64(1) {
		t.Fatalf("insights: %v", got)
	}
	e.call("GET", "/v1/broadcasts/bc_nope/insights", nil, http.StatusNotFound)
}

// People who had left every topic before the upgrade become opted out.
func TestCampaignGateKeepsStateConflict(t *testing.T) {
	e := newCampaignEnv(t)
	e.contact("ada@example.com")
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"legal_name": "Acme", "postal_address": "Main 1"}, http.StatusOK)
	id := e.broadcast(nil)
	e.send(id)
	// Make preflight fail, then try to start the completed broadcast again:
	// the state conflict must win over the check failure.
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"require_checks": true, "legal_name": "", "postal_address": ""}, http.StatusOK)
	got := e.call("POST", "/v1/broadcasts/"+id+"/start", nil, http.StatusConflict)
	if got["error"].(map[string]any)["code"] != "broadcast_state_conflict" {
		t.Fatalf("start completed broadcast: %v", got)
	}
	// Same for resuming a broadcast that is not paused while checks fail.
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"require_checks": false}, http.StatusOK)
	live := e.broadcast(nil)
	e.call("POST", "/v1/broadcasts/"+live+"/start", nil, http.StatusOK)
	e.call("PATCH", "/v1/settings/campaigns", map[string]any{"require_checks": true}, http.StatusOK)
	got = e.call("POST", "/v1/broadcasts/"+live+"/resume", nil, http.StatusConflict)
	if got["error"].(map[string]any)["code"] != "broadcast_state_conflict" {
		t.Fatalf("resume sending broadcast: %v", got)
	}
}

func TestCampaignMigrationBackfillsOptOuts(t *testing.T) {
	e := newCampaignEnv(t)
	left, stayed := e.contact("left@example.com"), e.contact("stayed@example.com")
	e.exec(`INSERT INTO subscriptions (contact_id, topic_id, status) VALUES ($1, $2, 'unsubscribed')`, left, e.topic.ID)
	raw, err := fs.ReadFile(migrations.FS, "20261228220000_campaign_compliance.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, backfill, _ := strings.Cut(string(raw), "UPDATE contacts")
	backfill, _, _ = strings.Cut(backfill, ";")
	e.exec("UPDATE contacts" + backfill)
	if got := e.call("GET", "/v1/contacts/"+left, nil, http.StatusOK); got["unsubscribed"] != true {
		t.Fatalf("left: %v", got)
	}
	if got := e.call("GET", "/v1/contacts/"+stayed, nil, http.StatusOK); got["unsubscribed"] != false {
		t.Fatalf("stayed: %v", got)
	}
}
