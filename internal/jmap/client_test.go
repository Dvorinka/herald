package jmap

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const rawMail = "From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\nMessage-ID: <m1@example.com>\r\n\r\nbody\r\n"

func fakeJMAP(t *testing.T, changesErr bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, `{"username":"u@example.com","apiUrl":"/jmap","downloadUrl":"/download/{accountId}/{blobId}/{name}?type={type}","primaryAccounts":{"urn:ietf:params:jmap:mail":"acc1"},"state":"s0"}`)
	})
	mux.HandleFunc("/jmap", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			MethodCalls []json.RawMessage `json:"methodCalls"`
		}
		_ = json.Unmarshal(body, &req)
		var call []json.RawMessage
		_ = json.Unmarshal(req.MethodCalls[0], &call)
		var method string
		_ = json.Unmarshal(call[0], &method)
		var resp any
		switch method {
		case "Email/query":
			resp = map[string]any{"accountId": "acc1", "queryState": "q1", "canCalculateChanges": true, "position": 0, "ids": []string{"em1"}}
		case "Email/changes":
			if changesErr {
				_, _ = io.WriteString(w, `{"methodResponses":[["error",{"type":"cannotCalculateChanges","description":"stubborn"},"0"]]}`)
				return
			}
			resp = map[string]any{"accountId": "acc1", "oldState": "s1", "newState": "s2", "created": []string{"em2"}, "updated": []string{}, "destroyed": []string{"em0"}, "hasMoreChanges": false}
		case "Email/get":
			resp = map[string]any{"accountId": "acc1", "list": []map[string]any{{"id": "em1", "blobId": "blob1", "size": len(rawMail), "receivedAt": "2026-01-02T03:04:05Z", "messageId": "<m1@example.com>"}}}
		default:
			w.WriteHeader(400)
			return
		}
		out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, resp, "0"}}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/acc1/blob1/") {
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, rawMail)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestJMAPBootstrapQueryChangesDownload(t *testing.T) {
	srv := fakeJMAP(t, false)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, err := c.DiscoverSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sess.MailAccountID() != "acc1" || !strings.HasSuffix(sess.APIURL, "/jmap") {
		t.Fatalf("session=%+v", sess)
	}
	ids, _, err := c.QueryRecent(ctx, "acc1", "inbox", 10)
	if err != nil || len(ids) != 1 || ids[0] != "em1" {
		t.Fatalf("query ids=%v err=%v", ids, err)
	}
	ch, err := c.Changes(ctx, "acc1", "s1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if ch.NewState != "s2" || len(ch.Created) != 1 || ch.Created[0] != "em2" || len(ch.Destroyed) != 1 {
		t.Fatalf("changes=%+v", ch)
	}
	metas, err := c.GetMeta(ctx, "acc1", ids)
	if err != nil || len(metas) != 1 || metas[0].BlobID != "blob1" {
		t.Fatalf("metas=%v err=%v", metas, err)
	}
	raw, err := c.DownloadRaw(ctx, "acc1", metas[0].BlobID, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != rawMail {
		t.Fatalf("raw mismatch %q", raw)
	}
	if _, err := c.DownloadRaw(ctx, "acc1", "blob1", 4); err == nil || !strings.Contains(err.Error(), "maxBytes") {
		t.Fatalf("size limit not enforced: %v", err)
	}
}

func TestJMAPCannotCalculateChanges(t *testing.T) {
	srv := fakeJMAP(t, true)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Changes(context.Background(), "acc1", "s1", 10)
	if err == nil || !IsCannotCalculateChanges(err) {
		t.Fatalf("err=%v want cannotCalculateChanges", err)
	}
}

func TestJMAPAuthRejected(t *testing.T) {
	srv := fakeJMAP(t, false)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DiscoverSession(context.Background()); err == nil {
		t.Fatal("bad token accepted")
	}
}
