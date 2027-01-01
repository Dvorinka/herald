package provider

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

func TestSESMonitoringReadsAccountAndCloudWatch(t *testing.T) {
	var sawAuth, sawCWAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/email/account" {
			sawAuth = r.Header.Get("Authorization")
			_, _ = io.WriteString(w, `{"SendQuota":{"Max24HourSend":200,"MaxSendRate":1,"SentLast24Hours":12},"SendingEnabled":true,"ProductionAccessEnabled":true,"EnforcementStatus":"HEALTHY"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if form.Get("Action") != "GetMetricStatistics" || form.Get("Namespace") != "AWS/SES" || form.Get("MetricName") != "Send" || form.Get("Statistics.member.1") != "Sum" {
			http.Error(w, "unexpected cloudwatch request", http.StatusBadRequest)
			return
		}
		sawCWAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `<GetMetricStatisticsResponse><GetMetricStatisticsResult><Datapoints><member><Timestamp>2026-12-10T00:00:00Z</Timestamp><Sum>5</Sum></member><member><Timestamp>2026-12-11T00:00:00Z</Timestamp><Sum>7</Sum></member></Datapoints></GetMetricStatisticsResult></GetMetricStatisticsResponse>`)
	}))
	defer srv.Close()
	p, err := NewSESv2(SESv2Config{
		Region: "eu-west-1", AccessKeyID: "AKID", SecretAccessKey: "secret", BaseURL: srv.URL,
		Now: func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Monitoring(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out.ProviderType != "sesv2" || out.Region != "eu-west-1" || out.Max24HourSend != 200 || out.MaxSendRate != 1 || out.SentLast24Hours != 12 {
		t.Fatalf("quota fields %+v", out)
	}
	if out.MonthToDateSent != 12 || !out.SendingEnabled || !out.ProductionAccess || out.EnforcementStatus != "HEALTHY" {
		t.Fatalf("usage fields %+v", out)
	}
	if out.UsageMetricAt == nil || out.UsageMetricAt.Format(time.RFC3339) != "2026-12-11T00:00:00Z" || out.CheckedAt.Format(time.RFC3339) != "2026-12-12T10:00:00Z" {
		t.Fatalf("timestamps %+v", out)
	}
	if !strings.Contains(sawAuth, "/ses/aws4_request,") || !strings.Contains(sawCWAuth, "/monitoring/aws4_request,") {
		t.Fatalf("auth service scopes: ses=%q cw=%q", sawAuth, sawCWAuth)
	}
}

func TestSESMonitoringClassifiesAccessDenied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"__type":"AccessDeniedException","message":"not authorized to perform ses:GetAccount"}`)
	}))
	defer srv.Close()
	p, err := NewSESv2(SESv2Config{Region: "eu-west-1", AccessKeyID: "AKID", SecretAccessKey: "secret", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Monitoring(context.Background()); err == nil || !IsPermanent(err) {
		t.Fatalf("err = %v, want permanent", err)
	}
}
