package feedback

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	snsCertCacheTTL = time.Hour
	snsCertCacheMax = 64
)

type cachedSNSCert struct {
	cert      *x509.Certificate
	expiresAt time.Time
}

var (
	snsCertCacheMu sync.Mutex
	snsCertCache   = map[string]cachedSNSCert{}
)

func getCachedSNSCert(certURL string) (*x509.Certificate, bool) {
	now := time.Now()
	snsCertCacheMu.Lock()
	defer snsCertCacheMu.Unlock()
	e, ok := snsCertCache[certURL]
	if !ok {
		return nil, false
	}
	if now.After(e.expiresAt) || now.Before(e.cert.NotBefore) || now.After(e.cert.NotAfter) {
		delete(snsCertCache, certURL)
		return nil, false
	}
	return e.cert, true
}

func putCachedSNSCert(certURL string, cert *x509.Certificate) {
	now := time.Now()
	snsCertCacheMu.Lock()
	defer snsCertCacheMu.Unlock()
	if len(snsCertCache) >= snsCertCacheMax {
		for k, v := range snsCertCache {
			if now.After(v.expiresAt) {
				delete(snsCertCache, k)
			}
		}
		if len(snsCertCache) >= snsCertCacheMax {
			for k := range snsCertCache {
				delete(snsCertCache, k)
				break
			}
		}
	}
	snsCertCache[certURL] = cachedSNSCert{cert: cert, expiresAt: now.Add(snsCertCacheTTL)}
}

// SNSEnvelope is the subset of an Amazon SNS message herald acts on:
// SubscriptionConfirmation (auto-confirmed) and Notification (SES events).
type SNSEnvelope struct {
	Type             string `json:"Type"`
	MessageID        string `json:"MessageId"`
	TopicARN         string `json:"TopicArn"`
	Message          string `json:"Message"`
	Timestamp        string `json:"Timestamp"`
	Signature        string `json:"Signature"`
	SignatureVersion string `json:"SignatureVersion"`
	SigningCertURL   string `json:"SigningCertURL"`
	Subject          string `json:"Subject"`
	SubscribeURL     string `json:"SubscribeURL"`
	Token            string `json:"Token"`
}

