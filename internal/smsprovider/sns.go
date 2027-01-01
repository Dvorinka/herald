package smsprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// --- AWS SNS ---
//
// SNS SMS goes through the Query API: POST https://sns.{region}.amazonaws.com/
// with Action=Publish, a PhoneNumber destination, and MessageAttributes for
// the sender identity (AWS.SNS.SMS.SenderID for an alphanumeric Sender ID,
// AWS.MM.SMS.OriginationNumber for a dedicated E.164 origination number
// purchased in AWS End User Messaging SMS), the message class (AWS.SNS.SMS.SMSType) and an
// optional price cap (AWS.SNS.SMS.MaxPrice). Requests are SigV4-signed the
// same way as the SESv2 adapter (internal/provider/sesv2.go), with service
// "sns" and the session token header when temporary credentials are used.

type SNSConfig struct {
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string // optional, for temporary credentials
	BaseURL         string // override for tests; default is the regional endpoint
	SMSType         string // transactional (default) | promotional
	MaxPrice        string // optional AWS.SNS.SMS.MaxPrice passthrough, e.g. "0.25" (USD)
	HTTPClient      *http.Client
	From            string
	Now             func() time.Time
}

type SNS struct {
	cfg    SNSConfig
	client *http.Client
}

var snsE164Pattern = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

func NewSNS(cfg SNSConfig) (*SNS, error) {
	if strings.TrimSpace(cfg.Region) == "" || strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, fmt.Errorf("sns needs region, access_key_id and secret_access_key")
	}
	cfg.Region = strings.TrimSpace(cfg.Region)
	switch strings.ToLower(strings.TrimSpace(cfg.SMSType)) {
	case "", "transactional":
		cfg.SMSType = "Transactional"
	case "promotional":
		cfg.SMSType = "Promotional"
	default:
		return nil, fmt.Errorf("sns sms_type %q must be transactional or promotional", cfg.SMSType)
	}
	cfg.MaxPrice = strings.TrimSpace(cfg.MaxPrice)
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://sns." + cfg.Region + ".amazonaws.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &SNS{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (s *SNS) Name() string { return "sns" }

type snsPublishResponse struct {
	Result struct {
		MessageID string `xml:"MessageId"`
	} `xml:"PublishResult"`
}

type snsErrorResponse struct {
	Error struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Error"`
}

func (s *SNS) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = s.cfg.From
	}
	form := url.Values{}
	form.Set("Action", "Publish")
	form.Set("Version", "2010-03-31")
	form.Set("PhoneNumber", msg.To)
	form.Set("Message", msg.Body)
	// Message attributes use AWS SNS Query API entry indexing:
	// MessageAttributes.entry.N.{Name,Value.DataType,Value.StringValue}.
	setAttr := func(n int, name, dataType, value string) {
		form.Set(fmt.Sprintf("MessageAttributes.entry.%d.Name", n), name)
		form.Set(fmt.Sprintf("MessageAttributes.entry.%d.Value.DataType", n), dataType)
		form.Set(fmt.Sprintf("MessageAttributes.entry.%d.Value.StringValue", n), value)
	}
	setAttr(1, "AWS.SNS.SMS.SMSType", "String", s.cfg.SMSType)
	next := 2
	if from != "" {
		if snsE164Pattern.MatchString(from) {
			setAttr(next, "AWS.MM.SMS.OriginationNumber", "String", from)
		} else {
			setAttr(next, "AWS.SNS.SMS.SenderID", "String", from)
		}
		next++
	}
	if s.cfg.MaxPrice != "" {
		setAttr(next, "AWS.SNS.SMS.MaxPrice", "Number", s.cfg.MaxPrice)
	}
	body, status, err := s.do(ctx, form)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", s.classifyError(status, body, msg.To)
	}
	var out snsPublishResponse
	_ = xml.Unmarshal(body, &out)
	if out.Result.MessageID == "" {
		return "", Transient(fmt.Errorf("sns response carries no MessageId"))
	}
	return out.Result.MessageID, nil
}

// TestConnection validates the stored configuration locally and makes no AWS
// API call (SNS ListTopics is not used; credentials are proven by sending).
func (s *SNS) TestConnection(context.Context) error {
	if strings.TrimSpace(s.cfg.Region) == "" || strings.TrimSpace(s.cfg.AccessKeyID) == "" || strings.TrimSpace(s.cfg.SecretAccessKey) == "" {
		return Permanent(fmt.Errorf("sns credentials are incomplete"), "")
	}
	return nil
}

