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

func TestLiveSendRequiresOwnedVerifiedSenderDomain(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	projA, _, keyA, err := d.Store.CreateProject(ctx, "tenant-a", "Tenant A", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	projB, _, keyB, err := d.Store.CreateProject(ctx, "tenant-b", "Tenant B", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, projA.ID, "a.example.test")
	ensureTestDomain(t, d, projB.ID, "b.example.test")
	ensureTestDomain(t, d, projA.ID, "pending.example.test")
	if _, err := d.DB.Exec(ctx, `UPDATE domains SET status = 'pending' WHERE project_id = $1 AND name = 'pending.example.test'`, projA.ID); err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, projA.ID, "off.example.test")
	if _, err := d.DB.Exec(ctx, `UPDATE domains SET sending = false WHERE project_id = $1 AND name = 'off.example.test'`, projA.ID); err != nil {
		t.Fatal(err)
	}
	sendKey := createKeyThroughAPI(t, New(d), keyA, map[string]any{
		"name": "sender", "scopes": []string{"send"}, "mode": "live",
	})
	r := New(d)

	payload := func(from string) map[string]any {
		return map[string]any{"from": from, "to": []string{"rcpt@example.com"}, "subject": "Gate", "text": "body"}
	}
	assertRejected := func(name string, body map[string]any, wantCode string) {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/emails", sendKey.Key, body, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s, want 422", name, rec.Code, rec.Body)
		}
		var eb errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil || eb.Error.Code != wantCode {
			t.Fatalf("%s: code %q, want %s (%s)", name, eb.Error.Code, wantCode, rec.Body)
		}
	}
	assertRejected("foreign from", payload("Sender <x@b.example.test>"), "domain_not_owned")
	assertRejected("unregistered from", payload("x@unregistered.example.test"), "domain_not_owned")
	assertRejected("pending from", payload("x@pending.example.test"), "domain_not_verified")
	assertRejected("sending-disabled from", payload("x@off.example.test"), "domain_sending_disabled")

	withReply := payload("x@a.example.test")
	withReply["reply_to"] = "Replies <r@b.example.test>"
	assertRejected("foreign reply_to", withReply, "domain_not_owned")
	withReply["reply_to"] = "r@unregistered.example.test"
	assertRejected("unregistered reply_to", withReply, "domain_not_owned")
	withReply["reply_to"] = "r@pending.example.test"
	assertRejected("pending reply_to", withReply, "domain_not_verified")
	withReply["reply_to"] = "Replies <r@a.example.test>"
	if rec := jsonRequest(t, r, "POST", "/v1/emails", sendKey.Key, withReply, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("owned reply_to: %d %s, want 202", rec.Code, rec.Body)
	}

	// Foreign sender domain for tenant B is governed by B's ownership too.
	foreignForB := jsonRequest(t, r, "POST", "/v1/emails", keyB, payload("x@a.example.test"), nil)
	if foreignForB.Code != http.StatusUnprocessableEntity || !strings.Contains(foreignForB.Body.String(), "domain_not_owned") {
		t.Fatalf("tenant B sending as tenant A: %d %s", foreignForB.Code, foreignForB.Body)
	}

	// Batch reports the error per item and commits only owned neighbours.
	batch := jsonRequest(t, r, "POST", "/v1/emails/batch", sendKey.Key, map[string]any{"emails": []map[string]any{
		payload("x@b.example.test"),
		func() map[string]any {
			b := payload("x@a.example.test")
			b["subject"] = "Owned"
			b["reply_to"] = "r@b.example.test"
			return b
		}(),
		func() map[string]any {
			b := payload("x@a.example.test")
			b["subject"] = "Good"
			return b
		}(),
	}}, nil)
	if batch.Code != http.StatusAccepted {
		t.Fatalf("batch: %d %s", batch.Code, batch.Body)
	}
	results := batchResults(t, batch.Body.Bytes())
	if len(results) != 3 || results[0].Error == nil || results[0].Error.Code != "domain_not_owned" ||
		results[1].Error == nil || results[1].Error.Code != "domain_not_owned" ||
		results[2].Error != nil || results[2].ID == "" {
		t.Fatalf("batch results = %+v", results)
	}

	// Template test-send runs the same live gate.
	tmpl := createTemplateViaAPI(t, r, keyA, map[string]any{
		"name": "gate", "subject": "Hi", "text": "Hello",
	})
	ts := jsonRequest(t, r, "POST", "/v1/templates/"+tmpl.ID+"/test-send", sendKey.Key, map[string]any{
		"from": "x@b.example.test", "to": []string{"rcpt@example.com"},
	}, nil)
	if ts.Code != http.StatusUnprocessableEntity || !strings.Contains(ts.Body.String(), "domain_not_owned") {
		t.Fatalf("template test-send foreign domain: %d %s", ts.Code, ts.Body)
	}

	// Test-mode keys stay sandbox-only and may use unregistered domains.
	testKey := createKeyThroughAPI(t, r, keyA, map[string]any{
		"name": "sandbox", "scopes": []string{"send"}, "mode": "test",
	})
	if rec := jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, payload("x@unregistered.example.test"), nil); rec.Code != http.StatusAccepted {
		t.Fatalf("test-mode unregistered from: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, withReply, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("test-mode reply_to: %d %s", rec.Code, rec.Body)
	}
}

func TestDomainNamesAreGloballyUniqueAndNormalized(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	projA, _, keyA, err := d.Store.CreateProject(ctx, "tenant-a", "Tenant A", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, keyB, err := d.Store.CreateProject(ctx, "tenant-b", "Tenant B", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	create := func(key, name string, want int) *http.Response {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": name}, nil)
		if rec.Code != want {
			t.Fatalf("create domain %q: %d %s, want %d", name, rec.Code, rec.Body, want)
		}
		return rec.Result()
	}
	first := create(keyA, "B.Example.TEST.", http.StatusCreated)
	var created struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(first.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "b.example.test" {
		t.Fatalf("normalized name = %q, want b.example.test", created.Name)
	}

	for _, variant := range []string{"b.example.test", "B.EXAMPLE.TEST", "b.example.test."} {
		rec := jsonRequest(t, r, "POST", "/v1/domains", keyB, map[string]any{"name": variant}, nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "domain_exists") {
			t.Fatalf("tenant B duplicate %q: %d %s, want 409 domain_exists", variant, rec.Code, rec.Body)
		}
	}
	// A's original row is unchanged and B got no DKIM row for it.
	var owner string
	_ = d.DB.QueryRow(ctx, `SELECT project_id FROM domains WHERE id = $1`, created.ID).Scan(&owner)
	if owner != projA.ID {
		t.Fatalf("original owner = %q, want %q", owner, projA.ID)
	}
	var rows int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM domains WHERE name = 'b.example.test'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("b.example.test rows = %d (%v), want 1", rows, err)
	}

	// IDNA labels normalize to punycode and share the global namespace.
	idnaRec := jsonRequest(t, r, "POST", "/v1/domains", keyA, map[string]any{"name": "Bücher.example"}, nil)
	if idnaRec.Code != http.StatusCreated || !strings.Contains(idnaRec.Body.String(), `"name":"xn--bcher-kva.example"`) {
		t.Fatalf("IDNA create: %d %s", idnaRec.Code, idnaRec.Body)
	}
	dup := jsonRequest(t, r, "POST", "/v1/domains", keyB, map[string]any{"name": "XN--BCHER-KVA.EXAMPLE"}, nil)
	if dup.Code != http.StatusConflict {
		t.Fatalf("IDNA duplicate: %d %s, want 409", dup.Code, dup.Body)
	}
}
