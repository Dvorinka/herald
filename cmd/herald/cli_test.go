package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigCheckOKAndProblems(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	env := map[string]string{
		"HERALD_DATABASE_URL": "postgres://x", "HERALD_SECRET_KEY": key,
		"HERALD_OUTBOUND_PROVIDER": "smtp", "HERALD_SMTP_HOST": "mail.example.com",
	}
	var out bytes.Buffer
	if err := configCheck(func(k string) string { return env[k] }, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "config ok") {
		t.Fatalf("out=%q", out.String())
	}
	empty := map[string]string{}
	if err := configCheck(func(k string) string { return empty[k] }, &out); err == nil {
		t.Fatal("want problems for empty env")
	}
}

func TestSendCLI(t *testing.T) {
	var gotAuth, gotIdem string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotIdem = r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key")
		json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(202)
		json.NewEncoder(w).Encode(map[string]string{"id": "em_1", "status": "queued"})
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_secret"}
	var out bytes.Buffer
	err := sendCLI(context.Background(), []string{"--from", "a@b.co", "--to", "c@d.co,e@f.co", "--subject", "Hi", "--text", "hello", "--message-id", "<inv-1@example.org>", "--idempotency-key", "k1", "--yes"}, func(k string) string { return env[k] }, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer hk_live_secret" || gotIdem != "k1" {
		t.Fatalf("auth=%q idem=%q", gotAuth, gotIdem)
	}
	if payload["subject"] != "Hi" || len(payload["to"].([]any)) != 2 || payload["message_id"] != "<inv-1@example.org>" {
		t.Fatalf("payload=%v", payload)
	}
	if out.String() != "em_1 queued\n" {
		t.Fatalf("out=%q", out.String())
	}
}

