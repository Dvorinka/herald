package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type resendError struct {
	StatusCode int    `json:"statusCode"`
	Name       string `json:"name"`
	Message    string `json:"message"`
}

func resendErr(t *testing.T, recBody []byte) resendError {
	t.Helper()
	var e resendError
	if err := json.Unmarshal(recBody, &e); err != nil || e.Name == "" {
		t.Fatalf("not a resend error shape: %s", recBody)
	}
	return e
}

func resendKey(t *testing.T, d Deps, scopes ...apikey.Scope) string {
	t.Helper()
	proj, _, key, err := d.Store.CreateProject(context.Background(), "resend-"+string(scopes[0]), "Resend", scopes)
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	return key
}

func TestResendSendGetAndListEmail(t *testing.T) {
	d := deps(testdb.New(t))
	d.LookupTXT = missingTXT
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": "customer@example.com",
		"subject": "Your invoice", "html": "<p>hi</p>", "text": "hi",
		"reply_to": "support@example.com",
		"headers":  map[string]string{"X-Campaign": "spring"},
		"tags":     []map[string]string{{"name": "invoice", "value": "INV-1"}},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails/"+sent.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend get: %d %s", rec.Code, rec.Body)
	}
	var email struct {
		Object    string   `json:"object"`
		ID        string   `json:"id"`
		To        []string `json:"to"`
		From      string   `json:"from"`
		Subject   string   `json:"subject"`
		HTML      string   `json:"html"`
		ReplyTo   []string `json:"reply_to"`
		LastEvent string   `json:"last_event"`
		Tags      []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if email.Object != "email" || email.ID != sent.ID || len(email.To) != 1 || email.To[0] != "customer@example.com" ||
		email.Subject != "Your invoice" || email.HTML != "<p>hi</p>" || email.LastEvent != "queued" ||
		len(email.ReplyTo) != 1 || email.ReplyTo[0] != "support@example.com" || len(email.Tags) != 1 || email.Tags[0].Name != "invoice" {
		t.Fatalf("resend email %+v", email)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails?limit=10", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID        string   `json:"id"`
			To        []string `json:"to"`
			LastEvent string   `json:"last_event"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Object != "list" || list.HasMore || len(list.Data) != 1 || list.Data[0].ID != sent.ID {
		t.Fatalf("resend list %+v", list)
	}
}

func TestResendSendMultiReplyTo(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	ensureTestDomain(t, d, projectIDBySlug(t, d, "acme"), "x.com")
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "sender@example.com", "to": "customer@example.com",
		"subject": "hi", "text": "hi",
		"reply_to": []string{"a@x.com", "Team <b@x.com>"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend multi reply_to send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails/"+sent.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend get: %d %s", rec.Code, rec.Body)
	}
	var email struct {
		ReplyTo []string `json:"reply_to"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if len(email.ReplyTo) != 2 || email.ReplyTo[0] != "a@x.com" || email.ReplyTo[1] != "b@x.com" {
		t.Fatalf("reply_to %+v", email.ReplyTo)
	}

	rec = jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "sender@example.com", "to": "customer@example.com",
		"subject": "hi", "text": "hi", "reply_to": []string{"a@x.com", "not-an-address"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad reply_to: %d %s", rec.Code, rec.Body)
	}
}

func TestResendSendIdempotency(t *testing.T) {
	d := deps(testdb.New(t))
	key := resendKey(t, d, apikey.Send)
	r := New(d)
	payload := map[string]any{
		"from": "a@example.com", "to": []string{"b@example.com"}, "subject": "Hi", "text": "body",
	}
	headers := map[string]string{"Idempotency-Key": "resend-idem-1"}
	first := jsonRequest(t, r, "POST", "/resend/emails", key, payload, headers)
	second := jsonRequest(t, r, "POST", "/resend/emails", key, payload, headers)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("resend idempotent sends: %d %s / %d %s", first.Code, first.Body, second.Code, second.Body)
	}
	var a, b struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &a); err != nil || json.Unmarshal(second.Body.Bytes(), &b) != nil {
		t.Fatal("bad send response")
	}
	if a.ID == "" || a.ID != b.ID {
		t.Fatalf("idempotent resend ids %q and %q", a.ID, b.ID)
	}
	payload["subject"] = "Changed"
	conflict := jsonRequest(t, r, "POST", "/resend/emails", key, payload, headers)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("changed payload same key: %d %s", conflict.Code, conflict.Body)
	}
	e := resendErr(t, conflict.Body.Bytes())
	if e.StatusCode != 409 || e.Name != "idempotency_conflict" {
		t.Fatalf("conflict error %+v", e)
	}
}

