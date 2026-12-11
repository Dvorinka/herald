package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func pushInbound(t *testing.T, r http.Handler, key, messageID, subject string, malformed bool) string {
	t.Helper()
	to := "rcpt@example.com"
	if malformed {
		to = "not an address"
	}
	raw := []byte(fmt.Sprintf("From: sender@example.com\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s>\r\n\r\nbody\r\n", to, subject, messageID))
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push inbound %s: %d %s", messageID, rec.Code, rec.Body)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("push inbound response %q", rec.Body)
	}
	return accepted.ID
}

type bulkResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type bulkResponse struct {
	Matched     int          `json:"matched"`
	Reprocessed int          `json:"reprocessed"`
	Results     []bulkResult `json:"results"`
}

func callBulk(t *testing.T, r http.Handler, key string, body any) (*httptest.ResponseRecorder, bulkResponse) {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, body, nil)
	var out bulkResponse
	if rec.Code == http.StatusAccepted {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("bulk reprocess response %q: %v", rec.Body, err)
		}
	}
	return rec, out
}

func TestBulkReprocessInbound(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	valid1 := pushInbound(t, r, key, "bulk-valid-1@example.com", "Valid one", false)
	valid2 := pushInbound(t, r, key, "bulk-valid-2@example.com", "Valid two", false)
	broken := pushInbound(t, r, key, "bulk-broken@example.com", "Broken", true)
	pushInbound(t, r, otherKey, "bulk-other@example.com", "Other broken", true)

	bad := jsonRequest(t, r, "POST", "/v1/inbound/reprocess", key, map[string]any{"status": "bogus"}, nil)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), `"code":"invalid_filter"`) {
		t.Fatalf("invalid status: %d %s", bad.Code, bad.Body)
	}

	readKeyRec := jsonRequest(t, r, "POST", "/v1/api-keys", key, map[string]any{"name": "reader", "scopes": []string{"read"}}, nil)
	if readKeyRec.Code != http.StatusCreated {
		t.Fatalf("create read key: %d %s", readKeyRec.Code, readKeyRec.Body)
	}
	var readKey struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(readKeyRec.Body.Bytes(), &readKey); err != nil || readKey.Key == "" {
		t.Fatalf("read key response %q", readKeyRec.Body)
	}
	forbidden, _ := callBulk(t, r, readKey.Key, map[string]any{"status": "failed"})
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("read-scope bulk reprocess: %d %s, want 403", forbidden.Code, forbidden.Body)
	}

	// Default filter is failed; the other project's broken message is not matched.
	def, out := callBulk(t, r, key, map[string]any{})
	if def.Code != http.StatusAccepted {
		t.Fatalf("default bulk: %d %s", def.Code, def.Body)
	}
	if out.Matched != 1 || out.Reprocessed != 1 || len(out.Results) != 1 || out.Results[0].ID != broken || out.Results[0].Status != "failed" {
		t.Fatalf("default bulk = %+v, want matched/reprocessed 1 for the broken message, still failed", out)
	}

	parsed, out := callBulk(t, r, key, map[string]any{"status": "parsed"})
	if parsed.Code != http.StatusAccepted {
		t.Fatalf("parsed bulk: %d %s", parsed.Code, parsed.Body)
	}
	if out.Matched != 2 || out.Reprocessed != 2 || len(out.Results) != 2 ||
		out.Results[0].ID != valid1 || out.Results[1].ID != valid2 ||
		out.Results[0].Status != "parsed" || out.Results[1].Status != "parsed" {
		t.Fatalf("parsed bulk = %+v, want oldest-first %s then %s, both parsed", out, valid1, valid2)
	}

	empty, out := callBulk(t, r, key, map[string]any{"status": "routed"})
	if empty.Code != http.StatusAccepted || out.Matched != 0 || out.Reprocessed != 0 || len(out.Results) != 0 {
		t.Fatalf("routed bulk: %d %+v, want matched/reprocessed 0", empty.Code, out)
	}
	if !strings.Contains(empty.Body.String(), `"results":[]`) {
		t.Fatalf("routed bulk body %q, want empty results array, not null", empty.Body)
	}
}

func TestBulkReprocessInboundCap(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	ids := []string{}
	for i := range 101 {
		ids = append(ids, pushInbound(t, r, key, fmt.Sprintf("bulk-cap-%d@example.com", i), fmt.Sprintf("Cap %d", i), false))
	}

	first, out := callBulk(t, r, key, map[string]any{"status": "parsed"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("first capped bulk: %d %s", first.Code, first.Body)
	}
	if out.Matched != 101 || out.Reprocessed != 100 || len(out.Results) != 100 {
		t.Fatalf("first capped bulk = matched %d reprocessed %d results %d, want 101/100/100", out.Matched, out.Reprocessed, len(out.Results))
	}
	for i, res := range out.Results {
		if res.ID != ids[i] {
			t.Fatalf("first capped bulk results[%d] = %s, want oldest-first %s", i, res.ID, ids[i])
		}
	}

	// Reprocessing a parsed message leaves it parsed, so a repeat call
	// matches the same set again; with a parser fix in between, the ones
	// whose status changed would drop out of the next call's matched set.
	second, out := callBulk(t, r, key, map[string]any{"status": "parsed"})
	if second.Code != http.StatusAccepted {
		t.Fatalf("second capped bulk: %d %s", second.Code, second.Body)
	}
	if out.Matched != 101 || out.Reprocessed != 100 || len(out.Results) != 100 || out.Results[0].ID != ids[0] {
		t.Fatalf("second capped bulk = matched %d reprocessed %d, want 101/100 starting at %s", out.Matched, out.Reprocessed, ids[0])
	}
}
