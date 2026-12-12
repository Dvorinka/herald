package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

type capturedSendGridRequest struct {
	path string
	auth string
	body sendgridSendRequest
	raw  string
}

func sendgridTestMessage(t *testing.T) Message {
	t.Helper()
	text := "hello text"
	html := "<p>hello</p>"
	replyTo := "reply@example.com"
	e := store.Email{
		ID: "em_sendgrid1", Sender: "App <app@example.com>", Subject: "Welcome",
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

func fakeSendGrid(t *testing.T, status int, response string, captured *capturedSendGridRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		captured.auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		captured.raw = string(raw)
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Message-Id", "sg-msg-123")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSendGridSendRequestShape(t *testing.T) {
	var captured capturedSendGridRequest
	srv := fakeSendGrid(t, http.StatusAccepted, ``, &captured)
	sg, err := NewSendGrid(SendGridConfig{APIKey: "key-secret", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := sg.Send(context.Background(), sendgridTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "sg-msg-123" {
		t.Fatalf("message id = %q, want sg-msg-123 (from X-Message-Id)", id)
	}
	if captured.path != "/v3/mail/send" {
		t.Fatalf("path = %q", captured.path)
	}
	if captured.auth != "Bearer key-secret" {
		t.Fatalf("auth = %q, want Bearer key-secret", captured.auth)
	}
	body := captured.body
	if body.From.Email != "app@example.com" || body.From.Name != "App" {
		t.Fatalf("from = %+v", body.From)
	}
	if body.ReplyTo == nil || body.ReplyTo.Email != "reply@example.com" {
		t.Fatalf("reply_to = %+v", body.ReplyTo)
	}
	if body.Subject != "Welcome" {
		t.Fatalf("subject = %q", body.Subject)
	}
	if len(body.Personalizations) != 1 {
		t.Fatalf("personalizations = %d, want 1", len(body.Personalizations))
	}
	pers := body.Personalizations[0]
	if len(pers.To) != 1 || pers.To[0].Email != "to@example.com" || len(pers.Cc) != 1 || pers.Cc[0].Email != "cc@example.com" || len(pers.Bcc) != 1 || pers.Bcc[0].Email != "bcc@example.com" {
		t.Fatalf("personalization recipients = %+v", pers)
	}
	if got := pers.CustomArgs["herald_email_id"]; got != "em_sendgrid1" {
		t.Fatalf("custom_args herald_email_id = %q", got)
	}
	checks := map[string]string{"text/plain": "hello text", "text/html": "<p>hello</p>"}
	if len(body.Content) != len(checks) {
		t.Fatalf("content = %+v, want %d parts", body.Content, len(checks))
	}
	for _, c := range body.Content {
		want, ok := checks[c.Type]
		if !ok || c.Value != want {
			t.Fatalf("content part %+v, want value %q", c, want)
		}
	}
	// Plain before HTML.
	if body.Content[0].Type != "text/plain" {
		t.Fatalf("first content type = %q, want text/plain", body.Content[0].Type)
	}
	if got := body.Headers["X-Custom"]; got != "42" {
		t.Fatalf("headers X-Custom = %q (headers %v)", got, body.Headers)
	}
	for _, leaked := range []string{"Message-ID", "MIME-Version", "From", "To", "Subject"} {
		if _, ok := body.Headers[leaked]; ok {
			t.Fatalf("controlled header leaked as %s", leaked)
		}
	}
}

func TestSendGridSendAttachment(t *testing.T) {
	var captured capturedSendGridRequest
	srv := fakeSendGrid(t, http.StatusAccepted, ``, &captured)
	sg, err := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	msg := sendgridTestMessage(t)
	msg.Raw = []byte("From: App <app@example.com>\r\nTo: to@example.com\r\nSubject: Files\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BB\r\n\r\n--BB\r\nContent-Type: text/plain\r\n\r\nbody text\r\n--BB\r\nContent-Type: text/plain; name=\"note.txt\"\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\nContent-Transfer-Encoding: base64\r\n\r\nbm90ZSBib2R5\r\n--BB--\r\n")
	if _, err := sg.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if len(captured.body.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want 1", captured.body.Attachments)
	}
	att := captured.body.Attachments[0]
	if att.Filename != "note.txt" || att.Disposition != "attachment" {
		t.Fatalf("attachment = %+v", att)
	}
	decoded, err := base64.StdEncoding.DecodeString(att.Content)
	if err != nil || string(decoded) != "note body" {
		t.Fatalf("attachment content decodes to %q, %v; want note body", decoded, err)
	}
	if len(captured.body.Content) != 1 || captured.body.Content[0].Value != "body text" {
		t.Fatalf("content = %+v", captured.body.Content)
	}
}

func TestSendGridErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		response  string
		transient bool
		recipient string
	}{
		{"bad request", 400, `{"errors":[{"message":"from email is required"}]}`, false, ""},
		{"unauthorized", 401, `{"errors":[{"message":"authorization failure"}]}`, false, ""},
		{"rate limited", 429, `{"errors":[{"message":"too many requests"}]}`, true, ""},
		{"server error", 500, `{"errors":[{"message":"internal error"}]}`, true, ""},
		{"recipient named", 400, `{"errors":[{"message":"to@example.com is not a valid email address","field":"personalizations.0.to"}]}`, false, "to@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured capturedSendGridRequest
			srv := fakeSendGrid(t, tc.status, tc.response, &captured)
			sg, err := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sg.Send(context.Background(), sendgridTestMessage(t))
			if err == nil {
				t.Fatal("expected error")
			}
			if IsTransient(err) != tc.transient || IsPermanent(err) == tc.transient {
				t.Fatalf("transient=%v permanent=%v err=%v, want transient=%v", IsTransient(err), IsPermanent(err), err, tc.transient)
			}
			if got := RejectedRecipient(err); got != tc.recipient {
				t.Fatalf("recipient = %q, want %q", got, tc.recipient)
			}
			var errBody struct {
				Errors []struct {
					Message string `json:"message"`
				} `json:"errors"`
			}
			_ = json.Unmarshal([]byte(tc.response), &errBody)
			if len(errBody.Errors) == 0 || !strings.Contains(err.Error(), errBody.Errors[0].Message) {
				t.Fatalf("error %q does not carry SendGrid message %q", err, tc.response)
			}
		})
	}

	// Network failure is transient.
	var captured capturedSendGridRequest
	srv := fakeSendGrid(t, http.StatusAccepted, ``, &captured)
	deadURL := srv.URL
	srv.Close()
	sg, err := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: deadURL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sg.Send(context.Background(), sendgridTestMessage(t)); !IsTransient(err) {
		t.Fatalf("network error transient=%v err=%v", IsTransient(err), err)
	}

	// A 202 without X-Message-Id cannot be correlated later: transient.
	var noID capturedSendGridRequest
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		noID.path = r.URL.Path
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv2.Close)
	sg2, _ := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: srv2.URL})
	if _, err := sg2.Send(context.Background(), sendgridTestMessage(t)); !IsTransient(err) {
		t.Fatalf("missing message id transient=%v err=%v", IsTransient(err), err)
	}
}

