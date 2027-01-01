package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestProviderMonitoringDisabledWithoutAWSCall(t *testing.T) {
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

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "Amazon SES (eu-west-1)", "type": "sesv2", "region": "eu-west-1",
		"access_key_id": "AKIAEXAMPLE", "secret_access_key": "secret", "host": srv.URL,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses provider: %d %s", rec.Code, rec.Body)
	}
	var providerResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &providerResp); err != nil || providerResp.ID == "" {
		t.Fatalf("create response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/providers/"+providerResp.ID+"/monitoring", key, nil, nil)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "monitoring_disabled") {
		t.Fatalf("monitoring should be disabled: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "AKIAEXAMPLE") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("monitoring response leaked credentials: %s", rec.Body)
	}
	if hits.Load() != 0 {
		t.Fatalf("monitoring called AWS %d times, want 0", hits.Load())
	}
}