func TestKeysCLIAndReplay(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api-keys":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"id": "ak_1", "name": "ci", "prefix": "hk_live_ab12", "scopes": []string{"send"}, "created_at": "2026-01-01T00:00:00Z"},
				{"id": "ak_2", "name": "old", "prefix": "hk_live_cd34", "scopes": []string{"read"}, "created_at": "2026-01-01T00:00:00Z", "revoked_at": "2026-01-02T00:00:00Z"},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api-keys":
			var p map[string]any
			json.NewDecoder(r.Body).Decode(&p)
			if p["name"] != "ci" || p["scopes"].([]any)[0] != "send" {
				t.Errorf("create payload=%v", p)
			}
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(map[string]string{"id": "ak_3", "prefix": "hk_live_ef56", "key": "hk_live_secretvalue"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/api-keys/ak_1":
			w.WriteHeader(204)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/webhook-deliveries/wd_9/replay":
			w.WriteHeader(202)
			json.NewEncoder(w).Encode(map[string]string{"id": "wd_10", "status": "pending"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_admin"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	if err := keysCLI(context.Background(), []string{"list"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ak_1 hk_live_ab12 ci") || !strings.Contains(out.String(), "revoked=2026-01-02") || strings.Contains(out.String(), "secret") {
		t.Fatalf("list out=%q", out.String())
	}
	out.Reset()
	if err := keysCLI(context.Background(), []string{"create", "--name", "ci", "--scopes", "send,read"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "hk_live_secretvalue") {
		t.Fatalf("create out=%q", out.String())
	}
	out.Reset()
	if err := keysCLI(context.Background(), []string{"revoke", "ak_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "revoked ak_1\n" {
		t.Fatalf("revoke out=%q", out.String())
	}
	out.Reset()
	if err := replayCLI(context.Background(), []string{"wd_9", "--yes"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "wd_10 pending\n" {
		t.Fatalf("replay out=%q", out.String())
	}
	want := "GET /v1/api-keys|POST /v1/api-keys|DELETE /v1/api-keys/ak_1|POST /v1/webhook-deliveries/wd_9/replay"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
	if err := keysCLI(context.Background(), nil, getenv, &out, nil); err == nil {
		t.Fatal("want usage error for keys with no subcommand")
	}
	if err := replayCLI(context.Background(), nil, getenv, &out, nil); err == nil {
		t.Fatal("want usage error for replay with no id")
	}
}

func TestBulkWebhookReplayCLI(t *testing.T) {
	var calls []string
	var lastPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer hk_live_admin" {
			t.Errorf("auth=%q", r.Header.Get("Authorization"))
		}
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		lastPayload = p
		switch {
		case r.URL.Path == "/v1/webhook-endpoints/we_unknown/replay":
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "not_found", "message": "no such endpoint"}})
		case p["dry_run"] == true:
			json.NewEncoder(w).Encode(map[string]any{"matched": 150, "replayed": 0, "truncated": true})
		default:
			w.WriteHeader(202)
			json.NewEncoder(w).Encode(map[string]any{"matched": 2, "replayed": 2, "truncated": false})
		}
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_admin"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	err := webhooksCLI(context.Background(), []string{"replay", "we_1", "--status", "failed", "--after=2026-01-01T00:00:00Z", "--before", "2026-02-01T00:00:00Z"}, getenv, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "matched=2 replayed=2 truncated=false\n" {
		t.Fatalf("out=%q", out.String())
	}
	if lastPayload["status"] != "failed" || lastPayload["after"] != "2026-01-01T00:00:00Z" || lastPayload["before"] != "2026-02-01T00:00:00Z" || lastPayload["dry_run"] != nil {
		t.Fatalf("payload=%v", lastPayload)
	}
	out.Reset()
	if err := webhooksCLI(context.Background(), []string{"replay", "we_1", "--status", "delivered", "--dry-run"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "matched=150 replayed=0 truncated=true (dry run)\n" {
		t.Fatalf("dry-run out=%q", out.String())
	}
	if lastPayload["dry_run"] != true || lastPayload["after"] != nil {
		t.Fatalf("dry-run payload=%v", lastPayload)
	}
	// Top-level dispatch reaches the same command without a database.
	out.Reset()
	if err := run(context.Background(), []string{"webhooks", "replay", "we_1", "--yes"}, getenv, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "matched=2 replayed=2 truncated=false\n" {
		t.Fatalf("dispatch out=%q", out.String())
	}
	if err := webhooksCLI(context.Background(), []string{"replay", "we_unknown"}, getenv, &out, nil); err == nil || !strings.Contains(err.Error(), "not_found:") {
		t.Fatalf("unknown endpoint err=%v", err)
	}
	for _, tc := range [][]string{
		nil,
		{"list"},
		{"replay"},
		{"replay", "--status", "failed"},
		{"replay", "we_1", "--bogus"},
		{"replay", "we_1", "--status"},
		{"replay", "we_1", "--dry-run=true"},
		{"replay", "we_1", "extra"},
	} {
		if err := webhooksCLI(context.Background(), tc, getenv, &out, nil); err == nil {
			t.Fatalf("args=%v: want usage error", tc)
		}
	}
	want := "POST /v1/webhook-endpoints/we_1/replay|POST /v1/webhook-endpoints/we_1/replay|POST /v1/webhook-endpoints/we_1/replay|POST /v1/webhook-endpoints/we_unknown/replay"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
}

func TestEventsTailOnceAndDedupeOrder(t *testing.T) {
	var streamHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": "ev_2", "type": "email.sent", "subject_id": "em_1", "created_at": "2026-01-01T00:00:02Z"},
			{"id": "ev_1", "type": "email.queued", "subject_id": "em_1", "created_at": "2026-01-01T00:00:01Z"},
		}, "next_cursor": nil})
	})
	mux.HandleFunc("/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		streamHits.Add(1)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	var out bytes.Buffer
	if err := eventsTail(context.Background(), []string{"tail", "--once"}, func(k string) string { return env[k] }, &out, nil); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "email.queued") {
		t.Fatalf("lines=%v", lines)
	}
	if streamHits.Load() != 0 {
		t.Fatalf("--once opened the stream %d time(s); a live-only stream would hang", streamHits.Load())
	}
	if err := eventsTail(context.Background(), []string{"tail", "--once"}, func(k string) string { return env[k] }, &out, nil); err != nil {
		t.Fatal(err)
	}
}

