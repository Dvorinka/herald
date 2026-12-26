package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestToolsCallVoiceTools(t *testing.T) {
	fake, srv := newFakeHerald(200, `{"id":"vc_1","mode":"live","status":"queued","data":[]}`)
	defer srv.Close()

	// create_voice_call forwards fields and Idempotency-Key header.
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_voice_call","arguments":{"to":"+14155550122","from":"+14155550100","sender_id":"vcs_1","tts_text":"Hello","tts_voice":"man","tts_language":"en-US","record":true,"scheduled_at":"2030-01-01T00:00:00Z","metadata":{"order":7},"idempotency_key":"vk-1"}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	tr := mustToolResult(t, parseLines(t, out)[0])
	if tr.IsError {
		t.Fatalf("create_voice_call isError: %+v", tr.Content)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("fake saw %d requests, want 1", len(fake.requests))
	}
	r := fake.requests[0]
	if r.Method != http.MethodPost || r.Path != "/v1/voice/calls" || r.IdempotencyKey != "vk-1" {
		t.Fatalf("create request = %s %s idem=%q", r.Method, r.Path, r.IdempotencyKey)
	}
	for _, want := range []string{`"to":"+14155550122"`, `"from":"+14155550100"`, `"sender_id":"vcs_1"`, `"tts_text":"Hello"`, `"tts_voice":"man"`, `"tts_language":"en-US"`, `"record":true`, `"scheduled_at":"2030-01-01T00:00:00Z"`, `"metadata":{"order":7}`} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("create body %s missing %s", r.Body, want)
		}
	}

	cases := []struct {
		name       string
		args       string
		wantMethod string
		wantPath   string
		wantQuery  []string
	}{
		{"list_voice_senders", `{}`, http.MethodGet, "/v1/voice/senders", nil},
		{"list_voice_calls", `{"status":"test","sender_id":"vcs_1","to":"+14155550122","limit":10,"cursor":"cur_1"}`, http.MethodGet, "/v1/voice/calls", []string{"status=test", "sender_id=vcs_1", "to=%2B14155550122", "limit=10", "cursor=cur_1"}},
		{"get_voice_call", `{"id":"vc_1"}`, http.MethodGet, "/v1/voice/calls/vc_1", nil},
		{"cancel_voice_call", `{"id":"vc_1"}`, http.MethodPost, "/v1/voice/calls/vc_1/cancel", nil},
		{"list_voice_inbound", `{"sender_id":"vcs_1","from_number":"+14155550100","limit":5,"cursor":"c2"}`, http.MethodGet, "/v1/voice/inbound", []string{"sender_id=vcs_1", "from_number=%2B14155550100", "limit=5", "cursor=c2"}},
	}
	for i, tc := range cases {
		fake.requests = nil
		line := `{"jsonrpc":"2.0","id":` + string(rune('1'+i)) + `,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}` + "\n"
		out := runSession(t, testConfig(srv.URL), line)
		tr := mustToolResult(t, parseLines(t, out)[0])
		if tr.IsError {
			t.Fatalf("%s isError: %+v", tc.name, tr.Content)
		}
		if len(fake.requests) != 1 {
			t.Fatalf("%s saw %d requests", tc.name, len(fake.requests))
		}
		r := fake.requests[0]
		if r.Method != tc.wantMethod || r.Path != tc.wantPath {
			t.Errorf("%s = %s %s, want %s %s", tc.name, r.Method, r.Path, tc.wantMethod, tc.wantPath)
		}
		for _, q := range tc.wantQuery {
			if !strings.Contains(r.Query, q) {
				t.Errorf("%s query %q missing %q", tc.name, r.Query, q)
			}
		}
	}

	// Local validation: missing to or tts/audio returns a tools/call error.
	for _, args := range []string{`{"tts_text":"hi"}`, `{"to":"+14155550122"}`} {
		line := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"create_voice_call","arguments":` + args + `}}` + "\n"
		lines := parseLines(t, runSession(t, testConfig(srv.URL), line))
		if len(lines) != 1 || lines[0].Error == nil || lines[0].Error.Code != codeInvalidParams {
			t.Errorf("create_voice_call args %s did not return invalidParams: %+v", args, lines)
		}
	}
}
