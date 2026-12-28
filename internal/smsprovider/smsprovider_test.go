package smsprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTwilioSendRequestShape(t *testing.T) {
	var gotForm url.Values
	var gotUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/2010-04-01/Accounts/ACtest/Messages.json" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		gotUser, _, _ = r.BasicAuth()
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		_, _ = w.Write([]byte(`{"sid":"SM123","status":"queued"}`))
	}))
	defer srv.Close()
	p, err := NewTwilio(TwilioConfig{AccountSID: "ACtest", AuthToken: "secret", BaseURL: srv.URL, From: "+15550001111"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+14155550132", From: "+15550001111", Body: "hello there"})
	if err != nil || id != "SM123" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	if gotUser != "ACtest" || gotForm.Get("To") != "+14155550132" || gotForm.Get("From") != "+15550001111" || gotForm.Get("Body") != "hello there" {
		t.Fatalf("form user=%q form=%v", gotUser, gotForm)
	}
}

func TestTwilioErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		transient bool
		recipient bool
	}{
		{"invalid number", 400, `{"code":21211,"message":"Invalid 'To' Phone Number"}`, false, true},
		{"cannot receive", 400, `{"code":21610,"message":"not reachable"}`, false, true},
		{"auth", 401, `{"code":20003,"message":"bad auth"}`, false, false},
		{"rate limited", 429, `{"code":20429}`, true, false},
		{"server error", 503, `{}`, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, _ := NewTwilio(TwilioConfig{AccountSID: "ACx", AuthToken: "t", BaseURL: srv.URL, From: "+15550001111"})
			_, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+14155550132", Body: "x"})
			if err == nil {
				t.Fatal("want error")
			}
			if IsTransient(err) != tc.transient || IsPermanent(err) == tc.transient {
				t.Fatalf("classification transient=%v err=%v", IsTransient(err), err)
			}
			gotRecipient := RejectedRecipient(err) == "+14155550132"
			if gotRecipient != tc.recipient {
				t.Fatalf("recipient named=%v want %v (err=%v)", gotRecipient, tc.recipient, err)
			}
		})
	}
}

func TestTwilioTestConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/2010-04-01/Accounts/ACx.json" {
			t.Errorf("probe = %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"sid":"ACx"}`))
	}))
	defer srv.Close()
	p, _ := NewTwilio(TwilioConfig{AccountSID: "ACx", AuthToken: "t", BaseURL: srv.URL, From: "+15550001111"})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPSendBearerAndEmptyBodyID(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.WriteHeader(http.StatusAccepted) // empty body: herald falls back to its own id
	}))
	defer srv.Close()
	p, err := NewHTTP(HTTPConfig{Endpoint: srv.URL + "/sms", APIKey: "k1", From: "+15550001111"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{ID: "sms_42", To: "+14155550132", Body: "hi"})
	if err != nil || id != "sms_42" {
		t.Fatalf("Send = %q %v", id, err)
	}
	if gotAuth != "Bearer k1" || gotBody["to"] != "+14155550132" || gotBody["from"] != "+15550001111" || gotBody["body"] != "hi" || gotBody["id"] != "sms_42" {
		t.Fatalf("auth=%q body=%v", gotAuth, gotBody)
	}
}

func TestHTTPSendBasicAuthAndClassification(t *testing.T) {
	var user, pass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
		w.WriteHeader(422)
	}))
	defer srv.Close()
	p, err := NewHTTP(HTTPConfig{Endpoint: srv.URL, AuthStyle: "basic", Username: "u", Password: "pw", From: "+15550001111"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Send(context.Background(), Message{ID: "sms_1", To: "+14155550132", Body: "x"})
	if user != "u" || pass != "pw" {
		t.Fatalf("basic auth = %q/%q", user, pass)
	}
	if !IsPermanent(err) || RejectedRecipient(err) != "+14155550132" {
		t.Fatalf("422 classification: %v recipient=%q", err, RejectedRecipient(err))
	}
	// 401 is permanent but suppresses nothing (credential problem).
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv2.Close()
	p2, _ := NewHTTP(HTTPConfig{Endpoint: srv2.URL, APIKey: "bad", From: "+15550001111"})
	_, err = p2.Send(context.Background(), Message{ID: "sms_1", To: "+14155550132", Body: "x"})
	if !IsPermanent(err) || RejectedRecipient(err) != "" {
		t.Fatalf("401 classification: %v recipient=%q", err, RejectedRecipient(err))
	}
}

const snsPublishOK = `<PublishResponse xmlns="https://sns.amazonaws.com/doc/2010-03-31/"><PublishResult><MessageId>msg-123</MessageId></PublishResult><ResponseMetadata><RequestId>req-1</RequestId></ResponseMetadata></PublishResponse>`

func snsFixedNow() time.Time { return time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) }

