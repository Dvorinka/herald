package smsprovider

import (
	"bytes"
	"context"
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

// SNSMonitoring is the live AWS SNS/CloudWatch snapshot for one SNS sender:
// account spend limit, month-to-date spend, and month-to-date text-message
// parts sent/delivered. All values are aggregate at the AWS account/region
// level, never per recipient.
type SNSMonitoring struct {
	SenderID                  string     `json:"sender_id"`
	Region                    string     `json:"region"`
	SMSType                   string     `json:"sms_type"`
	MonthlySpendLimitUSD      float64    `json:"monthly_spend_limit_usd"`
	MonthToDateSpendUSD       float64    `json:"month_to_date_spend_usd"`
	RemainingBudgetUSD        float64    `json:"remaining_budget_usd"`
	MonthToDateSentParts      int        `json:"month_to_date_sent_parts"`
	MonthToDateDeliveredParts int        `json:"month_to_date_delivered_parts"`
	DeliveryRate              float64    `json:"delivery_rate"`
	SpendMetricAt             *time.Time `json:"spend_metric_at"`
	CheckedAt                 time.Time  `json:"checked_at"`
}

// SNSMonitor is implemented by adapters that can read live provider
// spend and delivery metrics without sending a message.
type SNSMonitor interface {
	Monitoring(ctx context.Context) (SNSMonitoring, error)
}

type snsGetSMSAttributesResponse struct {
	Result struct {
		Attributes struct {
			Entries []struct {
				Key   string `xml:"key"`
				Value string `xml:"value"`
			} `xml:"entry"`
		} `xml:"attributes"`
	} `xml:"GetSMSAttributesResult"`
}

func (s *SNS) smsAttributes(ctx context.Context) (map[string]string, error) {
	form := url.Values{}
	form.Set("Action", "GetSMSAttributes")
	form.Set("Version", "2010-03-31")
	body, status, err := s.do(ctx, form)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, s.classifyError(status, body, "")
	}
	var out snsGetSMSAttributesResponse
	if err := xml.Unmarshal(body, &out); err != nil {
		return nil, Transient(fmt.Errorf("decode sns sms attributes: %w", err))
	}
	attrs := make(map[string]string, len(out.Result.Attributes.Entries))
	for _, e := range out.Result.Attributes.Entries {
		attrs[e.Key] = e.Value
	}
	return attrs, nil
}

type cwDatapoint struct {
	Timestamp time.Time
	Value     float64
}

type cwGetMetricStatisticsResponse struct {
	Result struct {
		Datapoints []struct {
			Timestamp string `xml:"Timestamp"`
			Maximum   string `xml:"Maximum"`
			Sum       string `xml:"Sum"`
		} `xml:"Datapoints>member"`
	} `xml:"GetMetricStatisticsResult"`
}

// cloudwatchBaseURL keeps production traffic on the regional monitoring
// endpoint while letting tests point BaseURL at one fake AWS server.
func (s *SNS) cloudwatchBaseURL() string {
	if s.cfg.BaseURL == "" || s.cfg.BaseURL == "https://sns."+s.cfg.Region+".amazonaws.com" {
		return "https://monitoring." + s.cfg.Region + ".amazonaws.com"
	}
	return s.cfg.BaseURL
}

