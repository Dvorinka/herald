package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSendWithTopicIDDropsUnsubscribed(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	r := New(d)

	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}
	unsub, err := d.Store.CreateContact(ctx, proj.ID, "gone@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, unsub.ID, topic.ID, "unsubscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	// A subscribed contact and a non-contact both still receive.
	sub, err := d.Store.CreateContact(ctx, proj.ID, "in@example.com", nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SetSubscription(ctx, proj.ID, sub.ID, topic.ID, "subscribed", store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from":    "News <news@example.com>",
		"to":      []string{"gone@example.com", "in@example.com", "stranger@example.com"},
		"subject": "Hello", "text": "body", "topic_id": topic.ID,
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("topic send: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get email: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		TopicID    *string `json:"topic_id"`
		Recipients []struct {
			Address string `json:"address"`
		} `json:"recipients"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.TopicID == nil || *detail.TopicID != topic.ID {
		t.Fatalf("topic_id = %v, want %s", detail.TopicID, topic.ID)
	}
	if len(detail.Recipients) != 2 || detail.Recipients[0].Address != "in@example.com" || detail.Recipients[1].Address != "stranger@example.com" {
		t.Fatalf("recipients %+v, want in+stranger only", detail.Recipients)
	}

	// All recipients dropped: terminal suppressed, nothing handed off.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "News <news@example.com>", "to": []string{"gone@example.com"},
		"subject": "Hello", "text": "body", "topic_id": topic.ID,
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("all-dropped send: %d %s", rec.Code, rec.Body)
	}
	var sent2 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent2); err != nil {
		t.Fatal(err)
	}
	if sent2.Status != "suppressed" {
		t.Fatalf("all-dropped status = %q, want suppressed", sent2.Status)
	}

	// Unknown topic is a client error, never a silent send.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "News <news@example.com>", "to": []string{"in@example.com"},
		"subject": "Hello", "text": "body", "topic_id": "top_nope",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown topic: %d %s", rec.Code, rec.Body)
	}
}

func TestResendSendWithTopicID(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	r := New(d)
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "POST", "/resend/emails", key, map[string]any{
		"from": "News <news@example.com>", "to": "in@example.com",
		"subject": "Hello", "text": "body", "topic_id": topic.ID,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend topic send: %d %s", rec.Code, rec.Body)
	}
	var storedTopic *string
	if err := d.DB.QueryRow(ctx, `SELECT topic_id FROM emails WHERE topic_id = $1`, topic.ID).Scan(&storedTopic); err != nil {
		t.Fatalf("stored topic: %v", err)
	}
}

func TestBatchTopicIDPerItem(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	r := New(d)
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "Newsletter")
	if err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{
		"emails": []map[string]any{
			{"from": "News <news@example.com>", "to": []string{"in@example.com"}, "subject": "A", "text": "body"},
			{"from": "News <news@example.com>", "to": []string{"in@example.com"}, "subject": "B", "text": "body", "topic_id": topic.ID},
		},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Data []struct {
			ID    string `json:"id"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 || out.Data[0].ID == "" || out.Data[1].ID == "" || out.Data[1].Error != nil {
		t.Fatalf("batch data %+v", out.Data)
	}
	var storedTopic *string
	if err := d.DB.QueryRow(ctx, `SELECT topic_id FROM emails WHERE id = $1`, out.Data[1].ID).Scan(&storedTopic); err != nil {
		t.Fatal(err)
	}
	if storedTopic == nil || *storedTopic != topic.ID {
		t.Fatalf("batch topic_id stored = %v, want %s", storedTopic, topic.ID)
	}
	// Unknown topic still fails per item without blocking neighbours.
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{
		"emails": []map[string]any{
			{"from": "News <news@example.com>", "to": []string{"in@example.com"}, "subject": "C", "text": "body", "topic_id": "top_unknown"},
			{"from": "News <news@example.com>", "to": []string{"in@example.com"}, "subject": "D", "text": "body"},
		},
	}, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 || out.Data[0].Error == nil || out.Data[0].Error.Code != "invalid_request" || out.Data[1].ID == "" {
		t.Fatalf("batch unknown-topic data %+v", out.Data)
	}
}
