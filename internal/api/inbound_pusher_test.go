package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetInboundRecordsPusher(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, _, _, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pusher, pusherPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "Inbound pusher", []apikey.Scope{apikey.Inbound, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, secondPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "Second pusher", []apikey.Scope{apikey.Inbound, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Pusher\r\nMessage-ID: <pusher@example.com>\r\n\r\nhello\r\n")
	push := func(token, remote string) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
		req.RemoteAddr = remote
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("inbound push: %d %s", rec.Code, rec.Body)
		}
		var accepted struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
			t.Fatalf("push response %q", rec.Body)
		}
		return accepted.ID
	}
	getDetail := func(t *testing.T, id string) struct {
		PusherAPIKeyID   *string `json:"pusher_api_key_id"`
		PusherAPIKeyName *string `json:"pusher_api_key_name"`
		PusherIP         *string `json:"pusher_ip"`
	} {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, pusherPlain, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("inbound detail: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			PusherAPIKeyID   *string `json:"pusher_api_key_id"`
			PusherAPIKeyName *string `json:"pusher_api_key_name"`
			PusherIP         *string `json:"pusher_ip"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("inbound detail json: %v", err)
		}
		return out
	}

	id := push(pusherPlain, "198.51.100.7:54321")
	out := getDetail(t, id)
	if out.PusherAPIKeyID == nil || *out.PusherAPIKeyID != pusher.ID {
		t.Errorf("pusher_api_key_id: got %v, want %s", out.PusherAPIKeyID, pusher.ID)
	}
	if out.PusherAPIKeyName == nil || *out.PusherAPIKeyName != "Inbound pusher" {
		t.Errorf("pusher_api_key_name: got %v, want Inbound pusher", out.PusherAPIKeyName)
	}
	if out.PusherIP == nil || *out.PusherIP != "198.51.100.7" {
		t.Errorf("pusher_ip: got %v, want 198.51.100.7", out.PusherIP)
	}

	// A byte-identical retry returns the existing row, so the first
	// pusher stands even when a different key pushes the same bytes.
	if retryID := push(secondPlain, "203.0.113.9:1111"); retryID != id {
		t.Fatalf("retry id %q, want original %q", retryID, id)
	}
	// The second key cannot read the detail back as the pusher; flip the
	// detail read to it to prove the stored fact did not move.
	rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, secondPlain, nil, nil)
	var retryOut struct {
		PusherAPIKeyID *string `json:"pusher_api_key_id"`
		PusherIP       *string `json:"pusher_ip"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &retryOut); err != nil {
		t.Fatalf("retry detail json: %v", err)
	}
	if retryOut.PusherAPIKeyID == nil || *retryOut.PusherAPIKeyID != pusher.ID {
		t.Errorf("after retry pusher_api_key_id: got %v, want first pusher %s", retryOut.PusherAPIKeyID, pusher.ID)
	}
	if retryOut.PusherIP == nil || *retryOut.PusherIP != "198.51.100.7" {
		t.Errorf("after retry pusher_ip: got %v, want 198.51.100.7", out.PusherIP)
	}

	// The pusher fact is detail-only: the list summary does not carry it.
	list := jsonRequest(t, r, "GET", "/v1/inbound", pusherPlain, nil, nil)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "pusher") {
		t.Fatalf("inbound list leaks pusher fact: %d %s", list.Code, list.Body)
	}
}
