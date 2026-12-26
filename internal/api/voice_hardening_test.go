package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func voiceSign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func postVoiceSigned(t *testing.T, r http.Handler, senderID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/feedback/voice/http/"+senderID, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Herald-Signature", voiceSign("cbsec", raw))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestVoiceTestModeIsolationAndNoSender(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	r := New(d)
	p, _, adminKey, err := d.Store.CreateProject(ctx, "vtm", "Voice Test Mode", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, testKey, err := d.Store.CreateAPIKey(ctx, p.ID, "voice-sandbox", []apikey.Scope{
		apikey.VoiceRead, apikey.VoiceSend, apikey.VoiceAdmin,
	}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}

	// Test-mode call succeeds with no configured sender at all.
	rec := jsonRequest(t, r, "POST", "/v1/voice/calls", testKey, map[string]any{
		"to": "+14155550122", "tts_text": "Hello sandbox",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("test-mode call = %d: %s", rec.Code, rec.Body.String())
	}
	var call struct {
		ID       string  `json:"id"`
		Mode     string  `json:"mode"`
		Status   string  `json:"status"`
		SenderID *string `json:"sender_id"`
		From     string  `json:"from"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &call); err != nil {
		t.Fatal(err)
	}
	if call.Mode != "test" || call.Status != "test" || call.SenderID != nil || call.From != "" {
		t.Fatalf("test-mode call = %+v, want mode/status test, nil sender, empty from", call)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls", testKey, map[string]any{
		"to": "+14155550123", "from": "not-a-number", "tts_text": "Hi",
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid from in test mode = %d, want 400", rec.Code)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls", testKey, map[string]any{
		"to": "+14155550123", "tts_text": "Hi", "metadata": []any{1, 2},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-object metadata = %d, want 400", rec.Code)
	}

	// voice.test event is recorded.
	events, _, err := d.Store.ListEvents(ctx, p.ID, call.ID, "", "", 50)
	if err != nil || len(events) != 1 || events[0].Type != "voice.test" {
		t.Fatalf("test call events = %+v err=%v, want [voice.test]", events, err)
	}

	// Mode-scoped reads: test key sees it; live key cannot get/list it.
	if rec := jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, testKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("test get = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, adminKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("live get of test call = %d, want 404", rec.Code)
	}
	liveList := jsonRequest(t, r, "GET", "/v1/voice/calls", adminKey, nil, nil)
	if strings.Contains(liveList.Body.String(), call.ID) {
		t.Fatalf("live list leaked test call: %s", liveList.Body.String())
	}
	testList := jsonRequest(t, r, "GET", "/v1/voice/calls", testKey, nil, nil)
	if !strings.Contains(testList.Body.String(), call.ID) {
		t.Fatalf("test list missing test call: %s", testList.Body.String())
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls/"+call.ID+"/cancel", testKey, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("cancel test call = %d, want 409", rec.Code)
	}

	// The worker never claims test rows.
	if claimed, err := d.Store.ClaimVoiceCallBatch(ctx, 10); err != nil || len(claimed) != 0 {
		t.Fatalf("ClaimVoiceCallBatch = %+v err=%v, want none (test row must never dial)", claimed, err)
	}

	// Live mode still requires a sender.
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{
		"to": "+14155550122", "tts_text": "live",
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "no_voice_sender" {
		t.Fatalf("live no sender = %d %s, want 400 no_voice_sender", rec.Code, rec.Body.String())
	}

	// Test-mode DNC suppression stays sandboxed (status suppressed, mode test).
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", adminKey, map[string]any{
		"type": "voice", "address": "+14155550198", "reason": "DNC",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create suppression = %d: %s", rec.Code, rec.Body.String())
	}
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", testKey, map[string]any{
		"to": "+14155550198", "tts_text": "blocked",
	}, nil)
	var suppressed struct {
		Mode   string `json:"mode"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &suppressed); err != nil || rec.Code != http.StatusCreated || suppressed.Status != "suppressed" || suppressed.Mode != "test" {
		t.Fatalf("test suppressed call = %d %+v err=%v", rec.Code, suppressed, err)
	}
	if claimed, err := d.Store.ClaimVoiceCallBatch(ctx, 10); err != nil || len(claimed) != 0 {
		t.Fatalf("ClaimVoiceCallBatch after suppressed test = %+v err=%v", claimed, err)
	}
}

func TestVoiceWebhookHardeningStatusMapAndRecording(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	g, err := netguard.New("127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = g
	p, _, adminKey, err := d.Store.CreateProject(ctx, "vhard", "Voice Hardening", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("AUDIO_DATA"))
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html>evil</html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer audioSrv.Close()
	r := New(d)

	// Sender input validation rejects unusable/insecure configs.
	if rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind": "http", "name": "No Secret", "from_number": "+14155550100",
		"config": map[string]any{"endpoint": audioSrv.URL},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("http sender without callback_secret = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind": "http", "name": "No Endpoint", "from_number": "+14155550100",
		"credentials": map[string]any{"callback_secret": "cbsec"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("http sender without endpoint = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind": "twilio", "name": "Bad Base", "from_number": "+14155550100",
		"credentials": map[string]any{"account_sid": "AC1", "auth_token": "tok"},
		"config":      map[string]any{"base_url": "ftp://api.twilio.com"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad base_url = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind": "http", "name": "Bridge", "from_number": "+14155550100",
		"credentials": map[string]any{"callback_secret": "cbsec"},
		"config":      map[string]any{"endpoint": audioSrv.URL, "auth_style": "none"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sender = %d: %s", rec.Code, rec.Body.String())
	}
	var snd struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snd); err != nil {
		t.Fatal(err)
	}

	// Legacy unconfigured HTTP sender fails closed at callback time.
	cfgRaw, _ := json.Marshal(map[string]any{"endpoint": audioSrv.URL})
	legacy, err := d.Store.CreateVoiceSender(ctx, store.VoiceSender{
		ProjectID: p.ID, Kind: "http", Name: "Legacy", Enabled: true,
		FromNumber: "+14155550100", ConfigJSON: cfgRaw,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"provider_call_id": "legacy-1", "status": "completed"}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/feedback/voice/http/"+legacy.ID, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || apiKeyErrorCode(t, rec) != "webhook_unconfigured" {
		t.Fatalf("unconfigured HTTP callback = %d %s, want 401 webhook_unconfigured", rec.Code, rec.Body.String())
	}

	// Create a live call and give it a provider call id.
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{
		"to": "+14155550122", "tts_text": "Hi", "tts_voice": "woman", "tts_language": "en-US",
		"record": true, "metadata": map[string]any{"order": 42},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create live call = %d: %s", rec.Code, rec.Body.String())
	}
	var call struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &call); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkVoiceCallDialed(ctx, call.ID, "prov-1", "dialing"); err != nil {
		t.Fatal(err)
	}

	// Unknown outbound callback with a From must be a 200 no-op, never inbound.
	rec = postVoiceSigned(t, r, snd.ID, map[string]any{
		"provider_call_id": "unknown-prov", "direction": "outbound",
		"from": "+14155550111", "to": "+14155550100", "status": "completed",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown outbound callback = %d: %s", rec.Code, rec.Body.String())
	}
	inRec := jsonRequest(t, r, "GET", "/v1/voice/inbound", adminKey, nil, nil)
	var inList struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal(inRec.Body.Bytes(), &inList); err != nil || len(inList.Data) != 0 {
		t.Fatalf("unknown outbound callback created inbound rows: %s", inRec.Body.String())
	}

	// Unknown status string is ignored without mutating the call.
	if rec := postVoiceSigned(t, r, snd.ID, map[string]any{
		"provider_call_id": "prov-1", "status": "totally-unknown", "duration_seconds": 9,
	}); rec.Code != http.StatusOK {
		t.Fatalf("unknown status callback = %d: %s", rec.Code, rec.Body.String())
	}
	rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, adminKey, nil, nil)
	var got struct {
		Status          string  `json:"status"`
		DurationSeconds *int    `json:"duration_seconds"`
		RecordingURL    *string `json:"recording_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "dialing" {
		t.Fatalf("unknown status mutated call: %s", rec.Body.String())
	}

	// Forward status updates; late callbacks do not regress terminal state.
	for _, step := range []struct {
		status string
		dur    int
		recURL string
	}{
		{"ringing", 0, ""},
		{"in-progress", 0, ""},
		{"completed", 17, audioSrv.URL + "/html"},
	} {
		payload := map[string]any{"provider_call_id": "prov-1", "status": step.status}
		if step.dur > 0 {
			payload["duration_seconds"] = step.dur
		}
		if step.recURL != "" {
			payload["recording_url"] = step.recURL
		}
		if rec := postVoiceSigned(t, r, snd.ID, payload); rec.Code != http.StatusOK {
			t.Fatalf("status %s callback = %d: %s", step.status, rec.Code, rec.Body.String())
		}
		rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, adminKey, nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != mapStatusForTest(step.status) {
			t.Fatalf("after %s status = %s (%+v)", step.status, rec.Body.String(), got)
		}
	}
	// Late ringing and busy callbacks are recorded but status stays completed.
	_ = postVoiceSigned(t, r, snd.ID, map[string]any{"provider_call_id": "prov-1", "status": "ringing"})
	_ = postVoiceSigned(t, r, snd.ID, map[string]any{"provider_call_id": "prov-1", "status": "busy"})
	rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, adminKey, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "completed" || got.DurationSeconds == nil || *got.DurationSeconds != 17 {
		t.Fatalf("late callbacks regressed call: %s", rec.Body.String())
	}
	events, _, err := d.Store.ListEvents(ctx, p.ID, call.ID, "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	sawLate := false
	sawBusy := false
	for _, e := range events {
		if e.Type == "voice.ringing" && e.Data["late"] == true {
			sawLate = true
		}
		if e.Type == "voice.busy" {
			sawBusy = true
		}
	}
	if !sawLate || !sawBusy {
		t.Fatalf("late callbacks not recorded as events (late=%v busy=%v): %+v", sawLate, sawBusy, events)
	}

	// Recording proxy allowlists types and hardens headers: text/html -> octet-stream.
	rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID+"/recording", adminKey, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>evil</html>" {
		t.Fatalf("recording html = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/octet-stream") {
		t.Fatalf("unsafe recording type reflected: %q", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("recording missing nosniff")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "filename=") {
		t.Fatalf("recording Content-Disposition = %q", cd)
	}
	// Update recording to an allowlisted audio type.
	_ = postVoiceSigned(t, r, snd.ID, map[string]any{
		"provider_call_id": "prov-1", "status": "completed", "duration_seconds": 20, "recording_url": audioSrv.URL + "/mp3",
	})
	rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID+"/recording", adminKey, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "AUDIO_DATA" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "audio/mpeg") {
		t.Fatalf("recording mp3 = %d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func mapStatusForTest(raw string) string {
	switch raw {
	case "in-progress":
		return "in_progress"
	}
	return mapVoiceStatus(raw)
}

func TestMapVoiceStatusExplicitOnly(t *testing.T) {
	cases := map[string]string{
		"queued": "queued", "initiated": "dialing", "dialing": "dialing", "call.initiated": "dialing",
		"ringing": "ringing", "call.ringing": "ringing",
		"in-progress": "in_progress", "in_progress": "in_progress", "answered": "in_progress",
		"bridged": "in_progress", "call.answered": "in_progress", "call.bridged": "in_progress",
		"completed": "completed", "hangup": "completed", "call.hangup": "completed",
		"busy": "busy", "no-answer": "no_answer", "no_answer": "no_answer", "timeout": "no_answer",
		"canceled": "canceled", "cancelled": "canceled", "failed": "failed",
		"something-else": "", "": "", "200": "", "unknown-event": "",
	}
	for raw, want := range cases {
		if got := mapVoiceStatus(raw); got != want {
			t.Errorf("mapVoiceStatus(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestVoiceIdempotencyFullPayloadAndBounds(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	g, err := netguard.New("127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = g
	_, _, adminKey, err := d.Store.CreateProject(ctx, "videm", "Voice Idem", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("AUDIO"))
	}))
	defer audioSrv.Close()
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind": "http", "name": "Bridge", "from_number": "+14155550100",
		"credentials": map[string]any{"callback_secret": "cbsec"},
		"config":      map[string]any{"endpoint": audioSrv.URL, "auth_style": "none"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sender = %d: %s", rec.Code, rec.Body.String())
	}
	var snd struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snd); err != nil {
		t.Fatal(err)
	}

	base := map[string]any{
		"to": "+14155550122", "tts_text": "Hello", "tts_voice": "man", "tts_language": "en-US",
		"record": true, "metadata": map[string]any{"order": 1}, "scheduled_at": "2030-01-01T00:00:00Z",
	}
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, base, map[string]string{"Idempotency-Key": "idem-full"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("initial call = %d: %s", rec.Code, rec.Body.String())
	}
	var first struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil || first.Status != "scheduled" {
		t.Fatalf("initial call = %+v err=%v", first, err)
	}
	// Effective sender resolution: explicit same sender replays.
	replay := map[string]any{}
	for k, v := range base {
		replay[k] = v
	}
	replay["sender_id"] = snd.ID
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, replay, map[string]string{"Idempotency-Key": "idem-full"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), first.ID) {
		t.Fatalf("effective-sender replay = %d: %s", rec.Code, rec.Body.String())
	}
	for _, mutate := range []struct {
		name string
		fn   func(map[string]any)
	}{
		{"tts_voice", func(m map[string]any) { m["tts_voice"] = "woman" }},
		{"tts_language", func(m map[string]any) { m["tts_language"] = "cs-CZ" }},
		{"record", func(m map[string]any) { m["record"] = false }},
		{"metadata", func(m map[string]any) { m["metadata"] = map[string]any{"order": 2} }},
		{"scheduled_at", func(m map[string]any) { m["scheduled_at"] = "2030-01-02T00:00:00Z" }},
		{"audio_url", func(m map[string]any) { m["audio_url"] = audioSrv.URL + "/a.mp3" }},
	} {
		changed := map[string]any{}
		for k, v := range base {
			changed[k] = v
		}
		mutate.fn(changed)
		rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, changed, map[string]string{"Idempotency-Key": "idem-full"})
		if rec.Code != http.StatusConflict || apiKeyErrorCode(t, rec) != "idempotency_conflict" {
			t.Fatalf("changed %s = %d %s, want 409 idempotency_conflict", mutate.name, rec.Code, rec.Body.String())
		}
	}

	// Field bounds and metadata validation.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"metadata array", map[string]any{"to": "+14155550123", "tts_text": "x", "metadata": []any{1}}},
		{"metadata too large", map[string]any{"to": "+14155550123", "tts_text": "x", "metadata": map[string]any{"blob": strings.Repeat("a", 17<<10)}}},
		{"tts_voice too long", map[string]any{"to": "+14155550123", "tts_text": "x", "tts_voice": strings.Repeat("v", 81)}},
		{"tts_language too long", map[string]any{"to": "+14155550123", "tts_text": "x", "tts_language": strings.Repeat("l", 21)}},
		{"audio_url too long", map[string]any{"to": "+14155550123", "audio_url": "https://example.com/" + strings.Repeat("a", 2040)}},
	} {
		if rec := jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, tc.body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400: %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey,
		map[string]any{"to": "+14155550123", "tts_text": "x"},
		map[string]string{"Idempotency-Key": strings.Repeat("k", 256)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("long idempotency key = %d, want 400", rec.Code)
	}
}

func TestVerificationsBurstAtomicityAndNoCallerKeyForwarding(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	r := New(d)
	p, _, adminKey, err := d.Store.CreateProject(ctx, "vhard2", "Verif Hardening", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, testKey, err := d.Store.CreateAPIKey(ctx, p.ID, "verif-test", []apikey.Scope{
		apikey.VerificationsRead, apikey.VerificationsWrite,
	}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}

	// Same caller Idempotency-Key twice creates two distinct challenges and
	// emails with different codes (never replayed from the first send).
	headers := map[string]string{"Idempotency-Key": "caller-same-key"}
	body := map[string]any{"channel": "email", "to": "dup@example.test", "from": "auth@example.test", "brand_name": "Acme"}
	rec1 := jsonRequest(t, r, "POST", "/v1/verifications", testKey, body, headers)
	rec2 := jsonRequest(t, r, "POST", "/v1/verifications", testKey, body, headers)
	if rec1.Code != http.StatusCreated || rec2.Code != http.StatusCreated {
		t.Fatalf("duplicate verifications codes = %d/%d: %s / %s", rec1.Code, rec2.Code, rec1.Body.String(), rec2.Body.String())
	}
	var v1, v2 struct {
		ID        string  `json:"id"`
		MessageID *string `json:"message_id"`
		TestCode  string  `json:"test_code"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &v1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &v2); err != nil {
		t.Fatal(err)
	}
	if v1.ID == v2.ID || v1.MessageID == nil || v2.MessageID == nil || *v1.MessageID == *v2.MessageID {
		t.Fatalf("verifications collided: v1=%+v v2=%+v", v1, v2)
	}
	if v1.TestCode == "" || v2.TestCode == "" || v1.TestCode == v2.TestCode {
		t.Fatalf("codes collided/reused: %q vs %q", v1.TestCode, v2.TestCode)
	}
	// Both distinct test emails exist.
	e1, err := d.Store.GetEmail(ctx, p.ID, *v1.MessageID)
	if err != nil || e1.Text == nil || !strings.Contains(*e1.Text, v1.TestCode) {
		t.Fatalf("email 1 = %+v err=%v", e1, err)
	}

	// Burst limit counts all recent challenges: create+cancel cannot reset it.
	to := "+14155550177"
	for i := 0; i < verificationBurstLimit; i++ {
		rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": to}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("burst create %d = %d: %s", i+1, rec.Code, rec.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		if rec := jsonRequest(t, r, "POST", "/v1/verifications/"+created.ID+"/cancel", testKey, nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("cancel %d = %d: %s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, map[string]any{"channel": "sms", "to": to}, nil)
	if rec.Code != http.StatusTooManyRequests || apiKeyErrorCode(t, rec) != "verification_rate_limited" {
		t.Fatalf("6th after cancels = %d %s, want 429 verification_rate_limited", rec.Code, rec.Body.String())
	}

	// Dispatch failure after the challenge row is persisted marks it failed
	// (no pending orphan) and returns the dispatch error.
	rec = jsonRequest(t, r, "POST", "/v1/verifications", adminKey, map[string]any{
		"channel": "email", "to": "dispatchfail@example.test", "from": "auth@example.test", "template_id": "tpl_missing",
	}, nil)
	if rec.Code == http.StatusCreated {
		t.Fatalf("missing template verification unexpectedly succeeded: %s", rec.Body.String())
	}
	listRec := jsonRequest(t, r, "GET", "/v1/verifications?channel=email&to=dispatchfail@example.test", adminKey, nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list verifications = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listed struct {
		Data []struct {
			Status    string  `json:"status"`
			MessageID *string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 1 || listed.Data[0].Status != "failed" || listed.Data[0].MessageID != nil {
		t.Fatalf("failed dispatch verification = %+v, want one failed pending-free row without message_id", listed.Data)
	}

	// Brand/subject bounds and control character rejection.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"brand newline", map[string]any{"channel": "email", "to": "a@example.test", "from": "auth@example.test", "brand_name": "Bad\nName"}},
		{"brand too long", map[string]any{"channel": "email", "to": "a@example.test", "from": "auth@example.test", "brand_name": strings.Repeat("b", 81)}},
		{"subject newline", map[string]any{"channel": "email", "to": "a@example.test", "from": "auth@example.test", "subject": "Hi\r\nBcc: x@y.z"}},
		{"subject too long", map[string]any{"channel": "email", "to": "a@example.test", "from": "auth@example.test", "subject": strings.Repeat("s", 201)}},
	} {
		if rec := jsonRequest(t, r, "POST", "/v1/verifications", testKey, tc.body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400: %s", tc.name, rec.Code, rec.Body.String())
		}
	}
}
