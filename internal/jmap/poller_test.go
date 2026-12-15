package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// pollerFake serves discovery, query/changes/get and downloads for a
// tiny mailbox: em1/blob1, em2/blob2.
type pollerFakeOpts struct {
	cannotCalculate bool
	// changesBySince maps sinceState -> (created, newState, hasMore).
	// Key "" is not used; delta always starts from a cursor.
	changesBySince map[string]pollerChange
	queryIDs       []string
	getState       string
}

type pollerChange struct {
	created  []string
	newState string
	hasMore  bool
}

func pollerFake(t *testing.T, opts pollerFakeOpts) *httptest.Server {
	t.Helper()
	blobs := map[string]string{
		"blob1": "From: a@example.com\r\n\r\none\r\n",
		"blob2": "From: a@example.com\r\n\r\ntwo\r\n",
	}
	idToBlob := map[string]string{"em1": "blob1", "em2": "blob2"}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"username":"u","apiUrl":"/jmap","downloadUrl":"/download/{accountId}/{blobId}/{name}?type={type}","primaryAccounts":{"urn:ietf:params:jmap:mail":"acc1"},"state":"session-state"}`)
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
		var params map[string]any
		_ = json.Unmarshal(call[1], &params)
		respond := func(resp any) {
			out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, resp, "0"}}})
			_, _ = w.Write(out)
		}
		switch method {
		case "Email/query":
			ids := opts.queryIDs
			if ids == nil {
				ids = []string{"em1"}
			}
			respond(map[string]any{"accountId": "acc1", "queryState": "q1", "ids": ids})
		case "Email/changes":
			if opts.cannotCalculate {
				_, _ = io.WriteString(w, `{"methodResponses":[["error",{"type":"cannotCalculateChanges","description":"stubborn"},"0"]]}`)
				return
			}
			since, _ := params["sinceState"].(string)
			ch, ok := opts.changesBySince[since]
			if !ok {
				respond(map[string]any{"accountId": "acc1", "oldState": since, "newState": since, "created": []string{}, "hasMoreChanges": false})
				return
			}
			respond(map[string]any{"accountId": "acc1", "oldState": since, "newState": ch.newState, "created": ch.created, "updated": []string{}, "destroyed": []string{}, "hasMoreChanges": ch.hasMore})
		case "Email/get":
			state := opts.getState
			if state == "" {
				state = "get-state"
			}
			var ids []string
			if raw, ok := params["ids"]; ok {
				if arr, ok := raw.([]any); ok {
					for _, v := range arr {
						if s, ok := v.(string); ok {
							ids = append(ids, s)
						}
					}
				}
			}
			var list []map[string]any
			for _, id := range ids {
				list = append(list, map[string]any{"id": id, "blobId": idToBlob[id], "size": 10, "receivedAt": "2026-01-02T03:04:05Z", "messageId": []string{"<" + id + "@example.com>"}})
			}
			if list == nil {
				list = []map[string]any{}
			}
			respond(map[string]any{"accountId": "acc1", "state": state, "list": list})
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		for blob, content := range blobs {
			if strings.Contains(r.URL.Path, "/acc1/"+blob+"/") {
				_, _ = io.WriteString(w, content)
				return
			}
		}
		w.WriteHeader(404)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func pollerClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPollerDeltaStoreBeforeCursor(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{
		changesBySince: map[string]pollerChange{"s1": {created: []string{"em1"}, newState: "s2"}},
	})
	var stored []string
	var saved []string
	p := &Poller{
		Client:   pollerClient(t, srv),
		MaxBytes: 1 << 20,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			if len(saved) != 0 {
				t.Errorf("cursor saved before store completed")
			}
			stored = append(stored, meta.ID+":"+string(raw))
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error {
			saved = append(saved, state)
			return nil
		},
	}
	next, n, err := p.SyncOnce(context.Background(), "acc1", "inbox", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if next != "s2" || n != 1 {
		t.Fatalf("next=%q ingested=%d want s2/1", next, n)
	}
	if len(stored) != 1 || !strings.Contains(stored[0], "one") {
		t.Fatalf("stored=%v", stored)
	}
	if len(saved) != 1 || saved[0] != "s2" {
		t.Fatalf("saved=%v want [s2]", saved)
	}
}

func TestPollerStoreFailureLeavesCursorUntouched(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{
		changesBySince: map[string]pollerChange{"s1": {created: []string{"em1", "em2"}, newState: "s2"}},
	})
	calls := 0
	saveCalls := 0
	p := &Poller{
		Client:   pollerClient(t, srv),
		MaxBytes: 1 << 20,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			calls++
			if calls == 2 {
				return errors.New("disk full")
			}
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error {
			saveCalls++
			return nil
		},
	}
	next, _, err := p.SyncOnce(context.Background(), "acc1", "inbox", "s1")
	if err == nil {
		t.Fatal("want store error")
	}
	if saveCalls != 0 {
		t.Fatalf("SaveCursor called %d times on mid-batch failure, want 0", saveCalls)
	}
	if next != "s1" {
		t.Fatalf("next=%q want untouched cursor s1", next)
	}
}

func TestPollerBootstrapOnCannotCalculateChanges(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{
		cannotCalculate: true,
		queryIDs:        []string{"em1", "em2"},
		getState:        "boot-state",
	})
	var stored []string
	var saved []string
	p := &Poller{
		Client:   pollerClient(t, srv),
		MaxBytes: 1 << 20,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			stored = append(stored, meta.ID)
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error {
			saved = append(saved, state)
			return nil
		},
	}
	next, n, err := p.SyncOnce(context.Background(), "acc1", "inbox", "stale-cursor")
	if err != nil {
		t.Fatal(err)
	}
	if next != "boot-state" || n != 2 {
		t.Fatalf("next=%q ingested=%d want boot-state/2", next, n)
	}
	if len(stored) != 2 || len(saved) != 1 || saved[0] != "boot-state" {
		t.Fatalf("stored=%v saved=%v", stored, saved)
	}
}

func TestPollerBootstrapEmptyCursor(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{queryIDs: []string{"em1"}, getState: "fresh-state"})
	var saved []string
	p := &Poller{
		Client:       pollerClient(t, srv),
		MaxBytes:     1 << 20,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error { return nil },
		SaveCursor:   func(_ context.Context, state string) error { saved = append(saved, state); return nil },
	}
	next, n, err := p.SyncOnce(context.Background(), "acc1", "inbox", "")
	if err != nil || next != "fresh-state" || n != 1 {
		t.Fatalf("next=%q n=%d err=%v", next, n, err)
	}
	if len(saved) != 1 || saved[0] != "fresh-state" {
		t.Fatalf("saved=%v", saved)
	}
}

func TestPollerHasMoreChangesMultiPage(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{
		changesBySince: map[string]pollerChange{
			"s1": {created: []string{"em1"}, newState: "s2", hasMore: true},
			"s2": {created: []string{"em2"}, newState: "s3", hasMore: false},
		},
	})
	var stored []string
	var saved []string
	p := &Poller{
		Client:   pollerClient(t, srv),
		MaxBytes: 1 << 20,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			stored = append(stored, meta.ID)
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error {
			saved = append(saved, state)
			return nil
		},
	}
	next, n, err := p.SyncOnce(context.Background(), "acc1", "inbox", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if next != "s3" || n != 2 {
		t.Fatalf("next=%q ingested=%d want s3/2", next, n)
	}
	if len(stored) != 2 {
		t.Fatalf("stored=%v", stored)
	}
	if len(saved) == 0 || saved[len(saved)-1] != "s3" {
		t.Fatalf("saved=%v want last s3", saved)
	}
}
