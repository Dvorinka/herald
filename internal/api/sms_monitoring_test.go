package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func fakeSNSMonitoringServer(t *testing.T, denied *bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if denied != nil && *denied {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<ErrorResponse><Error><Code>AccessDenied</Code><Message>not authorized</Message></Error></ErrorResponse>`)
			return
		}
		switch form.Get("Action") {
		case "GetSMSAttributes":
			_, _ = io.WriteString(w, `<GetSMSAttributesResponse><GetSMSAttributesResult><attributes><entry><key>DefaultSMSType</key><value>Transactional</value></entry><entry><key>MonthlySpendLimit</key><value>50</value></entry></attributes></GetSMSAttributesResult></GetSMSAttributesResponse>`)
		case "GetMetricStatistics":
			if form.Get("MetricName") == "SMSMonthToDateSpentUSD" {
				_, _ = io.WriteString(w, `<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-31T17:30:00Z</Timestamp><Maximum>0.06609</Maximum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`)
				return
			}
			_, _ = io.WriteString(w, `<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-29T00:00:00Z</Timestamp><Sum>1</Sum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`)
		default:
			http.Error(w, "unexpected action", http.StatusBadRequest)
		}
	}))
}

func TestSMSSenderMonitoringAPI(t *testing.T) {
	denied := false
	srv := fakeSNSMonitoringServer(t, &denied)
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
	if rec.Code != http.StatusOK {
		t.Fatalf("monitoring: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "AKIAEXAMPLE") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("monitoring leaked credentials: %s", rec.Body)
	}
	var out struct {
		SenderID                  string  `json:"sender_id"`
		Region                    string  `json:"region"`
		SMSType                   string  `json:"sms_type"`
		MonthlySpendLimitUSD      float64 `json:"monthly_spend_limit_usd"`
		MonthToDateSpendUSD       float64 `json:"month_to_date_spend_usd"`
		RemainingBudgetUSD        float64 `json:"remaining_budget_usd"`
		MonthToDateSentParts      int     `json:"month_to_date_sent_parts"`
		MonthToDateDeliveredParts int     `json:"month_to_date_delivered_parts"`
		DeliveryRate              float64 `json:"delivery_rate"`
		SpendMetricAt             *string `json:"spend_metric_at"`
		CheckedAt                 string  `json:"checked_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.SenderID != sender.ID || out.Region != "eu-north-1" || out.SMSType != "Transactional" {
		t.Fatalf("identity: %+v", out)
	}
	if out.MonthlySpendLimitUSD != 50 || out.MonthToDateSpendUSD != 0.06609 || out.RemainingBudgetUSD != 49.93391 {
		t.Fatalf("spend: %+v", out)
	}
	if out.MonthToDateSentParts != 1 || out.MonthToDateDeliveredParts != 1 || out.DeliveryRate != 1 {
		t.Fatalf("parts: %+v", out)
	}
	if out.SpendMetricAt == nil || *out.SpendMetricAt != "2026-12-31T17:30:00Z" || out.CheckedAt == "" {
		t.Fatalf("timestamps: %+v", out)
	}

	// Non-SNS senders are refused cleanly.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{"name": "Pixel", "kind": "android"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create android: %d %s", rec.Code, rec.Body)
	}
	var android smsSenderResp
	decodeSMS(t, rec, &android)
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/"+android.ID+"/monitoring", key, nil, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("android monitoring: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/missing/monitoring", key, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing sender monitoring: %d %s", rec.Code, rec.Body)
	}

	// A rejected AWS credential is a 502 with sms_monitoring_rejected.
	denied = true
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID+"/monitoring", key, nil, nil); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "sms_monitoring_rejected") {
		t.Fatalf("denied monitoring: %d %s", rec.Code, rec.Body)
	}

	// sms:read (live) can read monitoring; a test-mode key is refused.
	_, readKey, err := d.Store.CreateAPIKey(t.Context(), projectIDBySlug(t, d, "acme"), "reader", []apikey.Scope{apikey.SMSRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	denied = false
	if rec := jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID+"/monitoring", readKey, nil, nil); rec.Code != http.StatusOK {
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
