package smsprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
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