func parseCloudWatchFloat(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// cloudwatchStatistic fetches one CloudWatch metric's datapoints over the
// inclusive [start, end] window. statistic is "Maximum" or "Sum".
func (s *SNS) cloudwatchStatistic(ctx context.Context, namespace, metric, statistic string, start, end time.Time, period int) ([]cwDatapoint, error) {
	form := url.Values{}
	form.Set("Action", "GetMetricStatistics")
	form.Set("Version", "2010-08-01")
	form.Set("Namespace", namespace)
	form.Set("MetricName", metric)
	form.Set("StartTime", start.UTC().Format(time.RFC3339))
	form.Set("EndTime", end.UTC().Format(time.RFC3339))
	form.Set("Period", strconv.Itoa(period))
	form.Set("Statistics.member.1", statistic)

	payload := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cloudwatchBaseURL()+"/", bytes.NewReader(payload))
	if err != nil {
		return nil, Permanent(fmt.Errorf("cloudwatch build request: %w", err), "")
	}
	signAWSSigV4(req, payload, "monitoring", s.cfg.Region, s.cfg.AccessKeyID, s.cfg.SecretAccessKey, s.cfg.SessionToken, s.cfg.Now())
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, Transient(fmt.Errorf("cloudwatch query: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s.classifyError(resp.StatusCode, body, "")
	}
	var out cwGetMetricStatisticsResponse
	if err := xml.Unmarshal(body, &out); err != nil {
		return nil, Transient(fmt.Errorf("decode cloudwatch response: %w", err))
	}
	points := make([]cwDatapoint, 0, len(out.Result.Datapoints))
	for _, dp := range out.Result.Datapoints {
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(dp.Timestamp))
		if err != nil {
			t, err = time.Parse(time.RFC3339, strings.TrimSpace(dp.Timestamp))
		}
		if err != nil {
			continue
		}
		raw := dp.Maximum
		if statistic == "Sum" {
			raw = dp.Sum
		}
		v, ok := parseCloudWatchFloat(raw)
		if !ok {
			return nil, Transient(fmt.Errorf("decode cloudwatch %s %s value %q", namespace, metric, raw))
		}
		points = append(points, cwDatapoint{Timestamp: t.UTC(), Value: v})
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Timestamp.Before(points[j].Timestamp) })
	return points, nil
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// Monitoring reads the sender's live SNS spend limit and CloudWatch usage.
// It requires sns:GetSMSAttributes, cloudwatch:GetMetricStatistics and sms-voice:DescribeSpendLimits on the
// stored IAM principal; access errors are classified like send errors.
func (s *SNS) Monitoring(ctx context.Context) (SNSMonitoring, error) {
	attrs, err := s.smsAttributes(ctx)
	if err != nil {
		return SNSMonitoring{}, err
	}
	out := SNSMonitoring{
		Region:  s.cfg.Region,
		SMSType: strings.TrimSpace(attrs["DefaultSMSType"]),
	}
	if out.SMSType == "" {
		out.SMSType = s.cfg.SMSType
	}
	if rawLimit := strings.TrimSpace(attrs["MonthlySpendLimit"]); rawLimit != "" {
		limit, err := strconv.ParseFloat(rawLimit, 64)
		if err != nil || math.IsNaN(limit) || math.IsInf(limit, 0) || limit < 0 {
			return SNSMonitoring{}, Transient(fmt.Errorf("invalid SNS MonthlySpendLimit attribute %q", rawLimit))
		}
		out.MonthlySpendLimitUSD = limit
	}

	now := s.cfg.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	// The spend metric resets monthly; never pick up a previous month's
	// last datapoint in the hours just after the UTC month rollover.
	spendStart := now.Add(-48 * time.Hour)
	if spendStart.Before(monthStart) {
		spendStart = monthStart
	}
	var spendPoints []cwDatapoint
	if now.After(spendStart) {
		spendPoints, err = s.cloudwatchStatistic(ctx, "AWS/SNS", "SMSMonthToDateSpentUSD", "Maximum", spendStart, now, 3600)
		if err != nil {
			return SNSMonitoring{}, err
		}
	}
	if len(spendPoints) > 0 {
		latest := spendPoints[len(spendPoints)-1]
		out.MonthToDateSpendUSD = round6(latest.Value)
		at := latest.Timestamp
		out.SpendMetricAt = &at
	}

	sentPoints, err := s.cloudwatchStatistic(ctx, "AWS/SMSVoice", "NumberOfTextMessagePartsSent", "Sum", monthStart, now, 86400)
	if err != nil {
		return SNSMonitoring{}, err
	}
	deliveredPoints, err := s.cloudwatchStatistic(ctx, "AWS/SMSVoice", "NumberOfTextMessagePartsDelivered", "Sum", monthStart, now, 86400)
	if err != nil {
		return SNSMonitoring{}, err
	}
	for _, p := range sentPoints {
		out.MonthToDateSentParts += int(math.Round(p.Value))
	}
	for _, p := range deliveredPoints {
		out.MonthToDateDeliveredParts += int(math.Round(p.Value))
	}
	if out.MonthlySpendLimitUSD > out.MonthToDateSpendUSD {
		out.RemainingBudgetUSD = round6(out.MonthlySpendLimitUSD - out.MonthToDateSpendUSD)
	}
	if out.MonthToDateSentParts > 0 {
		rate := float64(out.MonthToDateDeliveredParts) / float64(out.MonthToDateSentParts)
		if rate > 1 {
			rate = 1
		}
		out.DeliveryRate = round4(rate)
	}
	out.CheckedAt = now
	return out, nil
}