func TestEventsTailOnceSubjectPageIsOldestFirst(t *testing.T) {
	var gotSubject string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		gotSubject = r.URL.Query().Get("subject_id")
		// With a subject the API pages oldest first already.
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": "ev_1", "type": "email.queued", "subject_id": "em_1", "created_at": "2026-01-01T00:00:01Z"},
			{"id": "ev_2", "type": "email.sent", "subject_id": "em_1", "created_at": "2026-01-01T00:00:02Z"},
		}, "next_cursor": nil})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	var out bytes.Buffer
	if err := eventsTail(context.Background(), []string{"tail", "--once", "--subject", "em_1"}, func(k string) string { return env[k] }, &out, nil); err != nil {
		t.Fatal(err)
	}
	if gotSubject != "em_1" {
		t.Fatalf("subject_id=%q", gotSubject)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "email.queued") {
		t.Fatalf("lines=%v", lines)
	}
}

func sseFrame(id, typ, detail string) string {
	row := map[string]string{"id": id, "type": typ, "subject_id": "em_1", "created_at": "2026-01-01T00:00:03Z"}
	if detail != "" {
		row["detail"] = detail
	}
	raw, _ := json.Marshal(row)
	return "id: " + id + "\nevent: " + typ + "\ndata: " + string(raw) + "\n\n"
}

func waitForTail(t *testing.T, out *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("tail output %q never contained %q", out.String(), want)
}

func runTail(t *testing.T, srvURL string, args ...string) (*lockedBuffer, context.CancelFunc, chan error) {
	t.Helper()
	env := map[string]string{"HERALD_API_URL": srvURL, "HERALD_API_KEY": "hk_live_x"}
	ctx, cancel := context.WithCancel(context.Background())
	out := &lockedBuffer{}
	done := make(chan error, 1)
	go func() { done <- eventsTail(ctx, args, func(k string) string { return env[k] }, out, nil) }()
	return out, cancel, done
}

func stopTail(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("tail after cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tail did not return after cancel")
	}
}

func eventsPageHandler(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
		{"id": "ev_2", "type": "email.sent", "subject_id": "em_1", "created_at": "2026-01-01T00:00:02Z"},
		{"id": "ev_1", "type": "email.queued", "subject_id": "em_1", "created_at": "2026-01-01T00:00:01Z"},
	}, "next_cursor": nil})
}

func TestEventsTailStreamsAfterInitialPage(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got["list_type"] = r.URL.Query().Get("type")
		mu.Unlock()
		eventsPageHandler(w, r)
	})
	mux.HandleFunc("/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got["after"] = r.URL.Query().Get("after")
		got["type"] = r.URL.Query().Get("type")
		got["auth"] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		writeStream(t, w, ": connected\n\n: heartbeat\n\n")
		writeStream(t, w, sseFrame("ev_3", "email.delivered", ""))
		writeStream(t, w, sseFrame("ev_4", "email.bounced", "mailbox gone"))
		flusher.Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	out, cancel, done := runTail(t, srv.URL, "tail", "--type", "email.*", "--interval", "10ms")
	waitForTail(t, out, "mailbox gone")
	stopTail(t, cancel, done)
	text := out.String()
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], "email.queued") || !strings.Contains(lines[2], "email.delivered") || !strings.Contains(lines[3], "email.bounced") {
		t.Fatalf("lines=%v", lines)
	}
	mu.Lock()
	defer mu.Unlock()
	if got["after"] != "ev_2" || got["type"] != "email.*" || got["list_type"] != "email.*" || got["auth"] != "Bearer hk_live_x" {
		t.Fatalf("requests=%v", got)
	}
}

