package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func jsonRequest(t *testing.T, h http.Handler, method, path, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// ensureTestDomain inserts a verified sending domain for fixtures that do
// not exercise the domain lifecycle. It is direct SQL so creating a project
// fixture adds no domain.created event to tests that count events.
func ensureTestDomain(t *testing.T, d Deps, projectID, name string) {
	t.Helper()
	_, err := d.DB.Exec(context.Background(), `
		INSERT INTO domains (id, project_id, name, status, dkim_private_encrypted, dkim_public_key)
		VALUES ($1, $2, $3, 'verified', '\x00'::bytea, 'test-public-key')
		ON CONFLICT DO NOTHING`,
		"dom_test_"+projectID+"_"+strings.ReplaceAll(name, ".", "_"), projectID, name)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.DB.Exec(context.Background(), `
		UPDATE domains SET status = 'verified', sending = true
		WHERE project_id = $1 AND name = $2`, projectID, name)
	if err != nil {
		t.Fatal(err)
	}
}

func projectIDBySlug(t *testing.T, d Deps, slug string) string {
	t.Helper()
	var id string
	if err := d.DB.QueryRow(context.Background(), `SELECT id FROM projects WHERE slug = $1`, slug).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func projectAndKey(t *testing.T, d Deps) string {
	t.Helper()
	proj, _, key, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	return key
}

func TestSendIdempotency(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"customer@example.com"},
		"subject": "Hello", "text": "body",
	}
	first := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "invoice-1"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("first send: %d %s", first.Code, first.Body)
	}
	second := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "invoice-1"})
	if second.Code != http.StatusOK {
		t.Fatalf("repeat send: %d %s", second.Code, second.Body)
	}
	var a, b struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &a); err != nil || json.Unmarshal(second.Body.Bytes(), &b) != nil {
		t.Fatal("bad send response")
	}
	if a.ID == "" || a.ID != b.ID {
		t.Fatalf("idempotent repeat ids %q and %q", a.ID, b.ID)
	}
	payload["subject"] = "Different"
	conflict := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "invoice-1"})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("changed payload with same key: %d %s", conflict.Code, conflict.Body)
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("emails stored=%d, want 1", count)
	}
}

func TestSendWithOnlySuppressedRecipientsIsTerminal(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	suppression := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "manual", "address": "blocked@example.com", "reason": "test",
	}, nil)
	if suppression.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", suppression.Code, suppression.Body)
	}

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"blocked@example.com"},
		"subject": "Do not send", "text": "body",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("suppressed send: %d %s", rec.Code, rec.Body)
	}
	var body struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ID == "" {
		t.Fatalf("bad suppressed send response %q", rec.Body)
	}
	if body.Status != "suppressed" {
		t.Fatalf("status=%s, want suppressed", body.Status)
	}

	var recipients, queuedEvents, suppressedEvents int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM email_recipients WHERE email_id = $1`, body.ID).Scan(&recipients); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.queued'`, body.ID).Scan(&queuedEvents); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppressed'`, body.ID).Scan(&suppressedEvents); err != nil {
		t.Fatal(err)
	}
	if recipients != 0 || queuedEvents != 0 || suppressedEvents == 0 {
		t.Fatalf("recipients=%d queued events=%d suppressed events=%d; want 0/0/at least one", recipients, queuedEvents, suppressedEvents)
	}
}

func sameInstant(got, want string) bool {
	g, err := time.Parse(time.RFC3339, got)
	if err != nil {
		return false
	}
	w, err := time.Parse(time.RFC3339, want)
	return err == nil && g.Equal(w)
}

