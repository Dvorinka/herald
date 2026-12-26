package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func voiceTestProject(t *testing.T, st *store.Store) string {
	t.Helper()
	p, _, _, err := st.CreateProject(context.Background(), "voice-store", "Voice Store", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func voiceTestSender(t *testing.T, st *store.Store, projectID string) store.VoiceSender {
	t.Helper()
	snd, err := st.CreateVoiceSender(context.Background(), store.VoiceSender{
		ProjectID: projectID, Kind: "http", Name: "Bridge", Enabled: true, FromNumber: "+14155550100",
		ConfigJSON: json.RawMessage(`{"endpoint":"http://voice-bridge:8090/calls"}`),
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return snd
}

func TestVoiceTestModeStoreIsolationAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	projectID := voiceTestProject(t, st)

	tts := "Hello test"
	testCall, replayed, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "test", ToNumber: "+14155550122", FromNumber: "", TTSText: &tts,
	})
	if err != nil || replayed {
		t.Fatalf("test CreateVoiceCall: replayed=%v err=%v", replayed, err)
	}
	if testCall.Mode != "test" || testCall.Status != "test" || testCall.SenderID != nil {
		t.Fatalf("test call = %+v", testCall)
	}
	claimed, err := st.ClaimVoiceCallBatch(ctx, 10)
	if err != nil || len(claimed) != 0 {
		t.Fatalf("claim after test call = %+v err=%v", claimed, err)
	}
	if _, err := st.GetVoiceCall(ctx, projectID, "live", testCall.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("live get test call err=%v, want ErrNotFound", err)
	}
	if got, err := st.GetVoiceCall(ctx, projectID, "test", testCall.ID); err != nil || got.ID != testCall.ID {
		t.Fatalf("test get = %+v err=%v", got, err)
	}
	liveRows, _, err := st.ListVoiceCalls(ctx, projectID, store.VoiceCallFilter{Mode: "live"}, "", 10)
	if err != nil || len(liveRows) != 0 {
		t.Fatalf("live list = %+v err=%v, want none", liveRows, err)
	}
	testRows, _, err := st.ListVoiceCalls(ctx, projectID, store.VoiceCallFilter{Mode: "test"}, "", 10)
	if err != nil || len(testRows) != 1 || testRows[0].ID != testCall.ID {
		t.Fatalf("test list = %+v err=%v", testRows, err)
	}
	if _, err := st.CancelVoiceCall(ctx, projectID, "test", testCall.ID, store.EventActor{}); !errors.Is(err, store.ErrVoiceCallNotCancelable) {
		t.Fatalf("cancel test call err=%v, want not cancelable", err)
	}

	// Metadata must be a JSON object.
	if _, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, ToNumber: "+14155550123", FromNumber: "+14155550100", TTSText: &tts,
		Metadata: json.RawMessage(`[1,2]`),
	}); err == nil {
		t.Fatal("non-object metadata accepted by store")
	}

	// Full-payload idempotency: replay matches; changed fields conflict.
	sched := time.Now().Add(2 * time.Hour).UTC()
	voice := "man"
	lang := "en-US"
	meta := json.RawMessage(`{"order":1}`)
	base := store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "live", ToNumber: "+14155550124", FromNumber: "+14155550100",
		TTSText: &tts, TTSVoice: &voice, TTSLanguage: &lang, Record: true,
		ScheduledAt: &sched, IdempotencyKey: "full-key", Metadata: meta,
	}
	created, replayed, err := st.CreateVoiceCall(ctx, base)
	if err != nil || replayed || created.Status != "scheduled" {
		t.Fatalf("create keyed live call = %+v replayed=%v err=%v", created, replayed, err)
	}
	same, replayed, err := st.CreateVoiceCall(ctx, base)
	if err != nil || !replayed || same.ID != created.ID {
		t.Fatalf("replay keyed call = %+v replayed=%v err=%v", same, replayed, err)
	}
	for _, mutate := range []struct {
		name string
		fn   func(*store.CreateVoiceCallInput)
	}{
		{"tts_voice", func(in *store.CreateVoiceCallInput) { v := "woman"; in.TTSVoice = &v }},
		{"tts_language", func(in *store.CreateVoiceCallInput) { v := "cs-CZ"; in.TTSLanguage = &v }},
		{"audio_url", func(in *store.CreateVoiceCallInput) { v := "https://example.com/a.mp3"; in.AudioURL = &v }},
		{"scheduled_at", func(in *store.CreateVoiceCallInput) { t := sched.Add(time.Hour); in.ScheduledAt = &t }},
		{"metadata", func(in *store.CreateVoiceCallInput) { in.Metadata = json.RawMessage(`{"order":2}`) }},
		{"record", func(in *store.CreateVoiceCallInput) { in.Record = false }},
	} {
		changed := base
		mutate.fn(&changed)
		if _, _, err := st.CreateVoiceCall(ctx, changed); !errors.Is(err, store.ErrIdempotencyConflict) {
			t.Errorf("changed %s err=%v, want ErrIdempotencyConflict", mutate.name, err)
		}
	}

	// Concurrent same-key creation replays cleanly instead of surfacing a unique violation.
	tts2 := "Concurrent"
	start := make(chan struct{})
	type result struct {
		call     store.VoiceCall
		replayed bool
		err      error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			c, replay, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
				ProjectID: projectID, Mode: "live", ToNumber: "+14155550125", FromNumber: "+14155550100",
				TTSText: &tts2, IdempotencyKey: "race-key",
			})
			results <- result{call: c, replayed: replay, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	seenID := ""
	replays := 0
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent same-key create err=%v", res.err)
		}
		if seenID == "" {
			seenID = res.call.ID
		} else if res.call.ID != seenID {
			t.Fatalf("concurrent same-key returned different calls: %s vs %s", seenID, res.call.ID)
		}
		if res.replayed {
			replays++
		}
	}
	if replays != 1 {
		t.Fatalf("concurrent same-key replays = %d, want exactly 1", replays)
	}
}

