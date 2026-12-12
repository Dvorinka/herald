package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type streamFrame struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	SubjectID string `json:"subject_id"`
}

// connectStream opens GET /v1/events/stream against a live test server and
// delivers each event frame on the channel. The test cancels ctx to hang up.
func connectStream(t *testing.T, srv *httptest.Server, key, query string) <-chan streamFrame {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/events/stream"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream: %d %s, want 200", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("stream content type %q, want text/event-stream", ct)
	}
	frames := make(chan streamFrame, 16)
	go func() {
		defer close(frames)
		r := bufio.NewReader(resp.Body)
		var data []string
		for {
			line, err := r.ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if len(data) == 0 {
					if err != nil {
						return
					}
					continue
				}
				var f streamFrame
				if jerr := json.Unmarshal([]byte(strings.Join(data, "\n")), &f); jerr == nil {
					frames <- f
				}
				data = nil
			} else if strings.HasPrefix(line, "data:") {
				data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
			if err != nil {
				return
			}
		}
	}()
	return frames
}

func expectFrame(t *testing.T, frames <-chan streamFrame, wantType, wantSubject string) streamFrame {
	t.Helper()
	select {
	case f, ok := <-frames:
		if !ok {
			t.Fatalf("stream closed before %s for %s", wantType, wantSubject)
		}
		if f.Type != wantType || f.SubjectID != wantSubject {
			t.Fatalf("frame %+v, want type %s subject %s", f, wantType, wantSubject)
		}
		return f
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s for %s", wantType, wantSubject)
		return streamFrame{}
	}
}

func TestEventStreamLiveTailFiltersAndProjectScope(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	acme, _, acmeKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	globex, _, _, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(d))
	t.Cleanup(srv.Close)

	record := func(projectID, typ, subject string) {
		t.Helper()
		if _, err := d.Store.RecordEvent(ctx, projectID, typ, "email", subject, map[string]any{"detail": "x"}); err != nil {
			t.Fatal(err)
		}
	}

	frames := connectStream(t, srv, acmeKey, "?type=email.*")
	record(acme.ID, "email.queued", "em_one")
	expectFrame(t, frames, "email.queued", "em_one")

	// Wrong type and wrong project are skipped: the next frame is the
	// second matching acme event, not either of these two.
	record(acme.ID, "inbound.received", "in_one")
	record(globex.ID, "email.sent", "em_other")
	record(acme.ID, "email.sent", "em_one")
	expectFrame(t, frames, "email.sent", "em_one")

	// A subject filter narrows the same stream to one subject.
	bySubject := connectStream(t, srv, acmeKey, "?subject_id=em_two")
	record(acme.ID, "email.queued", "em_three")
	record(acme.ID, "email.queued", "em_two")
	expectFrame(t, bySubject, "email.queued", "em_two")
}

func TestEventStreamResumeAfterCursor(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	acme, _, acmeKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(d))
	t.Cleanup(srv.Close)

	first, err := d.Store.RecordEvent(ctx, acme.ID, "email.queued", "email", "em_one", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.Store.RecordEvent(ctx, acme.ID, "email.sent", "email", "em_one", nil)
	if err != nil {
		t.Fatal(err)
	}

	frames := connectStream(t, srv, acmeKey, "?after="+first.ID)
	got := expectFrame(t, frames, "email.sent", "em_one")
	if got.ID != second.ID {
		t.Fatalf("resume frame id %s, want %s (the event right after the cursor)", got.ID, second.ID)
	}
	if _, err := d.Store.RecordEvent(ctx, acme.ID, "email.delivered", "email", "em_one", nil); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, frames, "email.delivered", "em_one")

	// An unknown cursor is a plain 400 before the stream starts.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/events/stream?after=ev_unknown", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+acmeKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"code":"invalid_cursor"`) {
		t.Fatalf("unknown after: %d %s, want 400 invalid_cursor", resp.StatusCode, body)
	}
}

func TestEventStreamAuth(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	_, _, sendKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	if rec, body := do(t, r, "GET", "/v1/events/stream", nil); rec.Code != http.StatusUnauthorized || body.Error.Code != "unauthorized" {
		t.Fatalf("no key: %d %q, want 401 unauthorized", rec.Code, body.Error.Code)
	}
	header := map[string]string{"Authorization": "Bearer " + sendKey}
	if rec, body := do(t, r, "GET", "/v1/events/stream", header); rec.Code != http.StatusForbidden || body.Error.Code != "forbidden" {
		t.Fatalf("send-only key: %d %q, want 403 forbidden (stream needs read)", rec.Code, body.Error.Code)
	}
}