func TestListEventsIsProjectScopedAndOrdered(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()
	_, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	send := func(idem string) string {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
			"from": "Sender <sender@example.com>", "to": []string{"customer@example.com"},
			"subject": "Event list", "text": "body",
		}, map[string]string{"Idempotency-Key": idem})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("send: %d %s", rec.Code, rec.Body)
		}
		var accepted struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
			t.Fatalf("bad send response %q", rec.Body)
		}
		return accepted.ID
	}
	firstID := send("events-first")
	secondID := send("events-second")

	type eventList struct {
		Data []struct {
			ID       string  `json:"id"`
			Type     string  `json:"type"`
			Subject  string  `json:"subject_id"`
			Detail   *string `json:"detail"`
			Response *string `json:"response"`
		} `json:"data"`
	}
	getEvents := func(path, token string) eventList {
		t.Helper()
		rec := jsonRequest(t, r, "GET", path, token, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		var body eventList
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("events json: %v", err)
		}
		return body
	}

	subject := getEvents("/v1/events?subject_id="+firstID, key)
	if len(subject.Data) != 1 || subject.Data[0].Type != "email.queued" || subject.Data[0].Subject != firstID {
		t.Fatalf("subject events %+v, want the first email's queued event", subject.Data)
	}
	if subject.Data[0].Detail == nil || *subject.Data[0].Detail == "" {
		t.Fatalf("queued event lacks public detail: %+v", subject.Data[0])
	}

	crossProject := getEvents("/v1/events?subject_id="+firstID, otherKey)
	if len(crossProject.Data) != 0 {
		t.Fatalf("another project can read subject events: %+v", crossProject.Data)
	}

	all := getEvents("/v1/events?limit=10", key)
	if len(all.Data) != 3 || all.Data[0].Subject != secondID || all.Data[1].Subject != firstID || all.Data[2].Type != "project.created" {
		t.Fatalf("project events %+v, want newest send first and the project's creation last", all.Data)
	}

	prefix := getEvents("/v1/events?type=email.*&limit=10", key)
	if len(prefix.Data) != 2 {
		t.Fatalf("type=email.* events %+v, want both queued events", prefix.Data)
	}
	for _, e := range prefix.Data {
		if !strings.HasPrefix(e.Type, "email.") {
			t.Fatalf("type=email.* leaked %q", e.Type)
		}
	}
	exact := getEvents("/v1/events?type=email.queued&limit=10", key)
	if len(exact.Data) != 2 {
		t.Fatalf("type=email.queued events %+v, want both sends", exact.Data)
	}
	none := getEvents("/v1/events?type=inbound.*&limit=10", key)
	if len(none.Data) != 0 {
		t.Fatalf("type=inbound.* events %+v, want none in this project yet", none.Data)
	}
}