func (s *SNS) do(ctx context.Context, form url.Values) ([]byte, int, error) {
	payload := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.BaseURL+"/", bytes.NewReader(payload))
	if err != nil {
		return nil, 0, Permanent(fmt.Errorf("sns build request: %w", err), "")
	}
	s.sign(req, payload)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, Transient(fmt.Errorf("sns send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, nil
}

// sign applies SigV4 (service "sns") over host, content-type,
// x-amz-content-sha256, x-amz-date and, when temporary credentials are in
// use, x-amz-security-token — the same approach as the SESv2 signer.
func (s *SNS) sign(req *http.Request, payload []byte) {
	signAWSSigV4(req, payload, "sns", s.cfg.Region, s.cfg.AccessKeyID, s.cfg.SecretAccessKey, s.cfg.SessionToken, s.cfg.Now())
}

// signAWSSigV4 signs an AWS Query API request with SigV4. service is the
// SigV4 signing name ("sns", "monitoring", ...).
func signAWSSigV4(req *http.Request, payload []byte, service, region, accessKey, secretKey, sessionToken string, now time.Time) {
	now = now.UTC()
	payloadHash := sha256.Sum256(payload)
	payloadHashHex := hex.EncodeToString(payloadHash[:])
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	req.Header.Set("X-Amz-Content-Sha256", payloadHashHex)
	if sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", sessionToken)
	}

	headers := map[string]string{
		"content-type":         req.Header.Get("Content-Type"),
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHashHex,
		"x-amz-date":           req.Header.Get("X-Amz-Date"),
	}
	if sessionToken != "" {
		headers["x-amz-security-token"] = sessionToken
	}
	names := make([]string, 0, len(headers))
	for n := range headers {
		names = append(names, n)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		fmt.Fprintf(&canonHeaders, "%s:%s\n", n, strings.TrimSpace(headers[n]))
	}
	signedHeaders := strings.Join(names, ";")
	canonURI := req.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonical := strings.Join([]string{req.Method, canonURI, req.URL.RawQuery, canonHeaders.String(), signedHeaders, payloadHashHex}, "\n")
	dateStamp := now.Format("20060102")
	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	canonHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])
	signature := hex.EncodeToString(awsHMACChain(secretKey, dateStamp, region, service, toSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, scope, signedHeaders, signature))
}

func awsHMACChain(secret, date, region, service, toSign string) []byte {
	h := func(key []byte, data string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(data))
		return m.Sum(nil)
	}
	kDate := h([]byte("AWS4"+secret), date)
	kRegion := h(kDate, region)
	kService := h(kRegion, service)
	kSigning := h(kService, "aws4_request")
	return h(kSigning, toSign)
}

// snsTransientCodes are SNS error codes worth retrying: throttling,
// timeouts and service-side failures.
var snsTransientCodes = map[string]bool{
	"Throttling":                  true,
	"ThrottlingException":         true,
	"RequestThrottled":            true,
	"RequestTimeout":              true,
	"RequestTimeoutException":     true,
	"ServiceUnavailable":          true,
	"ServiceUnavailableException": true,
	"InternalError":               true,
	"InternalFailure":             true,
}

// snsRecipientCodes are permanent rejections unambiguously about the
// destination number itself; the worker auto-suppresses the number for these.
var snsRecipientCodes = map[string]bool{
	"InvalidPhoneNumber": true,
}

// isSNSRecipientParameterError reports whether an InvalidParameter or
// InvalidParameterValue error explicitly names the destination phone number
// rather than a misconfigured sender id, origination number, max price, or body.
func isSNSRecipientParameterError(code, msg string) bool {
	if code != "InvalidParameter" && code != "InvalidParameterValue" {
		return false
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "senderid") || strings.Contains(lower, "sender id") ||
		strings.Contains(lower, "origination") || strings.Contains(lower, "maxprice") ||
		strings.Contains(lower, "max price") || strings.Contains(lower, "message") {
		return false
	}
	return strings.Contains(lower, "phonenumber") || strings.Contains(lower, "phone number") || strings.Contains(lower, "destination")
}

// snsPermanentCodes are permanent failures that name no recipient to
// suppress: credential, authorization and account-opt-out problems.
var snsPermanentCodes = map[string]bool{
	"KMSOptedOut":              true,
	"InvalidSecurity":          true,
	"InvalidSecurityException": true,
	"SignatureDoesNotMatch":    true,
	"AuthorizationError":       true,
	"AccessDenied":             true,
	"AccessDeniedException":    true,
	"OptInRequired":            true,
	"InvalidClientTokenId":     true,
	"AuthFailure":              true,
}

func (s *SNS) classifyError(status int, body []byte, to string) error {
	var e snsErrorResponse
	_ = xml.Unmarshal(body, &e)
	code := e.Error.Code
	detail := e.Error.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if code != "" {
		detail = code + ": " + detail
	}
	err := fmt.Errorf("sns %d %s", status, detail)
	lower := strings.ToLower(detail)
	if status == http.StatusTooManyRequests || status >= 500 || snsTransientCodes[code] || strings.Contains(lower, "throttl") {
		return Transient(err)
	}
	if snsRecipientCodes[code] || isSNSRecipientParameterError(code, e.Error.Message) {
		return Permanent(err, to)
	}
	if snsPermanentCodes[code] {
		return Permanent(err, "")
	}
	// Unknown 4xx: permanent, but nothing safe to suppress.
	return Permanent(err, "")
}
