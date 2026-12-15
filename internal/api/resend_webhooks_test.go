package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestResendWebhooksCRUD(t *testing.T) {
	d := deps(testdb.New(t))
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = guard
	key := projectAndKey(t, d)
	r := New(d)

	// Create: signing secret shown once, filters translated.
	rec := jsonRequest(t, r, "POST", "/resend/webhooks", key, map[string]any{
		"endpoint": "http://127.0.0.1:9999/hook",
		"events":   []string{"email.sent", "email.delivery_delayed", "email.received"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Object        string `json:"object"`
		ID            string `json:"id"`
		SigningSecret string `json:"signing_secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Object != "webhook" || created.ID == "" || !strings.HasPrefix(created.SigningSecret, "whsec_") {
		t.Fatalf("created webhook: %+v", created)
	}
	if strings.Count(rec.Body.String(), created.SigningSecret) != 1 {
		t.Fatalf("signing secret leaked or missing: %s", rec.Body)
	}

	// Unsupported event type refused.
	rec = jsonRequest(t, r, "POST", "/resend/webhooks", key, map[string]any{
		"endpoint": "http://127.0.0.1:9999/hook",
		"events":   []string{"inbox.created"},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("inbox event create: %d %s, want 422", rec.Code, rec.Body)
	}

	// The v1 read shows the translated filters as stored.
	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("v1 get webhook: %d %s", rec.Code, rec.Body)
	}
	var v1ep struct {
		Events []string `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v1ep); err != nil {
		t.Fatal(err)
	}
	ep := struct{ Events []string }{Events: v1ep.Events}
	wantFilters := map[string]bool{"email.sent": true, "email.delayed": true, "inbound.received": true}
	if len(ep.Events) != len(wantFilters) {
		t.Fatalf("stored filters = %v, want %v", ep.Events, wantFilters)
	}
	for _, f := range ep.Events {
		if !wantFilters[f] {
			t.Fatalf("stored filter %q not translated as expected (all: %v)", f, ep.Events)
		}
	}

	// Get: Resend shape with events translated back.
	rec = jsonRequest(t, r, "GET", "/resend/webhooks/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get webhook: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		ID       string   `json:"id"`
		Status   string   `json:"status"`
		Endpoint string   `json:"endpoint"`
		Events   []string `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "enabled" || got.Endpoint != "http://127.0.0.1:9999/hook" {
		t.Fatalf("got webhook: %+v", got)
	}
	for _, want := range []string{"email.sent", "email.delivery_delayed", "email.received"} {
		found := false
		for _, e := range got.Events {
			if e == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("events %v missing %s", got.Events, want)
		}
	}

	// Patch: disable, then list reflects it.
	rec = jsonRequest(t, r, "PATCH", "/resend/webhooks/"+created.ID, key, map[string]any{"status": "disabled"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch webhook: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/webhooks/"+created.ID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("after disable status=%q", got.Status)
	}

	// List shape + pagination.
	rec = jsonRequest(t, r, "GET", "/resend/webhooks?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list webhooks: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Object != "list" || len(list.Data) != 1 || list.Data[0].ID != created.ID {
		t.Fatalf("list: %+v", list)
	}

	// Delete, then get 404s.
	rec = jsonRequest(t, r, "DELETE", "/resend/webhooks/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete webhook: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/webhooks/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete: %d %s, want 404", rec.Code, rec.Body)
	}
}
