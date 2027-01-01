package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSMSSenderMonitoringDisabledWithoutAWSCall(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected AWS API call", http.StatusBadGateway)
	}))
	defer srv.Close()
	d := deps(testdb.New(t))
	guard, err := netguard.New("127.0.0.1/8,::1/128")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = guard
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "Amazon SNS (INVICO)", "kind": "sns", "from_number": "INVICO",
		"credentials": map[string]any{"access_key_id": "AKIAEXAMPLE", "secret_access_key": "secret"},
		"config":      map[string]any{"region": "eu-north-1", "sms_type": "transactional", "base_url": srv.URL},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sns sender: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	rec = jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID+"/monitoring", key, nil, nil)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "monitoring_disabled") {
		t.Fatalf("monitoring should be disabled: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "AKIAEXAMPLE") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("monitoring response leaked credentials: %s", rec.Body)
	}
	if hits.Load() != 0 {
		t.Fatalf("monitoring called AWS %d times, want 0", hits.Load())
	}

	_, readKey, err := d.Store.CreateAPIKey(t.Context(), projectIDBySlug(t, d, "acme"), "reader", []apikey.Scope{apikey.SMSRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID+"/monitoring", readKey, nil, nil); rec.Code != http.StatusGone {
		t.Fatalf("sms:read monitoring: %d %s", rec.Code, rec.Body)
	}
	_, testKey, err := d.Store.CreateAPIKey(t.Context(), projectIDBySlug(t, d, "acme"), "test-reader", []apikey.Scope{apikey.SMSRead}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID+"/monitoring", testKey, nil, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "test_mode_forbidden") {
		t.Fatalf("test-mode monitoring: %d %s", rec.Code, rec.Body)
	}
}
