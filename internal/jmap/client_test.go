package jmap

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
			resp = map[string]any{"accountId": "acc1", "state": "sGet", "list": []map[string]any{{"id": "em1", "blobId": "blob1", "size": len(rawMail), "receivedAt": "2026-01-02T03:04:05Z", "messageId": []string{"<m1@example.com>"}}}}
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
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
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
	if len(metas[0].MessageID) != 1 || metas[0].MessageID[0] != "<m1@example.com>" {
		t.Fatalf("messageId=%v want [<m1@example.com>]", metas[0].MessageID)
	}
	metas2, state, err := c.GetMetaWithState(ctx, "acc1", ids)
	if err != nil || len(metas2) != 1 || state != "sGet" {
		t.Fatalf("metas2=%v state=%q err=%v", metas2, state, err)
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
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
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
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "wrong", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DiscoverSession(context.Background()); err == nil {
		t.Fatal("bad token accepted")
	}
}

// jmapTestServer builds a server whose session advertises apiURL /
// downloadURL verbatim, with a /jmap handler answering Email/query.
func jmapSessionServer(t *testing.T, apiURL, downloadURL string, onJMAP func(w http.ResponseWriter, method string)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"username": "u@example.com", "apiUrl": apiURL, "downloadUrl": downloadURL,
			"primaryAccounts": map[string]string{"urn:ietf:params:jmap:mail": "acc1"}, "state": "s0",
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			MethodCalls []json.RawMessage `json:"methodCalls"`
		}
		_ = json.Unmarshal(body, &req)
		var call []json.RawMessage
		method := ""
		if len(req.MethodCalls) > 0 {
			_ = json.Unmarshal(req.MethodCalls[0], &call)
			if len(call) > 0 {
				_ = json.Unmarshal(call[0], &method)
			}
		}
		if onJMAP != nil {
			onJMAP(w, method)
			return
		}
		out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, map[string]any{"accountId": "acc1", "queryState": "q1", "ids": []string{"em1"}}, "0"}}})
		_, _ = w.Write(out)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestJMAPQueryWireAndNullMessageID(t *testing.T) {
	var capturedParams map[string]any
	var mode atomic.Int32 // 0=query capture, 1=get null messageId
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"username":"u","apiUrl":"/jmap","downloadUrl":"/download/{accountId}/{blobId}/{name}?type={type}","primaryAccounts":{"urn:ietf:params:jmap:mail":"acc1"},"state":"s0"}`)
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
		if method == "Email/query" {
			_ = json.Unmarshal(call[1], &capturedParams)
			mode.Store(1)
			out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, map[string]any{"accountId": "acc1", "queryState": "q1", "ids": []string{"em1"}}, "0"}}})
			_, _ = w.Write(out)
			return
		}
		out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{method, map[string]any{"accountId": "acc1", "state": "sNull", "list": []map[string]any{{"id": "em1", "blobId": "blob1", "messageId": nil}}}, "0"}}})
		_, _ = w.Write(out)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := c.QueryRecent(ctx, "acc1", "inboxId", 10); err != nil {
		t.Fatal(err)
	}
	sortRaw, _ := json.Marshal(capturedParams["sort"])
	if string(sortRaw) != `[{"isAscending":false,"property":"receivedAt"}]` {
		t.Fatalf("sort=%s want RFC8621 receivedAt descending comparator", sortRaw)
	}
	filter, _ := capturedParams["filter"].(map[string]any)
	if filter["inMailbox"] != "inboxId" {
		t.Fatalf("filter=%v want inMailbox=inboxId", filter)
	}
	if _, bad := filter["mailboxId"]; bad {
		t.Fatalf("filter must not use mailboxId: %v", filter)
	}
	if capturedParams["position"] != float64(0) || capturedParams["limit"] != float64(10) || capturedParams["calculateTotal"] != true {
		t.Fatalf("query paging params=%v want position=0 limit=10 calculateTotal=true", capturedParams)
	}
	metas, state, err := c.GetMetaWithState(ctx, "acc1", []string{"em1"})
	if err != nil || len(metas) != 1 || metas[0].MessageID != nil || state != "sNull" {
		t.Fatalf("null messageId decode: metas=%+v state=%q err=%v", metas, state, err)
	}
}

func TestJMAPDisallowedOriginDiscovery(t *testing.T) {
	var evilHits atomic.Int32
	var evilAuth atomic.Value
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		evilAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{}`)
	}))
	defer evil.Close()

	for _, tc := range []struct {
		name string
		api  string
		dl   string
	}{
		{"apiUrl", evil.URL + "/jmap", "/download/{accountId}/{blobId}"},
		{"downloadUrl", "/jmap", evil.URL + "/download/{accountId}/{blobId}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evilHits.Store(0)
			srv := jmapSessionServer(t, tc.api, tc.dl, nil)
			c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.DiscoverSession(context.Background()); err == nil {
				t.Fatal("disallowed third-party origin accepted at discovery")
			}
			if evilHits.Load() != 0 {
				t.Fatalf("evil origin hit %d times; credentials must not be sent there", evilHits.Load())
			}
			if v := evilAuth.Load(); v != nil && v != "" {
				t.Fatalf("evil origin received Authorization %q", v)
			}
		})
	}
}