func TestResendUnsupportedFieldsRejected(t *testing.T) {
	d := deps(testdb.New(t))
	key := resendKey(t, d, apikey.Send)
	r := New(d)
	base := map[string]any{"from": "a@example.com", "to": "b@example.com", "subject": "Hi", "text": "body"}
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"template alias", func(p map[string]any) { p["template"] = map[string]any{"alias": "invoice"} }},
	}
	for _, tc := range cases {
		payload := map[string]any{}
		for k, v := range base {
			payload[k] = v
		}
		tc.mutate(payload)
		rec := jsonRequest(t, r, "POST", "/resend/emails", key, payload, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
		e := resendErr(t, rec.Body.Bytes())
		if e.StatusCode != 422 || e.Name != "unsupported_option" {
			t.Fatalf("%s error %+v", tc.name, e)
		}
	}
}

func TestResendSendWithTemplate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "invoice", "subject": "Invoice {{number}}",
		"html": "<p>Hi {{name}}</p>", "text": "Hi {{name}}",
	})
	// No subject/html/text: the template provides them, rendered with the
	// scalar variables (number/bool stringified from their JSON literals).
	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"template": map[string]any{"id": tmpl.ID, "variables": map[string]any{"name": "Ada", "number": 42}},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend template send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response %q", rec.Body)
	}
	got := jsonRequest(t, r, "GET", "/resend/emails/"+sent.ID, key, nil, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("resend get template email: %d %s", got.Code, got.Body)
	}
	var email struct {
		Subject string `json:"subject"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if email.Subject != "Invoice 42" || email.Text != "Hi Ada" {
		t.Fatalf("rendered = %q / %q, want Invoice 42 / Hi Ada", email.Subject, email.Text)
	}
	// Nested variable values have no herald form.
	bad := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"template": map[string]any{"id": tmpl.ID, "variables": map[string]any{"name": map[string]any{"x": 1}, "number": 42}},
	}, nil)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("nested variable: %d %s, want 400", bad.Code, bad.Body)
	}
}

func TestResendSendWithAttachments(t *testing.T) {
	srv, hits := urlAttachmentServer(t)
	d := allowLoopback(t, deps(testdb.New(t)))
	key := projectAndKey(t, d)
	r := New(d)
	content := base64.StdEncoding.EncodeToString([]byte("hello file"))
	payload := map[string]any{
		"from": "sender@example.com", "to": "customer@example.com",
		"subject": "Report", "text": "See attached",
		"attachments": []map[string]any{
			{"filename": "inline.txt", "content_type": "text/plain", "content": content},
			{"filename": "report.txt", "path": srv.URL + "/report.txt"},
		},
	}
	headers := map[string]string{"Idempotency-Key": "resend-att-1"}
	rec := jsonRequest(t, r, "POST", "/resend/emails", key, payload, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend send with attachments: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response %q", rec.Body)
	}

	// Idempotent replay returns the same email without refetching the path.
	rec = jsonRequest(t, r, "POST", "/resend/emails", key, payload, headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend replay: %d %s", rec.Code, rec.Body)
	}
	var replay struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &replay); err != nil || replay.ID != sent.ID {
		t.Fatalf("replay response %q want id %s", rec.Body, sent.ID)
	}
	if got := hits("/report.txt"); got != 1 {
		t.Fatalf("path fetched %d times, want 1 (replay must not refetch)", got)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails/"+sent.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend get: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		Attachments []struct {
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Attachments) != 2 ||
		detail.Attachments[0].Filename != "inline.txt" || detail.Attachments[0].ContentType != "text/plain" || detail.Attachments[0].SizeBytes != 10 ||
		detail.Attachments[1].Filename != "report.txt" || detail.Attachments[1].ContentType != "text/plain" || detail.Attachments[1].SizeBytes != 10 {
		t.Fatalf("attachment metadata: %+v body=%s", detail.Attachments, rec.Body)
	}
	if strings.Contains(rec.Body.String(), srv.URL) {
		t.Fatal("attachment path must not be returned in email detail")
	}

	// The fetched bytes are stored with the email.
	var stored []byte
	if err := d.DB.QueryRow(context.Background(),
		`SELECT content FROM email_attachments WHERE email_id = $1 AND position = 1`, sent.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != "hello file" {
		t.Fatalf("stored path bytes %q", stored)
	}
}

func TestResendAttachmentRejections(t *testing.T) {
	srv, _ := urlAttachmentServer(t)
	content := base64.StdEncoding.EncodeToString([]byte("hello file"))
	cases := []struct {
		name       string
		attachment map[string]any
		wantName   string
	}{
		{"neither content nor path", map[string]any{"filename": "a.pdf"}, "invalid_attachment"},
		{"both content and path", map[string]any{"filename": "a.pdf", "content": content, "path": srv.URL + "/report.txt"}, "invalid_attachment"},
		{"content not base64", map[string]any{"filename": "a.pdf", "content": "!!not-base64!!"}, "invalid_attachment"},
		{"bad filename", map[string]any{"filename": "dir/a.pdf", "content": content}, "invalid_attachment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := allowLoopback(t, deps(testdb.New(t)))
			key := projectAndKey(t, d)
			r := New(d)
			rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
				"from": "sender@example.com", "to": "customer@example.com",
				"subject": "Report", "text": "See attached",
				"attachments": []map[string]any{tc.attachment},
			}, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: %d %s", tc.name, rec.Code, rec.Body)
			}
			e := resendErr(t, rec.Body.Bytes())
			if e.StatusCode != 400 || e.Name != tc.wantName {
				t.Fatalf("%s error %+v", tc.name, e)
			}
		})
	}

	// Without an operator allowlist the loopback path host is private and
	// the fetch is refused before any email is created.
	t.Run("path to private host blocked", func(t *testing.T) {
		d := deps(testdb.New(t))
		key := projectAndKey(t, d)
		r := New(d)
		rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
			"from": "sender@example.com", "to": "customer@example.com",
			"subject": "Report", "text": "See attached",
			"attachments": []map[string]any{{"filename": "report.txt", "path": srv.URL + "/report.txt"}},
		}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("private path: %d %s", rec.Code, rec.Body)
		}
		e := resendErr(t, rec.Body.Bytes())
		if e.Name != "invalid_attachment_url" {
			t.Fatalf("private path error %+v", e)
		}
	})
}

func TestResendBatchWithAttachments(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	content := base64.StdEncoding.EncodeToString([]byte("hello file"))
	rec := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []any{
		map[string]any{
			"from": "a@example.com", "to": "b@example.com", "subject": "One", "text": "one",
			"attachments": []map[string]any{{"filename": "a.txt", "content": content}},
		},
		map[string]any{"from": "a@example.com", "to": "c@example.com", "subject": "Two", "text": "two"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend batch with attachment: %d %s", rec.Code, rec.Body)
	}
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Data) != 2 {
		t.Fatalf("batch response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails/"+resp.Data[0].ID, key, nil, nil)
	var detail struct {
		Attachments []struct {
			Filename  string `json:"filename"`
			SizeBytes int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "a.txt" || detail.Attachments[0].SizeBytes != 10 {
		t.Fatalf("batch attachment metadata: %+v body=%s", detail.Attachments, rec.Body)
	}

	// An invalid attachment in any message rejects the whole batch before
	// queueing: the valid first message must not appear afterwards.
	postAll := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []any{
		map[string]any{"from": "a@example.com", "to": "b@example.com", "subject": "Three", "text": "three"},
		map[string]any{
			"from": "a@example.com", "to": "c@example.com", "subject": "Four", "text": "four",
			"attachments": []map[string]any{{"filename": "a.txt"}},
		},
	}, nil)
	if postAll.Code != http.StatusBadRequest {
		t.Fatalf("batch with invalid attachment: %d %s", postAll.Code, postAll.Body)
	}
	list := jsonRequest(t, r, "GET", "/resend/emails", key, nil, nil)
	var listed struct {
		Data []struct {
			Subject string `json:"subject"`
		} `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	for _, item := range listed.Data {
		if item.Subject == "Three" {
			t.Fatal("rejected batch left the valid first message queued")
		}
	}
}

