package smsprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVonageSendRequestShape(t *testing.T) {
	var gotBody map[string]any
	var gotUser, gotPass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/sms/json" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		gotUser, gotPass, _ = r.BasicAuth()
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		_, _ = w.Write([]byte(`{"message-count":"1","messages":[{"status":"0","message-id":"0B00000127FDBC63","to":"420777123456"}]}`))
	}))
	defer srv.Close()
	p, err := NewVonage(VonageConfig{APIKey: "vnkey", APISecret: "vnsecret", BaseURL: srv.URL, From: "INVICO"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{ID: "sms_1", To: "+420777123456", From: "INVICO", Body: "hello there"})
	if err != nil || id != "0B00000127FDBC63" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	if gotUser != "vnkey" || gotPass != "vnsecret" {
		t.Fatalf("basic auth = %q/%q, want api_key/api_secret", gotUser, gotPass)
	}
	if gotBody["from"] != "INVICO" || gotBody["to"] != "+420777123456" || gotBody["text"] != "hello there" || gotBody["type"] != "text" {
		t.Fatalf("body = %v", gotBody)
	}
}

func vonageStatusBody(status, errText string) string {
	body := `{"message-count":"1","messages":[{"status":"` + status + `","message-id":"0B00000127FDBC63","to":"420777123456"`
	if errText != "" {
		body += `,"error-text":"` + errText + `"`
	}
	return body + `}]}`
}

func TestVonageErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		transient bool
		recipient bool
	}{
		{"throttled 1", 200, vonageStatusBody("1", "Throttled"), true, false},
		{"missing params 2", 200, vonageStatusBody("2", "Missing Parameters"), false, false},
		{"invalid params 3", 200, vonageStatusBody("3", "Invalid Parameters"), false, false},
		{"invalid credentials 4", 401, vonageStatusBody("4", "Invalid Credentials"), false, false},
		{"internal error 5", 200, vonageStatusBody("5", "Internal Error"), true, false},
		{"invalid message 6", 200, vonageStatusBody("6", "Invalid Message"), false, true},
		{"number barred 7", 200, vonageStatusBody("7", "Number Barred"), false, true},
		{"partner barred 8", 200, vonageStatusBody("8", "Partner Account Barred"), false, false},
		{"quota 9", 200, vonageStatusBody("9", "Partner Quota Violation"), true, false},
		{"too many binds 10", 200, vonageStatusBody("10", "Too Many Existing Binds"), true, false},
		{"invalid signature 14", 200, vonageStatusBody("14", "Invalid Signature"), false, false},
		{"invalid sender 15", 200, vonageStatusBody("15", "Invalid Sender Address"), false, false},
		{"blocked by provider 17", 200, vonageStatusBody("17", "Message Blocked by Provider"), false, false},
		{"number de-activated 33", 200, vonageStatusBody("33", "Number De-activated"), false, true},
		{"unknown code 99", 200, vonageStatusBody("99", "Mystery"), false, false},
		{"http 429 no body", 429, ``, true, false},
		{"http 503 no body", 503, ``, true, false},
		{"http 401 no body", 401, ``, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, _ := NewVonage(VonageConfig{APIKey: "k", APISecret: "s", BaseURL: srv.URL, From: "INVICO"})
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

func TestVonageTestConnectionGetBalance(t *testing.T) {
	var gotUser, gotPass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/account/get-balance" {
			t.Errorf("probe = %s %s", r.Method, r.URL.Path)
		}
		gotUser, gotPass, _ = r.BasicAuth()
		_, _ = w.Write([]byte(`{"current-balance":"10.00"}`))
	}))
	defer srv.Close()
	p, _ := NewVonage(VonageConfig{APIKey: "k", APISecret: "s", BaseURL: srv.URL, From: "INVICO"})
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotUser != "k" || gotPass != "s" {
		t.Fatalf("probe auth = %q/%q", gotUser, gotPass)
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv2.Close()
	p2, _ := NewVonage(VonageConfig{APIKey: "k", APISecret: "bad", BaseURL: srv2.URL, From: "INVICO"})
	if err := p2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("401 probe classification: %v", err)
	}
}

func TestVonageRequiresConfig(t *testing.T) {
	if _, err := NewVonage(VonageConfig{APISecret: "s", From: "INVICO"}); err == nil {
		t.Fatal("api_key required")
	}
	if _, err := NewVonage(VonageConfig{APIKey: "k", From: "INVICO"}); err == nil {
		t.Fatal("api_secret required")
	}
	if _, err := NewVonage(VonageConfig{APIKey: "k", APISecret: "s"}); err == nil {
		t.Fatal("from required")
	}
}