func TestJMAPAllowedOriginsPermitsSecondary(t *testing.T) {
	var evilHits atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		_, _ = io.WriteString(w, `{"methodResponses":[["Email/query",{"accountId":"acc1","queryState":"q1","ids":["em1"]},"0"]]}`)
	}))
	defer evil.Close()
	srv := jmapSessionServer(t, evil.URL+"/jmap", "/download/{accountId}/{blobId}", nil)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowedOrigins: []string{evil.URL}, AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, err := c.DiscoverSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sess.APIURL != evil.URL+"/jmap" {
		t.Fatalf("apiUrl=%q", sess.APIURL)
	}
	ids, _, err := c.QueryRecent(ctx, "acc1", "", 5)
	if err != nil || len(ids) != 1 {
		t.Fatalf("query via allowed origin: ids=%v err=%v", ids, err)
	}
	if evilHits.Load() == 0 {
		t.Fatal("allowed secondary origin was never used")
	}
}

func TestJMAPCrossOriginRedirectBlocked(t *testing.T) {
	var evilHits atomic.Int32
	var evilAuth atomic.Value
	evilAuth.Store("")
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		evilAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"username":"pwned"}`)
	}))
	defer evil.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/.well-known/jmap", http.StatusFound)
	}))
	defer good.Close()
	caller := good.Client()
	c, err := New(Config{BaseURL: good.URL, AccessToken: "test-token", HTTPClient: caller, AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if caller.CheckRedirect != nil {
		t.Fatal("caller client mutated; New must clone it")
	}
	if _, err := c.DiscoverSession(context.Background()); err == nil {
		t.Fatal("cross-origin redirect accepted")
	}
	if evilHits.Load() != 0 {
		t.Fatalf("redirect target hit %d times, want 0", evilHits.Load())
	}
	if got := evilAuth.Load(); got != "" {
		t.Fatalf("Authorization leaked to redirect target: %q", got)
	}
}

func TestJMAPDefaultClientBlocksLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"username":"u","apiUrl":"/jmap","state":"s0"}`)
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", AllowInsecureHTTP: true}) // no HTTPClient: netguard default
	if err != nil {
		t.Fatal(err)
	}
	if c.client == nil || c.client.Transport == nil {
		t.Fatal("default client must use netguard transport, not a bare client")
	}
	if _, err := c.DiscoverSession(context.Background()); err == nil {
		t.Fatal("loopback allowed by default netguard client")
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server hit %d times under netguard default", hits.Load())
	}
}

func TestJMAPRejectsCleartextHTTPByDefault(t *testing.T) {
	if _, err := New(Config{BaseURL: "http://example.com", AccessToken: "t"}); err == nil {
		t.Fatal("default config accepted cleartext http BaseURL")
	}
	if _, err := New(Config{SessionURL: "http://example.com/jmap", AccessToken: "t"}); err == nil {
		t.Fatal("default config accepted cleartext http SessionURL")
	}
	if _, err := New(Config{BaseURL: "https://example.com", AccessToken: "t", AllowedOrigins: []string{"http://example.com"}}); err == nil {
		t.Fatal("default config accepted cleartext http AllowedOrigins")
	}
	if _, err := New(Config{BaseURL: "http://example.com", AccessToken: "t", AllowInsecureHTTP: true}); err != nil {
		t.Fatalf("AllowInsecureHTTP opt-in rejected: %v", err)
	}
	if _, err := New(Config{BaseURL: "https://example.com", AccessToken: "t"}); err != nil {
		t.Fatalf("https rejected: %v", err)
	}
}

func TestJMAPDownloadDefaultLimitOverflowErrors(t *testing.T) {
	if defaultMaxDownloadBytes != 64<<20 {
		t.Fatalf("defaultMaxDownloadBytes=%d want 64MiB", defaultMaxDownloadBytes)
	}
	srv := fakeJMAP(t, false)
	c, err := New(Config{BaseURL: srv.URL, AccessToken: "test-token", HTTPClient: srv.Client(), AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	// Shrink the default in-package so the test need not allocate 64 MiB:
	// DownloadRaw with maxBytes<=0 must still probe limit+1 and error
	// on overflow rather than silently truncating at the limit.
	c.defaultMaxDownloadBytesOverride = 4
	data, err := c.DownloadRaw(context.Background(), "acc1", "blob1", 0)
	if err == nil || !strings.Contains(err.Error(), "maxBytes") {
		t.Fatalf("default-limit overflow not enforced: data=%d bytes err=%v", len(data), err)
	}
	if data != nil {
		t.Fatalf("overflow returned truncated data (%d bytes), want nil", len(data))
	}
}
