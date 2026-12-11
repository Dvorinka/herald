package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func listIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list json: %v (%s)", err, rec.Body)
	}
	ids := make([]string, 0, len(list.Data))
	for _, row := range list.Data {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestListEmailsSearchesProviderMessageID(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	id := sendListedEmail(t, r, key, "jordan.lee@example.com", "Palette bait", nil)
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET provider_message_id = 'ses-0102018cPALETTE99' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	got := listIDs(t, jsonRequest(t, r, "GET", "/v1/emails?q=PALETTE99", key, nil, nil))
	if len(got) != 1 || got[0] != id {
		t.Fatalf("q=provider id rows %v, want [%s]", got, id)
	}
	if got := listIDs(t, jsonRequest(t, r, "GET", "/v1/emails?q=absent-provider", key, nil, nil)); len(got) != 0 {
		t.Fatalf("q=absent rows %v, want none", got)
	}
}

func TestListInboundSearchesMessageIDAndSuppressionsSearchAddress(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Palette bait\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <palette-search@example.com>\r\n\r\nbody\r\n")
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
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("accept response %q", rec.Body)
	}

	for _, q := range []string{"palette-search@example.com", "sender@example.com", accepted.ID} {
		got := listIDs(t, jsonRequest(t, r, "GET", "/v1/inbound?q="+q, key, nil, nil))
		if len(got) != 1 || got[0] != accepted.ID {
			t.Fatalf("inbound q=%s rows %v, want [%s]", q, got, accepted.ID)
		}
	}
	if got := listIDs(t, jsonRequest(t, r, "GET", "/v1/inbound?q=absent-sender", key, nil, nil)); len(got) != 0 {
		t.Fatalf("inbound q=absent rows %v, want none", got)
	}

	created := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "bounce", "address": "blocked.palette@example.com", "reason": "hard bounce at provider",
	}, nil)
	if created.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", created.Code, created.Body)
	}
	for _, q := range []string{"blocked.palette@", "hard+bounce"} {
		got := listIDs(t, jsonRequest(t, r, "GET", "/v1/suppressions?q="+q, key, nil, nil))
		if len(got) != 1 {
			t.Fatalf("suppressions q=%s rows %v, want one", q, got)
		}
	}
	if got := listIDs(t, jsonRequest(t, r, "GET", "/v1/suppressions?q=absent", key, nil, nil)); len(got) != 0 {
		t.Fatalf("suppressions q=absent rows %v, want none", got)
	}
}
