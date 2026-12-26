package voiceworker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func hardeningProjectAndSender(t *testing.T, st *store.Store, endpoint string) (string, store.VoiceSender) {
	t.Helper()
	ctx := context.Background()
	p, _, _, err := st.CreateProject(ctx, "vwhard", "Voice Worker Hardening", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"endpoint": endpoint, "auth_style": "none"})
	snd, err := st.CreateVoiceSender(ctx, store.VoiceSender{
		ProjectID: p.ID, Kind: "http", Name: "Bridge", Enabled: true,
		FromNumber: "+14155550100", ConfigJSON: cfg,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID, snd
}

func TestWorkerNeverDialsTestMode(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	var key secret.Key
	key[0] = 0x11
	var dialed int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&dialed, 1)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"provider_call_id":"sip-x","status":"dialing"}`))
	}))
	defer srv.Close()
	projectID, snd := hardeningProjectAndSender(t, st, srv.URL)
	tts := "Test mode"
	call, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "test", SenderID: &snd.ID,
		ToNumber: "+14155550122", FromNumber: snd.FromNumber, TTSText: &tts,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&dialed); got != 0 {
		t.Fatalf("worker dialed test-mode call %d times", got)
	}
	got, err := st.GetVoiceCall(ctx, projectID, "test", call.ID)
	if err != nil || got.Status != "test" || got.Attempts != 0 {
		t.Fatalf("test call after worker pass = %+v err=%v", got, err)
	}
}

func TestWorkerRevalidatesAudioURLBeforeDial(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	var key secret.Key
	key[0] = 0x12
	var dialed int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&dialed, 1)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"provider_call_id":"sip-x","status":"dialing"}`))
	}))
	defer srv.Close()
	projectID, snd := hardeningProjectAndSender(t, st, srv.URL)
	audio := "http://127.0.0.1/blocked.mp3"
	call, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "live", SenderID: &snd.ID,
		ToNumber: "+14155550122", FromNumber: snd.FromNumber, AudioURL: &audio,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Default worker guard rejects loopback (policy changed after accept).
	w := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&dialed); got != 0 {
		t.Fatalf("worker dialed with a blocked audio_url %d times", got)
	}
	got, err := st.GetVoiceCall(ctx, projectID, "live", call.ID)
	if err != nil || got.Status != "failed" || got.LastError == nil || !strings.Contains(*got.LastError, "audio_url rejected by egress policy") {
		t.Fatalf("blocked audio call = %+v err=%v", got, err)
	}
}

func TestWorkerPromoteRetryDialRecordsEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	var key secret.Key
	key[0] = 0x13
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("temporarily busy"))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"provider_call_id":"sip-ring","status":"ringing"}`))
	}))
	defer srv.Close()
	projectID, snd := hardeningProjectAndSender(t, st, srv.URL)
	tts := "Hello"
	future := time.Now().Add(time.Hour)
	call, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "live", SenderID: &snd.ID,
		ToNumber: "+14155550122", FromNumber: snd.FromNumber, TTSText: &tts, ScheduledAt: &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE voice_calls SET scheduled_at = now() - interval '1 minute' WHERE id = $1`, call.ID); err != nil {
		t.Fatal(err)
	}
	w := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithHTTPClient(srv.Client()), WithConcurrency(2))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetVoiceCall(ctx, projectID, "live", call.ID)
	if err != nil || got.Status != "queued" || got.LastError == nil || !strings.Contains(*got.LastError, "503") {
		t.Fatalf("after transient failure = %+v err=%v", got, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE voice_calls SET next_attempt_at = now() WHERE id = $1`, call.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetVoiceCall(ctx, projectID, "live", call.ID)
	if err != nil || got.Status != "ringing" || got.ProviderCallID == nil || *got.ProviderCallID != "sip-ring" {
		t.Fatalf("after retry success = %+v err=%v", got, err)
	}
	events, _, err := st.ListEvents(ctx, projectID, call.ID, "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	reasons := map[string]bool{}
	for _, e := range events {
		counts[e.Type]++
		if r, ok := e.Data["reason"].(string); ok {
			reasons[r] = true
		}
	}
	for _, want := range []string{"voice.scheduled", "voice.queued", "voice.dialing", "voice.ringing"} {
		if counts[want] == 0 {
			t.Errorf("events %v missing %s", counts, want)
		}
	}
	if counts["voice.dialing"] != 2 {
		t.Errorf("voice.dialing count = %d, want 2 (claim attempts)", counts["voice.dialing"])
	}
	if !reasons["scheduled_due"] || !reasons["transient_error"] {
		t.Errorf("event reasons = %v, want scheduled_due and transient_error", reasons)
	}
}
