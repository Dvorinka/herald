package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestTelnyxSenderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "telnyx", "kind": "telnyx", "from_number": "+15551234567",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key") {
		t.Fatalf("telnyx without api_key: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "telnyx", "kind": "telnyx", "from_number": "INVICO",
		"credentials": map[string]any{"api_key": "KEY123"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "E.164") {
		t.Fatalf("telnyx alphanumeric from: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "telnyx", "kind": "telnyx", "from_number": "+15551234567",
		"credentials": map[string]any{"api_key": "KEY123"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create telnyx sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "KEY123") {
		t.Fatalf("telnyx create response leaks api key: %s", rec.Body)
	}
}

func TestNtfyGotifyPushSenderValidation(t *testing.T) {
	d := deps(testdb.New(t))
	allowLocal, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = allowLocal
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "ntfy", "kind": "ntfy",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "server_url") {
		t.Fatalf("ntfy without server_url: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "ntfy", "kind": "ntfy", "config": map[string]any{"server_url": "http://127.0.0.1:8081", "topic": "alerts"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ntfy sender: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "gotify", "kind": "gotify", "config": map[string]any{"server_url": "http://127.0.0.1:8082"},
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("gotify without token: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/push/senders", key, map[string]any{
		"name": "gotify", "kind": "gotify", "config": map[string]any{"server_url": "http://127.0.0.1:8082"},
		"credentials": map[string]any{"token": "gotify-app-token"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create gotify sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "gotify-app-token") {
		t.Fatalf("gotify create response leaks token: %s", rec.Body)
	}
}
