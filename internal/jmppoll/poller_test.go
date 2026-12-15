package jmppoll

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// fakeJMAP serves session discovery, Email/query bootstrap,
// Email/get and one blob download for a one-message mailbox.
func fakeJMAP(t *testing.T) *httptest.Server {
	t.Helper()
	raw := "From: sender@example.com\r\nTo: owner@example.com\r\nSubject: hello\r\nMessage-ID: <j1@example.com>\r\n\r\nbody text\r\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"username":"owner@example.com","apiUrl":"/jmap","downloadUrl":"/download/{accountId}/{blobId}/{name}?type={type}","primaryAccounts":{"urn:ietf:params:jmap:mail":"acc1"},"state":"session-state"}`)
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
		respond := func(resp any) {
			out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, resp, "0"}}})
			_, _ = w.Write(out)
		}
		switch method {
		case "Email/query":
			respond(map[string]any{"accountId": "acc1", "queryState": "q1", "position": 0, "total": 1, "ids": []string{"em1"}})
		case "Email/get":
			respond(map[string]any{"accountId": "acc1", "state": "get-state", "list": []map[string]any{{"id": "em1", "blobId": "blob1", "size": len(raw), "receivedAt": "2026-01-02T03:04:05Z", "messageId": []string{"<j1@example.com>"}}}})
		case "Email/changes":
			respond(map[string]any{"accountId": "acc1", "oldState": "get-state", "newState": "get-state", "created": []string{}, "updated": []string{}, "destroyed": []string{}, "hasMoreChanges": false})
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/acc1/blob1/") {
			_, _ = io.WriteString(w, raw)
			return
		}
		w.WriteHeader(404)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestPollOnceStoresMessageAndAdvancesCursor(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	key := secret.Key{1, 2, 3}
	proj, _, _, err := st.CreateProject(ctx, "jmap-test", "JMAP Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := fakeJMAP(t)
	plain, err := store.InboundSourceCredentials{AccessToken: "tok"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	host := srv.URL
	src, err := st.CreateInboundSource(ctx, store.InboundSource{
		ProjectID: proj.ID, Name: "jmap", Type: store.InboundSourceJMAP, Enabled: true,
		Host: &host, CredentialsEncrypted: sealed,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}

	p := New(st, key, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.AllowInsecureHTTP = true
	p.HTTPClient = srv.Client()
	stats := p.PollOnce(ctx)
	if stats.Sources != 1 || stats.Ingested != 1 || stats.Failed != 0 {
		t.Fatalf("stats: %+v", stats)
	}
	msgs, _, err := st.ListInbound(ctx, proj.ID, store.InboundFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("stored inbound messages: %d, want 1", len(msgs))
	}
	got, err := st.GetInboundSource(ctx, proj.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor == "" {
		t.Fatal("cursor did not advance after successful sync")
	}
	// Second pass is a no-cursor-change delta with nothing new.
	stats = p.PollOnce(ctx)
	if stats.Ingested != 0 || stats.Failed != 0 {
		t.Fatalf("second pass stats: %+v, want no ingest/failure", stats)
	}
}
