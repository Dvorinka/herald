package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestUsageLimitsAPIAndProjectCaps(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	// Defaults are all disabled.
	rec := jsonRequest(t, r, "GET", "/v1/settings/usage-limits", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get defaults: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"monthly_message_limit", "sms_daily_limit", "voice_daily_limit", "usage_alert_percent"} {
		if got[k] != float64(0) {
			t.Fatalf("default %s = %v, want 0", k, got[k])
		}
	}

	// Validation and empty patch.
	for _, body := range []map[string]any{
		{}, {"usage_alert_percent": 101}, {"sms_daily_limit": -1}, {"monthly_message_limit": 100000001},
	} {
		rec := jsonRequest(t, r, "PATCH", "/v1/settings/usage-limits", key, body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("patch %v: %d %s, want 400", body, rec.Code, rec.Body)
		}
	}

	// Project monthly cap of one live email blocks the next single send and batch.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/usage-limits", key, map[string]any{
		"monthly_message_limit": 1, "sms_daily_limit": 1, "usage_alert_percent": 80,
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"monthly_message_limit":1`) {
		t.Fatalf("patch limits: %d %s", rec.Code, rec.Body)
	}
	payload := map[string]any{"from": "sender@example.com", "to": []string{"a@example.com"}, "subject": "Hi", "text": "one"}
	if rec := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("first live send: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "project_quota_exceeded") {
		t.Fatalf("second live send: %d %s, want 429 project_quota_exceeded", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []map[string]any{payload}}, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "project_quota_exceeded") {
		t.Fatalf("batch over project cap: %d %s, want 429 project_quota_exceeded", rec.Code, rec.Body)
	}

	// Project SMS daily cap of one blocks the second message with the shared code.
	createAndroidSender(t, r, key, nil)
	if rec := sendSMSMsg(t, r, key, "+14155550132", "one", nil); rec.Code != http.StatusCreated {
		t.Fatalf("first SMS: %d %s", rec.Code, rec.Body)
	}
	rec = sendSMSMsg(t, r, key, "+14155550133", "two", nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "daily_cap_reached") {
		t.Fatalf("second SMS over project cap: %d %s, want 429 daily_cap_reached", rec.Code, rec.Body)
	}

	// Project voice daily cap of one blocks the second call; instance cap zero still applies it.
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/usage-limits", key, map[string]any{"voice_daily_limit": 1}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch voice cap: %d %s", rec.Code, rec.Body)
	}
	project, err := d.Store.ProjectBySlug(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	text := "hello"
	if _, _, err := d.Store.CreateVoiceCall(context.Background(), store.CreateVoiceCallInput{
		ProjectID: project.ID, Mode: "live", ToNumber: "+14155550100", FromNumber: "+14155550101", TTSText: &text,
	}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, _, err := d.Store.CreateVoiceCall(context.Background(), store.CreateVoiceCallInput{
		ProjectID: project.ID, Mode: "live", ToNumber: "+14155550102", FromNumber: "+14155550101", TTSText: &text,
	}); err != store.ErrVoiceDailyLimit {
		t.Fatalf("second call err = %v, want ErrVoiceDailyLimit", err)
	}

	// The change was audited.
	rec = jsonRequest(t, r, "GET", "/v1/audit-log?type=settings.usage_limits_changed", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "monthly_message_limit") {
		t.Fatalf("audit log: %d %s", rec.Code, rec.Body)
	}
}

// TestUsageLimitsEffectiveDailyCapMergesInstanceAndProject ensures a project
// cap can lower but never raise the operator ceiling.
func TestUsageLimitsEffectiveDailyCapMergesInstanceAndProject(t *testing.T) {
	if got := store.EffectiveDailyCap(0, 5); got != 5 {
		t.Fatalf("unset instance + project 5 = %d, want 5", got)
	}
	if got := store.EffectiveDailyCap(10, 5); got != 5 {
		t.Fatalf("instance 10 + project 5 = %d, want 5", got)
	}
	if got := store.EffectiveDailyCap(10, 50); got != 10 {
		t.Fatalf("instance 10 + project 50 = %d, want 10", got)
	}
	if got := store.EffectiveDailyCap(10, 0); got != 10 {
		t.Fatalf("instance 10 + project 0 = %d, want 10", got)
	}
}
