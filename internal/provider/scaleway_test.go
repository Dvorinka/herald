package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type capturedScalewayRequest struct {
	path  string
	token string
	body  map[string]any
	raw   []byte
}

func fakeScaleway(t *testing.T, status int, response string, captured *capturedScalewayRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.token = r.Header.Get("X-Auth-Token")
		captured.raw = raw
		_ = json.Unmarshal(raw, &captured.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestScalewaySendRequestShape(t *testing.T) {
	var captured capturedScalewayRequest
	srv := fakeScaleway(t, http.StatusOK, `{"emails":[{"id":"scw-1","message_id":"msg-1"}]}`, &captured)
	p, err := NewScaleway(ScalewayConfig{APIKey: "scw-secret", ProjectID: "proj-1", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), postmarkTestMessage(t))
	if err != nil {
		t.Fatal(err)
	}
	if id != "msg-1" {
		t.Fatalf("message id = %q, want msg-1", id)
	}
	if captured.path != "/regions/fr-par/emails" || captured.token != "scw-secret" {
		t.Fatalf("path=%q token=%q", captured.path, captured.token)
	}
	body := captured.body
	if body["project_id"] != "proj-1" || body["subject"] != "Welcome" || body["text"] != "hello text" || body["html"] != "<p>hello</p>" {
		t.Fatalf("fields wrong (body %s)", captured.raw)
	}
	from, _ := body["from"].(map[string]any)
	if from["email"] != "app@example.com" || from["name"] != "App" {
		t.Fatalf("from = %v (body %s)", from, captured.raw)
	}
	found := map[string]string{}
	for _, h := range body["additional_headers"].([]any) {
		m := h.(map[string]any)
		found[m["key"].(string)] = m["value"].(string)
	}
	if found["X-Herald-Email-Id"] != "em_postmark1" || found["Reply-To"] != "reply@example.com" || found["X-Custom"] != "42" {
		t.Fatalf("headers = %v (body %s)", found, captured.raw)
	}
}

func TestScalewayErrorClassification(t *testing.T) {
	var captured capturedScalewayRequest
	srv := fakeScaleway(t, http.StatusBadRequest, `{"message":"to@example.com is invalid"}`, &captured)
	p, err := NewScaleway(ScalewayConfig{APIKey: "k", ProjectID: "p1", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Send(context.Background(), postmarkTestMessage(t))
	if err == nil || IsTransient(err) || !strings.Contains(err.Error(), "to@example.com") {
		t.Fatalf("err = %v, want permanent naming recipient", err)
	}
}

func TestScalewayTransientClassification(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		var captured capturedScalewayRequest
		srv := fakeScaleway(t, status, `{"message":"try later"}`, &captured)
		p, err := NewScaleway(ScalewayConfig{APIKey: "k", ProjectID: "p1", BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Send(context.Background(), postmarkTestMessage(t)); err == nil || !IsTransient(err) {
			t.Fatalf("status %d err = %v, want transient", status, err)
		}
	}
}

func TestScalewayTestConnection(t *testing.T) {
	var captured capturedScalewayRequest
	srv := fakeScaleway(t, http.StatusOK, `{}`, &captured)
	p, err := NewScaleway(ScalewayConfig{APIKey: "k", ProjectID: "p1", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatal(err)
	}
	if captured.path != "/regions/fr-par/domains" {
		t.Fatalf("path = %q, want /regions/fr-par/domains", captured.path)
	}
}

func TestScalewayNeedsProject(t *testing.T) {
	if _, err := NewScaleway(ScalewayConfig{APIKey: "k"}); err == nil {
		t.Fatal("want error without project_id")
	}
}
