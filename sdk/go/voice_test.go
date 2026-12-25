package herald

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVoiceMethodsPathsHeadersAndBodies(t *testing.T) {
	type rec struct {
		method, path, query, idem, body string
	}
	var recs []rec
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recs = append(recs, rec{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Idempotency-Key"), string(body)})
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/recording") {
			_, _ = w.Write([]byte("AUDIO"))
			return
		}
		switch {
		case r.URL.Path == "/v1/voice/senders" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"data":[{"id":"vcs_1","kind":"http","name":"Bridge","from_number":"+14155550100"}]}`))
		case r.URL.Path == "/v1/voice/calls" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"data":[{"id":"vc_1","mode":"live","status":"queued"}],"next_cursor":"cur_2"}`))
		case r.URL.Path == "/v1/voice/inbound" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"data":[{"id":"vcin_1","from_number":"+14155550111","to_number":"+14155550100"}]}`))
		default:
			_, _ = w.Write([]byte(`{"id":"vc_1","mode":"live","status":"queued","data":[]}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := NewWithOptions(srv.URL, "hk_test_x", WithProject("acme"))
	call := func(fn func() error) rec {
		t.Helper()
		before := len(recs)
		if err := fn(); err != nil {
			t.Fatalf("call: %v", err)
		}
		if len(recs) != before+1 {
			t.Fatalf("expected 1 request, got %d", len(recs)-before)
		}
		return recs[before]
	}

	r := call(func() error { _, e := c.ListVoiceSenders(ctx); return e })
	if r.method != http.MethodGet || r.path != "/v1/voice/senders" {
		t.Fatalf("list senders = %+v", r)
	}
	r = call(func() error { _, e := c.GetVoiceSender(ctx, "vcs_1"); return e })
	if r.path != "/v1/voice/senders/vcs_1" {
		t.Fatalf("get sender = %+v", r)
	}
	r = call(func() error {
		_, e := c.CreateVoiceSender(ctx, CreateVoiceSenderRequest{Kind: "http", Name: "Bridge", FromNumber: "+14155550100"})
		return e
	})
	if r.method != http.MethodPost || r.path != "/v1/voice/senders" || !strings.Contains(r.body, `"from_number":"+14155550100"`) {
		t.Fatalf("create sender = %+v", r)
	}
	enabled := true
	r = call(func() error {
		_, e := c.UpdateVoiceSender(ctx, "vcs_1", UpdateVoiceSenderRequest{Name: strPtrSDK("New"), Enabled: &enabled})
		return e
	})
	if r.method != http.MethodPatch || r.path != "/v1/voice/senders/vcs_1" || !strings.Contains(r.body, `"name":"New"`) || !strings.Contains(r.body, `"enabled":true`) {
		t.Fatalf("update sender = %+v", r)
	}
	r = call(func() error { return c.DeleteVoiceSender(ctx, "vcs_1") })
	if r.method != http.MethodDelete || r.path != "/v1/voice/senders/vcs_1" {
		t.Fatalf("delete sender = %+v", r)
	}
	sched := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	r = call(func() error {
		_, e := c.CreateVoiceCall(ctx, CreateVoiceCallRequest{
			To: "+14155550122", TTSText: "Hello", Record: true, Metadata: map[string]any{"k": 1}, ScheduledAt: &sched,
		}, "idem-1")
		return e
	})
	if r.method != http.MethodPost || r.path != "/v1/voice/calls" || r.idem != "idem-1" {
		t.Fatalf("create call = %+v", r)
	}
	for _, want := range []string{`"to":"+14155550122"`, `"tts_text":"Hello"`, `"record":true`, `"scheduled_at":"2030-01-01T00:00:00Z"`, `"metadata":{"k":1}`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("create call body %s missing %s", r.body, want)
		}
	}
	r = call(func() error {
		out, e := c.ListVoiceCalls(ctx, map[string][]string{"status": {"queued"}})
		if e == nil && (out.NextCursor == nil || *out.NextCursor != "cur_2") {
			t.Errorf("next cursor = %v", out.NextCursor)
		}
		return e
	})
	if r.path != "/v1/voice/calls" || r.query != "status=queued" {
		t.Fatalf("list calls = %+v", r)
	}
	r = call(func() error { _, e := c.GetVoiceCall(ctx, "vc_1"); return e })
	if r.path != "/v1/voice/calls/vc_1" {
		t.Fatalf("get call = %+v", r)
	}
	r = call(func() error { _, e := c.CancelVoiceCall(ctx, "vc_1"); return e })
	if r.method != http.MethodPost || r.path != "/v1/voice/calls/vc_1/cancel" {
		t.Fatalf("cancel call = %+v", r)
	}
	var recBytes []byte
	r = call(func() error {
		b, e := c.GetVoiceCallRecording(ctx, "vc_1")
		recBytes = b
		return e
	})
	if r.path != "/v1/voice/calls/vc_1/recording" || string(recBytes) != "AUDIO" {
		t.Fatalf("recording = %+v bytes=%q", r, recBytes)
	}
	r = call(func() error {
		_, e := c.ListVoiceInbound(ctx, map[string][]string{"sender_id": {"vcs_1"}})
		return e
	})
	if r.path != "/v1/voice/inbound" || r.query != "sender_id=vcs_1" {
		t.Fatalf("list inbound = %+v", r)
	}
	r = call(func() error { _, e := c.GetVoiceInbound(ctx, "vcin_1"); return e })
	if r.path != "/v1/voice/inbound/vcin_1" {
		t.Fatalf("get inbound = %+v", r)
	}

	// Recording error surfaces the spec error shape.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"recording_not_found","message":"none"}}`))
	}))
	defer errSrv.Close()
	errc := New(errSrv.URL, "hk_test_x")
	if _, err := errc.GetVoiceCallRecording(ctx, "vc_missing"); err == nil || !strings.Contains(err.Error(), "recording_not_found") {
		t.Fatalf("recording error = %v", err)
	}
}

func strPtrSDK(s string) *string { return &s }
