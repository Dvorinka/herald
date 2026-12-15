package smtpd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// rspamdVerdict is the parsed /checkv2 response. The raw message is never
// logged and the password (when set) is sent only in the Password header.
type rspamdVerdict struct {
	Score         float64 `json:"score"`
	RequiredScore float64 `json:"required_score"`
	Action        string  `json:"action"`
	IsSkipped     bool    `json:"is_skipped"`
	Spam          bool    `json:"-"`
}

const defaultRspamdTimeout = 5 * time.Second

func rspamdIsSpam(v rspamdVerdict) bool {
	if v.IsSkipped {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v.Action)) {
	case "reject", "add header", "rewrite subject":
		return true
	}
	return v.RequiredScore > 0 && v.Score >= v.RequiredScore
}

// rspamdCheck POSTs the raw message to <url>/checkv2. Fail-open: any error
// (timeout, network, non-2xx, bad JSON) returns a clean verdict so mail is
// never lost or bounced because rspamd is down.
// spam is true only on a parsed reject/add-header/rewrite-subject action or
// score >= required_score; every failure path is clean (fail-open).
func (b *backend) rspamdCheck(ctx context.Context, ip string, raw []byte, from string, rcpts []string) rspamdVerdict {
	if b.rspamdURL == "" {
		return rspamdVerdict{}
	}
	timeout := b.rspamdTimeout
	if timeout <= 0 {
		timeout = defaultRspamdTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := strings.TrimSuffix(b.rspamdURL, "/") + "/checkv2"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		b.log.Warn("rspamd check failed open", "error", err)
		return rspamdVerdict{}
	}
	if ip != "" {
		req.Header.Set("IP", ip)
	}
	if from != "" {
		req.Header.Set("From", from)
	}
	for _, rcpt := range rcpts {
		req.Header.Add("Rcpt", rcpt)
	}
	if b.rspamdPassword != "" {
		req.Header.Set("Password", b.rspamdPassword)
	}
	client := b.rspamdClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		b.log.Warn("rspamd check failed open", "error", err)
		return rspamdVerdict{}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b.log.Warn("rspamd check failed open", "status", resp.StatusCode)
		return rspamdVerdict{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		b.log.Warn("rspamd check failed open", "error", err)
		return rspamdVerdict{}
	}
	var v rspamdVerdict
	if err := json.Unmarshal(body, &v); err != nil {
		b.log.Warn("rspamd check failed open", "error", err)
		return rspamdVerdict{}
	}
	v.Action = strings.TrimSpace(v.Action)
	v.Spam = rspamdIsSpam(v)
	b.log.Info("rspamd verdict", "spam", v.Spam, "score", v.Score, "required_score", v.RequiredScore, "action", v.Action)
	return v
}

func (v rspamdVerdict) headerValue() string {
	label := "clean"
	if v.Spam {
		label = "spam"
	}
	return fmt.Sprintf("%s score=%.2f required_score=%.2f action=%s", label, v.Score, v.RequiredScore, v.Action)
}
