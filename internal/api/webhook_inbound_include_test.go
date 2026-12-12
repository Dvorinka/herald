package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func endpointInclude(t *testing.T, body []byte) []string {
	t.Helper()
	var out struct {
		InboundInclude []string `json:"inbound_include"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("endpoint response %q: %v", body, err)
	}
	return out.InboundInclude
}

func TestWebhookEndpointInboundInclude(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Unknown values are refused on create and update.
	rec := jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{
		"url": "http://8.8.8.8/hook", "events": []string{"inbound.*"}, "inbound_include": []string{"bogus"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !containsErrCode(rec.Body.String(), "invalid_request") {
		t.Fatalf("create with bogus inbound_include: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}

	// Duplicates collapse and the selection round-trips through create/get.
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{
		"url": "http://8.8.8.8/hook", "events": []string{"inbound.*"}, "inbound_include": []string{"raw", "parsed", "raw"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with inbound_include: %d %s, want 201", rec.Code, rec.Body)
	}
	if got := endpointInclude(t, rec.Body.Bytes()); !reflect.DeepEqual(got, []string{"raw", "parsed"}) {
		t.Fatalf("created inbound_include %v, want [raw parsed]", got)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+created.ID, key, nil, nil)
	if rec.Code != http.StatusOK || !reflect.DeepEqual(endpointInclude(t, rec.Body.Bytes()), []string{"raw", "parsed"}) {
		t.Fatalf("get inbound_include: %d %s", rec.Code, rec.Body)
	}

	// An inbound_include-only patch replaces the selection; omitted fields
	// keep their values, so no url/events are needed.
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{
		"inbound_include": []string{"attachments"},
	}, nil)
	if rec.Code != http.StatusOK || !reflect.DeepEqual(endpointInclude(t, rec.Body.Bytes()), []string{"attachments"}) {
		t.Fatalf("patch inbound_include: %d %s", rec.Code, rec.Body)
	}

	// Unknown values are refused on update too, leaving the stored value.
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{
		"inbound_include": []string{"raw", "nope"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !containsErrCode(rec.Body.String(), "invalid_request") {
		t.Fatalf("patch with bogus inbound_include: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/webhook-endpoints/"+created.ID, key, nil, nil)
	if !reflect.DeepEqual(endpointInclude(t, rec.Body.Bytes()), []string{"attachments"}) {
		t.Fatalf("inbound_include after refused patch %v, want [attachments]", endpointInclude(t, rec.Body.Bytes()))
	}

	// An empty array clears back to the legacy payload.
	rec = jsonRequest(t, r, "PATCH", "/v1/webhook-endpoints/"+created.ID, key, map[string]any{
		"inbound_include": []string{},
	}, nil)
	if rec.Code != http.StatusOK || len(endpointInclude(t, rec.Body.Bytes())) != 0 {
		t.Fatalf("clear inbound_include: %d %s, want 200 with []", rec.Code, rec.Body)
	}

	// Omitted on create defaults to empty (legacy payloads).
	rec = jsonRequest(t, r, "POST", "/v1/webhook-endpoints", key, map[string]any{
		"url": "http://8.8.8.8/hook2", "events": []string{"email.*"},
	}, nil)
	if rec.Code != http.StatusCreated || len(endpointInclude(t, rec.Body.Bytes())) != 0 {
		t.Fatalf("create without inbound_include: %d %s, want 201 with []", rec.Code, rec.Body)
	}
}

func containsErrCode(body, code string) bool {
	return strings.Contains(body, `"`+code+`"`)
}
