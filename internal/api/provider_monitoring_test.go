package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func fakeSESMonitoringServer(t *testing.T, denied *bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if denied != nil && *denied {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"__type":"AccessDeniedException","message":"not authorized to perform ses:GetAccount"}`)
			return
		}
		if r.URL.Path == "/v2/email/account" {
			_, _ = io.WriteString(w, `{"SendQuota":{"Max24HourSend":200,"MaxSendRate":5,"SentLast24Hours":3},"SendingEnabled":true,"ProductionAccessEnabled":true,"EnforcementStatus":"HEALTHY"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if form.Get("Action") != "GetMetricStatistics" || form.Get("Namespace") != "AWS/SES" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-31T00:00:00Z</Timestamp><Sum>9</Sum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`)
	}))
}

func TestProviderMonitoringAPI(t *testing.T) {
	denied := false
	srv := fakeSESMonitoringServer(t, &denied)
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
	if rec.Code != http.StatusOK {
		t.Fatalf("monitoring: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "AKIAEXAMPLE") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("monitoring leaked credentials: %s", rec.Body)
	}
	var out struct {
		ProviderID        string  `json:"provider_id"`
		ProviderType      string  `json:"provider_type"`
		Region            string  `json:"region"`
		Max24HourSend     float64 `json:"max_24_hour_send"`
		MaxSendRate       float64 `json:"max_send_rate"`
		SentLast24Hours   float64 `json:"sent_last_24_hours"`
		MonthToDateSent   int     `json:"month_to_date_sent"`
		SendingEnabled    bool    `json:"sending_enabled"`
		ProductionAccess  bool    `json:"production_access_enabled"`
		EnforcementStatus string  `json:"enforcement_status"`
		UsageMetricAt     *string `json:"usage_metric_at"`
		CheckedAt         string  `json:"checked_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ProviderID != providerResp.ID || out.ProviderType != "sesv2" || out.Region != "eu-west-1" || out.Max24HourSend != 200 || out.MaxSendRate != 5 || out.SentLast24Hours != 3 || out.MonthToDateSent != 9 {
		t.Fatalf("monitoring fields %+v", out)
	}
	if !out.SendingEnabled || !out.ProductionAccess || out.EnforcementStatus != "HEALTHY" || out.UsageMetricAt == nil || *out.UsageMetricAt != "2026-12-31T00:00:00Z" || out.CheckedAt == "" {
		t.Fatalf("monitoring facts %+v", out)
	}

	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{"name": "Relay", "type": "direct"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create direct provider: %d %s", rec.Code, rec.Body)
	}
	var direct struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &direct)
	if rec := jsonRequest(t, r, "GET", "/v1/providers/"+direct.ID+"/monitoring", key, nil, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("non-ses monitoring: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/providers/missing/monitoring", key, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing provider monitoring: %d %s", rec.Code, rec.Body)
	}

	denied = true
	if rec := jsonRequest(t, r, "GET", "/v1/providers/"+providerResp.ID+"/monitoring", key, nil, nil); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "provider_monitoring_rejected") {
		t.Fatalf("denied monitoring: %d %s", rec.Code, rec.Body)
	}
}
