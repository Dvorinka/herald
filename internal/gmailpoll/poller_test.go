package gmailpoll

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const raw1 = "From: sender@example.com\r\nTo: owner@example.com\r\nSubject: one\r\nMessage-ID: <g1@example.com>\r\n\r\nfirst\r\n"
const raw2 = "From: sender@example.com\r\nTo: owner@example.com\r\nSubject: two\r\nMessage-ID: <g2@example.com>\r\n\r\nsecond\r\n"

func fakeGmail(t *testing.T) *httptest.Server {
	t.Helper()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return false
		}
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/gmail/v1/users/me/profile", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"historyId": 100, "emailAddress": "owner@example.com"})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []map[string]any{{"id": "m1"}},
		})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"raw": base64.RawURLEncoding.EncodeToString([]byte(raw1))})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages/m2", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"raw": base64.RawURLEncoding.EncodeToString([]byte(raw2))})
	})
	mux.HandleFunc("/gmail/v1/users/me/history", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		if r.URL.Query().Get("startHistoryId") != "100" {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"history": []map[string]any{{
				"messagesAdded": []map[string]any{{"message": map[string]any{"id": "m2"}}},
			}},
			"historyId": 101,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestPollBootstrapThenHistory(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	key := secret.Key{1, 2, 3}
	proj, _, _, err := st.CreateProject(ctx, "gmail-test", "Gmail Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := fakeGmail(t)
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
		ProjectID: proj.ID, Name: "gmail", Type: store.InboundSourceGmail, Enabled: true,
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
		t.Fatalf("bootstrap stats: %+v", stats)
	}
	got, err := st.GetInboundSource(ctx, proj.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor != "100" {
		t.Fatalf("cursor after bootstrap = %q, want 100", got.Cursor)
	}

	stats = p.PollOnce(ctx)
	if stats.Ingested != 1 || stats.Failed != 0 {
		t.Fatalf("history stats: %+v, want 1 ingested", stats)
	}
	got, err = st.GetInboundSource(ctx, proj.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor != "101" {
		t.Fatalf("cursor after history = %q, want 101", got.Cursor)
	}
	msgs, _, err := st.ListInbound(ctx, proj.ID, store.InboundFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("stored %d messages, want 2", len(msgs))
	}
}
