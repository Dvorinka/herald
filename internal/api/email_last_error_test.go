package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEmailDetailReportsLastError(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "Last error", "html": "<p>hi</p>",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}
	get := func() *string {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			LastError *string `json:"last_error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("get response: %v", err)
		}
		return out.LastError
	}
	if got := get(); got != nil {
		t.Errorf("before handoff: last_error=%q, want null", *got)
	}
	// The worker stores the handoff error on the row; the detail read carries it.
	if _, err := pool.Exec(ctx, `UPDATE emails SET last_error='451 4.7.1 try again later' WHERE id=$1`, sent.ID); err != nil {
		t.Fatal(err)
	}
	got := get()
	if got == nil || *got != "451 4.7.1 try again later" {
		t.Errorf("after failed attempt: last_error=%v, want the stored error", got)
	}
	// A successful handoff clears it.
	if _, err := pool.Exec(ctx, `UPDATE emails SET last_error=NULL WHERE id=$1`, sent.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != nil {
		t.Errorf("after success: last_error=%q, want null", *got)
	}
}
