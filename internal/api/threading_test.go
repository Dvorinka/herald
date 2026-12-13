package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func pushRawInbound(t *testing.T, h http.Handler, token, raw string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/inbound", strings.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "inbound@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func replyEventCount(t *testing.T, d Deps, emailID string) int {
	t.Helper()
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.replied' AND subject_id = $1`, emailID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestThreadingLinksInboundReplies(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	send := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"customer@example.com"},
		"subject": "Hello", "text": "body",
	}, nil)
	if send.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", send.Code, send.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(send.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	detail := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("email detail: %d %s", detail.Code, detail.Body)
	}
	var email struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(email.MessageID, "<"+sent.ID+"@") || !strings.HasSuffix(email.MessageID, "@example.com>") {
		t.Fatalf("wire message id %q does not use the stable email id/domain", email.MessageID)
	}

	raw := "From: Customer <customer@example.com>\r\n" +
		"To: sender@example.com\r\n" +
		"Subject: Re: Hello\r\n" +
		"Message-ID: <reply-1@customer.example>\r\n" +
		"In-Reply-To: " + email.MessageID + "\r\n" +
		"References: <unrelated@example.com> " + email.MessageID + "\r\n" +
		"Date: Thu, 11 Dec 2026 20:00:00 +0000\r\n" +
		"\r\nThanks!\r\n"
	accepted := pushRawInbound(t, r, key, raw)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("push reply: %d %s", accepted.Code, accepted.Body)
	}
	var pushed struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(accepted.Body.Bytes(), &pushed); err != nil {
		t.Fatal(err)
	}
	if pushed.Duplicate {
		t.Fatal("first reply was reported as a duplicate")
	}

	inboundDetail := jsonRequest(t, r, "GET", "/v1/inbound/"+pushed.ID, key, nil, nil)
	if inboundDetail.Code != http.StatusOK {
		t.Fatalf("inbound detail: %d %s", inboundDetail.Code, inboundDetail.Body)
	}
	var in struct {
		RepliedEmailID *string  `json:"replied_email_id"`
		ReferenceIDs   []string `json:"reference_ids"`
	}
	if err := json.Unmarshal(inboundDetail.Body.Bytes(), &in); err != nil {
		t.Fatal(err)
	}
	if in.RepliedEmailID == nil || *in.RepliedEmailID != sent.ID {
		t.Fatalf("replied_email_id=%v, want %q", in.RepliedEmailID, sent.ID)
	}
	if len(in.ReferenceIDs) != 2 || in.ReferenceIDs[1] != email.MessageID {
		t.Fatalf("reference_ids=%v", in.ReferenceIDs)
	}

	replies := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID+"/replies", key, nil, nil)
	if replies.Code != http.StatusOK {
		t.Fatalf("replies: %d %s", replies.Code, replies.Body)
	}
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
		} `json:"data"`
	}
	if err := json.Unmarshal(replies.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != pushed.ID || list.Data[0].Subject != "Re: Hello" {
		t.Fatalf("replies data=%+v", list.Data)
	}
	if got := replyEventCount(t, d, sent.ID); got != 1 {
		t.Fatalf("email.replied events=%d, want 1", got)
	}

	reprocess := jsonRequest(t, r, "POST", "/v1/inbound/"+pushed.ID+"/reprocess", key, nil, nil)
	if reprocess.Code != http.StatusAccepted {
		t.Fatalf("reprocess: %d %s", reprocess.Code, reprocess.Body)
	}
	if got := replyEventCount(t, d, sent.ID); got != 1 {
		t.Fatalf("reprocess emitted duplicate reply events: count=%d", got)
	}

	dupe := pushRawInbound(t, r, key, raw)
	if dupe.Code != http.StatusAccepted {
		t.Fatalf("repeat push: %d %s", dupe.Code, dupe.Body)
	}
	var repeated struct {
		Duplicate bool `json:"duplicate"`
	}
	if err := json.Unmarshal(dupe.Body.Bytes(), &repeated); err != nil {
		t.Fatal(err)
	}
	if !repeated.Duplicate {
		t.Fatal("byte-identical retry was not reported as a duplicate")
	}
	if got := replyEventCount(t, d, sent.ID); got != 1 {
		t.Fatalf("duplicate retry emitted another reply event: count=%d", got)
	}
}
