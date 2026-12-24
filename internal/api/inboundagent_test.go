package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type longPollResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
	NextCursor   string         `json:"next_cursor"`
	StatusCounts map[string]int `json:"status_counts"`
}

func rawInbound(from, to, subject, msgID, body string) []byte {
	return []byte("From: " + from + "\r\nTo: " + to + "\r\nSubject: " + subject +
		"\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <" + msgID + ">\r\n\r\n" + body + "\r\n")
}

func TestInboundLongPoll(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	bearer := map[string]string{"Authorization": "Bearer " + key}

	// Existing matches answer immediately even with wait set.
	existing := pushInboundForFilter(t, r, key, "billing@in.acme.test",
		rawInbound("sender@example.net", "billing@in.acme.test", "Already here", "poll-existing@example.net", "one"))
	start := time.Now()
	rec := jsonRequest(t, r, "GET", "/v1/inbound?to=billing@in.acme.test&wait=5", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("existing wait=5: %d %s", rec.Code, rec.Body)
	}
	var immediate longPollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &immediate); err != nil || len(immediate.Data) != 1 || immediate.Data[0].ID != existing {
		t.Fatalf("existing wait=5 body %s err %v", rec.Body, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("existing match took %v, want immediate", elapsed)
	}

	// Invalid wait values answer 400 invalid_filter.
	for _, bad := range []string{"-1", "31", "abc", "1.5", ""} {
		rec, body := do(t, r, "GET", "/v1/inbound?wait="+bad, bearer)
		if rec.Code != http.StatusBadRequest || body.Error.Code != "invalid_filter" {
			t.Fatalf("wait=%q: %d %q, want 400 invalid_filter", bad, rec.Code, body.Error.Code)
		}
	}

	// A filter with no matches holds for the wait and returns the empty page.
	start = time.Now()
	rec = jsonRequest(t, r, "GET", "/v1/inbound?to=nobody@in.acme.test&wait=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("timeout wait=1: %d %s", rec.Code, rec.Body)
	}
	var timedOut longPollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &timedOut); err != nil || len(timedOut.Data) != 0 {
		t.Fatalf("timeout body %s err %v", rec.Body, err)
	}
	if elapsed := time.Since(start); elapsed < 850*time.Millisecond {
		t.Fatalf("wait=1 returned after %v, want about 1s", elapsed)
	}

	// A wait wakes as soon as a matching message lands, while a non-matching
	// existing message does not satisfy it.
	req := httptest.NewRequest("GET", "/v1/inbound?to=agent@in.acme.test&wait=5", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	lpRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(lpRec, req)
		close(done)
	}()
	select {
	case <-done:
		t.Fatalf("long-poll returned before its message arrived: %d %s", lpRec.Code, lpRec.Body.String())
	case <-time.After(250 * time.Millisecond):
	}
	pushed := pushInboundForFilter(t, r, key, "agent@in.acme.test",
		rawInbound("sender@example.net", "agent@in.acme.test", "Confirmation code", "poll-agent@example.net", "code 1234"))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("long-poll did not wake for %s", pushed)
	}
	if lpRec.Code != http.StatusOK {
		t.Fatalf("woken long-poll: %d %s", lpRec.Code, lpRec.Body.String())
	}
	var woke longPollResponse
	if err := json.Unmarshal(lpRec.Body.Bytes(), &woke); err != nil || len(woke.Data) != 1 || woke.Data[0].ID != pushed {
		t.Fatalf("woken long-poll body %s err %v", lpRec.Body.String(), err)
	}
}

type inboundAddressExpiryBody struct {
	ID        string  `json:"id"`
	Address   string  `json:"address"`
	ExpiresAt *string `json:"expires_at"`
	Expired   bool    `json:"expired"`
}

