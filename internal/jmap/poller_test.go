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
	// order, when set, records the JMAP method names in call order.
	order *[]string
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
		if opts.order != nil {
			*opts.order = append(*opts.order, method)
		}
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
			position := 0
			if v, ok := params["position"].(float64); ok {
				position = int(v)
			}
			limit := len(ids)
			if v, ok := params["limit"].(float64); ok && int(v) > 0 {
				limit = int(v)
			}
			page := []string{}
			if position < len(ids) {
				end := position + limit
				if end > len(ids) {
					end = len(ids)
				}
				page = ids[position:end]
			}
			respond(map[string]any{"accountId": "acc1", "queryState": "q1", "position": position, "total": len(ids), "ids": page})
		case "Email/queryChanges":
			if opts.cannotCalculate {
				_, _ = io.WriteString(w, `{"methodResponses":[["error",{"type":"cannotCalculateChanges","description":"stubborn"},"0"]]}`)
				return
			}
			since, _ := params["sinceQueryState"].(string)
			ch, ok := opts.changesBySince[since]
			if !ok {
				respond(map[string]any{"accountId": "acc1", "oldQueryState": since, "newQueryState": since, "added": []any{}, "removed": []string{}, "total": 0, "hasMoreChanges": false})
				return
			}
			added := make([]map[string]any, 0, len(ch.created))
			for i, id := range ch.created {
				added = append(added, map[string]any{"id": id, "index": i})
			}
			respond(map[string]any{"accountId": "acc1", "oldQueryState": since, "newQueryState": ch.newState, "added": added, "removed": []string{}, "total": len(ch.created), "hasMoreChanges": ch.hasMore})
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
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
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
		Client:    pollerClient(t, srv),
		MaxBytes:  1 << 20,
		BatchSize: 1, // recovery must page through BOTH ids, not just page 1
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
	// Mailbox-scoped bootstrap saves page 0's queryState ("q1"), not
	// the Email/get state, so queryChanges deltas start from the
	// query snapshot.
	if next != "q1" || n != 2 {
		t.Fatalf("next=%q ingested=%d want q1/2", next, n)
	}
	if len(stored) != 2 || len(saved) != 1 || saved[0] != "q1" {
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
	if err != nil || next != "q1" || n != 1 {
		t.Fatalf("next=%q n=%d err=%v want q1/1 (mailbox queryState)", next, n, err)
	}
	if len(saved) != 1 || saved[0] != "q1" {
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

func TestPollerRequiresStoreMessage(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{
		changesBySince: map[string]pollerChange{"s1": {created: []string{"em1"}, newState: "s2"}},
	})
	saveCalls := 0
	p := &Poller{
		Client:     pollerClient(t, srv),
		MaxBytes:   1 << 20,
		SaveCursor: func(_ context.Context, state string) error { saveCalls++; return nil },
	}
	for _, tc := range []struct{ mailbox, cursor string }{{"inbox", "s1"}, {"inbox", ""}, {"", "s1"}} {
		next, n, err := p.SyncOnce(context.Background(), "acc1", tc.mailbox, tc.cursor)
		if err == nil {
			t.Fatalf("SyncOnce(mailbox=%q cursor=%q) without StoreMessage accepted", tc.mailbox, tc.cursor)
		}
		if next != tc.cursor || n != 0 {
			t.Fatalf("next=%q n=%d want untouched cursor %q/0", next, n, tc.cursor)
		}
	}
	if saveCalls != 0 {
		t.Fatalf("SaveCursor called %d times without StoreMessage, want 0", saveCalls)
	}
}

func TestPollerAccountWideBootstrapCapturesStateBeforeQuery(t *testing.T) {
	var order []string
	srv := pollerFake(t, pollerFakeOpts{queryIDs: []string{"em1", "em2"}, getState: "pre-state", order: &order})
	var stored, saved []string
	p := &Poller{
		Client:    pollerClient(t, srv),
		MaxBytes:  1 << 20,
		BatchSize: 1,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			stored = append(stored, meta.ID)
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error { saved = append(saved, state); return nil },
	}
	next, n, err := p.SyncOnce(context.Background(), "acc1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if next != "pre-state" || n != 2 {
		t.Fatalf("next=%q n=%d want pre-state/2 (state captured before query)", next, n)
	}
	if len(stored) != 2 || len(saved) != 1 || saved[0] != "pre-state" {
		t.Fatalf("stored=%v saved=%v", stored, saved)
	}
	// The very first JMAP call must be Email/get (state capture),
	// before any Email/query page.
	if len(order) == 0 || order[0] != "Email/get" {
		t.Fatalf("call order=%v want Email/get first", order)
	}
	queryIdx := -1
	for i, m := range order {
		if m == "Email/query" {
			queryIdx = i
			break
		}
	}
	if queryIdx <= 0 {
		t.Fatalf("call order=%v want Email/query after state capture", order)
	}
}

func TestPollerBootstrapPagingFailureNeverAdvancesCursor(t *testing.T) {
	srv := pollerFake(t, pollerFakeOpts{queryIDs: []string{"em1", "em2"}, getState: "pre-state"})
	calls := 0
	saveCalls := 0
	p := &Poller{
		Client:    pollerClient(t, srv),
		MaxBytes:  1 << 20,
		BatchSize: 1,
		StoreMessage: func(_ context.Context, meta EmailMeta, raw []byte) error {
			calls++
			if calls == 2 {
				return errors.New("disk full on page 2")
			}
			return nil
		},
		SaveCursor: func(_ context.Context, state string) error { saveCalls++; return nil },
	}
	next, _, err := p.SyncOnce(context.Background(), "acc1", "inbox", "")
	if err == nil {
		t.Fatal("want store error on second page")
	}
	if saveCalls != 0 || next != "" {
		t.Fatalf("cursor advanced on mid-bootstrap failure: next=%q saves=%d", next, saveCalls)
	}
}