// snsAttr returns the StringValue and DataType of the named SNS message attribute,
// requiring AWS Query API entry indexing (MessageAttributes.entry.N.*).
func snsAttrEntry(form url.Values, name string) (value, dataType string, ok bool) {
	for k, v := range form {
		if strings.HasPrefix(k, "MessageAttributes.entry.") && strings.HasSuffix(k, ".Name") && len(v) > 0 && v[0] == name {
			prefix := strings.TrimSuffix(k, ".Name")
			return form.Get(prefix + ".Value.StringValue"), form.Get(prefix + ".Value.DataType"), true
		}
	}
	return "", "", false
}

func snsAttr(form url.Values, name string) (string, bool) {
	v, _, ok := snsAttrEntry(form, name)
	return v, ok
}

func TestSNSSendSenderIDAndSigV4(t *testing.T) {
	var gotForm url.Values
	var gotAuth, gotToken, gotDate string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotToken = r.Header.Get("X-Amz-Security-Token")
		gotDate = r.Header.Get("X-Amz-Date")
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		_, _ = w.Write([]byte(snsPublishOK))
	}))
	defer srv.Close()
	p, err := NewSNS(SNSConfig{
		Region: "eu-west-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret",
		SessionToken: "tok", BaseURL: srv.URL, From: "ACME", Now: snsFixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+420777123456", From: "ACME", Body: "hello there"})
	if err != nil || id != "msg-123" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	if gotForm.Get("Action") != "Publish" || gotForm.Get("Version") != "2010-03-31" ||
		gotForm.Get("PhoneNumber") != "+420777123456" || gotForm.Get("Message") != "hello there" {
		t.Fatalf("form = %v", gotForm)
	}
	if v, ok := snsAttr(gotForm, "AWS.SNS.SMS.SenderID"); !ok || v != "ACME" {
		t.Fatalf("SenderID attr = %q ok=%v form=%v", v, ok, gotForm)
	}
	if _, ok := snsAttr(gotForm, "AWS.MM.SMS.OriginationNumber"); ok {
		t.Fatalf("alphanumeric from must not set OriginationNumber: %v", gotForm)
	}
	if v, ok := snsAttr(gotForm, "AWS.SNS.SMS.SMSType"); !ok || v != "Transactional" {
		t.Fatalf("SMSType attr = %q ok=%v (default transactional)", v, ok)
	}
	// SigV4 header is present and well-formed for service sns in the region.
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261213/eu-west-1/sns/aws4_request, SignedHeaders=") {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if !strings.Contains(gotAuth, "Signature=") || !strings.Contains(gotAuth, "x-amz-security-token") {
		t.Fatalf("Authorization missing signature/token header: %q", gotAuth)
	}
	if gotToken != "tok" || gotDate != "20261213T100000Z" {
		t.Fatalf("token header=%q date=%q", gotToken, gotDate)
	}
}

func TestSNSSendE164OriginationNoSenderID(t *testing.T) {
	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		_, _ = w.Write([]byte(snsPublishOK))
	}))
	defer srv.Close()
	p, err := NewSNS(SNSConfig{
		Region: "us-east-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secret",
		BaseURL: srv.URL, SMSType: "promotional", MaxPrice: "0.25", From: "+15550001111", Now: snsFixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Message.From empty falls back to the adapter's configured From.
	id, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+14155550132", Body: "promo"})
	if err != nil || id != "msg-123" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	if _, ok := snsAttr(gotForm, "AWS.SNS.SMS.SenderID"); ok {
		t.Fatalf("E.164 from must not set SenderID attr: %v", gotForm)
	}
	if v, ok := snsAttr(gotForm, "AWS.MM.SMS.OriginationNumber"); !ok || v != "+15550001111" {
		t.Fatalf("OriginationNumber attr = %q ok=%v form=%v", v, ok, gotForm)
	}
	if v, _ := snsAttr(gotForm, "AWS.SNS.SMS.SMSType"); v != "Promotional" {
		t.Fatalf("SMSType = %q want Promotional", v)
	}
	if v, dt, ok := snsAttrEntry(gotForm, "AWS.SNS.SMS.MaxPrice"); !ok || v != "0.25" || dt != "Number" {
		t.Fatalf("MaxPrice attr = %q dataType=%q ok=%v (want 0.25 Number)", v, dt, ok)
	}
}

func snsErrorXML(code, msg string) string {
	return `<ErrorResponse xmlns="https://sns.amazonaws.com/doc/2010-03-31/"><Error><Type>Sender</Type><Code>` + code + `</Code><Message>` + msg + `</Message></Error><RequestId>req-9</RequestId></ErrorResponse>`
}

func TestSNSErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		code      string
		msg       string
		transient bool
		recipient bool
	}{
		{"invalid phone number", 400, "InvalidPhoneNumber", "phone number is invalid", false, true},
		{"invalid parameter value phone", 400, "InvalidParameterValue", "Invalid parameter: PhoneNumber Reason: not E.164", false, true},
		{"invalid parameter value senderid", 400, "InvalidParameterValue", "Invalid parameter: SenderID is not registered", false, false},
		{"invalid parameter maxprice", 400, "InvalidParameter", "Invalid parameter: MaxPrice must be positive", false, false},
		{"invalid parameter generic", 400, "InvalidParameter", "detail for InvalidParameter", false, false},
		{"kms opted out", 403, "KMSOptedOut", "detail", false, false},
		{"invalid security", 403, "InvalidSecurity", "detail", false, false},
		{"signature mismatch", 403, "SignatureDoesNotMatch", "detail", false, false},
		{"access denied", 403, "AccessDeniedException", "detail", false, false},
		{"throttling", 400, "ThrottlingException", "detail", true, false},
		{"request timeout", 408, "RequestTimeout", "detail", true, false},
		{"service unavailable", 503, "ServiceUnavailable", "detail", true, false},
		{"internal error", 500, "InternalError", "detail", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(snsErrorXML(tc.code, tc.msg)))
			}))
			defer srv.Close()
			p, _ := NewSNS(SNSConfig{Region: "eu-west-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s", BaseURL: srv.URL, From: "ACME"})
			_, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+420777123456", Body: "x"})
			if err == nil {
				t.Fatal("want error")
			}
			if IsTransient(err) != tc.transient || IsPermanent(err) == tc.transient {
				t.Fatalf("classification transient=%v err=%v", IsTransient(err), err)
			}
			if got := RejectedRecipient(err) == "+420777123456"; got != tc.recipient {
				t.Fatalf("recipient named=%v want %v (err=%v)", got, tc.recipient, err)
			}
		})
	}
}