func TestInboundRawRoundTripAndDuplicate(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: Sender <sender@example.com>\r\nTo: First <first@example.com>, second@example.com\r\nCc: copy@example.com\r\nSubject: Round trip\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <roundtrip@example.com>\r\nIn-Reply-To: <root@example.com>\r\n\r\nbody bytes \x01\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" || accepted.Duplicate {
		t.Fatalf("accept response %q", rec.Body)
	}

	get := httptest.NewRequest("GET", "/v1/inbound/"+accepted.ID+"/raw", nil)
	get.Header.Set("Authorization", "Bearer "+key)
	got := httptest.NewRecorder()
	r.ServeHTTP(got, get)
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), raw) {
		t.Fatalf("raw round trip: status=%d equal=%v", got.Code, bytes.Equal(got.Body.Bytes(), raw))
	}

	detailRec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("inbound detail: %d %s", detailRec.Code, detailRec.Body)
	}
	var detail struct {
		To         []string `json:"to"`
		Cc         []string `json:"cc"`
		Recipients []string `json:"recipients"`
		Date       *string  `json:"date"`
		InReplyTo  string   `json:"in_reply_to"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("inbound detail json: %v", err)
	}
	if len(detail.To) != 2 || detail.To[0] != "first@example.com" || detail.To[1] != "second@example.com" || len(detail.Cc) != 1 || detail.Cc[0] != "copy@example.com" {
		t.Fatalf("structured header recipients %+v", detail)
	}
	if len(detail.Recipients) != 1 || detail.Recipients[0] != "rcpt@example.com" || detail.Date == nil || !sameInstant(*detail.Date, "2026-12-09T10:00:00Z") || detail.InReplyTo != "<root@example.com>" {
		t.Fatalf("inbound metadata %+v", detail)
	}

	post := func(message []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(message))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	var duplicate struct {
		ID          string `json:"id"`
		Duplicate   bool   `json:"duplicate"`
		DuplicateOf string `json:"duplicate_of"`
	}
	rec2 := post(raw)
	if err := json.Unmarshal(rec2.Body.Bytes(), &duplicate); err != nil || duplicate.ID != accepted.ID || !duplicate.Duplicate || duplicate.DuplicateOf != "" {
		t.Fatalf("byte-identical duplicate response %q", rec2.Body)
	}

	shiftedCopy := append([]byte("Return-Path: <sender@example.com>\r\nReceived: from mx.example.net by mail.example.com\r\n\twith esmtp id abc123\r\nAuthentication-Results: mx.example.net; spf=pass\r\n"), raw...)
	rec3 := post(shiftedCopy)
	if err := json.Unmarshal(rec3.Body.Bytes(), &duplicate); err != nil || duplicate.ID == "" || duplicate.ID == accepted.ID || !duplicate.Duplicate || duplicate.DuplicateOf != accepted.ID {
		t.Fatalf("shifted duplicate response %q", rec3.Body)
	}
	shiftedCopyID := duplicate.ID
	shiftedRaw := httptest.NewRecorder()
	getShiftedRaw := httptest.NewRequest("GET", "/v1/inbound/"+duplicate.ID+"/raw", nil)
	getShiftedRaw.Header.Set("Authorization", "Bearer "+key)
	r.ServeHTTP(shiftedRaw, getShiftedRaw)
	if shiftedRaw.Code != http.StatusOK || !bytes.Equal(shiftedRaw.Body.Bytes(), shiftedCopy) {
		t.Fatalf("shifted duplicate raw round trip: status=%d equal=%v", shiftedRaw.Code, bytes.Equal(shiftedRaw.Body.Bytes(), shiftedCopy))
	}
	shiftedDetailRec := jsonRequest(t, r, "GET", "/v1/inbound/"+duplicate.ID, key, nil, nil)
	var shiftedDetail struct {
		Status      string `json:"status"`
		DuplicateOf string `json:"duplicate_of"`
	}
	if err := json.Unmarshal(shiftedDetailRec.Body.Bytes(), &shiftedDetail); err != nil || shiftedDetail.Status != "duplicate" || shiftedDetail.DuplicateOf != accepted.ID {
		t.Fatalf("shifted duplicate detail %q", shiftedDetailRec.Body)
	}

	rec4 := post(shiftedCopy)
	if err := json.Unmarshal(rec4.Body.Bytes(), &duplicate); err != nil || duplicate.ID != shiftedCopyID || !duplicate.Duplicate || duplicate.DuplicateOf != accepted.ID {
		t.Fatalf("byte-identical shifted retry response %q", rec4.Body)
	}

	distinctContent := bytes.Replace(raw, []byte("Subject: Round trip"), []byte("Subject: Attacker controlled distinct content"), 1)
	rec5 := post(distinctContent)
	if err := json.Unmarshal(rec5.Body.Bytes(), &duplicate); err != nil || duplicate.ID == "" || duplicate.ID == accepted.ID || duplicate.Duplicate {
		t.Fatalf("distinct same-message-id response %q", rec5.Body)
	}
	distinctID := duplicate.ID
	distinctRaw := httptest.NewRecorder()
	getDistinctRaw := httptest.NewRequest("GET", "/v1/inbound/"+distinctID+"/raw", nil)
	getDistinctRaw.Header.Set("Authorization", "Bearer "+key)
	r.ServeHTTP(distinctRaw, getDistinctRaw)
	if distinctRaw.Code != http.StatusOK || !bytes.Equal(distinctRaw.Body.Bytes(), distinctContent) {
		t.Fatalf("distinct content raw round trip: status=%d equal=%v", distinctRaw.Code, bytes.Equal(distinctRaw.Body.Bytes(), distinctContent))
	}

	reprocessDuplicate := jsonRequest(t, r, "POST", "/v1/inbound/"+shiftedCopyID+"/reprocess", key, nil, nil)
	if reprocessDuplicate.Code != http.StatusAccepted || !strings.Contains(reprocessDuplicate.Body.String(), `"status":"duplicate"`) {
		t.Fatalf("reprocess duplicate copy: %d %s", reprocessDuplicate.Code, reprocessDuplicate.Body)
	}

	var stored, storedEvents, receivedEvents, sourcedReceivedEvents, duplicateEvents int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM inbound_messages`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'inbound.stored'`).Scan(&storedEvents); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'inbound.received'`).Scan(&receivedEvents); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'inbound.received' AND data->>'source' = 'push'`).Scan(&sourcedReceivedEvents); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'inbound.duplicate'`).Scan(&duplicateEvents); err != nil {
		t.Fatal(err)
	}
	if stored != 3 || storedEvents != 3 || receivedEvents != 2 || sourcedReceivedEvents != 2 || duplicateEvents != 1 {
		t.Fatalf("stored=%d stored events=%d received events=%d sourced=%d duplicate events=%d; want 3/3/2/2/1", stored, storedEvents, receivedEvents, sourcedReceivedEvents, duplicateEvents)
	}
}

