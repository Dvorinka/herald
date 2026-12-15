package graphpoll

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

const rawMsg = "From: sender@example.com\r\nTo: owner@example.com\r\nSubject: hello\r\nMessage-ID: <g1@example.com>\r\n\r\nbody text\r\n"

// fakeGraph serves messages/delta (initial + token passes) and
// $value downloads for a one-message mailbox.
func fakeGraph(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/v1.0/users/me/messages/delta", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		tok := r.URL.Query().Get("$deltatoken")
		base := srv.URL + "/v1.0/users/me/messages/delta"
		switch tok {
		case "":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value":            []map[string]any{{"id": "m1"}},
				"@odata.deltaLink": base + "?$deltatoken=tok1",
			})
		case "tok1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value":            []map[string]any{},
				"@odata.deltaLink": base + "?$deltatoken=tok2",
			})
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/v1.0/users/me/messages/m1/$value", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, rawMsg)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestPollOnceStoresMessageAndAdvancesCursor(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	key := secret.Key{1, 2, 3}
	proj, _, _, err := st.CreateProject(ctx, "graph-test", "Graph Test", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := fakeGraph(t)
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
		ProjectID: proj.ID, Name: "graph", Type: store.InboundSourceGraph, Enabled: true,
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
	if got.Cursor != "tok1" {
		t.Fatalf("cursor = %q, want tok1", got.Cursor)
	}
	// Second pass continues from the delta token: nothing new,
	// cursor advances to tok2.
	stats = p.PollOnce(ctx)
	if stats.Ingested != 0 || stats.Failed != 0 {
		t.Fatalf("second pass stats: %+v, want no ingest/failure", stats)
	}
	got, err = st.GetInboundSource(ctx, proj.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor != "tok2" {
		t.Fatalf("cursor after second pass = %q, want tok2", got.Cursor)
	}
	if !strings.Contains(rawMsg, "hello") {
		t.Fatal("fixture sanity")
	}
}
