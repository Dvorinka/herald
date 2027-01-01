package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SESMonitoring is the live SES quota and CloudWatch usage snapshot for one
// SES provider row. All values are account/region aggregates, never per
// recipient.
type SESMonitoring struct {
	ProviderID        string     `json:"provider_id"`
	ProviderType      string     `json:"provider_type"`
	Region            string     `json:"region"`
	Max24HourSend     float64    `json:"max_24_hour_send"`
	MaxSendRate       float64    `json:"max_send_rate"`
	SentLast24Hours   float64    `json:"sent_last_24_hours"`
	MonthToDateSent   int        `json:"month_to_date_sent"`
	SendingEnabled    bool       `json:"sending_enabled"`
	ProductionAccess  bool       `json:"production_access_enabled"`
	EnforcementStatus string     `json:"enforcement_status"`
	UsageMetricAt     *time.Time `json:"usage_metric_at"`
	CheckedAt         time.Time  `json:"checked_at"`
}

type sesv2GetAccountResponse struct {
	SendQuota struct {
		Max24HourSend   float64 `json:"Max24HourSend"`
		MaxSendRate     float64 `json:"MaxSendRate"`
		SentLast24Hours float64 `json:"SentLast24Hours"`
	} `json:"SendQuota"`
	SendingEnabled          bool   `json:"SendingEnabled"`
	ProductionAccessEnabled bool   `json:"ProductionAccessEnabled"`
	EnforcementStatus       string `json:"EnforcementStatus"`
}

type sesCWResponse struct {
	Result struct {
		Datapoints []struct {
			Timestamp string `xml:"Timestamp"`
			Sum       string `xml:"Sum"`
		} `xml:"Datapoints>member"`
	} `xml:"GetMetricStatisticsResult"`
}

func (p *SESv2) cloudwatchBaseURL() string {
	defaultSES := "https://email." + p.cfg.Region + ".amazonaws.com"
	if p.cfg.BaseURL == "" || p.cfg.BaseURL == defaultSES {
		return "https://monitoring." + p.cfg.Region + ".amazonaws.com"
	}
	return p.cfg.BaseURL
}

func (p *SESv2) sesMonthToDateSent(ctx context.Context, start, end time.Time) (int, *time.Time, error) {
	form := url.Values{}
	form.Set("Action", "GetMetricStatistics")
	form.Set("Version", "2010-08-01")
	form.Set("Namespace", "AWS/SES")
	form.Set("MetricName", "Send")
	form.Set("StartTime", start.UTC().Format(time.RFC3339))
	form.Set("EndTime", end.UTC().Format(time.RFC3339))
	form.Set("Period", "86400")
	form.Set("Statistics.member.1", "Sum")
	payload := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cloudwatchBaseURL()+"/", bytes.NewReader(payload))
	if err != nil {
		return 0, nil, Permanent(fmt.Errorf("cloudwatch build request: %w", err))
	}
	p.signAWS(req, payload, "monitoring", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, Transient(fmt.Errorf("cloudwatch query: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, nil, p.classifyError(resp.StatusCode, body, Message{})
	}
	var out sesCWResponse
	if err := xml.Unmarshal(body, &out); err != nil {
		return 0, nil, Transient(fmt.Errorf("decode cloudwatch response: %w", err))
	}
	sort.Slice(out.Result.Datapoints, func(i, j int) bool {
		return out.Result.Datapoints[i].Timestamp < out.Result.Datapoints[j].Timestamp
	})
	total := 0.0
	var latest *time.Time
	for _, dp := range out.Result.Datapoints {
		raw := strings.TrimSpace(dp.Sum)
		if raw != "" {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return 0, nil, Transient(fmt.Errorf("decode cloudwatch AWS/SES Send value %q", raw))
			}
			total += v
		}
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(dp.Timestamp))
		if err != nil {
			t, err = time.Parse(time.RFC3339, strings.TrimSpace(dp.Timestamp))
		}
		if err == nil {
			utc := t.UTC()
			latest = &utc
		}
	}
	return int(math.Round(total)), latest, nil
}

// Monitoring reads the provider's live SES quota via GetAccount and the
// current UTC month's CloudWatch Send count. It requires ses:GetAccount and
// cloudwatch:GetMetricStatistics on the stored IAM principal; access errors
// are classified like send errors.
func (p *SESv2) Monitoring(ctx context.Context) (SESMonitoring, error) {
	body, status, err := p.do(ctx, http.MethodGet, "/v2/email/account", nil)
	if err != nil {
		return SESMonitoring{}, err
	}
	if status < 200 || status >= 300 {
		return SESMonitoring{}, p.classifyError(status, body, Message{})
	}
	var account sesv2GetAccountResponse
	if err := json.Unmarshal(body, &account); err != nil {
		return SESMonitoring{}, Transient(fmt.Errorf("decode sesv2 account: %w", err))
	}
	now := p.cfg.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	sent, at, err := p.sesMonthToDateSent(ctx, monthStart, now)
	if err != nil {
		return SESMonitoring{}, err
	}
	return SESMonitoring{
		ProviderType:      p.Name(),
		Region:            p.cfg.Region,
		Max24HourSend:     account.SendQuota.Max24HourSend,
		MaxSendRate:       account.SendQuota.MaxSendRate,
		SentLast24Hours:   account.SendQuota.SentLast24Hours,
		MonthToDateSent:   sent,
		SendingEnabled:    account.SendingEnabled,
		ProductionAccess:  account.ProductionAccessEnabled,
		EnforcementStatus: strings.TrimSpace(account.EnforcementStatus),
		UsageMetricAt:     at,
		CheckedAt:         now,
	}, nil
}
