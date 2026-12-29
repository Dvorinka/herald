package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func sendResponseID(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
		t.Fatalf("bad send response %q", body)
	}
	return out.ID
}

func TestSendContractFieldsRoundTrip(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from":       "Sender <sender@example.com>",
		"to":         []string{"customer@example.com"},
		"cc":         []string{"copy@example.com"},
		"bcc":        []string{"blind@example.com"},
		"subject":    "Invoice INV-1",
		"html":       "<p>Hello</p>",
		"text":       "Hello",
		"reply_to":   "Replies <reply@example.com>",
		"message_id": "<inv-INV-1-ab12cd@example.com>",
		"headers": map[string]string{
			"In-Reply-To":           "<thread@example.com>",
			"X-Invoice":             "INV-1",
			"List-Unsubscribe":      "<https://example.com/unsubscribe?id=1>",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		},
		"tags": map[string]string{"invoice": "INV-1", "kind": "invoice"},
	}
	created := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if created.Code != http.StatusAccepted {
		t.Fatalf("send contract payload: %d %s", created.Code, created.Body)
	}
	var sendResp struct {
		ID        string `json:"id"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sendResp); err != nil {
		t.Fatalf("send response json: %v", err)
	}
	if sendResp.ID == "" || sendResp.MessageID != "<inv-INV-1-ab12cd@example.com>" {
		t.Fatalf("send response: %+v", sendResp)
	}
	id := sendResp.ID

	detailRec := jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("email detail: %d %s", detailRec.Code, detailRec.Body)
	}
	var detail struct {
		HTML      *string           `json:"html"`
		Text      *string           `json:"text"`
		ReplyTo   *string           `json:"reply_to"`
		MessageID string            `json:"message_id"`
		Tags      map[string]string `json:"tags"`
		Headers   []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("email detail json: %v", err)
	}
	if detail.HTML == nil || *detail.HTML != "<p>Hello</p>" || detail.Text == nil || *detail.Text != "Hello" || detail.ReplyTo == nil || *detail.ReplyTo != "Replies <reply@example.com>" {
		t.Fatalf("content/reply_to round trip %+v", detail)
	}
	if detail.MessageID != "<inv-INV-1-ab12cd@example.com>" {
		t.Fatalf("message_id round trip %q", detail.MessageID)
	}
	if detail.Tags["invoice"] != "INV-1" || detail.Tags["kind"] != "invoice" || len(detail.Tags) != 2 {
		t.Fatalf("tags round trip %+v", detail.Tags)
	}
	headers := map[string]string{}
	for _, h := range detail.Headers {
		headers[h.Name] = h.Value
	}
	if headers["In-Reply-To"] != "<thread@example.com>" || headers["X-Invoice"] != "INV-1" {
		t.Fatalf("headers round trip %+v", detail.Headers)
	}

	rows, err := d.DB.Query(context.Background(), `SELECT kind, address FROM email_recipients WHERE email_id = $1 ORDER BY kind, address`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var kind, address string
		if err := rows.Scan(&kind, &address); err != nil {
			t.Fatal(err)
		}
		got[kind] = address
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got["to"] != "customer@example.com" || got["cc"] != "copy@example.com" || got["bcc"] != "blind@example.com" {
		t.Fatalf("stored recipients %+v", got)
	}
}

func TestSendValidationCatchesInvalidContractInput(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	base := func() map[string]any {
		return map[string]any{
			"from": "sender@example.com", "to": []string{"customer@example.com"},
			"subject": "Hello", "text": "body",
		}
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
		code   string
	}{
		{"no content", func(p map[string]any) { delete(p, "text") }, "invalid_request"},
		{"bad reply_to", func(p map[string]any) { p["reply_to"] = "not an address" }, "invalid_reply_to"},
		{"controlled header", func(p map[string]any) { p["headers"] = map[string]string{"From": "evil@example.com"} }, "invalid_header"},
		{"malformed header name", func(p map[string]any) { p["headers"] = map[string]string{"Bad Header": "x"} }, "invalid_header"},
		{"header newline", func(p map[string]any) { p["headers"] = map[string]string{"X-Test": "one\ntwo"} }, "invalid_header"},
		{"malformed list-unsubscribe", func(p map[string]any) { p["headers"] = map[string]string{"List-Unsubscribe": "https://example.com/u"} }, "invalid_header"},
		{"bad list-unsubscribe-post", func(p map[string]any) {
			p["headers"] = map[string]string{"List-Unsubscribe-Post": "List-Unsubscribe=Two"}
		}, "invalid_header"},
		{"subject newline", func(p map[string]any) { p["subject"] = "one\ntwo" }, "invalid_subject"},
		{"message_id without brackets", func(p map[string]any) { p["message_id"] = "inv-1@example.com" }, "invalid_message_id"},
		{"message_id with newline", func(p map[string]any) { p["message_id"] = "<inv-1@example.com>\r\nBcc: x@y.z" }, "invalid_message_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := base()
			tc.mutate(payload)
			rec := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"`+tc.code+`"`) {
				t.Fatalf("%d %s, want 400 %s", rec.Code, rec.Body, tc.code)
			}
		})
	}
}