func TestSNSTestConnectionListTopics(t *testing.T) {
	var gotAction string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		gotAction = form.Get("Action")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			t.Errorf("probe not SigV4-signed: %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`<ListTopicsResponse xmlns="https://sns.amazonaws.com/doc/2010-03-31/"><ListTopicsResult><Topics/></ListTopicsResult><ResponseMetadata><RequestId>r</RequestId></ResponseMetadata></ListTopicsResponse>`))
	}))
	defer srv.Close()
	p, _ := NewSNS(SNSConfig{Region: "eu-west-1", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s", BaseURL: srv.URL})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotAction != "ListTopics" {
		t.Fatalf("probe action = %q want ListTopics", gotAction)
	}
}

func TestSNSRequiresConfig(t *testing.T) {
	if _, err := NewSNS(SNSConfig{AccessKeyID: "a", SecretAccessKey: "s"}); err == nil {
		t.Fatal("region required")
	}
	if _, err := NewSNS(SNSConfig{Region: "eu-west-1", SecretAccessKey: "s"}); err == nil {
		t.Fatal("access key required")
	}
	if _, err := NewSNS(SNSConfig{Region: "eu-west-1", AccessKeyID: "a"}); err == nil {
		t.Fatal("secret required")
	}
	if _, err := NewSNS(SNSConfig{Region: "eu-west-1", AccessKeyID: "a", SecretAccessKey: "s", SMSType: "bulk"}); err == nil {
		t.Fatal("sms_type must be transactional or promotional")
	}
}

func TestTwilioSendIncludesMediaURLs(t *testing.T) {
	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		_, _ = w.Write([]byte(`{"sid":"SMmms1","status":"queued"}`))
	}))
	defer srv.Close()
	p, err := NewTwilio(TwilioConfig{AccountSID: "ACtest", AuthToken: "secret", BaseURL: srv.URL, From: "+15550001111"})
	if err != nil {
		t.Fatal(err)
	}
	media := []string{"https://example.com/cat.jpg", "https://example.com/dog.jpg"}
	id, err := p.Send(context.Background(), Message{ID: "sms_m1", To: "+14155550132", Body: "pets", MediaURLs: media})
	if err != nil || id != "SMmms1" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	got := gotForm["MediaUrl"]
	if len(got) != 2 || got[0] != media[0] || got[1] != media[1] {
		t.Fatalf("MediaUrl params = %v, want %v (form %v)", got, media, gotForm)
	}
}

func TestHTTPSendIncludesMediaURLs(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{"id":"gw-9"}`))
	}))
	defer srv.Close()
	p, err := NewHTTP(HTTPConfig{Endpoint: srv.URL + "/sms", APIKey: "k1", From: "+15550001111"})
	if err != nil {
		t.Fatal(err)
	}
	media := []string{"https://example.com/cat.jpg"}
	id, err := p.Send(context.Background(), Message{ID: "sms_m2", To: "+14155550132", Body: "pets", MediaURLs: media})
	if err != nil || id != "gw-9" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	gotMedia, _ := gotBody["media_urls"].([]any)
	if len(gotMedia) != 1 || gotMedia[0] != media[0] {
		t.Fatalf("http payload media_urls = %v, want %v (body %v)", gotBody["media_urls"], media, gotBody)
	}
}

func TestHTTPRequiresConfig(t *testing.T) {
	if _, err := NewHTTP(HTTPConfig{APIKey: "k"}); err == nil {
		t.Fatal("endpoint required")
	}
	if _, err := NewHTTP(HTTPConfig{Endpoint: "http://x"}); err == nil {
		t.Fatal("bearer api_key required")
	}
	if _, err := NewHTTP(HTTPConfig{Endpoint: "http://x", AuthStyle: "basic", Username: "u"}); err == nil {
		t.Fatal("basic password required")
	}
}
