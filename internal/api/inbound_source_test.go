package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestInboundReadsCarryStoredSource(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects LIMIT 1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	r := New(d)
	raw := []byte("From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\nbody\r\n")
	sha := sha256.Sum256(raw)
	m, _, err := d.Store.StoreInboundRaw(ctx, projectID, "push", []string{"b@example.com"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d %s", path, rec.Code, rec.Body)
		}
		var out struct {
			Source string `json:"source"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Source
	}
	if got := get("/v1/inbound/" + m.ID); got != "push" {
		t.Errorf("detail source=%q want push", got)
	}
	rec := jsonRequest(t, r, "GET", "/v1/inbound", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range list.Data {
		if row.ID == m.ID {
			found = true
			if row.Source != "push" {
				t.Errorf("list source=%q want push", row.Source)
			}
		}
	}
	if !found {
		t.Fatal("stored inbound missing from list")
	}
	// Prove the read carries the stored value, not a handler constant.
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET source=$2 WHERE id=$1`, m.ID, "smtp"); err != nil {
		t.Fatal(err)
	}
	if got := get("/v1/inbound/" + m.ID); got != "smtp" {
		t.Errorf("detail source after update=%q want smtp", got)
	}
}