func TestSendIdempotencyUsesCanonicalEffectiveBody(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	firstPayload := map[string]any{
		"from":    "sender@example.com",
		"to":      []string{"B@EXAMPLE.COM", "a@example.com", "a@example.com"},
		"cc":      []string{"C2@EXAMPLE.COM", "c1@example.com"},
		"bcc":     []string{"blind@example.com"},
		"subject": "Hello", "text": "body",
		"html": "", "reply_to": "", "headers": map[string]string{}, "tags": map[string]string{},
	}
	secondPayload := map[string]any{
		"from":    "sender@example.com",
		"to":      []string{"a@example.com", "b@EXAMPLE.com"},
		"cc":      []string{"c1@EXAMPLE.com", "c2@example.com"},
		"bcc":     []string{"BLIND@example.com"},
		"subject": "Hello", "text": "body",
	}
	headers := map[string]string{"Idempotency-Key": "canonical-1"}
	first := jsonRequest(t, r, "POST", "/v1/emails", key, firstPayload, headers)
	second := jsonRequest(t, r, "POST", "/v1/emails", key, secondPayload, headers)
	if first.Code != http.StatusAccepted || second.Code != http.StatusOK {
		t.Fatalf("canonical duplicate statuses %d/%d: %s / %s", first.Code, second.Code, first.Body, second.Body)
	}
	if a, b := sendResponseID(t, first.Body.Bytes()), sendResponseID(t, second.Body.Bytes()); a != b {
		t.Fatalf("canonical effective bodies created different ids %q and %q", a, b)
	}

	secondPayload["text"] = "changed body"
	conflict := jsonRequest(t, r, "POST", "/v1/emails", key, secondPayload, headers)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_conflict") {
		t.Fatalf("changed body with same key: %d %s, want 409 idempotency_conflict", conflict.Code, conflict.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("emails stored=%d, want 1", count)
	}
}

func TestSendIdempotencyKeyExpiresAfter24Hours(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "Hello", "text": "body",
	}
	headers := map[string]string{"Idempotency-Key": "expires-1"}
	first := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first send: %d %s", first.Code, first.Body)
	}
	firstID := sendResponseID(t, first.Body.Bytes())
	if _, err := d.DB.Exec(context.Background(), `UPDATE idempotency_keys SET expires_at = now() - interval '1 second' WHERE key = 'expires-1'`); err != nil {
		t.Fatal(err)
	}
	second := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers)
	if second.Code != http.StatusAccepted {
		t.Fatalf("send after expiry: %d %s", second.Code, second.Body)
	}
	if secondID := sendResponseID(t, second.Body.Bytes()); secondID == firstID {
		t.Fatalf("expired key reused original id %q", secondID)
	}
}

func TestSendIdempotentReplaySkipsSuppressionLookup(t *testing.T) {
	d := deps(testdb.New(t))
	project, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "example.com")
	blocked := "blocked@example.com"
	if _, err := d.Store.CreateSuppression(context.Background(), project.ID, "manual", &blocked, nil, "test", nil); err != nil {
		t.Fatal(err)
	}
	r := New(d)
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{blocked, "customer@example.com"},
		"subject": "Hello", "text": "body",
	}
	headers := map[string]string{"Idempotency-Key": "suppressed-1"}
	first := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first send: %d %s", first.Code, first.Body)
	}
	firstID := sendResponseID(t, first.Body.Bytes())
	if _, err := d.DB.Exec(context.Background(), `DROP TABLE suppressions`); err != nil {
		t.Fatal(err)
	}
	second := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers)
	if second.Code != http.StatusOK {
		t.Fatalf("repeat after suppression lookup became unavailable: %d %s", second.Code, second.Body)
	}
	if secondID := sendResponseID(t, second.Body.Bytes()); secondID != firstID {
		t.Fatalf("repeat after suppression lookup became unavailable returned ids %q and %q", firstID, secondID)
	}
	var recipients, emails, suppressedEvents int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM email_recipients WHERE email_id = $1`, firstID).Scan(&recipients); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&emails); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.suppressed' AND subject_id = $1`, firstID).Scan(&suppressedEvents); err != nil {
		t.Fatal(err)
	}
	if recipients != 1 || emails != 1 || suppressedEvents != 1 {
		t.Fatalf("recipients=%d emails=%d suppressed events=%d, want 1/1/1", recipients, emails, suppressedEvents)
	}
}