func TestInboundParseFailureEventContract(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: sender@example.com\r\nTo: not an address\r\nMessage-ID: <bad-to@example.com>\r\n\r\nbody\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("malformed inbound accept: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("malformed inbound response %q", rec.Body)
	}

	detail := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"status":"failed"`) {
		t.Fatalf("malformed inbound detail: %d %s", detail.Code, detail.Body)
	}
	for range 2 {
		reprocessed := jsonRequest(t, r, "POST", "/v1/inbound/"+accepted.ID+"/reprocess", key, nil, nil)
		if reprocessed.Code != http.StatusAccepted || !strings.Contains(reprocessed.Body.String(), `"status":"failed"`) {
			t.Fatalf("malformed inbound reprocess: %d %s", reprocessed.Code, reprocessed.Body)
		}
	}

	rows, err := d.DB.Query(context.Background(), `SELECT type, data->>'source', COALESCE(data->>'response', '') FROM events WHERE subject_id = $1 ORDER BY seq`, accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var types, sources, responses []string
	for rows.Next() {
		var typ, source, response string
		if err := rows.Scan(&typ, &source, &response); err != nil {
			t.Fatal(err)
		}
		types = append(types, typ)
		sources = append(sources, source)
		responses = append(responses, response)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(types) != 2 || types[0] != "inbound.stored" || types[1] != "inbound.failed" {
		t.Fatalf("event types %v, want [inbound.stored inbound.failed]", types)
	}
	if len(sources) != 2 || sources[0] != "push" || sources[1] != "push" {
		t.Fatalf("event sources %v, want push on both events", sources)
	}
	if len(responses) != 2 || responses[0] != "" || !strings.Contains(responses[1], "To header") {
		t.Fatalf("event responses %v, want the parse error on inbound.failed", responses)
	}
	var wrongNames int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type IN ('inbound.parse_failed', 'inbound.received')`, accepted.ID).Scan(&wrongNames); err != nil {
		t.Fatal(err)
	}
	if wrongNames != 0 {
		t.Fatalf("parse failure wrote inbound.received or inbound.parse_failed events: %d", wrongNames)
	}
}

func TestInboundRejectsTooManyRecipients(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: sender@example.com\r\nTo: rcpt@example.com\r\n\r\nbody\r\n")
	recipients := strings.Repeat("rcpt@example.com,", 100) + "rcpt@example.com"
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", recipients)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_recipient") {
		t.Fatalf("101 recipients: %d %s", rec.Code, rec.Body)
	}
}

func TestInboundHonoursConfiguredSizeLimit(t *testing.T) {
	d := deps(testdb.New(t))
	d.InboundMaxBytes = 32
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: sender@example.com\r\nTo: rcpt@example.com\r\n\r\nthis is over thirty-two bytes\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-limit inbound: %d %s", rec.Code, rec.Body)
	}
}

