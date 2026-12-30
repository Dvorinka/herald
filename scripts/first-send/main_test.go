package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseHostPort(t *testing.T) {
	got, err := parseHostPort("127.0.0.1:32768\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != "32768" {
		t.Fatalf("parseHostPort() = %q, want %q", got, "32768")
	}
	if _, err := parseHostPort("not-an-address"); err == nil {
		t.Fatal("parseHostPort() accepted invalid output")
	}
}

func TestParseInitKey(t *testing.T) {
	out := "Created project first-send-1 (prj_1).\n\nIts admin API key, shown this once. Store it now:\n\n  hk_live_abcdefghijklmnopqrstuvwxyz234567\n"
	key, err := parseInitKey(out)
	if err != nil {
		t.Fatal(err)
	}
	if key != "hk_live_abcdefghijklmnopqrstuvwxyz234567" {
		t.Fatalf("parseInitKey() = %q", key)
	}
	if _, err := parseInitKey("no key here"); err == nil {
		t.Fatal("parseInitKey() accepted output without a key")
	}
}

func TestComposeEnvOverridesManagedValues(t *testing.T) {
	env := composeEnv([]string{
		"PATH=/usr/bin",
		"HERALD_PORT=9000",
		"HERALD_SECRET_KEY=old",
		"HERALD_SMTP_HOST=example.com",
	}, "new-secret")

	values := map[string]int{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		values[name]++
		switch name {
		case "HERALD_PORT":
			if value != "0" {
				t.Fatalf("HERALD_PORT = %q, want 0", value)
			}
		case "HERALD_SECRET_KEY":
			if value != "new-secret" {
				t.Fatalf("HERALD_SECRET_KEY = %q, want new-secret", value)
			}
		case "HERALD_SMTP_HOST":
			if value != "example.com" {
				t.Fatalf("HERALD_SMTP_HOST = %q, want preserved env value", value)
			}
		}
	}
	for _, name := range managedEnv {
		if values[name] != 1 {
			t.Fatalf("%s appears %d times in compose env", name, values[name])
		}
	}
	if values["PATH"] != 1 {
		t.Fatalf("PATH appears %d times in compose env", values["PATH"])
	}
}

func TestSendEmailPostsExpectedRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/emails" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer hk_test_key" {
			t.Fatalf("Authorization = %q", got)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "first-send-test" {
			t.Fatalf("Idempotency-Key = %q", got)
		}
		var body sendEmailRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Subject != "herald first-send smoke" || len(body.To) != 1 || body.To[0] != "sink@example.com" || !strings.Contains(body.From, "@herald.test>") {
			t.Fatalf("unexpected email body: %+v", body)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"em_123","status":"queued"}`))
	}))
	defer server.Close()

	id, err := sendEmail(context.Background(), server.Client(), server.URL, "hk_test_key", "first-send-test", "herald.test")
	if err != nil {
		t.Fatal(err)
	}
	if id != "em_123" {
		t.Fatalf("sendEmail() id = %q", id)
	}
}

func TestPollEmailWaitsForProviderAcceptance(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		status := "queued"
		provider := ""
		providerMessageID := ""
		if calls > 1 {
			status = "sent"
			provider = "smtp"
			providerMessageID = "mailpit-1"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":                  "em_123",
			"status":              status,
			"provider":            provider,
			"provider_message_id": providerMessageID,
			"subject":             "herald first-send smoke",
		})
	}))
	defer server.Close()

	email, err := pollEmail(context.Background(), server.Client(), server.URL, "hk_test_key", "em_123")
	if err != nil {
		t.Fatal(err)
	}
	if email.Status != "sent" || deref(email.ProviderMessageID) != "mailpit-1" {
		t.Fatalf("pollEmail() = %+v", email)
	}
}

func TestCheckMailpitFindsCapturedMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/messages" {
			t.Fatalf("unexpected mailpit path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{{
				"Subject": "herald first-send smoke",
				"To":      []map[string]any{{"Address": "sink@example.com"}},
			}},
		})
	}))
	defer server.Close()

	if err := checkMailpit(context.Background(), server.Client(), server.URL, "herald first-send smoke"); err != nil {
		t.Fatal(err)
	}
}