func TestInboundAddressExpiryAndAgentInbox(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pub := "public-key"
	if _, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreateDomain(ctx, proj.ID, "off.example", nil, nil, nil, []byte("sealed"), &pub); err != nil {
		t.Fatal(err)
	}
	// Make off.example non-receiving.
	if err := d.DB.QueryRow(ctx, `UPDATE domains SET receiving = false WHERE project_id = $1 AND name = 'off.example' RETURNING id`, proj.ID).Scan(new(string)); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	create := func(body map[string]any) (*httptest.ResponseRecorder, inboundAddressExpiryBody) {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/inbound-addresses", key, body, nil)
		var out inboundAddressExpiryBody
		if rec.Code == http.StatusCreated {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode address: %v (%s)", err, rec.Body)
			}
		}
		return rec, out
	}

	// Explicit expiry in seconds and via absolute timestamp.
	rec, temp := create(map[string]any{"address": "temp@Example.COM", "expires_in": 60})
	if rec.Code != http.StatusCreated || temp.Address != "temp@example.com" || temp.ExpiresAt == nil || temp.Expired {
		t.Fatalf("expiring address: %d %+v", rec.Code, temp)
	}
	expires, err := time.Parse(time.RFC3339, *temp.ExpiresAt)
	if err != nil || time.Until(expires) < 45*time.Second || time.Until(expires) > 75*time.Second {
		t.Fatalf("expires_at %v err %v, want ~60s", temp.ExpiresAt, err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/"+temp.ID, key, nil, nil)
	var got inboundAddressExpiryBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.ExpiresAt == nil {
		t.Fatalf("get expiring address: %d %s %+v", rec.Code, rec.Body, got)
	}

	at := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	rec, abs := create(map[string]any{"address": "abs@example.com", "expires_at": at})
	if rec.Code != http.StatusCreated || abs.ExpiresAt == nil {
		t.Fatalf("absolute expiry: %d %+v", rec.Code, abs)
	}
	gotAbs, _ := time.Parse(time.RFC3339, *abs.ExpiresAt)
	if gotAbs.Sub(time.Now().UTC()) < 90*time.Minute || gotAbs.Sub(time.Now().UTC()) > 150*time.Minute {
		t.Fatalf("absolute expiry %v, want ~2h", gotAbs)
	}

	// Generated agent inbox addresses are random, on the receiving domain,
	// and default to a one-hour expiry.
	rec, inbox1 := create(map[string]any{"domain": "Example.COM"})
	rec2, inbox2 := create(map[string]any{"domain": "example.com", "expires_in": 120})
	if rec.Code != http.StatusCreated || rec2.Code != http.StatusCreated {
		t.Fatalf("generated inbox: %d %s / %d %s", rec.Code, rec.Body, rec2.Code, rec2.Body)
	}
	agentRE := regexp.MustCompile(`^agent-[0-9a-f]{20}@example\.com$`)
	if !agentRE.MatchString(inbox1.Address) || !agentRE.MatchString(inbox2.Address) || inbox1.Address == inbox2.Address {
		t.Fatalf("generated addresses %q %q", inbox1.Address, inbox2.Address)
	}
	if inbox1.ExpiresAt == nil || inbox2.ExpiresAt == nil {
		t.Fatalf("generated inboxes lack expiry: %+v %+v", inbox1, inbox2)
	}
	firstExpiry, _ := time.Parse(time.RFC3339, *inbox1.ExpiresAt)
	if time.Until(firstExpiry) < 50*time.Minute || time.Until(firstExpiry) > 70*time.Minute {
		t.Fatalf("default inbox expiry %v, want ~1h", firstExpiry)
	}
	secondExpiry, _ := time.Parse(time.RFC3339, *inbox2.ExpiresAt)
	if time.Until(secondExpiry) < 90*time.Second || time.Until(secondExpiry) > 150*time.Second {
		t.Fatalf("custom inbox expiry %v, want ~120s", secondExpiry)
	}

	// Invalid shapes and expiries answer 400 invalid_request.
	for _, bad := range []map[string]any{
		{},
		{"address": "a@example.com", "domain": "example.com"},
		{"domain": "off.example"},
		{"domain": "unknown.example"},
		{"domain": "bad domain.example"},
		{"address": "a@example.com", "expires_in": 0},
		{"address": "a@example.com", "expires_in": 2592001},
		{"address": "a@example.com", "expires_at": time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)},
		{"address": "a@example.com", "expires_at": "tomorrow"},
		{"address": "a@example.com", "expires_in": 60, "expires_at": at},
	} {
		rec, _ := create(bad)
		var eb errorBody
		_ = json.Unmarshal(rec.Body.Bytes(), &eb)
		if rec.Code != http.StatusBadRequest || eb.Error.Code != "invalid_request" {
			t.Fatalf("invalid address %v: %d %s", bad, rec.Code, rec.Body)
		}
	}

	// Expired addresses still list (with expired true) but stop matching;
	// the sweep deletes them, and an expired address can be re-registered.
	if _, err := d.DB.Exec(ctx, `UPDATE inbound_addresses SET expires_at = now() - interval '1 second' WHERE id = $1`, temp.ID); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/"+temp.ID, key, nil, nil)
	got = inboundAddressExpiryBody{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || !got.Expired || got.ExpiresAt == nil {
		t.Fatalf("expired get: %d %s %+v", rec.Code, rec.Body, got)
	}
	if _, ok, err := d.Store.MatchInboundAddress(ctx, proj.ID, "temp@example.com"); err != nil || ok {
		t.Fatalf("expired address matched: ok=%v err=%v", ok, err)
	}
	rec, renewed := create(map[string]any{"address": "temp@example.com", "expires_in": 60})
	if rec.Code != http.StatusCreated || renewed.ID == temp.ID {
		t.Fatalf("re-register expired: %d %s", rec.Code, rec.Body)
	}
	if _, ok, err := d.Store.MatchInboundAddress(ctx, proj.ID, "temp@example.com"); err != nil || !ok {
		t.Fatalf("renewed address did not match: ok=%v err=%v", ok, err)
	}

	if _, err := d.DB.Exec(ctx, `UPDATE inbound_addresses SET expires_at = now() - interval '1 second' WHERE id = $1`, renewed.ID); err != nil {
		t.Fatal(err)
	}
	res, err := d.Store.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatalf("sweep retention: %v", err)
	}
	if res.ExpiredAddressesDeleted < 1 {
		t.Fatalf("expired addresses deleted = %d, want >= 1", res.ExpiredAddressesDeleted)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-addresses/"+renewed.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("swept address get: %d %s", rec.Code, rec.Body)
	}
}
