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
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestVoiceEndToEndDNCWebhookRecordingAndOTP(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	g, err := netguard.New("127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = g
	p, _, adminKey, err := d.Store.CreateProject(ctx, "voice-p", "Voice", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, legacySendKey, err := d.Store.CreateAPIKey(ctx, p.ID, "legacy", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, _, otherKey, err := d.Store.CreateProject(ctx, "voice-other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	audioSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("AUDIO_DATA"))
	}))
	defer audioSrv.Close()

	r := New(d)

	// Legacy send bundle must NOT pass voice:send.
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls", legacySendKey, map[string]any{"to": "+14155550101", "tts_text": "hi"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("legacy voice call = %d, want 403", rec.Code)
	}

	// Create HTTP voice bridge sender with callback secret.
	rec := jsonRequest(t, r, "POST", "/v1/voice/senders", adminKey, map[string]any{
		"kind":        "http",
		"name":        "Local SIP Bridge",
		"from_number": "+14155550100",
		"credentials": map[string]any{"callback_secret": "cbsec"},
		"config":      map[string]any{"endpoint": audioSrv.URL, "auth_style": "none"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sender = %d: %s", rec.Code, rec.Body.String())
	}
	var snd struct {
		ID             string `json:"id"`
		CredentialsSet bool   `json:"credentials_set"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snd); err != nil {
		t.Fatal(err)
	}
	if !snd.CredentialsSet {
		t.Fatal("expected credentials_set=true")
	}

	// Queue TTS call with Idempotency-Key.
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{
		"to":       "+14155550122",
		"tts_text": "Your alert is ready.",
		"record":   true,
	}, map[string]string{"Idempotency-Key": "vc-key-1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create call = %d: %s", rec.Code, rec.Body.String())
	}
	var call struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &call); err != nil {
		t.Fatal(err)
	}
	if call.Status != "queued" {
		t.Fatalf("status = %q, want queued", call.Status)
	}

	// Replay returns 200 with same ID.
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{
		"to":       "+14155550122",
		"tts_text": "Your alert is ready.",
		"record":   true,
	}, map[string]string{"Idempotency-Key": "vc-key-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("replay = %d, want 200", rec.Code)
	}

	// Cross-project read returns 404.
	if rec := jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID, otherKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-project get = %d, want 404", rec.Code)
	}

	// Simulate worker assigning provider_call_id then receiving signed callback.
	if err := d.Store.MarkVoiceCallDialed(ctx, call.ID, "sip-101", "dialing"); err != nil {
		t.Fatal(err)
	}
	cbBody, _ := json.Marshal(map[string]any{
		"provider_call_id": "sip-101",
		"status":           "completed",
		"duration_seconds": 17,
		"recording_url":    audioSrv.URL + "/call.mp3",
	})
	mac := hmac.New(sha256.New, []byte("cbsec"))
	mac.Write(cbBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	// Bad signature rejected.
	badReq := httptest.NewRequest("POST", "/feedback/voice/http/"+snd.ID, bytes.NewReader(cbBody))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-Herald-Signature", "sha256=deadbeef")
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig = %d, want 401", badRec.Code)
	}

	// Valid signature updates call status, duration, and recording URL.
	okReq := httptest.NewRequest("POST", "/feedback/voice/http/"+snd.ID, bytes.NewReader(cbBody))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("X-Herald-Signature", sig)
	okRec := httptest.NewRecorder()
	r.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid cb = %d: %s", okRec.Code, okRec.Body.String())
	}

	// Proxy recording returns fetched audio bytes.
	rec = jsonRequest(t, r, "GET", "/v1/voice/calls/"+call.ID+"/recording", adminKey, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "AUDIO_DATA" {
		t.Fatalf("recording = %d %q", rec.Code, rec.Body.String())
	}

	// Inbound call webhook persists voice_inbound_calls row.
	inBody, _ := json.Marshal(map[string]any{
		"provider_call_id": "sip-in-1",
		"direction":        "inbound",
		"from":             "+14155550177",
		"to":               "+14155550100",
		"status":           "completed",
		"digits":           "123",
	})
	imac := hmac.New(sha256.New, []byte("cbsec"))
	imac.Write(inBody)
	inReq := httptest.NewRequest("POST", "/feedback/voice/http/"+snd.ID, bytes.NewReader(inBody))
	inReq.Header.Set("Content-Type", "application/json")
	inReq.Header.Set("X-Herald-Signature", "sha256="+hex.EncodeToString(imac.Sum(nil)))
	inRec := httptest.NewRecorder()
	r.ServeHTTP(inRec, inReq)
	if inRec.Code != http.StatusOK {
		t.Fatalf("inbound cb = %d: %s", inRec.Code, inRec.Body.String())
	}
	rec = jsonRequest(t, r, "GET", "/v1/voice/inbound", adminKey, nil, nil)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("sip-in-1")) {
		t.Fatalf("list inbound = %d: %s", rec.Code, rec.Body.String())
	}

	// Voice DNC suppression marks queued call suppressed at accept time.
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", adminKey, map[string]any{
		"type":    "voice",
		"address": "+1 415 555 0198",
		"reason":  "DNC request",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create voice suppression = %d: %s", rec.Code, rec.Body.String())
	}
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{
		"to":       "+14155550198",
		"tts_text": "Blocked call",
	}, nil)
	if rec.Code != http.StatusCreated || !bytes.Contains(rec.Body.Bytes(), []byte(`"suppressed"`)) {
		t.Fatalf("dnc call = %d: %s", rec.Code, rec.Body.String())
	}

	// Voice OTP verification dispatches a voice call and links message_id.
	rec = jsonRequest(t, r, "POST", "/v1/verifications", adminKey, map[string]any{
		"channel":    "voice",
		"to":         "+14155550133",
		"brand_name": "Acme",
	}, nil)
	if rec.Code != http.StatusCreated || !bytes.Contains(rec.Body.Bytes(), []byte(`"vc_`)) {
		t.Fatalf("voice verification = %d: %s", rec.Code, rec.Body.String())
	}

	// Cancel a queued call works; canceling a completed call returns 409.
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", adminKey, map[string]any{"to": "+14155550144", "tts_text": "Cancel me"}, nil)
	var qc struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &qc)
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls/"+qc.ID+"/cancel", adminKey, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("cancel queued = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := jsonRequest(t, r, "POST", "/v1/voice/calls/"+call.ID+"/cancel", adminKey, nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("cancel completed = %d, want 409", rec.Code)
	}
}
