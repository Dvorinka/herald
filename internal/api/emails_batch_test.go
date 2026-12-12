package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

type batchResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func batchResults(t *testing.T, recBody []byte) []batchResult {
	t.Helper()
	var out struct {
		Data []batchResult `json:"data"`
	}
	if err := json.Unmarshal(recBody, &out); err != nil {
		t.Fatalf("bad batch response %q: %v", recBody, err)
	}
	if len(out.Data) == 0 {
		t.Fatalf("batch response carries no results: %q", recBody)
	}
	return out.Data
}

func emailItem(to, subject string) map[string]any {
	return map[string]any{
		"from": "sender@example.com", "to": []string{to},
		"subject": subject, "text": "body",
	}
}

func emailCount(t *testing.T, d Deps) int {
	t.Helper()
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestBatchSendCreatesAllInOrder(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{"emails": []map[string]any{
		emailItem("a@example.com", "One"),
		emailItem("b@example.com", "Two"),
		emailItem("c@example.com", "Three"),
	}}
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch send: %d %s", rec.Code, rec.Body)
	}
	results := batchResults(t, rec.Body.Bytes())
	if len(results) != 3 {
		t.Fatalf("results=%d, want 3", len(results))
	}
	seen := map[string]bool{}
	for i, res := range results {
		if res.Error != nil || res.ID == "" || res.Status != "queued" {
			t.Fatalf("result %d: %+v", i, res)
		}
		if seen[res.ID] {
			t.Fatalf("duplicate id %q", res.ID)
		}
		seen[res.ID] = true
		detail := jsonRequest(t, r, "GET", "/v1/emails/"+res.ID, key, nil, nil)
		if detail.Code != http.StatusOK {
			t.Fatalf("get batch email %s: %d %s", res.ID, detail.Code, detail.Body)
		}
	}
	if n := emailCount(t, d); n != 3 {
		t.Fatalf("emails stored=%d, want 3", n)
	}
}

func TestBatchSendPerItemErrorsCommitNeighbours(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	bad := emailItem("bad@example.com", "one\ntwo")
	good := emailItem("good@example.com", "Good")
	payload := map[string]any{"emails": []map[string]any{bad, good}}
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch send: %d %s", rec.Code, rec.Body)
	}
	results := batchResults(t, rec.Body.Bytes())
	if results[0].Error == nil || results[0].Error.Code != "invalid_subject" || results[0].ID != "" {
		t.Fatalf("bad item result: %+v", results[0])
	}
	if results[1].Error != nil || results[1].ID == "" {
		t.Fatalf("good item result: %+v", results[1])
	}
	if n := emailCount(t, d); n != 1 {
		t.Fatalf("emails stored=%d, want 1 (only the valid item)", n)
	}
}

func TestBatchSendRejectsEmptyAndOversizedBatches(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	empty := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []any{}}, nil)
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("empty batch: %d %s, want 400", empty.Code, empty.Body)
	}
	items := make([]map[string]any, 101)
	for i := range items {
		items[i] = emailItem("a@example.com", "Bulk")
	}
	oversized := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": items}, nil)
	if oversized.Code != http.StatusBadRequest {
		t.Fatalf("101-item batch: %d %s, want 400", oversized.Code, oversized.Body)
	}
	if n := emailCount(t, d); n != 0 {
		t.Fatalf("rejected batches stored=%d emails, want 0", n)
	}
}