// sesEvent is the SES notification payload inside SNSEnvelope.Message.
// Both Configuration Set event publishing (eventType) and classic SES
// identity notifications (notificationType) are accepted.
type sesEvent struct {
	EventType        string `json:"eventType"`
	NotificationType string `json:"notificationType"`
	Mail             struct {
		MessageID   string              `json:"messageId"`
		Destination []string            `json:"destination"`
		Tags        map[string][]string `json:"tags"`
		Headers     []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
		CommonHeaders struct {
			MessageID string   `json:"messageId"`
			To        []string `json:"to"`
		} `json:"commonHeaders"`
	} `json:"mail"`
	Bounce *struct {
		FeedbackID        string `json:"feedbackId"`
		BounceType        string `json:"bounceType"`
		BounceSubType     string `json:"bounceSubType"`
		Timestamp         string `json:"timestamp"`
		ReportingMTA      string `json:"reportingMTA"`
		RemoteMtaIP       string `json:"remoteMtaIp"`
		BouncedRecipients []struct {
			EmailAddress   string `json:"emailAddress"`
			Action         string `json:"action"`
			Status         string `json:"status"`
			DiagnosticCode string `json:"diagnosticCode"`
		} `json:"bouncedRecipients"`
	} `json:"bounce"`
	Complaint *struct {
		FeedbackID           string `json:"feedbackId"`
		ComplaintSubType     string `json:"complaintSubType"`
		Timestamp            string `json:"timestamp"`
		ComplainedRecipients []struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"complainedRecipients"`
	} `json:"complaint"`
	Delivery *struct {
		Timestamp            string   `json:"timestamp"`
		ProcessingTimeMillis int      `json:"processingTimeMillis"`
		Recipients           []string `json:"recipients"`
		SMTPResponse         string   `json:"smtpResponse"`
		ReportingMTA         string   `json:"reportingMTA"`
		RemoteMtaIP          string   `json:"remoteMtaIp"`
	} `json:"delivery"`
	DeliveryDelay *struct {
		Timestamp         string `json:"timestamp"`
		DelayType         string `json:"delayType"`
		ExpirationTime    string `json:"expirationTime"`
		ReportingMTA      string `json:"reportingMTA"`
		DelayedRecipients []struct {
			EmailAddress   string `json:"emailAddress"`
			Status         string `json:"status"`
			DiagnosticCode string `json:"diagnosticCode"`
		} `json:"delayedRecipients"`
	} `json:"deliveryDelay"`
}

// snsSignedFields are the envelope fields SNS signs, in canonical order.
// A SubscriptionConfirmation additionally signs SubscribeURL and Token.
func snsStringToSign(env SNSEnvelope) string {
	fields := map[string]string{
		"Message":   env.Message,
		"MessageId": env.MessageID,
		"Timestamp": env.Timestamp,
		"TopicArn":  env.TopicARN,
		"Type":      env.Type,
	}
	if env.Subject != "" {
		fields["Subject"] = env.Subject
	}
	if env.Type == "SubscriptionConfirmation" {
		fields["SubscribeURL"] = env.SubscribeURL
		fields["Token"] = env.Token
	}
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
		b.WriteString(fields[n])
		b.WriteByte('\n')
	}
	return b.String()
}

// snsHost matches the SNS endpoint shape AWS's own SDKs accept:
// sns.<region>.amazonaws.com, with .amazonaws.com.cn in China. Accepting any
// *.amazonaws.com host would trust tenant-controlled services such as S3
// virtual-hosted buckets, whose contents are not AWS signing certificates.
func snsHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	region, ok := strings.CutPrefix(host, "sns.")
	if !ok {
		return false
	}
	for _, suffix := range []string{".amazonaws.com.cn", ".amazonaws.com"} {
		if r, ok := strings.CutSuffix(region, suffix); ok {
			region = r
			if len(region) < 3 {
				return false
			}
			for _, c := range region {
				if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
					return false
				}
			}
			return true
		}
	}
	return false
}

func signingCertURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return snsHost(raw) && strings.HasSuffix(strings.ToLower(u.Path), ".pem")
}

// VerifySNSSignature checks an SNS envelope's signature against the
// certificate at its SigningCertURL (AWS SNS hosts only). Exported for
// the SES inbound endpoint, which authenticates the same way feedback
// does; client must be SSRF-guarded.
func VerifySNSSignature(ctx context.Context, client *http.Client, env SNSEnvelope) error {
	return verifySNSSignature(ctx, client, env)
}

// ConfirmSubscription GETs an SNS SubscribeURL, completing the handshake.
// Only AWS SNS hosts are contacted.
func ConfirmSubscription(ctx context.Context, client *http.Client, raw string) error {
	return confirmSubscription(ctx, client, raw)
}

func useSNSCertCache(client *http.Client) bool {
	if client == nil || client.Transport == nil {
		return true
	}
	_, ok := client.Transport.(*http.Transport)
	return ok
}

// verifySNSSignature checks the SNS signature against the certificate at
// SigningCertURL. Version 1 is RSA-SHA1, version 2 RSA-SHA256.
func verifySNSSignature(ctx context.Context, client *http.Client, env SNSEnvelope) error {
	if !signingCertURL(env.SigningCertURL) {
		return errors.New("signing certificate URL is not an SNS PEM URL")
	}
	cacheable := useSNSCertCache(client)
	var cert *x509.Certificate
	var cached bool
	if cacheable {
		cert, cached = getCachedSNSCert(env.SigningCertURL)
	}
	if !cached {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, env.SigningCertURL, nil)
		if err != nil {
			return err
		}
		resp, err := noRedirectClient(client).Do(req)
		if err != nil {
			return fmt.Errorf("fetch signing certificate: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("signing certificate fetch: %s", resp.Status)
		}
		pemBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		block, _ := pem.Decode(pemBytes)
		if block == nil {
			return errors.New("signing certificate is not PEM")
		}
		var perr error
		cert, perr = x509.ParseCertificate(block.Bytes)
		if perr != nil {
			return fmt.Errorf("parse signing certificate: %w", perr)
		}
		if cacheable {
			putCachedSNSCert(env.SigningCertURL, cert)
		}
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("signing certificate is not currently valid")
	}
	key, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return errors.New("signing certificate is not RSA")
	}
	if key.N.BitLen() < 2048 {
		return errors.New("signing certificate RSA key must be at least 2048 bits")
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return errors.New("SNS signature is not base64")
	}
	toSign := []byte(snsStringToSign(env))
	switch env.SignatureVersion {
	case "1":
		sum := sha1.Sum(toSign)
		if err := rsa.VerifyPKCS1v15(key, crypto.SHA1, sum[:], sig); err != nil {
			return errors.New("SNS signature does not verify")
		}
	case "2":
		sum := sha256.Sum256(toSign)
		if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
			return errors.New("SNS signature does not verify")
		}
	default:
		return fmt.Errorf("unsupported SNS SignatureVersion %q", env.SignatureVersion)
	}
	return nil
}

// confirmSubscription GETs the SubscribeURL SNS provides, which completes
// the handshake. Only AWS hosts are contacted.
func confirmSubscription(ctx context.Context, client *http.Client, raw string) error {
	if !snsHost(raw) {
		return errors.New("subscribe URL is not an SNS host")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	resp, err := noRedirectClient(client).Do(req)
	if err != nil {
		return fmt.Errorf("confirm subscription: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("confirm subscription: %s", resp.Status)
	}
	return nil
}

// noRedirectClient clones client with redirects disabled (a 3xx is
// returned as the response, which verifySNSSignature then rejects as
// non-200): a redirect from the cert URL must never bounce the fetch
// to an attacker-chosen host. The caller's client is not mutated;
// a nil client gets a plain no-redirect client.
func noRedirectClient(client *http.Client) *http.Client {
	if client == nil {
		return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	clone := *client
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &clone
}

// emailIDFromMessageID extracts the herald email id from an RFC Message-ID
// value. herald writes Message-ID as "<em_...@domain>".
func emailIDFromMessageID(messageID string) string {
	mid := strings.TrimSpace(messageID)
	mid = strings.TrimPrefix(mid, "<")
	mid = strings.TrimSuffix(mid, ">")
	if at := strings.LastIndex(mid, "@"); at > 0 {
		mid = mid[:at]
	}
	return mid
}

// parseSESEvent turns the SNS Message payload into delivery events, one per
// affected recipient. ok is false for event types herald does not track.
func parseSESEvent(raw string) ([]Event, bool, error) {
	var ev sesEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return nil, false, fmt.Errorf("SES event is not JSON: %w", err)
	}
	rfcID := strings.TrimSpace(ev.Mail.CommonHeaders.MessageID)
	if rfcID == "" {
		for _, hdr := range ev.Mail.Headers {
			if strings.EqualFold(hdr.Name, "Message-ID") && strings.TrimSpace(hdr.Value) != "" {
				rfcID = strings.TrimSpace(hdr.Value)
				break
			}
		}
	}
	if rfcID != "" && !strings.HasPrefix(rfcID, "<") {
		rfcID = "<" + strings.Trim(rfcID, "<>") + ">"
	}
	emailID := ""
	if ids := ev.Mail.Tags["herald-email-id"]; len(ids) > 0 {
		emailID = strings.TrimSpace(ids[0])
	}
	providerPID := ev.Mail.MessageID
	newEvent := func(kind string, class Class, recipients []string, detail string, data map[string]any) []Event {
		out := make([]Event, 0, len(recipients))
		for _, rcpt := range recipients {
			out = append(out, Event{
				Kind: kind, Class: class, Recipient: strings.ToLower(strings.TrimSpace(rcpt)),
				EmailID: emailID, ProviderMessageID: providerPID, MessageID: rfcID, Detail: detail, Data: data,
			})
		}
		return out
	}
	eventType := ev.EventType
	if eventType == "" {
		eventType = ev.NotificationType
	}
	switch eventType {
	case "DeliveryDelay":
		if ev.DeliveryDelay == nil {
			return nil, false, nil
		}
		var out []Event
		for _, r := range ev.DeliveryDelay.DelayedRecipients {
			d := map[string]any{
				"delay_type": ev.DeliveryDelay.DelayType,
				"timestamp":  ev.DeliveryDelay.Timestamp,
			}
			if r.Status != "" {
				d["smtp_status"] = r.Status
			}
			if r.DiagnosticCode != "" {
				d["diagnostic"] = r.DiagnosticCode
			}
			detail := "The provider reported a delivery delay"
			if ev.DeliveryDelay.DelayType != "" {
				detail = "The provider reported a delivery delay (" + ev.DeliveryDelay.DelayType + ")"
			}
			out = append(out, newEvent("delayed", "", []string{r.EmailAddress}, detail, d)...)
		}
		return out, true, nil
	case "Delivery":
		if ev.Delivery == nil {
			return nil, false, nil
		}
		data := map[string]any{"smtp_response": ev.Delivery.SMTPResponse, "processing_ms": ev.Delivery.ProcessingTimeMillis, "timestamp": ev.Delivery.Timestamp}
		return newEvent("delivered", "", ev.Delivery.Recipients, "The provider confirmed delivery", data), true, nil
	case "Bounce":
		if ev.Bounce == nil {
			return nil, false, nil
		}
		data := map[string]any{
			"bounce_type": ev.Bounce.BounceType, "bounce_subtype": ev.Bounce.BounceSubType,
			"feedback_id": ev.Bounce.FeedbackID, "timestamp": ev.Bounce.Timestamp, "remote_mta": ev.Bounce.RemoteMtaIP,
		}
		// The bounce-level type is coarse; the per-recipient SMTP status is
		// the most specific signal. Fall back: enhanced status → SES type →
		// diagnostic text.
		bounceClass := ClassifySESBounce(ev.Bounce.BounceType, ev.Bounce.BounceSubType)
		classify := func(r struct {
			EmailAddress   string `json:"emailAddress"`
			Action         string `json:"action"`
			Status         string `json:"status"`
			DiagnosticCode string `json:"diagnosticCode"`
		}) Class {
			if c := ClassifyEnhanced(r.Status); c != ClassUnknown {
				return c
			}
			if bounceClass != ClassUnknown {
				return bounceClass
			}
			return ClassifyDiagnostic(r.DiagnosticCode)
		}
		var out []Event
		for _, r := range ev.Bounce.BouncedRecipients {
			d := map[string]any{}
			for k, v := range data {
				d[k] = v
			}
			d["smtp_status"] = r.Status
			if r.DiagnosticCode != "" {
				d["diagnostic"] = r.DiagnosticCode
			}
			detail := "The provider reported a bounce"
			if r.Status != "" {
				detail = "The provider reported a bounce (" + r.Status + ")"
			}
			out = append(out, newEvent("bounced", classify(r), []string{r.EmailAddress}, detail, d)...)
		}
		return out, true, nil
	case "Complaint":
		if ev.Complaint == nil {
			return nil, false, nil
		}
		data := map[string]any{"complaint_subtype": ev.Complaint.ComplaintSubType, "feedback_id": ev.Complaint.FeedbackID, "timestamp": ev.Complaint.Timestamp}
		var addrs []string
		for _, r := range ev.Complaint.ComplainedRecipients {
			addrs = append(addrs, r.EmailAddress)
		}
		return newEvent("complained", "", addrs, "The provider reported a spam complaint", data), true, nil
	}
	return nil, false, nil
}
