package smsprovider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSNSMonitoringReadsAttributesAndCloudWatch(t *testing.T) {
	var actions []string
	var services = map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		action := form.Get("Action")
		actions = append(actions, action)
		auth := r.Header.Get("Authorization")
		switch {
		case strings.Contains(auth, "/sns/aws4_request"):
			services["sns"] = true
		case strings.Contains(auth, "/monitoring/aws4_request"):
			services["monitoring"] = true
		}
		w.Header().Set("Content-Type", "text/xml")
		switch action {
		case "GetSMSAttributes":
			_, _ = w.Write([]byte(`<GetSMSAttributesResponse xmlns="https://sns.amazonaws.com/doc/2010-03-31/"><GetSMSAttributesResult><attributes><entry><key>DefaultSMSType</key><value>Transactional</value></entry><entry><key>MonthlySpendLimit</key><value>50</value></entry></attributes></GetSMSAttributesResult></GetSMSAttributesResponse>`))
		case "GetMetricStatistics":
			ns, metric := form.Get("Namespace"), form.Get("MetricName")
			if ns == "AWS/SNS" && metric == "SMSMonthToDateSpentUSD" {
				_, _ = w.Write([]byte(`<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-31T17:00:00Z</Timestamp><Maximum>0.05</Maximum></member><member><Timestamp>2026-12-31T17:30:00Z</Timestamp><Maximum>0.06609</Maximum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`))
				return
			}
			if ns == "AWS/SMSVoice" && metric == "NumberOfTextMessagePartsSent" {
				_, _ = w.Write([]byte(`<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-29T00:00:00Z</Timestamp><Sum>1</Sum></member><member><Timestamp>2026-12-30T00:00:00Z</Timestamp><Sum>2</Sum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`))
				return
			}
			if ns == "AWS/SMSVoice" && metric == "NumberOfTextMessagePartsDelivered" {
				_, _ = w.Write([]byte(`<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-29T00:00:00Z</Timestamp><Sum>2</Sum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`))
				return
			}
			http.Error(w, "unexpected metric "+ns+"/"+metric, http.StatusBadRequest)
		default:
			http.Error(w, "unexpected action "+action, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	fixed := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	p, err := NewSNS(SNSConfig{
		Region: "eu-north-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret",
		BaseURL: srv.URL, From: "INVICO", Now: func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Region != "eu-north-1" || got.SMSType != "Transactional" {
		t.Fatalf("identity = %+v", got)
	}
	if got.MonthlySpendLimitUSD != 50 || got.MonthToDateSpendUSD != 0.06609 || got.RemainingBudgetUSD != 49.93391 {
		t.Fatalf("spend = %+v", got)
	}
	if got.MonthToDateSentParts != 3 || got.MonthToDateDeliveredParts != 2 || got.DeliveryRate != 0.6667 {
		t.Fatalf("parts = %+v", got)
	}
	if got.SpendMetricAt == nil || got.SpendMetricAt.Format(time.RFC3339) != "2026-12-31T17:30:00Z" {
		t.Fatalf("spend metric at = %v", got.SpendMetricAt)
	}
	if got.CheckedAt.Format(time.RFC3339) != "2026-12-31T18:00:00Z" {
		t.Fatalf("checked at = %v", got.CheckedAt)
	}
	if !services["sns"] || !services["monitoring"] {
		t.Fatalf("SigV4 services = %v (actions %v)", services, actions)
	}
	if len(actions) != 4 {
		t.Fatalf("actions = %v, want 4 calls", actions)
	}
}

func TestSNSMonitoringNoUsageAndZeroLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if form.Get("Action") == "GetSMSAttributes" {
			_, _ = w.Write([]byte(`<GetSMSAttributesResponse><GetSMSAttributesResult><attributes><entry><key>DefaultSMSType</key><value>Promotional</value></entry></attributes></GetSMSAttributesResult></GetSMSAttributesResponse>`))
			return
		}
		_, _ = w.Write([]byte(`<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints/></GetMetricStatisticsResult></GetMetricStatisticsResponse>`))
	}))
	defer srv.Close()
	p, _ := NewSNS(SNSConfig{
		Region: "eu-north-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret",
		BaseURL: srv.URL, Now: func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
	})
	got, err := p.Monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.SMSType != "Promotional" || got.MonthlySpendLimitUSD != 0 || got.MonthToDateSpendUSD != 0 || got.RemainingBudgetUSD != 0 || got.DeliveryRate != 0 || got.SpendMetricAt != nil {
		t.Fatalf("zero monitoring = %+v", got)
	}
}

func TestSNSMonitoringErrorClassification(t *testing.T) {
	t.Run("sns access denied is permanent", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(snsErrorXML("AccessDenied", "not authorized to perform sns:GetSMSAttributes")))
		}))
		defer srv.Close()
		p, _ := NewSNS(SNSConfig{Region: "eu-north-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret", BaseURL: srv.URL})
		_, err := p.Monitoring(context.Background())
		if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "AccessDenied") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("cloudwatch throttling is transient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(body))
			if form.Get("Action") == "GetSMSAttributes" {
				_, _ = w.Write([]byte(`<GetSMSAttributesResponse><GetSMSAttributesResult><attributes></attributes></GetSMSAttributesResult></GetSMSAttributesResponse>`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(snsErrorXML("Throttling", "Rate exceeded")))
		}))
		defer srv.Close()
		p, _ := NewSNS(SNSConfig{Region: "eu-north-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret", BaseURL: srv.URL})
		_, err := p.Monitoring(context.Background())
		if err == nil || !IsTransient(err) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestSNSMonitoringSpendWindowStartsAtMonthBoundary(t *testing.T) {
	var spendStart string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		switch form.Get("Action") {
		case "GetSMSAttributes":
			_, _ = w.Write([]byte(`<GetSMSAttributesResponse><GetSMSAttributesResult><attributes><entry><key>MonthlySpendLimit</key><value>50</value></entry></attributes></GetSMSAttributesResult></GetSMSAttributesResponse>`))
		case "GetMetricStatistics":
			if form.Get("MetricName") == "SMSMonthToDateSpentUSD" {
				spendStart = form.Get("StartTime")
			}
			_, _ = w.Write([]byte(`<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints/></GetMetricStatisticsResult></GetMetricStatisticsResponse>`))
		}
	}))
	defer srv.Close()
	p, _ := NewSNS(SNSConfig{
		Region: "eu-north-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret", BaseURL: srv.URL,
		Now: func() time.Time { return time.Date(2027, 1, 1, 1, 0, 0, 0, time.UTC) },
	})
	if _, err := p.Monitoring(context.Background()); err != nil {
		t.Fatal(err)
	}
	if spendStart != "2027-01-01T00:00:00Z" {
		t.Fatalf("spend StartTime = %q, want 2027-01-01T00:00:00Z", spendStart)
	}
}