func TestBatchSendSuppressionIsPerItem(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	projectID := ""
	if err := d.DB.QueryRow(context.Background(), `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	blocked := "blocked@example.com"
	if _, err := d.Store.CreateSuppression(context.Background(), projectID, "manual", &blocked, nil, "test", nil); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"emails": []map[string]any{
		emailItem(blocked, "Suppressed entirely"),
		emailItem("fine@example.com", "Fine"),
	}}
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch send: %d %s", rec.Code, rec.Body)
	}
	results := batchResults(t, rec.Body.Bytes())
	if results[0].ID == "" || results[0].Status != "suppressed" {
		t.Fatalf("fully suppressed item: %+v, want status suppressed", results[0])
	}
	if results[1].ID == "" || results[1].Status != "queued" {
		t.Fatalf("neighbour item: %+v, want queued", results[1])
	}
}

func TestBatchSendIdempotencyPerItem(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	first := emailItem("a@example.com", "One")
	first["idempotency_key"] = "batch-key-1"
	second := emailItem("b@example.com", "Two")
	second["idempotency_key"] = "batch-key-2"
	payload := map[string]any{"emails": []map[string]any{first, second}}

	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first batch: %d %s", rec.Code, rec.Body)
	}
	firstResults := batchResults(t, rec.Body.Bytes())

	// Replaying the same batch returns the originals, creates nothing new.
	replay := jsonRequest(t, r, "POST", "/v1/emails/batch", key, payload, nil)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("replayed batch: %d %s", replay.Code, replay.Body)
	}
	replayResults := batchResults(t, replay.Body.Bytes())
	for i := range firstResults {
		if replayResults[i].ID != firstResults[i].ID {
			t.Fatalf("replay result %d id=%q, want original %q", i, replayResults[i].ID, firstResults[i].ID)
		}
	}
	if n := emailCount(t, d); n != 2 {
		t.Fatalf("emails stored=%d, want 2 after replay", n)
	}

	// Same key, changed payload: only that item is rejected.
	changed := emailItem("a@example.com", "Changed")
	changed["idempotency_key"] = "batch-key-1"
	other := emailItem("c@example.com", "Three")
	mixed := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []map[string]any{changed, other}}, nil)
	if mixed.Code != http.StatusAccepted {
		t.Fatalf("mixed batch: %d %s", mixed.Code, mixed.Body)
	}
	mixedResults := batchResults(t, mixed.Body.Bytes())
	if mixedResults[0].Error == nil || mixedResults[0].Error.Code != "idempotency_conflict" {
		t.Fatalf("changed-payload item: %+v, want idempotency_conflict", mixedResults[0])
	}
	if mixedResults[1].Error != nil || mixedResults[1].ID == "" {
		t.Fatalf("new item beside conflict: %+v", mixedResults[1])
	}
	if n := emailCount(t, d); n != 3 {
		t.Fatalf("emails stored=%d, want 3", n)
	}
}

func TestBatchSendWithTemplatePerItem(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	tmpl := createTemplateViaAPI(t, r, key, map[string]any{
		"name": "invoice", "subject": "Invoice {{number}}",
		"html": "<p>Hi {{name}}</p>", "text": "Hi {{name}}, invoice {{number}}",
	})
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []map[string]any{
		{"from": "billing@example.com", "to": []string{"customer@example.com"}, "template_id": tmpl.ID, "variables": map[string]string{"number": "42", "name": "Ada"}},
		{"from": "billing@example.com", "to": []string{"customer@example.com"}, "template_id": "tp_unknown", "variables": map[string]string{}},
		emailItem("other@example.com", "Plain"),
	}}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch template: %d %s", rec.Code, rec.Body)
	}
	results := batchResults(t, rec.Body.Bytes())
	if results[0].Error != nil || results[0].ID == "" {
		t.Fatalf("template item: %+v", results[0])
	}
	if results[1].Error == nil || results[1].Error.Code != "not_found" {
		t.Fatalf("unknown template item: %+v, want not_found", results[1])
	}
	if results[2].Error != nil || results[2].ID == "" {
		t.Fatalf("plain neighbour: %+v", results[2])
	}
	got := jsonRequest(t, r, "GET", "/v1/emails/"+results[0].ID, key, nil, nil)
	var email struct {
		Subject         string  `json:"subject"`
		Text            *string `json:"text"`
		TemplateID      *string `json:"template_id"`
		TemplateVersion *int    `json:"template_version"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &email); err != nil {
		t.Fatal(err)
	}
	if email.Subject != "Invoice 42" || email.Text == nil || *email.Text != "Hi Ada, invoice 42" || email.TemplateID == nil || *email.TemplateID != tmpl.ID || email.TemplateVersion == nil || *email.TemplateVersion != 1 {
		t.Fatalf("batch template email = %+v, want rendered + snapshot", email)
	}
}
