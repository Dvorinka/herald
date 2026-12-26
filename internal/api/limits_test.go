package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// Both limits protected by explicit tests: destination prefix allowlist
// rejects live sends/verifications outside the configured prefixes, and the
// per-project daily caps return 429 (and replay idempotent calls cleanly).

func TestDestinationPrefixAllowlistAndSMSDailyCap(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.AllowedDestinationPrefixes = []string{"+1"}
	d.SMSDailyCap = 2
	p, _, key, err := d.Store.CreateProject(context.Background(), "limits", "Limits", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	createAndroidSender(t, r, key, nil)

	// Prefix allowlist rejects non-+1 live SMS and voice sends and OTPs.
	rec := sendSMSMsg(t, r, key, "+447911123456", "blocked", nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "destination_not_allowed") {
		t.Fatalf("blocked SMS = %d %s, want 422 destination_not_allowed", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/voice/calls", key, map[string]any{"to": "+447911123456", "tts_text": "hi"}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "destination_not_allowed") {
		t.Fatalf("blocked voice = %d %s, want 422 destination_not_allowed", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/verifications", key, map[string]any{"channel": "sms", "to": "+447911123456"}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "destination_not_allowed") {
		t.Fatalf("blocked OTP = %d %s, want 422 destination_not_allowed", rec.Code, rec.Body)
	}

	// Allowed prefix passes the policy gate; +1 reaches the queue.
	for i := range 2 {
		rec := sendSMSMsg(t, r, key, "+14155550132", "allowed", nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("allowed SMS %d = %d %s", i+1, rec.Code, rec.Body)
		}
	}
	// Third SMS in the same UTC day hits the project daily cap.
	rec = sendSMSMsg(t, r, key, "+14155550133", "over cap", nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "daily_cap_reached") {
		t.Fatalf("over-cap SMS = %d %s, want 429 daily_cap_reached", rec.Code, rec.Body)
	}

	// SMS batch rows respect the allowlist and report the per-row cap error.
	rec = jsonRequest(t, r, "POST", "/v1/sms/batch", key, map[string]any{"messages": []map[string]any{
		{"to": "+447911123456", "body": "blocked"},
		{"to": "+14155550134", "body": "over cap"},
	}}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "destination_not_allowed") || !strings.Contains(rec.Body.String(), "daily_cap_reached") {
		t.Fatalf("batch results missing policy/cap errors: %s", rec.Body)
	}

	// Stored project/suppression check still works after rejected sends.
	var rows int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM sms_messages WHERE project_id = $1`, p.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("sms rows = %d, want 2 accepted before the cap", rows)
	}
}

func TestVoiceDailyCapStoreAndIdempotentReplay(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	p, _, _, err := st.CreateProject(ctx, "vcap", "Voice Cap", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "hello"
	in := store.CreateVoiceCallInput{
		ProjectID: p.ID, Mode: "live", ToNumber: "+14155550199", FromNumber: "+14155550100",
		TTSText: &text, DailyCap: 1,
	}
	first, replayed, err := st.CreateVoiceCall(ctx, in)
	if err != nil || replayed || first.ID == "" {
		t.Fatalf("first call = (%+v, %v, %v)", first, replayed, err)
	}
	// A fresh call over the cap is rejected.
	second := in
	second.ToNumber = "+14155550198"
	if _, _, err := st.CreateVoiceCall(ctx, second); err != store.ErrVoiceDailyLimit {
		t.Fatalf("second call err = %v, want ErrVoiceDailyLimit", err)
	}
	// Free today's slot so a keyed call fits; its replay must still succeed
	// after the slot is taken again.
	if _, err := pool.Exec(ctx, `DELETE FROM voice_calls WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	replay := in
	replay.IdempotencyKey = "call-cap-1"
	orig, again, err := st.CreateVoiceCall(ctx, replay)
	if err != nil || again || orig.ID == "" {
		t.Fatalf("keyed call = (%+v, %v, %v)", orig, again, err)
	}
	replay2, again, err := st.CreateVoiceCall(ctx, replay)
	if err != nil || !again || replay2.ID != orig.ID {
		t.Fatalf("keyed replay = (%+v, %v, %v), want original %s", replay2, again, err, orig.ID)
	}
	// A different payload with the same key conflicts.
	other := replay
	different := "different"
	other.TTSText = &different
	if _, _, err := st.CreateVoiceCall(ctx, other); err != store.ErrIdempotencyConflict {
		t.Fatalf("different keyed payload err = %v, want ErrIdempotencyConflict", err)
	}
}

func TestVoiceDailyCapSurvivesConcurrentCreates(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()
	p, _, _, err := st.CreateProject(ctx, "vcap-conc", "Voice Cap Concurrent", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "hello"
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			in := store.CreateVoiceCallInput{
				ProjectID: p.ID, Mode: "live", ToNumber: "+1415555010" + string(rune('0'+n)),
				FromNumber: "+14155550100", TTSText: &text, DailyCap: 2,
			}
			_, _, err := st.CreateVoiceCall(ctx, in)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	created, capped := 0, 0
	for err := range errs {
		switch err {
		case nil:
			created++
		case store.ErrVoiceDailyLimit:
			capped++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if created != 2 || capped != 6 {
		t.Fatalf("concurrent creates created=%d capped=%d, want 2/6", created, capped)
	}
}
