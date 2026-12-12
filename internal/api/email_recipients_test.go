package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetEmailListsRecipientsWithStatuses(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from":    "Billing <billing@example.com>",
		"to":      []string{"to@example.com"},
		"cc":      []string{"cc@example.com"},
		"bcc":     []string{"bcc@example.com"},
		"subject": "Recipients", "text": "body",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("send response: %v", err)
	}

	for id, want := range map[string][]struct{ Kind, Address, Status string }{
		sent.ID: {
			{"to", "to@example.com", "queued"},
			{"cc", "cc@example.com", "queued"},
			{"bcc", "bcc@example.com", "queued"},
		},
		sendScheduled(t, r, key, time.Now().Add(time.Hour)): {
			{"to", "jordan@example.com", "queued"},
		},
	} {
		rec := jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d %s", id, rec.Code, rec.Body)
		}
		var out struct {
			Recipients []struct {
				Kind    string `json:"kind"`
				Address string `json:"address"`
				Status  string `json:"status"`
			} `json:"recipients"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("get response: %v", err)
		}
		if len(out.Recipients) != len(want) {
			t.Fatalf("recipients %s: got %v, want %v", id, out.Recipients, want)
		}
		for i, w := range want {
			got := out.Recipients[i]
			if got.Kind != w.Kind || got.Address != w.Address || got.Status != w.Status {
				t.Errorf("recipient %d: got %+v, want %+v", i, got, w)
			}
		}
	}
}