func TestSendGridTestConnection(t *testing.T) {
	var captured capturedSendGridRequest
	srv := fakeSendGrid(t, http.StatusOK, `{"scopes":["mail.send"]}`, &captured)
	sg, err := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := sg.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/v3/scopes" || captured.auth != "Bearer k" {
		t.Fatalf("probe path=%q auth=%q", captured.path, captured.auth)
	}

	var bad capturedSendGridRequest
	srv2 := fakeSendGrid(t, http.StatusForbidden, `{"errors":[{"message":"authorization failure"}]}`, &bad)
	sg2, _ := NewSendGrid(SendGridConfig{APIKey: "k", BaseURL: srv2.URL})
	if err := sg2.TestConnection(context.Background()); !IsPermanent(err) {
		t.Fatalf("403 probe permanent=%v err=%v", IsPermanent(err), err)
	}
}

func TestNewSendGridRequiresKey(t *testing.T) {
	if _, err := NewSendGrid(SendGridConfig{}); err == nil {
		t.Fatal("empty api key accepted")
	}
	if _, err := NewSendGrid(SendGridConfig{APIKey: "  "}); err == nil {
		t.Fatal("blank api key accepted")
	}
	// Default base URL when none is set.
	sg, err := NewSendGrid(SendGridConfig{APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if sg.cfg.BaseURL != defaultSendGridBaseURL {
		t.Fatalf("default base URL = %q", sg.cfg.BaseURL)
	}
}
