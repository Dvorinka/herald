package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVoiceCLICommandsAndFlags(t *testing.T) {
	var calls []string
	var lastBody map[string]any
	var lastIdem, lastProject string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		lastIdem = r.Header.Get("Idempotency-Key")
		lastProject = r.Header.Get("Herald-Project")
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"vc_1","mode":"live","status":"queued","data":[]}`))
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	ctx := context.Background()

	if err := voiceCLI(ctx, []string{"calls", "list", "--status", "queued", "--sender-id", "vcs_1", "--to", "+1000", "--limit", "5", "--project", "acme"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if lastProject != "acme" {
		t.Fatalf("project header on list = %q, want acme", lastProject)
	}
	if err := voiceCLI(ctx, []string{"calls", "get", "vc_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"calls", "create", "--to", "+14155550122", "--tts-text", "Hello", "--tts-voice", "man", "--tts-language", "en-US", "--record", "true", "--metadata", `{"k":1}`, "--scheduled-at", "2030-01-01T00:00:00Z", "--idempotency-key", "k1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if lastIdem != "k1" {
		t.Fatalf("idem=%q", lastIdem)
	}
	if lastBody["to"] != "+14155550122" || lastBody["tts_text"] != "Hello" || lastBody["tts_voice"] != "man" || lastBody["record"] != true || lastBody["scheduled_at"] != "2030-01-01T00:00:00Z" {
		t.Fatalf("create body = %+v", lastBody)
	}
	if meta, ok := lastBody["metadata"].(map[string]any); !ok || meta["k"] != float64(1) {
		t.Fatalf("metadata body = %+v", lastBody["metadata"])
	}
	if err := voiceCLI(ctx, []string{"calls", "create", "--to", "+14155550122", "--audio-url", "https://example.com/a.mp3"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"calls", "cancel", "vc_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"senders", "list"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"senders", "get", "vcs_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"senders", "create", "--kind", "http", "--name", "Bridge", "--from-number", "+14155550100", "--config", `{"endpoint":"http://bridge:8090/calls"}`, "--credentials", `{"callback_secret":"cbsec"}`, "--enabled", "false"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if lastBody["kind"] != "http" || lastBody["enabled"] != false || lastBody["from_number"] != "+14155550100" {
		t.Fatalf("sender create body = %+v", lastBody)
	}
	if err := voiceCLI(ctx, []string{"senders", "update", "vcs_1", "--name", "New", "--enabled", "true"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if lastBody["name"] != "New" || lastBody["enabled"] != true {
		t.Fatalf("sender update body = %+v", lastBody)
	}
	if err := voiceCLI(ctx, []string{"senders", "delete", "vcs_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"inbound", "list", "--sender-id", "vcs_1", "--from-number", "+1000"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := voiceCLI(ctx, []string{"inbound", "get", "vcin_1"}, getenv, &out, nil); err != nil {
		t.Fatal(err)
	}

	// Error paths: missing required flags / unknown subcommands.
	for _, args := range [][]string{
		{},
		{"calls"},
		{"calls", "create", "--to", "+1000"},
		{"calls", "create", "--tts-text", "hi"},
		{"calls", "create", "--to", "+1000", "--tts-text", "hi", "--metadata", "not-json"},
		{"calls", "create", "--to", "+1000", "--tts-text", "hi", "--record", "maybe"},
		{"senders", "create", "--kind", "http"},
		{"senders", "update", "vcs_1"},
		{"inbound"},
		{"bogus", "list"},
	} {
		if err := voiceCLI(ctx, args, getenv, &out, nil); err == nil {
			t.Errorf("voiceCLI(%v) succeeded, want error", args)
		}
	}

	want := []string{
		"GET /v1/voice/calls?limit=5&sender_id=vcs_1&status=queued&to=%2B1000",
		"GET /v1/voice/calls/vc_1",
		"POST /v1/voice/calls",
		"POST /v1/voice/calls",
		"POST /v1/voice/calls/vc_1/cancel",
		"GET /v1/voice/senders",
		"GET /v1/voice/senders/vcs_1",
		"POST /v1/voice/senders",
		"PATCH /v1/voice/senders/vcs_1",
		"DELETE /v1/voice/senders/vcs_1",
		"GET /v1/voice/inbound?from_number=%2B1000&sender_id=vcs_1",
		"GET /v1/voice/inbound/vcin_1",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call %d = %q, want %q", i, calls[i], want[i])
		}
	}
	// run() dispatches `herald voice` without requiring a DB.
	out.Reset()
	if err := run(ctx, []string{"voice", "inbound", "list", "--json"}, getenv, &out); err != nil {
		t.Fatalf("run voice: %v", err)
	}
	if !strings.Contains(out.String(), `"id":"vc_1"`) {
		t.Fatalf("voice inline JSON output = %q", out.String())
	}
}
