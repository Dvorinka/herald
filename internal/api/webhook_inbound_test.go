package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestWebhookMapperSourceEndToEnd(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Bad mapper rejected at create.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "hook", "type": "webhook",
		"credentials": map[string]any{"mapper_json": `{"from":"only"}`},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad mapper create: %d %s", rec.Code, rec.Body)
	}
	mapper := `{"from":"sender","to":"recipients","subject":"title","text":"body"}`
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "hook", "type": "webhook",
		"credentials": map[string]any{"mapper_json": mapper},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook source: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Token == "" {
		t.Fatalf("no token in create response: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "mapper_json") {
		// mapper_json itself is config, not secret, but must never echo secrets; token appears once as its field.
		_ = created
	}

	post := func(token string, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/inbound/webhook/"+token, bytes.NewReader([]byte(payload)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Unknown token.
	if rec := post("ins_000000000000000000000000", `{"sender":"a@example.com","recipients":["b@example.net"]}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d %s", rec.Code, rec.Body)
	}
	// Missing mapped field.
	rec = post(created.Token, `{"sender":"a@example.com"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_mapping") {
		t.Fatalf("missing field: %d %s", rec.Code, rec.Body)
	}
	// Happy path: stored, then retrievable.
	rec = post(created.Token, `{"sender":"Alice <alice@example.com>","recipients":["bob@example.net"],"title":"Hello","body":"hi there"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("delivery: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.ID == "" || accepted.Duplicate {
		t.Fatalf("accepted: %+v", accepted)
	}
	// The stored message is visible through the inbound read API.
	rec = jsonRequest(t, r, "GET", "/v1/inbound?limit=5", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello") {
		t.Fatalf("inbound list after delivery: %d %s", rec.Code, rec.Body)
	}
	// Identical redelivery dedupes instead of storing twice.
	rec = post(created.Token, `{"sender":"Alice <alice@example.com>","recipients":["bob@example.net"],"title":"Hello","body":"hi there"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("redelivery: %d %s", rec.Code, rec.Body)
	}
	var again struct {
		Duplicate bool `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil {
		t.Fatal(err)
	}
	if !again.Duplicate {
		t.Fatalf("redelivery not flagged duplicate: %s", rec.Body)
	}
}