func TestResendBatch(t *testing.T) {
	d := deps(testdb.New(t))
	key := resendKey(t, d, apikey.Send)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{
		{"from": "a@example.com", "to": "b@example.com", "subject": "One", "text": "1"},
		{"from": "a@example.com", "to": []string{"c@example.com", "d@example.com"}, "subject": "Two", "html": "<p>2</p>"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Data) != 2 || out.Data[0].ID == "" || out.Data[1].ID == "" {
		t.Fatalf("batch response %q", rec.Body)
	}

	// A bad item rejects the whole batch — nothing is queued.
	rec = jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{
		{"from": "a@example.com", "to": "b@example.com", "subject": "Good", "text": "1"},
		{"from": "a@example.com", "subject": "Missing to"},
	}, nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("batch with invalid item succeeded: %s", rec.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("emails after rejected batch=%d, want 2", count)
	}

	rec = jsonRequest(t, r, "POST", "/resend/emails/batch", key, []any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty batch: %d %s", rec.Code, rec.Body)
	}
}

func TestResendListEmailsPagination(t *testing.T) {
	d := deps(testdb.New(t))
	key := resendKey(t, d, apikey.Send, apikey.Read)
	r := New(d)
	for _, subject := range []string{"first", "second"} {
		rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
			"from": "a@example.com", "to": "b@example.com", "subject": subject, "text": "x",
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("send %s: %d %s", subject, rec.Code, rec.Body)
		}
	}

	rec := jsonRequest(t, r, "GET", "/resend/emails?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("page 1: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || !page.HasMore {
		t.Fatalf("page 1 %+v", page)
	}
	first := page.Data[0].ID

	// after= is the last item's id and maps onto the internal cursor.
	rec = jsonRequest(t, r, "GET", "/resend/emails?limit=1&after="+first, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("page 2: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].ID == first || page.HasMore {
		t.Fatalf("page 2 %+v", page)
	}
	second := page.Data[0].ID

	// before= is the first item of the current page and returns the page
	// immediately newer than it, newest first.
	rec = jsonRequest(t, r, "GET", "/resend/emails?limit=1&before="+second, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("before page: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].ID != first || page.HasMore {
		t.Fatalf("before page %+v", page)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails?before=x", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus before cursor: %d %s", rec.Code, rec.Body)
	}
	e := resendErr(t, rec.Body.Bytes())
	if e.Name != "invalid_cursor" {
		t.Fatalf("bogus before error %+v", e)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails?after="+first+"&before="+second, key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("after+before: %d %s", rec.Code, rec.Body)
	}
}

func TestResendDomains(t *testing.T) {
	d := deps(testdb.New(t))
	d.LookupTXT = missingTXT
	_, _, key, err := d.Store.CreateProject(context.Background(), "resend-domains", "Resend", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
		"name": "resend.example.com", "region": "eu-west-1",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("resend create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Object  string `json:"object"`
		ID      string `json:"id"`
		Name    string `json:"name"`
		Status  string `json:"status"`
		Region  string `json:"region"`
		Records []struct {
			Record string `json:"record"`
			Name   string `json:"name"`
			Type   string `json:"type"`
			Status string `json:"status"`
			Value  string `json:"value"`
		} `json:"records"`
		Capabilities struct {
			Sending   string `json:"sending"`
			Receiving string `json:"receiving"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Object != "domain" || created.Name != "resend.example.com" || created.Status != "not_started" ||
		created.Region != "eu-west-1" || len(created.Records) != 3 || created.Capabilities.Sending != "enabled" || created.Capabilities.Receiving != "enabled" {
		t.Fatalf("created domain %+v", created)
	}
	for _, rec := range created.Records {
		if rec.Status != "not_started" || rec.Type != "TXT" {
			t.Fatalf("record %+v", rec)
		}
	}

	// GET runs a live DNS check for the records but keeps the stored domain
	// status: never verified stays not_started until POST .../verify.
	rec = jsonRequest(t, r, "GET", "/resend/domains/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend get domain: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Status  string `json:"status"`
		Records []struct {
			Status string `json:"status"`
		} `json:"records"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "not_started" || len(got.Records) != 3 {
		t.Fatalf("checked domain %+v", got)
	}
	for _, record := range got.Records {
		if record.Status != "pending" {
			t.Fatalf("record status %q, want pending", record.Status)
		}
	}

	rec = jsonRequest(t, r, "POST", "/resend/domains/"+created.ID+"/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend verify: %d %s", rec.Code, rec.Body)
	}
	var verified struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &verified); err != nil || verified.Status != "failed" {
		t.Fatalf("verify response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/resend/domains", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend list domains: %d %s", rec.Code, rec.Body)
	}
	var domains struct {
		Object string `json:"object"`
		Data   []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domains); err != nil {
		t.Fatal(err)
	}
	if domains.Object != "list" || len(domains.Data) != 1 || domains.Data[0].ID != created.ID || domains.Data[0].Status != "failed" {
		t.Fatalf("domain list %+v", domains)
	}

	rec = jsonRequest(t, r, "DELETE", "/resend/domains/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend delete domain: %d %s", rec.Code, rec.Body)
	}
	var del struct {
		Deleted bool `json:"deleted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &del); err != nil || !del.Deleted {
		t.Fatalf("delete response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/domains/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete: %d %s", rec.Code, rec.Body)
	}
}

func TestResendDomainUnsupportedOptions(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	for _, field := range []map[string]any{
		map[string]any{"tls": "enforced"},
		map[string]any{"custom_return_path": "bounce.example.com"},
		map[string]any{"tracking_subdomain": "track.example.com"},
	} {
		payload := map[string]any{"name": "x.example.com"}
		for k, v := range field {
			payload[k] = v
		}
		rec := jsonRequest(t, r, "POST", "/resend/domains", key, payload, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%v: %d %s", field, rec.Code, rec.Body)
		}
		e := resendErr(t, rec.Body.Bytes())
		if e.Name != "unsupported_option" {
			t.Fatalf("%v error %+v", field, e)
		}
	}
	// Resend-default values are accepted.
	rec := jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
		"name": "ok.example.com", "open_tracking": false, "click_tracking": false,
		"tls": "opportunistic", "capabilities": map[string]string{"sending": "enabled", "receiving": "disabled"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("defaults should be accepted: %d %s", rec.Code, rec.Body)
	}
	// Capabilities are honored and persisted onto the domain switches:
	// sending disabled + receiving enabled reads back the same way.
	rec = jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
		"name": "caps.example.com", "capabilities": map[string]string{"sending": "disabled", "receiving": "enabled"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("capabilities domain: %d %s", rec.Code, rec.Body)
	}
	var capsDomain struct {
		ID           string `json:"id"`
		Capabilities struct {
			Sending   string `json:"sending"`
			Receiving string `json:"receiving"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &capsDomain); err != nil {
		t.Fatal(err)
	}
	if capsDomain.Capabilities.Sending != "disabled" || capsDomain.Capabilities.Receiving != "enabled" {
		t.Fatalf("capabilities domain %+v", capsDomain)
	}
	rec = jsonRequest(t, r, "GET", "/resend/domains/"+capsDomain.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get capabilities domain: %d %s", rec.Code, rec.Body)
	}
	var reread struct {
		Capabilities struct {
			Sending   string `json:"sending"`
			Receiving string `json:"receiving"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reread); err != nil {
		t.Fatal(err)
	}
	if reread.Capabilities.Sending != "disabled" || reread.Capabilities.Receiving != "enabled" {
		t.Fatalf("reread capabilities %+v", reread.Capabilities)
	}
	// Both disabled and unknown capability values are rejected.
	for _, caps := range []map[string]string{
		{"sending": "disabled", "receiving": "disabled"},
		{"sending": "sometimes"},
	} {
		rec = jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
			"name": "bad-caps.example.com", "capabilities": caps,
		}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("capabilities %v: %d %s", caps, rec.Code, rec.Body)
		}
		if e := resendErr(t, rec.Body.Bytes()); e.Name != "invalid_request" {
			t.Fatalf("capabilities %v error %+v", caps, e)
		}
	}
	// Bad region.
	rec = jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{"name": "bad.example.com", "region": "mars-1"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad region: %d %s", rec.Code, rec.Body)
	}
}

func TestResendDomainTracking(t *testing.T) {
	d := deps(testdb.New(t))
	_, _, key, err := d.Store.CreateProject(context.Background(), "resend-tracking", "Resend", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	trackingOf := func(recBody []byte) (bool, bool) {
		var v struct {
			OpenTracking  bool `json:"open_tracking"`
			ClickTracking bool `json:"click_tracking"`
		}
		if err := json.Unmarshal(recBody, &v); err != nil {
			t.Fatal(err)
		}
		return v.OpenTracking, v.ClickTracking
	}

	// Both flags true on create turns the project switch on, and the
	// create response, a domain read, and the list all report it.
	rec := jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
		"name": "track.example.com", "open_tracking": true, "click_tracking": true,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("tracking domain: %d %s", rec.Code, rec.Body)
	}
	if o, c := trackingOf(rec.Body.Bytes()); !o || !c {
		t.Fatalf("create tracking %v/%v", o, c)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	if rec.Code != http.StatusOK || !mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingEnabled {
		t.Fatalf("project tracking after create: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/domains/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get tracking domain: %d %s", rec.Code, rec.Body)
	}
	if o, c := trackingOf(rec.Body.Bytes()); !o || !c {
		t.Fatalf("get tracking %v/%v", o, c)
	}
	rec = jsonRequest(t, r, "GET", "/resend/domains", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list domains: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			OpenTracking  bool `json:"open_tracking"`
			ClickTracking bool `json:"click_tracking"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || !list.Data[0].OpenTracking || !list.Data[0].ClickTracking {
		t.Fatalf("list tracking %+v", list)
	}

	// A single true flag also sets the switch (mismatch needs both sent);
	// explicit false pair turns it back off.
	rec = jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{
		"name": "off.example.com", "open_tracking": false, "click_tracking": false,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("tracking-off domain: %d %s", rec.Code, rec.Body)
	}
	if o, c := trackingOf(rec.Body.Bytes()); o || c {
		t.Fatalf("off tracking %v/%v", o, c)
	}
	rec = jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	if mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingEnabled {
		t.Fatalf("project tracking should be off: %s", rec.Body)
	}
}

func TestResendUpdateScheduledEmail(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	future := func(h int) string { return time.Now().Add(time.Duration(h) * time.Hour).UTC().Format(time.RFC3339) }

	scheduled := future(2)
	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com",
		"subject": "Later", "text": "hi", "scheduled_at": scheduled,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("scheduled send: %d %s", rec.Code, rec.Body)
	}
	id := sendResponseID(t, rec.Body.Bytes())

	next := future(3)
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+id, key, map[string]any{"scheduled_at": next}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reschedule: %d %s", rec.Code, rec.Body)
	}
	var updated struct {
		Object string `json:"object"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.Object != "email" || updated.ID != id {
		t.Fatalf("reschedule response %q (%v)", rec.Body, err)
	}

	rec = jsonRequest(t, r, "GET", "/resend/emails/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get rescheduled: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		LastEvent   string `json:"last_event"`
		ScheduledAt string `json:"scheduled_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantAt, _ := time.Parse(time.RFC3339, next)
	gotAt, err := time.Parse(time.RFC3339, got.ScheduledAt)
	if err != nil || got.LastEvent != "scheduled" || !gotAt.Equal(wantAt) {
		t.Fatalf("rescheduled email %+v (want scheduled_at %s)", got, next)
	}
	var auditDetail string
	if err := d.DB.QueryRow(context.Background(), `
		SELECT data->>'detail' FROM events WHERE subject_id = $1 AND type = 'email.scheduled' ORDER BY created_at DESC LIMIT 1`, id).Scan(&auditDetail); err != nil || auditDetail != "Rescheduled by the API" {
		t.Fatalf("reschedule audit event %q (%v)", auditDetail, err)
	}

	// Only a still-scheduled email can be rescheduled: queued, canceled and
	// unknown ids answer 409 or 404 in Resend's error envelope.
	rec = jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "billing@example.com", "to": "customer@example.com", "subject": "Now", "text": "hi",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("queued send: %d %s", rec.Code, rec.Body)
	}
	queuedID := sendResponseID(t, rec.Body.Bytes())
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+queuedID, key, map[string]any{"scheduled_at": future(4)}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("reschedule queued: %d %s", rec.Code, rec.Body)
	}
	if e := resendErr(t, rec.Body.Bytes()); e.Name != "email_not_scheduled" {
		t.Fatalf("reschedule queued error %+v", e)
	}
	rec = jsonRequest(t, r, "POST", "/resend/emails/"+id+"/cancel", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+id, key, map[string]any{"scheduled_at": future(5)}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("reschedule canceled: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/em_missing", key, map[string]any{"scheduled_at": future(5)}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reschedule missing: %d %s", rec.Code, rec.Body)
	}
	other := resendKey(t, d, apikey.Send)
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+queuedID, other, map[string]any{"scheduled_at": future(5)}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reschedule cross-project: %d %s", rec.Code, rec.Body)
	}

	for _, body := range []map[string]any{
		{},
		{"scheduled_at": "tomorrow"},
		{"scheduled_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
	} {
		rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+queuedID, key, body, nil)
		if rec.Code != http.StatusBadRequest || resendErr(t, rec.Body.Bytes()).Name != "invalid_request" {
			t.Fatalf("bad reschedule %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	readOnly := resendKey(t, d, apikey.Read)
	rec = jsonRequest(t, r, "PATCH", "/resend/emails/"+queuedID, readOnly, map[string]any{"scheduled_at": future(5)}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reschedule without send scope: %d %s", rec.Code, rec.Body)
	}
}

func TestResendUpdateDomain(t *testing.T) {
	d := deps(testdb.New(t))
	d.LookupTXT = missingTXT
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{"name": "update.example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("created domain %q", rec.Body)
	}
	domainCaps := func() (string, string) {
		t.Helper()
		res := jsonRequest(t, r, "GET", "/resend/domains/"+created.ID, key, nil, nil)
		if res.Code != http.StatusOK {
			t.Fatalf("get domain: %d %s", res.Code, res.Body)
		}
		var v struct {
			Capabilities struct {
				Sending   string `json:"sending"`
				Receiving string `json:"receiving"`
			} `json:"capabilities"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Capabilities.Sending, v.Capabilities.Receiving
	}

	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"capabilities": map[string]string{"sending": "disabled"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable sending: %d %s", rec.Code, rec.Body)
	}
	var updated struct {
		Object string `json:"object"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.Object != "domain" || updated.ID != created.ID {
		t.Fatalf("update response %q (%v)", rec.Body, err)
	}
	if s, rcv := domainCaps(); s != "disabled" || rcv != "enabled" {
		t.Fatalf("after disabling sending: %s/%s", s, rcv)
	}
	// Disabling the remaining switch is refused; the stored value stays as-is.
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"capabilities": map[string]string{"receiving": "disabled"},
	}, nil)
	if rec.Code != http.StatusBadRequest || resendErr(t, rec.Body.Bytes()).Name != "invalid_request" {
		t.Fatalf("disable both: %d %s", rec.Code, rec.Body)
	}
	if s, rcv := domainCaps(); s != "disabled" || rcv != "enabled" {
		t.Fatalf("switches changed after refused update: %s/%s", s, rcv)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"capabilities": map[string]string{"sending": "enabled", "receiving": "disabled"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("swap capabilities: %d %s", rec.Code, rec.Body)
	}
	if s, rcv := domainCaps(); s != "enabled" || rcv != "disabled" {
		t.Fatalf("after swap: %s/%s", s, rcv)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"capabilities": map[string]string{"receiving": "sometimes"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid capability: %d %s", rec.Code, rec.Body)
	}

	// open_tracking/click_tracking set the project's own switches.
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"open_tracking": true, "click_tracking": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tracking on: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	ts := mustJSON[trackingSettings](t, rec.Body.Bytes())
	if rec.Code != http.StatusOK || !ts.TrackingEnabled || !ts.TrackingOpen || !ts.TrackingClick {
		t.Fatalf("project tracking after patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{"open_tracking": false}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("open tracking off: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	ts = mustJSON[trackingSettings](t, rec.Body.Bytes())
	if rec.Code != http.StatusOK || !ts.TrackingEnabled || ts.TrackingOpen || !ts.TrackingClick {
		t.Fatalf("project tracking after disabling opens: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{"click_tracking": false}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("click tracking off: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/settings/tracking", key, nil, nil)
	if rec.Code != http.StatusOK || mustJSON[trackingSettings](t, rec.Body.Bytes()).TrackingEnabled {
		t.Fatalf("project tracking after disabling both: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, map[string]any{
		"tls": "opportunistic",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("opportunistic tls: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []map[string]any{
		{"tls": "enforced"},
		{"tracking_subdomain": "links.example.com"},
		{"custom_return_path": "bounce.example.com"},
	} {
		rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, key, body, nil)
		if rec.Code != http.StatusUnprocessableEntity || resendErr(t, rec.Body.Bytes()).Name != "unsupported_option" {
			t.Fatalf("unsupported %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/dom_missing", key, map[string]any{"open_tracking": true}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("update missing domain: %d %s", rec.Code, rec.Body)
	}
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "other-project", "Other", []apikey.Scope{apikey.DomainsWrite})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/domains/"+created.ID, otherKey, map[string]any{"open_tracking": true}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("update cross-project domain: %d %s", rec.Code, rec.Body)
	}
}

func TestResendAPIKeys(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/resend/api-keys", key, map[string]any{
		"name": "prod", "permission": "full_access",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Object string `json:"object"`
		ID     string `json:"id"`
		Token  string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Object != "api_key" || created.ID == "" || created.Token == "" {
		t.Fatalf("created key %+v", created)
	}

	rec = jsonRequest(t, r, "GET", "/resend/api-keys", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list keys: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Object string `json:"object"`
		Data   []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 2 { // projectAndKey's bootstrap key + prod
		t.Fatalf("keys %+v", list.Data)
	}

	// The new token works against /resend.
	rec = jsonRequest(t, r, "GET", "/resend/emails", created.Token, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("new key on resend list: %d %s", rec.Code, rec.Body)
	}

	// sending_access cannot list keys (needs admin) but can send.
	rec = jsonRequest(t, r, "POST", "/resend/api-keys", key, map[string]any{
		"name": "send-only", "permission": "sending_access",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create send-only key: %d %s", rec.Code, rec.Body)
	}
	var sendOnly struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sendOnly); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/resend/api-keys", sendOnly.Token, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-only key listing keys: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/emails", sendOnly.Token, map[string]any{
		"from": "a@example.com", "to": "b@example.com", "subject": "S", "text": "x",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send-only key sending: %d %s", rec.Code, rec.Body)
	}

	// Self-revoke is refused; revoke through the admin key works.
	rec = jsonRequest(t, r, "DELETE", "/resend/api-keys/"+created.ID, created.Token, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self revoke: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/api-keys/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails", created.Token, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key still works: %d %s", rec.Code, rec.Body)
	}
}

func TestResendRequiresAPIKey(t *testing.T) {
	d := deps(testdb.New(t))
	projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/emails", "", map[string]any{
		"from": "a@example.com", "to": "b@example.com", "subject": "S", "text": "x",
	}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body)
	}
	e := resendErr(t, rec.Body.Bytes())
	if e.StatusCode != 401 {
		t.Fatalf("unauthenticated error %+v", e)
	}
	// Herbad-shaped keys are rejected the same way /v1 rejects them.
	rec = jsonRequest(t, r, "GET", "/resend/emails", "not-a-key", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d %s", rec.Code, rec.Body)
	}
}

func TestResendBatchIdempotency(t *testing.T) {
	d := deps(testdb.New(t))
	key := resendKey(t, d, apikey.Send)
	r := New(d)
	payload := []map[string]any{
		{"from": "a@example.com", "to": "b@example.com", "subject": "One", "text": "1"},
		{"from": "a@example.com", "to": "c@example.com", "subject": "Two", "text": "2"},
	}
	headers := map[string]string{"Idempotency-Key": "batch-key-1"}
	first := jsonRequest(t, r, "POST", "/resend/emails/batch", key, payload, headers)
	second := jsonRequest(t, r, "POST", "/resend/emails/batch", key, payload, headers)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("batch sends: %d / %d", first.Code, second.Code)
	}
	var a, b struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &a); err != nil || json.Unmarshal(second.Body.Bytes(), &b) != nil {
		t.Fatal("bad batch response")
	}
	if len(a.Data) != 2 || len(b.Data) != 2 || a.Data[0].ID != b.Data[0].ID || a.Data[1].ID != b.Data[1].ID {
		t.Fatalf("batch retry produced different ids: %v vs %v", a.Data, b.Data)
	}
}

func TestResendBatchIdempotencySharesSingleSendNamespace(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	payload := map[string]any{"from": "a@example.com", "to": []string{"b@example.com"}, "subject": "Shared", "text": "body"}
	headers := map[string]string{"Idempotency-Key": "shared-batch-single-1"}

	// Batch first, then single /v1/emails with the same key and payload: replay.
	batch := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{payload}, headers)
	if batch.Code != http.StatusOK {
		t.Fatalf("batch send: %d %s", batch.Code, batch.Body)
	}
	var batchOut struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(batch.Body.Bytes(), &batchOut); err != nil || len(batchOut.Data) != 1 || batchOut.Data[0].ID == "" {
		t.Fatalf("batch response %q: %v", batch.Body, err)
	}
	single := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers)
	if single.Code != http.StatusOK {
		t.Fatalf("single replay: %d %s, want 200", single.Code, single.Body)
	}
	if got := sendResponseID(t, single.Body.Bytes()); got != batchOut.Data[0].ID {
		t.Fatalf("single replay id = %q, want batch id %q", got, batchOut.Data[0].ID)
	}
	if n := emailCount(t, d); n != 1 {
		t.Fatalf("emails after batch+single replay = %d, want 1", n)
	}

	// Single first, then batch with the same key and payload: replay.
	headers2 := map[string]string{"Idempotency-Key": "shared-batch-single-2"}
	single2 := jsonRequest(t, r, "POST", "/v1/emails", key, payload, headers2)
	if single2.Code != http.StatusAccepted {
		t.Fatalf("single send: %d %s", single2.Code, single2.Body)
	}
	singleID := sendResponseID(t, single2.Body.Bytes())
	batch2 := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{payload}, headers2)
	if batch2.Code != http.StatusOK {
		t.Fatalf("batch replay: %d %s", batch2.Code, batch2.Body)
	}
	if err := json.Unmarshal(batch2.Body.Bytes(), &batchOut); err != nil || len(batchOut.Data) != 1 || batchOut.Data[0].ID != singleID {
		t.Fatalf("batch replay %q, want id %q", batch2.Body, singleID)
	}
	if n := emailCount(t, d); n != 2 {
		t.Fatalf("emails after single+batch replay = %d, want 2", n)
	}

	// Different payload with the same key conflicts across routes.
	changed := map[string]any{"from": "a@example.com", "to": []string{"b@example.com"}, "subject": "Changed", "text": "body"}
	conflict := jsonRequest(t, r, "POST", "/v1/emails", key, changed, headers)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_conflict") {
		t.Fatalf("single conflict: %d %s", conflict.Code, conflict.Body)
	}
	batchConflict := jsonRequest(t, r, "POST", "/resend/emails/batch", key, []map[string]any{changed}, headers)
	if batchConflict.Code != http.StatusConflict || resendErr(t, batchConflict.Body.Bytes()).Name != "idempotency_conflict" {
		t.Fatalf("batch conflict: %d %s", batchConflict.Code, batchConflict.Body)
	}
	if n := emailCount(t, d); n != 2 {
		t.Fatalf("emails after conflicts = %d, want 2", n)
	}
}
