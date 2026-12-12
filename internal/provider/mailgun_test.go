package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

type capturedMailgunRequest struct {
	path        string
	user        string
	pass        string
	ok          bool
	contentType string
	form        url.Values
	files       map[string]string
}

func mailgunTestMessage(t *testing.T) Message {
	t.Helper()
	text := "hello text"
	html := "<p>hello</p>"
	replyTo := "reply@example.com"
	e := store.Email{
		ID: "em_mailgun1", Sender: "App <app@example.com>", Subject: "Welcome",
		Text: &text, HTML: &html, ReplyTo: &replyTo,
		Headers: map[string]string{"X-Custom": "42"},
	}
	raw, err := BuildMIME(e, []string{"to@example.com"}, []string{"cc@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return Message{
		ID: e.ID, From: "bounce@example.com",
		To: []string{"to@example.com"}, CC: []string{"cc@example.com"}, BCC: []string{"bcc@example.com"},
		Raw: raw,
	}
}

func fakeMailgun(t *testing.T, status int, response string, captured *capturedMailgunRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		captured.user, captured.pass, captured.ok = r.BasicAuth()
		captured.contentType = r.Header.Get("Content-Type")
		_ = r.ParseMultipartForm(32 << 20)
		captured.form = r.Form
		captured.files = map[string]string{}
		if r.MultipartForm != nil {
			for name, headers := range r.MultipartForm.File {
				if len(headers) == 0 {
					continue
				}
				f, _ := headers[0].Open()
				b, _ := io.ReadAll(f)
				_ = f.Close()
				captured.files[name] = string(b)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMailgunSendRequestShape(t *testing.T) {
	var captured capturedMailgunRequest
	srv := fakeMailgun(t, http.StatusOK, `{"id":"<mg-123>","message":"Queued. Thank you."}`, &captured)
	m, err := NewMailgun(MailgunConfig{APIKey: "key-secret", Domain: "mg.example.com", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Send(context.Background(), mailgunTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "mg-123" {
		t.Fatalf("message id = %q, want mg-123", id)
	}
	if captured.path != "/v3/mg.example.com/messages" {
		t.Fatalf("path = %q", captured.path)
	}
	if !captured.ok || captured.user != "api" || captured.pass != "key-secret" {
		t.Fatalf("basic auth user=%q pass=%q ok=%v", captured.user, captured.pass, captured.ok)
	}
	if !strings.HasPrefix(captured.contentType, "application/x-www-form-urlencoded") {
		t.Fatalf("content type = %q", captured.contentType)
	}
	checks := map[string]string{
		"from": "App <app@example.com>", "to": "to@example.com", "cc": "cc@example.com",
		"bcc": "bcc@example.com", "subject": "Welcome", "text": "hello text",
		"html": "<p>hello</p>", "reply-to": "reply@example.com",
		"o:tag": "em_mailgun1", "v:herald_email_id": "em_mailgun1", "h:X-Custom": "42",
	}
	for k, want := range checks {
		if got := captured.form.Get(k); got != want {
			t.Fatalf("%s = %q, want %q (form %v)", k, got, want, captured.form)
		}
	}
	for _, leaked := range []string{"h:Message-ID", "h:MIME-Version", "h:From", "h:To"} {
		if captured.form.Get(leaked) != "" {
			t.Fatalf("controlled header leaked as %s=%q", leaked, captured.form.Get(leaked))
		}
	}
}

func TestMailgunSendAttachmentMultipartAndDomainFallback(t *testing.T) {
	var captured capturedMailgunRequest
	srv := fakeMailgun(t, http.StatusOK, `{"id":"mg-att-1","message":"Queued"}`, &captured)
	// No configured domain: the path domain derives from the From
	// header (app@example.com).
	m, err := NewMailgun(MailgunConfig{APIKey: "key-secret", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	msg := mailgunTestMessage(t)
	msg.Raw = []byte("From: App <app@example.com>\r\nTo: to@example.com\r\nSubject: Files\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BB\r\n\r\n--BB\r\nContent-Type: text/plain\r\n\r\nbody text\r\n--BB\r\nContent-Type: text/plain; name=\"note.txt\"\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\nContent-Transfer-Encoding: base64\r\n\r\nbm90ZSBib2R5\r\n--BB--\r\n")
	if _, err := m.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/v3/example.com/messages" {
		t.Fatalf("path = %q, want sender-derived domain", captured.path)
	}
	if !strings.HasPrefix(captured.contentType, "multipart/form-data") {
		t.Fatalf("content type = %q, want multipart for attachments", captured.contentType)
	}
	if got := captured.files["attachment"]; got != "note body" {
		t.Fatalf("attachment = %q, want decoded body", got)
	}
	if got := captured.form.Get("text"); got != "body text" {
		t.Fatalf("text = %q", got)
	}
}

func TestMailgunErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		response  string
		transient bool
		recipient string
	}{
		{"bad request", 400, `{"message":"'from' parameter is not a valid address"}`, false, ""},
		{"unauthorized", 401, `{"message":"Forbidden"}`, false, ""},
		{"rate limited", 429, `{"message":"Too many requests"}`, true, ""},
		{"server error", 500, `{"message":"Internal error"}`, true, ""},
		{"recipient named", 400, `{"message":"to@example.com is not a valid address"}`, false, "to@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured capturedMailgunRequest
			srv := fakeMailgun(t, tc.status, tc.response, &captured)
			m, err := NewMailgun(MailgunConfig{APIKey: "k", Domain: "mg.example.com", BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = m.Send(context.Background(), mailgunTestMessage(t))
			if err == nil {
				t.Fatal("expected error")
			}
			if IsTransient(err) != tc.transient || IsPermanent(err) == tc.transient {
				t.Fatalf("transient=%v permanent=%v err=%v, want transient=%v", IsTransient(err), IsPermanent(err), err, tc.transient)
			}
			if got := RejectedRecipient(err); got != tc.recipient {
				t.Fatalf("recipient = %q, want %q", got, tc.recipient)
			}
		})
	}

	// Network failure is transient.
	var captured capturedMailgunRequest
	srv := fakeMailgun(t, http.StatusOK, `{}`, &captured)
	deadURL := srv.URL
	srv.Close()
	m, err := NewMailgun(MailgunConfig{APIKey: "k", Domain: "mg.example.com", BaseURL: deadURL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(context.Background(), mailgunTestMessage(t)); !IsTransient(err) {
		t.Fatalf("network error transient=%v err=%v", IsTransient(err), err)
	}
}

func TestMailgunTestConnection(t *testing.T) {
	var captured capturedMailgunRequest
	srv := fakeMailgun(t, http.StatusOK, `{"domain":"mg.example.com"}`, &captured)
	m, err := NewMailgun(MailgunConfig{APIKey: "k", Domain: "mg.example.com", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/v3/domains/mg.example.com" || captured.user != "api" || captured.pass != "k" {
		t.Fatalf("probe path=%q user=%q pass=%q", captured.path, captured.user, captured.pass)
	}

	var bad capturedMailgunRequest
	srv2 := fakeMailgun(t, http.StatusForbidden, `{"message":"Forbidden"}`, &bad)
	m2, _ := NewMailgun(MailgunConfig{APIKey: "k", BaseURL: srv2.URL})
	if err := m2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("403 probe permanent=%v err=%v", IsPermanent(err), err)
	}
	if bad.path != "/v3/domains" {
		t.Fatalf("probe without domain path=%q, want list endpoint", bad.path)
	}
}

func TestNewMailgunRequiresKey(t *testing.T) {
	if _, err := NewMailgun(MailgunConfig{}); err == nil {
		t.Fatal("empty api key accepted")
	}
	if _, err := NewMailgun(MailgunConfig{APIKey: "k", Domain: "bad/domain"}); err == nil {
		t.Fatal("domain with slash accepted")
	}
}