func TestWebhookEndpointUpdateAndSecretRotation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{"url": "http://8.8.8.8/hook", "events": []string{"email.*"}, "description": strings.Repeat("d", 1025)}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("overlong create description: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{"url": "http://8.8.8.8/hook", "events": []string{"email.*"}, "description": "first"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook endpoint: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" || created.Secret == "" {
		t.Fatalf("create response %q", rec.Body)
	}

	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("empty patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{"url": "http://127.0.0.1/hook"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_webhook_url") {
		t.Fatalf("private patch url: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{"events": []string{"no.such.event"}}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_event_filter") {
		t.Fatalf("bad event filter patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{"description": strings.Repeat("d", 1025)}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("overlong description patch: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{
		"url": "http://9.9.9.9/hooks/inbound", "events": []string{"inbound.*", "webhook.endpoint_disabled"}, "description": "inbound hooks",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch webhook endpoint: %d %s", rec.Code, rec.Body)
	}
	var patched struct {
		URL         string   `json:"url"`
		Events      []string `json:"events"`
		Description string   `json:"description"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.URL != "http://9.9.9.9/hooks/inbound" || patched.Description != "inbound hooks" || len(patched.Events) != 2 || patched.Events[0] != "inbound.*" {
		t.Fatalf("patched endpoint %+v", patched)
	}

	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints/"+created.ID+"/rotate-secret", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate webhook secret: %d %s", rec.Code, rec.Body)
	}
	var rotated struct {
		Secret           string `json:"secret"`
		OldSecretExpires string `json:"old_secret_expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Secret == "" || rotated.Secret == created.Secret || rotated.OldSecretExpires == "" {
		t.Fatalf("rotation response %q", rec.Body)
	}
	expires, err := time.Parse(time.RFC3339, rotated.OldSecretExpires)
	if err != nil || time.Until(expires) < 23*time.Hour || time.Until(expires) > 24*time.Hour {
		t.Fatalf("old secret expiry %q does not bound the 24h grace", rotated.OldSecretExpires)
	}

	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), created.Secret) || strings.Contains(rec.Body.String(), rotated.Secret) {
		t.Fatalf("get after rotation exposes a secret or failed: %d %s", rec.Code, rec.Body)
	}
	var currentSecret, previousSecret []byte
	if err := d.DB.QueryRow(context.Background(), `SELECT secret_encrypted FROM webhook_endpoints WHERE id = $1`, created.ID).Scan(&currentSecret); err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT secret_encrypted FROM webhook_endpoint_previous_secrets WHERE endpoint_id = $1`, created.ID).Scan(&previousSecret); err != nil {
		t.Fatal(err)
	}
	if string(currentSecret) == rotated.Secret || string(previousSecret) == created.Secret {
		t.Fatal("webhook secrets are stored in plaintext")
	}
}

func TestManagementEndpoints(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/api-keys", key, map[string]any{"name": "sender", "scopes": []string{"send"}}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create api key: %d %s", rec.Code, rec.Body)
	}
	var createdKey struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdKey); err != nil || createdKey.ID == "" || len(createdKey.Key) < 8 || createdKey.Key[:4] != "hk_l" {
		t.Fatalf("create api key response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/api-keys", key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), createdKey.Key) {
		t.Fatalf("list api keys exposes secret or failed: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/api-keys/"+createdKey.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke api key: %d %s", rec.Code, rec.Body)
	}

	suppression := map[string]any{"type": "manual", "address": "bad@example.com", "reason": "test"}
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, suppression, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", rec.Code, rec.Body)
	}
	var sup struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sup)
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, suppression, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate suppression: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/suppressions/"+sup.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete suppression: %d %s", rec.Code, rec.Body)
	}

	for _, badURL := range []string{"http://127.0.0.1/hook", "http://169.254.169.254/latest/meta-data", "http://10.0.0.8/hook"} {
		rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{"url": badURL, "events": []string{"email.*"}}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_webhook_url") {
			t.Fatalf("private webhook URL %s: %d %s", badURL, rec.Code, rec.Body)
		}
	}

	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{"url": "http://8.8.8.8/hook", "events": []string{"email.*"}}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook endpoint: %d %s", rec.Code, rec.Body)
	}
	var ep struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ep); err != nil || ep.ID == "" || !strings.HasPrefix(ep.Secret, "whsec_") {
		t.Fatalf("webhook endpoint response %q", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+ep.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), ep.Secret) {
		t.Fatalf("get webhook endpoint exposes secret or failed: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints/"+ep.ID+"/test", key, nil, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test webhook endpoint: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/webhook-endpoints/"+ep.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete webhook endpoint: %d %s", rec.Code, rec.Body)
	}
}