func TestApplyVoiceCallStatusForwardOnlyWithLateEvents(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	projectID := voiceTestProject(t, st)
	snd := voiceTestSender(t, st, projectID)
	tts := "Hi"
	mk := func(providerID string) store.VoiceCall {
		t.Helper()
		c, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
			ProjectID: projectID, Mode: "live", SenderID: &snd.ID,
			ToNumber: "+14155550122", FromNumber: snd.FromNumber, TTSText: &tts,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.MarkVoiceCallDialed(ctx, c.ID, providerID, "dialing"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	call := mk("prov-forward")

	// unknown status is a no-op
	if found, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{
		SenderID: snd.ID, ProviderCallID: "prov-forward", Status: "bogus",
	}); err != nil || found {
		t.Fatalf("unknown status found=%v err=%v, want false/nil", found, err)
	}
	if got, _ := st.GetVoiceCall(ctx, projectID, "live", call.ID); got.Status != "dialing" {
		t.Fatalf("unknown status mutated: %+v", got)
	}

	// forward: dialing -> ringing -> in_progress -> completed
	for _, stp := range []string{"ringing", "in_progress"} {
		if found, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{
			SenderID: snd.ID, ProviderCallID: "prov-forward", Status: stp,
		}); err != nil || !found {
			t.Fatalf("apply %s found=%v err=%v", stp, found, err)
		}
		got, _ := st.GetVoiceCall(ctx, projectID, "live", call.ID)
		if got.Status != stp {
			t.Fatalf("after %s status=%q", stp, got.Status)
		}
	}
	dur := 17
	rec := "https://recordings.example/1"
	if found, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{
		SenderID: snd.ID, ProviderCallID: "prov-forward", Status: "completed",
		DurationSeconds: &dur, RecordingURL: &rec,
	}); err != nil || !found {
		t.Fatalf("apply completed found=%v err=%v", found, err)
	}
	got, _ := st.GetVoiceCall(ctx, projectID, "live", call.ID)
	if got.Status != "completed" || got.DurationSeconds == nil || *got.DurationSeconds != 17 || got.RecordingURL == nil || *got.RecordingURL != rec || got.EndedAt == nil || got.AnsweredAt == nil || got.StartedAt == nil {
		t.Fatalf("completed call = %+v", got)
	}
	// Late lower-state and terminal events never regress status.
	for _, late := range []string{"queued", "dialing", "ringing", "in_progress", "busy", "canceled", "failed"} {
		if found, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{
			SenderID: snd.ID, ProviderCallID: "prov-forward", Status: late,
		}); err != nil || !found {
			t.Fatalf("late %s found=%v err=%v", late, found, err)
		}
		got, _ := st.GetVoiceCall(ctx, projectID, "live", call.ID)
		if got.Status != "completed" || got.DurationSeconds == nil || *got.DurationSeconds != 17 || got.RecordingURL == nil || *got.RecordingURL != rec {
			t.Fatalf("late %s regressed/mutated metadata: %+v", late, got)
		}
	}

	// Out-of-order mid-flight: in_progress then ringing keeps in_progress.
	call2 := mk("prov-ooo")
	if _, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{SenderID: snd.ID, ProviderCallID: "prov-ooo", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{SenderID: snd.ID, ProviderCallID: "prov-ooo", Status: "ringing"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetVoiceCall(ctx, projectID, "live", call2.ID); got.Status != "in_progress" {
		t.Fatalf("out-of-order status = %q, want in_progress", got.Status)
	}

	// Late events are still recorded in the event log.
	events, _, err := st.ListEvents(ctx, projectID, call.ID, "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	lateSeen := false
	for _, e := range events {
		if e.Type == "voice.ringing" && e.Data["late"] == true {
			lateSeen = true
		}
	}
	if !lateSeen {
		t.Fatalf("late ringing event not recorded: %+v", events)
	}
}

func TestVoiceRetryPromoteReclaimEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := voiceTestProject(t, st)
	snd := voiceTestSender(t, st, projectID)
	tts := "Events"
	future := time.Now().Add(time.Hour)
	call, _, err := st.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID: projectID, Mode: "live", SenderID: &snd.ID,
		ToNumber: "+14155550122", FromNumber: snd.FromNumber, TTSText: &tts, ScheduledAt: &future,
	})
	if err != nil || call.Status != "scheduled" {
		t.Fatalf("scheduled create = %+v err=%v", call, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE voice_calls SET scheduled_at = now() - interval '1 minute' WHERE id = $1`, call.ID); err != nil {
		t.Fatal(err)
	}
	promoted, err := st.PromoteDueScheduledVoiceCalls(ctx)
	if err != nil || promoted != 1 {
		t.Fatalf("promote = %d err=%v", promoted, err)
	}
	claimed, err := st.ClaimVoiceCallBatch(ctx, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != call.ID || claimed[0].Attempts != 1 {
		t.Fatalf("claim = %+v err=%v", claimed, err)
	}
	if err := st.MarkVoiceCallRetry(ctx, call.ID, "temporary failure", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE voice_calls SET next_attempt_at = now() WHERE id = $1`, call.ID); err != nil {
		t.Fatal(err)
	}
	// Claim again and expire lease with no provider_call_id -> reclaim.
	claimed, err = st.ClaimVoiceCallBatch(ctx, 10)
	if err != nil || len(claimed) != 1 || claimed[0].Attempts != 2 {
		t.Fatalf("second claim = %+v err=%v", claimed, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE voice_calls SET claimed_at = now() - interval '10 minutes' WHERE id = $1`, call.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := st.ReclaimExpiredVoiceCalls(ctx, time.Minute)
	if err != nil || reclaimed != 1 {
		t.Fatalf("reclaim = %d err=%v", reclaimed, err)
	}
	got, err := st.GetVoiceCall(ctx, projectID, "live", call.ID)
	if err != nil || got.Status != "queued" || got.LastError == nil || *got.LastError != "temporary failure" {
		t.Fatalf("after reclaim = %+v err=%v", got, err)
	}
	events, _, err := st.ListEvents(ctx, projectID, call.ID, "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	var reasons []string
	for _, e := range events {
		types = append(types, e.Type)
		if r, ok := e.Data["reason"].(string); ok {
			reasons = append(reasons, r)
		}
	}
	joined := strings.Join(types, ",")
	for _, want := range []string{"voice.scheduled", "voice.queued", "voice.dialing"} {
		if !strings.Contains(joined, want) {
			t.Errorf("events %v missing %s", types, want)
		}
	}
	if !strings.Contains(strings.Join(reasons, ","), "scheduled_due") || !strings.Contains(strings.Join(reasons, ","), "lease_expired") {
		t.Fatalf("events missing promote/reclaim reasons: types=%v reasons=%v", types, reasons)
	}
}

func TestVoiceInboundStatusIsForwardOnly(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	projectID := voiceTestProject(t, st)
	snd := voiceTestSender(t, st, projectID)
	callID := "CA_inbound_forward_only"
	senderID := snd.ID
	first, err := st.CreateVoiceInboundCall(ctx, store.VoiceInboundCall{
		ProjectID: projectID, SenderID: &senderID, FromNumber: "+14155550177", ToNumber: "+14155550100",
		ProviderCallID: &callID, Status: "ringing",
	})
	if err != nil {
		t.Fatal(err)
	}
	dur := 65
	completed, err := st.CreateVoiceInboundCall(ctx, store.VoiceInboundCall{
		ProjectID: projectID, SenderID: &senderID, FromNumber: "+14155550177", ToNumber: "+14155550100",
		ProviderCallID: &callID, Status: "completed", DurationSeconds: &dur,
	})
	if err != nil {
		t.Fatal(err)
	}
	if completed.ID != first.ID || completed.Status != "completed" || completed.DurationSeconds == nil || *completed.DurationSeconds != 65 {
		t.Fatalf("completed callback = %+v, want same row completed with duration", completed)
	}
	// Out-of-order late ringing event must not regress a terminal inbound call.
	late, err := st.CreateVoiceInboundCall(ctx, store.VoiceInboundCall{
		ProjectID: projectID, SenderID: &senderID, FromNumber: "+14155550177", ToNumber: "+14155550100",
		ProviderCallID: &callID, Status: "ringing",
	})
	if err != nil {
		t.Fatal(err)
	}
	if late.Status != "completed" || late.DurationSeconds == nil || *late.DurationSeconds != 65 {
		t.Fatalf("late ringing regressed inbound call: %+v", late)
	}
}
