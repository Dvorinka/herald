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
	if err := replayCLI(context.Background(), []string{"wd_9"}, getenv, &out, nil); err != nil {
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