func writeStream(t *testing.T, w http.ResponseWriter, s string) {
	t.Helper()
	if _, err := w.Write([]byte(s)); err != nil {
		t.Errorf("write stream: %v", err)
	}
}

func TestEventsTailReconnectsWithLastFrameID(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var secondAfter string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/events", eventsPageHandler)
	mux.HandleFunc("/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			writeStream(t, w, sseFrame("ev_3", "email.delivered", ""))
			flusher.Flush()
			return // server drops the stream: the tail must resume from ev_3
		}
		mu.Lock()
		secondAfter = r.URL.Query().Get("after")
		mu.Unlock()
		writeStream(t, w, sseFrame("ev_4", "email.bounced", ""))
		flusher.Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	out, cancel, done := runTail(t, srv.URL, "tail", "--interval", "10ms")
	waitForTail(t, out, "email.bounced")
	stopTail(t, cancel, done)
	mu.Lock()
	defer mu.Unlock()
	if secondAfter != "ev_3" {
		t.Fatalf("reconnect after=%q, want ev_3", secondAfter)
	}
	if n := strings.Count(out.String(), "email.delivered"); n != 1 {
		t.Fatalf("email.delivered printed %d times:\n%s", n, out.String())
	}
}

func TestEventsTailInvalidCursorRestartsLive(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var secondAfter = "unset"
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/events", eventsPageHandler)
	mux.HandleFunc("/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			writeStream(t, w, `{"error":{"code":"invalid_cursor","message":"unknown cursor"}}`)
			return
		}
		mu.Lock()
		secondAfter = r.URL.Query().Get("after")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		writeStream(t, w, sseFrame("ev_5", "email.delivered", ""))
		flusher.Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	out, cancel, done := runTail(t, srv.URL, "tail", "--interval", "10ms")
	waitForTail(t, out, "email.delivered")
	stopTail(t, cancel, done)
	mu.Lock()
	defer mu.Unlock()
	if secondAfter != "" {
		t.Fatalf("reconnect after=%q, want live-only (empty)", secondAfter)
	}
}

