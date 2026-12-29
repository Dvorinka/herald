package voiceworker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestWorkerChecksDNCSuppressionBeforeDialAndDialsHTTPBridge(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	var key secret.Key
	key[0] = 0x42
	p, _, _, err := st.CreateProject(ctx, "vw", "VW", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	dialed := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialed++
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"provider_call_id":"sip-77","status":"ringing"}`))
	}))
	defer srv.Close()

	cfgRaw, _ := json.Marshal(map[string]any{"endpoint": srv.URL, "auth_style": "none"})
	snd, err := st.CreateVoiceSender(ctx, store.VoiceSender{
		ProjectID:  p.ID,
		Kind:       "http",
		Name:       "Bridge",
		Enabled:    true,
		FromNumber: "+14155550100",
		ConfigJSON: cfgRaw,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}

	tts := "Hello world"
	callOK, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: p.ID, SenderID: &snd.ID, ToNumber: "+14155550111", FromNumber: snd.FromNumber, TTSText: &tts,
	})
	if err != nil {
		t.Fatal(err)
	}
	callDNC, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: p.ID, SenderID: &snd.ID, ToNumber: "+14155550199", FromNumber: snd.FromNumber, TTSText: &tts,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Suppress AFTER enqueue to prove the worker re-checks DNC before every dial.
	dncAddr := "+14155550199"
	if _, err := st.CreateSuppression(ctx, p.ID, "voice", &dncAddr, nil, "dnc", nil); err != nil {
		t.Fatal(err)
	}

	w := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()), WithPublicURL("https://herald.test"))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if dialed != 1 {
		t.Fatalf("dialed = %d, want 1", dialed)
	}
	gotOK, err := st.GetVoiceCall(ctx, p.ID, "live", callOK.ID)
	if err != nil || gotOK.Status != "ringing" || gotOK.ProviderCallID == nil || *gotOK.ProviderCallID != "sip-77" {
		t.Fatalf("gotOK = %+v, err=%v", gotOK, err)
	}
	gotDNC, err := st.GetVoiceCall(ctx, p.ID, "live", callDNC.ID)
	if err != nil || gotDNC.Status != "suppressed" {
		t.Fatalf("gotDNC = %+v, err=%v", gotDNC, err)
	}
}

func TestWorkerDailyCapRequeuesOverCap(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	var key secret.Key
	p, _, _, err := st.CreateProject(ctx, "vwcap", "VW Cap", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var dialed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialed.Add(1)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"provider_call_id":"sip-1","status":"ringing"}`))
	}))
	defer srv.Close()
	cfgRaw, _ := json.Marshal(map[string]any{"endpoint": srv.URL, "auth_style": "none"})
	snd, err := st.CreateVoiceSender(ctx, store.VoiceSender{
		ProjectID: p.ID, Kind: "http", Name: "Bridge", Enabled: true,
		FromNumber: "+14155550100", ConfigJSON: cfgRaw,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	tts := "Hello"
	c1, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: p.ID, SenderID: &snd.ID, ToNumber: "+14155550111", FromNumber: snd.FromNumber, TTSText: &tts,
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: p.ID, SenderID: &snd.ID, ToNumber: "+14155550112", FromNumber: snd.FromNumber, TTSText: &tts,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()), WithDailyCap(1))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if dialed.Load() != 1 {
		t.Fatalf("dialed = %d, want 1 (daily cap)", dialed.Load())
	}
	g1, _ := st.GetVoiceCall(ctx, p.ID, "live", c1.ID)
	g2, _ := st.GetVoiceCall(ctx, p.ID, "live", c2.ID)
	if g1.Status != "ringing" || g2.Status != "queued" {
		t.Fatalf("statuses = %s/%s, want ringing/queued", g1.Status, g2.Status)
	}
	nextUTC := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	if g2.NextAttemptAt.Before(nextUTC.Add(-time.Minute)) || g2.NextAttemptAt.After(nextUTC.Add(time.Minute)) {
		t.Fatalf("deferred call next_attempt_at = %v, want next UTC day %v", g2.NextAttemptAt, nextUTC)
	}
}
