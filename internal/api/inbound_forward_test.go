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

// TestInboundRouteForwardEvaluation covers the forward action end to
// end at ingest: a first-match forward rule queues an outbound email
// carrying the original raw message to forward_to, first-match
// precedence against the neighbouring actions is unchanged, a
// duplicate push never forwards twice, and a suppressed forward_to
// drops at queue time like an API send.
func TestInboundRouteForwardEvaluation(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	acme, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "", []string{"inbound.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}

	storeRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "invoices stored", "position": 0, "action": "store",
		"conditions": map[string]any{"subject_contains": "INVOICE"},
	})
	forwardRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "forward support", "position": 1, "action": "forward",
		"conditions":    map[string]any{"recipient": "in@example.com"},
		"action_config": map[string]any{"forward_to": "Dest@Elsewhere.Example"},
	})
	// Forward (1) must beat this later drop (2); the store rule (0)
	// must beat the forward for invoices.
	mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "drop alice", "position": 2, "action": "drop",
		"conditions": map[string]any{"sender": "alice@other.example"},
	})

	pushRaw := func(raw, envelope string) (string, int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader([]byte(raw)))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", envelope)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var accepted struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
			t.Fatalf("push: %d %s", rec.Code, rec.Body)
		}
		return accepted.ID, rec.Code
	}
	push := func(tag, from, to, subject, envelope string) string {
		t.Helper()
		raw := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s@routes.test>\r\n\r\nbody %s\r\n",
			from, to, subject, tag, tag)
		id, code := pushRaw(raw, envelope)
		if code != http.StatusAccepted {
			t.Fatalf("push %s: %d", tag, code)
		}
		return id
	}
	emailCount := func() int {
		var n int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id = $1`, acme.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	forwardedRow := func(inboundID string) (emailID, sender, subject, status, rawMIME, text string) {
		t.Helper()
		var evEmailID string
		if err := d.DB.QueryRow(ctx, `SELECT data->>'email_id' FROM events WHERE subject_id = $1 AND type = 'inbound.routed'`, inboundID).Scan(&evEmailID); err != nil {
			t.Fatalf("inbound.routed event for %s: %v", inboundID, err)
		}
		var rm []byte
		var txt *string
		if err := d.DB.QueryRow(ctx, `
			SELECT e.id, e.sender, e.subject, e.status, e.raw_mime, e.text FROM emails e
			JOIN email_recipients r ON r.email_id = e.id AND r.kind = 'to' AND lower(r.address) = 'dest@elsewhere.example'
			WHERE e.id = $1`, evEmailID).Scan(&emailID, &sender, &subject, &status, &rm, &txt); err != nil {
			t.Fatalf("forwarded email row: %v", err)
		}
		if txt != nil {
			text = *txt
		}
		return emailID, sender, subject, status, string(rm), text
	}

	// Matching forward: queued outbound copy addressed to forward_to,
	// original sender/subject/body, trace header, no webhook fan-out
	// (forward stores like `store`), routed event names the email.
	id := push("fwd-main", "Alice Liddell <alice@other.example>", "in@example.com", "Hello there", "in@example.com")
	emailID, sender, subject, status, rawMIME, text := forwardedRow(id)
	if sender != "Alice Liddell <alice@other.example>" || subject != "Hello there" {
		t.Fatalf("forwarded row sender/subject = %q/%q", sender, subject)
	}
	if status != "queued" {
		t.Fatalf("forwarded row status = %s, want queued", status)
	}
	for _, want := range []string{
		"X-Herald-Forwarded-From: " + id,
		"From: Alice Liddell <alice@other.example>",
		"Subject: Hello there",
		"Message-ID: <fwd-main@routes.test>",
		"body fwd-main",
	} {
		if !strings.Contains(rawMIME, want) {
			t.Fatalf("forwarded raw_mime missing %q:\n%s", want, rawMIME)
		}
	}
	if !strings.Contains(text, "body fwd-main") {
		t.Fatalf("forwarded preview text = %q", text)
	}
	var inStatus string
	var ruleID *string
	if err := d.DB.QueryRow(ctx, `SELECT status, route_rule_id FROM inbound_messages WHERE id = $1`, id).Scan(&inStatus, &ruleID); err != nil {
		t.Fatal(err)
	}
	if inStatus != "parsed" || ruleID == nil || *ruleID != forwardRule.ID {
		t.Fatalf("inbound after forward: status=%s rule=%v, want parsed/%s", inStatus, ruleID, forwardRule.ID)
	}
	var deliveries int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND event_id IN (SELECT id FROM events WHERE subject_id = $2)`, ep.ID, id).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if deliveries != 0 {
		t.Fatalf("forward fan-out deliveries = %d, want 0 (stored quietly like store)", deliveries)
	}
	if emailCount() != 1 {
		t.Fatalf("emails after forward = %d, want 1", emailCount())
	}

	// Byte-identical retry: same inbound id back, no second forward.
	rawDup := "From: Alice Liddell <alice@other.example>\r\nTo: in@example.com\r\nSubject: Hello there\r\nMessage-ID: <fwd-main@routes.test>\r\n\r\nbody fwd-main\r\n"
	dupID, _ := pushRaw(rawDup, "in@example.com")
	if dupID != id {
		t.Fatalf("duplicate push id = %s, want original %s", dupID, id)
	}
	if emailCount() != 1 {
		t.Fatalf("emails after duplicate push = %d, want still 1 (no double-forward)", emailCount())
	}

	// Auto-replies, bulk/list mail and an already-forwarded copy are not
	// forwarded again (mail loop guard); ingest still acknowledges and stores.
	for i, hdr := range []string{
		"Auto-Submitted: auto-replied\r\n",
		"Precedence: bulk\r\n",
		"X-Herald-Forwarded-From: em_earlier\r\n",
		"Content-Type: multipart/report; report-type=delivery-status; boundary=\"b\"\r\n",
	} {
		raw := fmt.Sprintf("From: Alice Liddell <alice@other.example>\r\nTo: in@example.com\r\nSubject: Loop %d\r\nMessage-ID: <loop-%d@routes.test>\r\n%s\r\nbody\r\n", i, i, hdr)
		_, code := pushRaw(raw, "in@example.com")
		if code != http.StatusAccepted {
			t.Fatalf("loop-guard push %d: %d, want 202", i, code)
		}
		if emailCount() != 1 {
			t.Fatalf("loop-guard push %d queued a forward; emails=%d, want 1", i, emailCount())
		}
	}

	// First match wins over the forward: the invoice store rule (0)
	// stores quietly and queues nothing.
	id = push("fwd-invoice", "Vendor <ap@supplier.example>", "in@example.com", "Your invoice is ready", "in@example.com")
	var r2 *string
	if err := d.DB.QueryRow(ctx, `SELECT route_rule_id FROM inbound_messages WHERE id = $1`, id).Scan(&r2); err != nil {
		t.Fatal(err)
	}
	if r2 == nil || *r2 != storeRule.ID {
		t.Fatalf("invoice push rule = %v, want store rule %s", r2, storeRule.ID)
	}
	if emailCount() != 1 {
		t.Fatalf("emails after invoice push = %d, want still 1 (store precedence)", emailCount())
	}

	// Non-matching recipient: default path, no forward.
	push("fwd-nomatch", "someone@else.example", "other@example.com", "Plain", "other@example.com")
	if emailCount() != 1 {
		t.Fatalf("emails after non-matching push = %d, want still 1", emailCount())
	}

	// A suppressed forward_to drops at queue time, like an API send:
	// the row lands suppressed instead of queued, and ingest still
	// succeeds.
	addr := "dest@elsewhere.example"
	if _, err := d.Store.CreateSuppression(ctx, acme.ID, "manual", &addr, nil, "test suppression", nil); err != nil {
		t.Fatal(err)
	}
	id = push("fwd-suppressed", "bob@other.example", "in@example.com", "Support question", "in@example.com")
	if emailCount() != 2 {
		t.Fatalf("emails after suppressed forward = %d, want 2", emailCount())
	}
	var supStatus string
	// The dropped row has no recipient rows left queued; find it via
	// the routed event's email id.
	var supEmailID string
	if err := d.DB.QueryRow(ctx, `SELECT data->>'email_id' FROM events WHERE subject_id = $1 AND type = 'inbound.routed'`, id).Scan(&supEmailID); err != nil {
		t.Fatalf("routed event for suppressed forward: %v", err)
	}
	if err := d.DB.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, supEmailID).Scan(&supStatus); err != nil {
		t.Fatal(err)
	}
	if supStatus != "suppressed" {
		t.Fatalf("suppressed forward row status = %s, want suppressed (email %s)", supStatus, supEmailID)
	}
	if emailID == supEmailID {
		t.Fatal("suppressed forward reuses the first forwarded email id")
	}
}