func TestDomainsCLI(t *testing.T) {
	var calls []string
	var project string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		project = r.Header.Get("Herald-Project")
		json.NewEncoder(w).Encode(map[string]any{"id": "d_1", "name": "mail.acme.test", "domain": "mail.acme.test", "records": []any{}, "instructions": []string{}})
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	if err := domainsCLI(context.Background(), []string{"list", "--project", "acme", "--json"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if project != "acme" || !strings.Contains(out.String(), `"id":"d_1"`) {
		t.Fatalf("project=%q out=%q", project, out.String())
	}
	out.Reset()
	if err := domainsCLI(context.Background(), []string{"create", "--name", "mail.acme.test", "--provider", "smtp"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := domainsCLI(context.Background(), []string{"records", "d_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := domainsCLI(context.Background(), []string{"verify", "d_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	want := "GET /v1/domains|POST /v1/domains|GET /v1/domains/d_1/records|POST /v1/domains/d_1/verify"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
}

func TestProvidersInboundSuppressionsCLI(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/raw") {
			_, _ = w.Write([]byte("From: a@b.co\r\n\r\nhello"))
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "x_1", "status": "ok", "data": []any{}})
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x", "HERALD_PROJECT": "envproj"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	run := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
	}
	run(providersCLI(context.Background(), []string{"list", "--json"}, getenv, &out, nil))
	run(inboundCLI(context.Background(), []string{"list", "--status", "received"}, getenv, &out, nil))
	if err := inboundCLI(context.Background(), []string{"raw", "in_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "hello") {
		t.Fatalf("raw out=%q", out.String())
	}
	out.Reset()
	run(inboundCLI(context.Background(), []string{"reprocess", "in_1"}, getenv, &out, nil))
	run(suppressionsCLI(context.Background(), []string{"list", "--type", "sms"}, getenv, &out, nil))
	run(suppressionsCLI(context.Background(), []string{"add", "--reason", "opted out", "--address", "a@b.co", "--type", "sms"}, getenv, &out, nil))
	if err := suppressionsCLI(context.Background(), []string{"remove", "s_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "removed s_1") {
		t.Fatalf("remove out=%q", out.String())
	}
	want := "GET /v1/providers|GET /v1/inbound|GET /v1/inbound/in_1/raw|POST /v1/inbound/in_1/reprocess|GET /v1/suppressions|POST /v1/suppressions|DELETE /v1/suppressions/s_1"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
}

func TestSMSPushCLIAndProjectJSON(t *testing.T) {
	var calls []string
	var projects []string
	var idem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		projects = append(projects, r.Header.Get("Herald-Project"))
		idem = r.Header.Get("Idempotency-Key")
		json.NewEncoder(w).Encode(map[string]any{"id": "x_1", "status": "queued"})
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	if err := smsCLI(context.Background(), []string{"send", "--body", "hi", "--to", "+1000", "--idempotency-key", "sms-k", "--project", "acme"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if idem != "sms-k" || projects[len(projects)-1] != "acme" {
		t.Fatalf("idem=%q projects=%v", idem, projects)
	}
	out.Reset()
	if err := smsCLI(context.Background(), []string{"list", "--json"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"id":"x_1"`) {
		t.Fatalf("sms list --json out=%q", out.String())
	}
	out.Reset()
	if err := pushCLI(context.Background(), []string{"send", "--subscription-id", "ps_1", "--title", "t", "--body", "b"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := pushCLI(context.Background(), []string{"list"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	want := "POST /v1/sms/messages|GET /v1/sms/messages|POST /v1/push/messages|GET /v1/push/messages"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
	// send honours --project/--json too.
	out.Reset()
	if err := sendCLI(context.Background(), []string{"--from", "a@b.co", "--to", "c@d.co", "--subject", "Hi", "--text", "x", "--project", "acme", "--json", "--yes"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"id":"x_1"`) || projects[len(projects)-1] != "acme" {
		t.Fatalf("send --json out=%q projects=%v", out.String(), projects)
	}
}

func TestRunDispatchesResourceCommandsWithoutDB(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		json.NewEncoder(w).Encode(map[string]any{"id": "x_1", "status": "ok", "data": []any{}})
	}))
	defer srv.Close()
	// No HERALD_DATABASE_URL: every command must reach the API via run()
	// without loadConfig/pool touching Postgres.
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	getenv := func(k string) string { return env[k] }
	cases := [][]string{
		{"domains", "list", "--json"},
		{"providers", "list", "--json"},
		{"inbound", "list", "--json"},
		{"suppressions", "list", "--json"},
		{"sms", "list", "--json"},
		{"push", "list", "--json"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		if err := run(context.Background(), args, getenv, &out); err != nil {
			t.Fatalf("run %v: %v", args, err)
		}
	}
	want := "GET /v1/domains|GET /v1/providers|GET /v1/inbound|GET /v1/suppressions|GET /v1/sms/messages|GET /v1/push/messages"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls=%s want %s", got, want)
	}
}

func TestInboundRawLargePayload(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), (1<<20)+(1<<19)) // 1.5 MiB
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/inbound/in_big/raw" {
			t.Errorf("path=%s", r.URL.Path)
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	if err := inboundCLI(context.Background(), []string{"raw", "in_big"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatalf("raw len=%d want %d", out.Len(), len(payload))
	}
	out.Reset()
	if err := inboundCLI(context.Background(), []string{"raw", "in_big", "--json"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		ID        string `json:"id"`
		RawBase64 string `json:"raw_base64"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	got, err := base64.StdEncoding.DecodeString(decoded.RawBase64)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("json raw len=%d err=%v", len(got), err)
	}
}
