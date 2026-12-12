package herald

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSendEmailSendsIdempotencyKeyAndAuth(t *testing.T) {
	var gotKey, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("Idempotency-Key")
		gotAuth = r.Header.Get("Authorization")
		var req SendEmailRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Subject != "hi" {
			t.Errorf("subject = %q", req.Subject)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"em_1","status":"queued"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "hk_test_x")
	out, err := c.SendEmail(context.Background(), SendEmailRequest{
		From: "a@b.co", To: []string{"c@d.co"}, Subject: "hi", Text: "x",
	}, "k-1")
	if err != nil {
		t.Fatal(err)
	}
	if out.ID != "em_1" {
		t.Errorf("id = %q", out.ID)
	}
	if gotKey != "k-1" {
		t.Errorf("Idempotency-Key = %q", gotKey)
	}
	if gotAuth != "Bearer hk_test_x" {
		t.Errorf("Authorization = %q", gotAuth)
	}
}

func TestErrorShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"nope","request_id":"req_1"}}`))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "k").GetEmail(context.Background(), "em_nope")
	e, ok := err.(*Error)
	if !ok || e.Code != "not_found" || e.Status != 404 || e.RequestID != "req_1" {
		t.Fatalf("err = %#v", err)
	}
}
