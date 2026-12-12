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

type inboundRouteResp struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Pos     int    `json:"position"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"`
}

func mustCreateInboundRoute(t *testing.T, r http.Handler, key string, body map[string]any) inboundRouteResp {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/inbound-routes", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create inbound route %v: %d %s", body, rec.Code, rec.Body)
	}
	var out inboundRouteResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("create inbound route response %q", rec.Body)
	}
	return out
}

func TestInboundRouteCRUDAndValidation(t *testing.T) {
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
	// A second project whose endpoint must not be routable from acme.
	other, _, readKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	foreignEP, err := d.Store.CreateWebhookEndpoint(ctx, other.ID, "https://example.com/foreign", "", []string{"inbound.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}

	bad := []map[string]any{
		{"name": "x", "action": "forward"},
		{"name": "x", "action": "forward", "action_config": map[string]any{"forward_to": "not-an-address"}},
		{"name": "x", "action": "forward", "action_config": map[string]any{"forward_to": "Bob <bob@example.com>"}},
		{"name": "x", "action": "forward", "action_config": map[string]any{"endpoint_id": ep.ID}},
		{"name": "x", "action": "forward", "action_config": map[string]any{"forward_to": "dest@example.com", "endpoint_id": ep.ID}},
		{"name": "x", "action": "forward", "action_config": map[string]any{"forward_to": "dest@example.com", "bogus": "x"}},
		{"name": "x", "action": "store", "action_config": map[string]any{"forward_to": "dest@example.com"}},
		{"name": "x", "action": "drop", "action_config": map[string]any{"forward_to": "dest@example.com"}},
		{"name": "x", "action": "webhook", "action_config": map[string]any{"endpoint_id": ep.ID, "forward_to": "dest@example.com"}},
		{"name": "x", "action": "store", "conditions": map[string]any{"bogus": "y"}},
		{"name": "x", "action": "store", "conditions": map[string]any{"recipient": "not-an-address"}},
		{"name": "x", "action": "store", "conditions": map[string]any{"sender_domain": "bad domain!"}},
		{"name": "x", "action": "store", "conditions": map[string]any{"header": map[string]any{"value_contains": "v"}}},
		{"name": "x", "action": "store", "conditions": map[string]any{"header": map[string]any{"name": "X-A", "bogus": "v"}}},
		{"name": "x", "action": "webhook"},
		{"name": "x", "action": "webhook", "action_config": map[string]any{"endpoint_id": "we_unknown"}},
		{"name": "x", "action": "webhook", "action_config": map[string]any{"endpoint_id": foreignEP.ID}},
		{"name": "x", "action": "store", "action_config": map[string]any{"endpoint_id": ep.ID}},
		{"name": "", "action": "store"},
	}
	for i, body := range bad {
		rec := jsonRequest(t, r, "POST", "/v1/inbound-routes", key, body, nil)
		if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte(`"invalid_request"`)) {
			t.Fatalf("bad route %d (%v): %d %s, want 400 invalid_request", i, body, rec.Code, rec.Body)
		}
	}

	// A read-scoped key cannot even read the rules: routes are admin.
	rec := jsonRequest(t, r, "GET", "/v1/inbound-routes", readKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read key list routes: %d %s, want 403", rec.Code, rec.Body)
	}

	first := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "drop billing", "position": 5, "action": "drop",
		"conditions": map[string]any{"recipient": "Billing@Example.com"},
	})
	if first.Pos != 5 || !first.Enabled {
		t.Fatalf("first route %+v, want position 5 enabled", first)
	}
	second := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "hook", "action": "webhook",
		"action_config": map[string]any{"endpoint_id": ep.ID},
	})
	if second.Pos != 6 {
		t.Fatalf("appended route position=%d, want 6", second.Pos)
	}

	rec = jsonRequest(t, r, "GET", "/v1/inbound-routes", key, nil, nil)
	var list struct {
		Data []inboundRouteResp `json:"data"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Data) != 2 ||
		list.Data[0].ID != first.ID || list.Data[1].ID != second.ID {
		t.Fatalf("list routes: %d %s", rec.Code, rec.Body)
	}

	// Patch merges and re-validates: switching the webhook rule to
	// store without clearing endpoint_id is rejected; clearing works.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/"+second.ID, key, map[string]any{"action": "store"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch to store keeping endpoint: %d %s, want 400", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/"+second.ID, key,
		map[string]any{"action": "store", "action_config": map[string]any{}, "enabled": false, "position": 1}, nil)
	var patched inboundRouteResp
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &patched) != nil ||
		patched.Action != "store" || patched.Enabled || patched.Pos != 1 {
		t.Fatalf("patch route: %d %s", rec.Code, rec.Body)
	}
	// Switching to forward needs a forward_to (its config was cleared
	// above); a mixed-case mailbox normalizes to lowercase.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/"+second.ID, key, map[string]any{"action": "forward"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch to forward without forward_to: %d %s, want 400", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/"+second.ID, key,
		map[string]any{"action": "forward", "action_config": map[string]any{"forward_to": "Dest@Example.COM"}}, nil)
	var fwd struct {
		Action       string `json:"action"`
		ActionConfig struct {
			ForwardTo string `json:"forward_to"`
		} `json:"action_config"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &fwd) != nil ||
		fwd.Action != "forward" || fwd.ActionConfig.ForwardTo != "dest@example.com" {
		t.Fatalf("patch route to forward: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/"+second.ID, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: %d %s, want 400", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-routes/inr_unknown", key, map[string]any{"enabled": true}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch unknown route: %d %s, want 404", rec.Code, rec.Body)
	}

	del := jsonRequest(t, r, "DELETE", "/v1/inbound-routes/"+first.ID, key, nil, nil)
	if del.Code != http.StatusNoContent {
		t.Fatalf("delete route: %d %s, want 204", del.Code, del.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-routes/"+first.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted route: %d %s, want 404", rec.Code, rec.Body)
	}
}

