package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSenderIdentitiesCRUDAndDefaultFallback(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	key := projectAndKey(t, d)
	r := New(d)

	// Add a verified sending domain so verification status enriches cleanly.
	domRes := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "mail.example.org"}, nil)
	if domRes.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", domRes.Code, domRes.Body)
	}
	var dom struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(domRes.Body.Bytes(), &dom); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(t.Context(), dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}

	// First sender becomes default automatically.
	s1Res := jsonRequest(t, r, "POST", "/v1/senders", key, map[string]any{
		"email": "billing@mail.example.org", "display_name": "Acme Billing", "reply_to": "reply@mail.example.org",
	}, nil)
	if s1Res.Code != http.StatusCreated {
		t.Fatalf("create sender 1: %d %s", s1Res.Code, s1Res.Body)
	}
	var s1 struct {
		ID           string `json:"id"`
		IsDefault    bool   `json:"is_default"`
		Verified     bool   `json:"verified"`
		DomainStatus string `json:"domain_status"`
		FromHeader   string `json:"from_header"`
	}
	if err := json.Unmarshal(s1Res.Body.Bytes(), &s1); err != nil {
		t.Fatal(err)
	}
	if !s1.IsDefault || !s1.Verified || s1.DomainStatus != "verified" || s1.FromHeader != `"Acme Billing" <billing@mail.example.org>` {
		t.Fatalf("unexpected sender 1: %+v", s1)
	}

	// Duplicate address is rejected.
	dup := jsonRequest(t, r, "POST", "/v1/senders", key, map[string]any{"email": "BILLING@mail.example.org"}, nil)
	if dup.Code != http.StatusConflict || !strings.Contains(dup.Body.String(), "sender_exists") {
		t.Fatalf("duplicate sender: %d %s", dup.Code, dup.Body)
	}

	// Second sender on an unregistered domain with is_default=true flips default.
	s2Res := jsonRequest(t, r, "POST", "/v1/senders", key, map[string]any{
		"email": "support@other.example.net", "display_name": "Support", "is_default": true,
	}, nil)
	if s2Res.Code != http.StatusCreated {
		t.Fatalf("create sender 2: %d %s", s2Res.Code, s2Res.Body)
	}
	var s2 struct {
		ID           string `json:"id"`
		IsDefault    bool   `json:"is_default"`
		Verified     bool   `json:"verified"`
		DomainStatus string `json:"domain_status"`
	}
	if err := json.Unmarshal(s2Res.Body.Bytes(), &s2); err != nil {
		t.Fatal(err)
	}
	if !s2.IsDefault || s2.Verified || s2.DomainStatus != "unregistered" {
		t.Fatalf("unexpected sender 2: %+v", s2)
	}

	// Deleting default promotes the remaining sender back to default.
	del := jsonRequest(t, r, "DELETE", "/v1/senders/"+s2.ID, key, nil, nil)
	if del.Code != http.StatusNoContent {
		t.Fatalf("delete sender 2: %d %s", del.Code, del.Body)
	}
	list := jsonRequest(t, r, "GET", "/v1/senders", key, nil, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"is_default":true`) {
		t.Fatalf("list after delete: %d %s", list.Code, list.Body)
	}

	// Update display_name.
	upd := jsonRequest(t, r, "PATCH", "/v1/senders/"+s1.ID, key, map[string]any{"display_name": "Invoices"}, nil)
	if upd.Code != http.StatusOK || !strings.Contains(upd.Body.String(), `"display_name":"Invoices"`) {
		t.Fatalf("update sender 1: %d %s", upd.Code, upd.Body)
	}

	// POST /v1/emails with omitted from falls back to default sender and reply_to.
	sent := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"to": []string{"customer@example.com"}, "subject": "Default sender test", "text": "hello",
	}, nil)
	if sent.Code != http.StatusAccepted {
		t.Fatalf("send with default sender: %d %s", sent.Code, sent.Body)
	}
	var emResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(sent.Body.Bytes(), &emResp); err != nil {
		t.Fatal(err)
	}
	detail := jsonRequest(t, r, "GET", "/v1/emails/"+emResp.ID, key, nil, nil)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `billing@mail.example.org`) || !strings.Contains(detail.Body.String(), `reply@mail.example.org`) {
		t.Fatalf("email detail missing default sender/reply_to: %d %s", detail.Code, detail.Body)
	}

	// Explicit from still overrides default sender.
	override := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "ops@mail.example.org", "to": []string{"customer@example.com"}, "subject": "Override", "text": "hi",
	}, nil)
	if override.Code != http.StatusAccepted {
		t.Fatalf("send with explicit from: %d %s", override.Code, override.Body)
	}
}
