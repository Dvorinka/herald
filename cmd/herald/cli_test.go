package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	err := sendCLI(context.Background(), []string{"--from", "a@b.co", "--to", "c@d.co,e@f.co", "--subject", "Hi", "--text", "hello", "--idempotency-key", "k1"}, func(k string) string { return env[k] }, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer hk_live_secret" || gotIdem != "k1" {
		t.Fatalf("auth=%q idem=%q", gotAuth, gotIdem)
	}
	if payload["subject"] != "Hi" || len(payload["to"].([]any)) != 2 {
		t.Fatalf("payload=%v", payload)
	}
	if out.String() != "em_1 queued\n" {
		t.Fatalf("out=%q", out.String())
	}
}

func TestEventsTailOnceAndDedupeOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": "ev_2", "type": "email.sent", "subject_id": "em_1", "created_at": "2026-01-01T00:00:02Z"},
			{"id": "ev_1", "type": "email.queued", "subject_id": "em_1", "created_at": "2026-01-01T00:00:01Z"},
		}, "next_cursor": nil})
	}))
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
	if err := eventsTail(context.Background(), []string{"tail", "--once"}, func(k string) string { return env[k] }, &out, nil); err != nil {
		t.Fatal(err)
	}
}