func TestInboundRouteEvaluation(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	acme, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	mkEP := func(url string) string {
		ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, url, "", []string{"inbound.*"}, nil, []byte("sealed"))
		if err != nil {
			t.Fatal(err)
		}
		return ep.ID
	}
	epA, epB := mkEP("https://example.com/a"), mkEP("https://example.com/b")

	// A disabled catch-all at position 0 must never win.
	mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "disabled catch-all", "position": 0, "enabled": false, "action": "drop",
	})
	storeRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "invoices stored", "position": 1, "action": "store",
		"conditions": map[string]any{"subject_contains": "INVOICE"},
	})
	supplierRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "supplier hook", "position": 2, "action": "webhook",
		"conditions":    map[string]any{"sender_domain": "Supplier.Example"},
		"action_config": map[string]any{"endpoint_id": epA},
	})
	billingRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "drop billing", "position": 3, "action": "drop",
		"conditions": map[string]any{"recipient": "billing@example.com"},
	})
	listRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "list hook", "position": 4, "action": "webhook",
		"conditions":    map[string]any{"header": map[string]any{"name": "x-herald-list", "value_contains": "OPS"}},
		"action_config": map[string]any{"endpoint_id": epB},
	})
	aliceRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "drop alice", "position": 5, "action": "drop",
		"conditions": map[string]any{"sender": "Alice@Other.Example"},
	})

	push := func(tag, from, to, subject, extraHeader, envelope string) string {
		t.Helper()
		raw := []byte(fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s@routes.test>\r\n%s\r\nbody\r\n",
			from, to, subject, tag, extraHeader))
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", envelope)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("push %s: %d %s", tag, rec.Code, rec.Body)
		}
		var accepted struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
			t.Fatalf("push %s response %q", tag, rec.Body)
		}
		return accepted.ID
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := d.DB.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deliveries := func(subjectID, endpointID string) int {
		return count(`SELECT count(*) FROM webhook_deliveries wd JOIN events e ON e.id = wd.event_id
			WHERE e.subject_id = $1 AND wd.endpoint_id = $2`, subjectID, endpointID)
	}
	eventsOf := func(subjectID, typ string) int {
		return count(`SELECT count(*) FROM events WHERE subject_id = $1 AND type = $2`, subjectID, typ)
	}
	check := func(tag, id, wantStatus, wantRule string, wantA, wantB, wantReceived int) {
		t.Helper()
		var status string
		var ruleID *string
		if err := d.DB.QueryRow(ctx, `SELECT status, route_rule_id FROM inbound_messages WHERE id = $1`, id).Scan(&status, &ruleID); err != nil {
			t.Fatal(err)
		}
		gotRule := ""
		if ruleID != nil {
			gotRule = *ruleID
		}
		if status != wantStatus || gotRule != wantRule {
			t.Fatalf("%s: status=%s route=%s, want %s/%s", tag, status, gotRule, wantStatus, wantRule)
		}
		if a, b := deliveries(id, epA), deliveries(id, epB); a != wantA || b != wantB {
			t.Fatalf("%s: deliveries A=%d B=%d, want A=%d B=%d", tag, a, b, wantA, wantB)
		}
		if got := eventsOf(id, "inbound.received"); got != wantReceived {
			t.Fatalf("%s: inbound.received events=%d, want %d", tag, got, wantReceived)
		}
	}

	// First match wins: the invoice store rule (1) beats the supplier
	// webhook rule (2) even though both match.
	id := push("first-match", "Vendor <ap@supplier.example>", "in@example.com", "Your invoice is ready", "", "in@example.com")
	check("first-match", id, "parsed", storeRule.ID, 0, 0, 1)

	// Sender-domain webhook: stored + received go to endpoint A only.
	id = push("supplier", "ap@supplier.example", "in@example.com", "Statement", "", "in@example.com")
	check("supplier", id, "parsed", supplierRule.ID, 2, 0, 1)

	// Envelope recipient drop: no received event, no deliveries.
	id = push("drop-envelope", "someone@else.example", "human@example.com", "Hello", "", "Billing@Example.com")
	check("drop-envelope", id, "dropped", billingRule.ID, 0, 0, 0)

	// To-header recipient drop (envelope is someone else).
	id = push("drop-to", "someone@else.example", "billing@example.com", "Hello again", "", "other@example.com")
	check("drop-to", id, "dropped", billingRule.ID, 0, 0, 0)

	// Header condition webhook to endpoint B only.
	id = push("list", "someone@else.example", "in@example.com", "Digest", "X-Herald-List: ops-alerts\r\n", "in@example.com")
	check("list", id, "parsed", listRule.ID, 0, 2, 1)

	// Exact sender (display name ignored, case-insensitive) drop.
	id = push("alice", "Alice Liddell <ALICE@other.example>", "in@example.com", "Wondering", "", "in@example.com")
	check("alice", id, "dropped", aliceRule.ID, 0, 0, 0)

	// No match (disabled catch-all skipped): default fan-out to both.
	id = push("default", "someone@else.example", "in@example.com", "Plain", "", "in@example.com")
	check("default", id, "parsed", "", 2, 2, 1)

	// The matched rule surfaces on the detail read.
	id = push("detail", "ap@supplier.example", "in@example.com", "Statement two", "", "in@example.com")
	rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
	var detail struct {
		RouteRuleID *string `json:"route_rule_id"`
		Status      string  `json:"status"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &detail) != nil ||
		detail.RouteRuleID == nil || *detail.RouteRuleID != supplierRule.ID || detail.Status != "parsed" {
		t.Fatalf("detail route: %d %s", rec.Code, rec.Body)
	}
}

type inboundRouteTestResp struct {
	MatchedRuleID *string `json:"matched_rule_id"`
	Action        *string `json:"action"`
	Evaluated     []struct {
		RuleID  string `json:"rule_id"`
		Name    string `json:"name"`
		Matched bool   `json:"matched"`
	} `json:"evaluated"`
}

func TestInboundRouteTestEndpoint(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	acme, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, _, readKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	ep, err := d.Store.CreateWebhookEndpoint(ctx, acme.ID, "https://example.com/hook", "", []string{"inbound.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}

	// A disabled catch-all at position 0 must never be evaluated.
	mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "disabled catch-all", "position": 0, "enabled": false, "action": "drop",
	})
	storeRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "invoices stored", "position": 1, "action": "store",
		"conditions": map[string]any{"subject_contains": "INVOICE"},
	})
	supplierRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "supplier hook", "position": 2, "action": "webhook",
		"conditions":    map[string]any{"sender_domain": "supplier.example"},
		"action_config": map[string]any{"endpoint_id": ep.ID},
	})
	billingRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "drop billing", "position": 3, "action": "drop",
		"conditions": map[string]any{"recipient": "billing@example.com"},
	})
	listRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "list hook", "position": 4, "action": "webhook",
		"conditions":    map[string]any{"header": map[string]any{"name": "x-herald-list", "value_contains": "ops"}},
		"action_config": map[string]any{"endpoint_id": ep.ID},
	})

	test := func(t *testing.T, k string, body map[string]any) inboundRouteTestResp {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/inbound-routes/test", k, body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("test route %v: %d %s, want 200", body, rec.Code, rec.Body)
		}
		var out inboundRouteTestResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("test route response %q: %v", rec.Body, err)
		}
		return out
	}
	matchedFlags := func(out inboundRouteTestResp) []bool {
		flags := make([]bool, len(out.Evaluated))
		for i, e := range out.Evaluated {
			flags[i] = e.Matched
		}
		return flags
	}
	wantFlags := func(t *testing.T, tag string, out inboundRouteTestResp, want ...bool) {
		t.Helper()
		got := matchedFlags(out)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: evaluated flags=%v, want %v", tag, got, want)
		}
		// Evaluation order is the enabled rules' order; the disabled
		// catch-all at position 0 never appears.
		wantIDs := []string{storeRule.ID, supplierRule.ID, billingRule.ID, listRule.ID}
		if len(out.Evaluated) != len(wantIDs) {
			t.Fatalf("%s: evaluated=%+v, want %d enabled rules", tag, out.Evaluated, len(wantIDs))
		}
		for i, id := range wantIDs {
			if out.Evaluated[i].RuleID != id {
				t.Fatalf("%s: evaluated[%d]=%s, want %s", tag, i, out.Evaluated[i].RuleID, id)
			}
		}
	}

	// First match wins: both the invoice store rule and the supplier
	// webhook rule match this sample; the earlier rule is reported,
	// while per-rule flags still show both matching.
	out := test(t, key, map[string]any{
		"recipients": []string{"in@example.com"},
		"from":       "AP <ap@supplier.example>",
		"subject":    "Your invoice is ready",
	})
	if out.MatchedRuleID == nil || *out.MatchedRuleID != storeRule.ID || out.Action == nil || *out.Action != "store" {
		t.Fatalf("first-match: matched=%v action=%v, want %s/store", out.MatchedRuleID, out.Action, storeRule.ID)
	}
	wantFlags(t, "first-match", out, true, true, false, false)

	// Recipient rule via the envelope, case-insensitive.
	out = test(t, key, map[string]any{
		"recipients": []string{"Billing@Example.com"},
		"subject":    "Hello",
	})
	if out.MatchedRuleID == nil || *out.MatchedRuleID != billingRule.ID || *out.Action != "drop" {
		t.Fatalf("envelope recipient: matched=%v action=%v, want %s/drop", out.MatchedRuleID, out.Action, billingRule.ID)
	}
	wantFlags(t, "envelope recipient", out, false, false, true, false)

	// Recipient rule via the parsed To values when the envelope differs.
	out = test(t, key, map[string]any{
		"recipients": []string{"other@example.com"},
		"to":         []string{"billing@example.com"},
		"subject":    "Hello again",
	})
	if out.MatchedRuleID == nil || *out.MatchedRuleID != billingRule.ID {
		t.Fatalf("to recipient: matched=%v, want %s", out.MatchedRuleID, billingRule.ID)
	}
	wantFlags(t, "to recipient", out, false, false, true, false)

	// Header condition matches case-insensitively on name and value.
	out = test(t, key, map[string]any{
		"recipients": []string{"in@example.com"},
		"subject":    "Digest",
		"headers":    []map[string]any{{"name": "X-HERALD-LIST", "value": "OPS-alerts"}},
	})
	if out.MatchedRuleID == nil || *out.MatchedRuleID != listRule.ID || *out.Action != "webhook" {
		t.Fatalf("header: matched=%v action=%v, want %s/webhook", out.MatchedRuleID, out.Action, listRule.ID)
	}
	wantFlags(t, "header", out, false, false, false, true)

	// No match: nulls, every enabled rule false.
	out = test(t, key, map[string]any{
		"recipients": []string{"in@example.com"},
		"from":       "someone@else.example",
		"subject":    "Plain receipt",
	})
	if out.MatchedRuleID != nil || out.Action != nil {
		t.Fatalf("no-match: matched=%v action=%v, want nulls", out.MatchedRuleID, out.Action)
	}
	wantFlags(t, "no-match", out, false, false, false, false)

	// A rule created through the API is reflected immediately.
	receiptRule := mustCreateInboundRoute(t, r, key, map[string]any{
		"name": "receipts stored", "action": "store",
		"conditions": map[string]any{"subject_contains": "receipt"},
	})
	out = test(t, key, map[string]any{
		"recipients": []string{"in@example.com"},
		"subject":    "Plain receipt",
	})
	if out.MatchedRuleID == nil || *out.MatchedRuleID != receiptRule.ID {
		t.Fatalf("after create: matched=%v, want %s", out.MatchedRuleID, receiptRule.ID)
	}

	// Invalid samples are 400 invalid_request.
	bad := []map[string]any{
		{},
		{"recipients": []string{}},
		{"recipients": []string{"not-an-address"}},
		{"recipients": []string{"a@example.com"}, "headers": []map[string]any{{"name": "bad name", "value": "x"}}},
		{"recipients": []string{"a@example.com"}, "headers": []map[string]any{{"name": "X-A", "value": strings.Repeat("v", 1001)}}},
		{"recipients": []string{"a@example.com"}, "subject": strings.Repeat("s", 1001)},
	}
	for i, body := range bad {
		rec := jsonRequest(t, r, "POST", "/v1/inbound-routes/test", key, body, nil)
		if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte(`"invalid_request"`)) {
			t.Fatalf("bad sample %d (%v): %d %s, want 400 invalid_request", i, body, rec.Code, rec.Body)
		}
	}

	// Routes are admin: a read-scoped key cannot test.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-routes/test", readKey,
		map[string]any{"recipients": []string{"a@example.com"}}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read key test routes: %d %s, want 403", rec.Code, rec.Body)
	}

	// Testing persists nothing: no inbound rows were created.
	var n int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM inbound_messages WHERE project_id = $1`, acme.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("inbound_messages=%d after route tests, want 0", n)
	}
}
