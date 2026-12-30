package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/testdb"
)

// urlAttachmentServer counts hits per path and serves the fixture files.
func urlAttachmentServer(t *testing.T) (*httptest.Server, func(path string) int) {
	t.Helper()
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/report.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, "hello file")
		case "/data.bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, "second")
		case "/redirected":
			fmt.Fprint(w, "redirected body")
		case "/redir":
			http.Redirect(w, r, "/redirected", http.StatusFound)
		case "/redir-private":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		case "/redir-userinfo":
			http.Redirect(w, r, "http://user:pass@127.0.0.1/secret", http.StatusFound)
		case "/big":
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, strings.Repeat("x", maxAttachmentBytes+1))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return hits[path]
	}
}

func allowLoopback(t *testing.T, d Deps) Deps {
	t.Helper()
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.AttachmentGuard = guard
	return d
}

func TestSendWithURLAttachmentsRoundTrip(t *testing.T) {
	srv, hits := urlAttachmentServer(t)
	d := allowLoopback(t, deps(testdb.New(t)))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "Report", "text": "See attached",
		"attachments": []map[string]any{
			{"filename": "report.txt", "url": srv.URL + "/report.txt"},
			{"filename": "data.pdf", "content_type": "application/pdf", "url": srv.URL + "/data.bin"},
		},
	}
	created := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "url-att-1"})
	if created.Code != http.StatusAccepted {
		t.Fatalf("send with URL attachments: %d %s", created.Code, created.Body)
	}
	id := sendResponseID(t, created.Body.Bytes())

	detailRec := jsonRequest(t, r, "GET", "/v1/emails/"+id, key, nil, nil)
	var detail struct {
		Attachments []struct {
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	// First attachment takes the origin media type (parameters stripped);
	// the caller's content_type wins on the second.
	if len(detail.Attachments) != 2 ||
		detail.Attachments[0].Filename != "report.txt" || detail.Attachments[0].ContentType != "text/plain" || detail.Attachments[0].SizeBytes != 10 ||
		detail.Attachments[1].Filename != "data.pdf" || detail.Attachments[1].ContentType != "application/pdf" || detail.Attachments[1].SizeBytes != 6 {
		t.Fatalf("attachment metadata: %+v body=%s", detail.Attachments, detailRec.Body)
	}
	if strings.Contains(detailRec.Body.String(), srv.URL) {
		t.Fatal("attachment URL must not be returned in email detail")
	}

	// Fetched bytes are stored with the email (bytea mode here; object-store
	// mode rides the same CreateEmail path from #63).
	var stored []string
	rows, err := d.DB.Query(context.Background(), `SELECT content FROM email_attachments WHERE email_id = $1 ORDER BY position`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var content []byte
		if err := rows.Scan(&content); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, string(content))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored[0] != "hello file" || stored[1] != "second" {
		t.Fatalf("stored attachment bytes: %q", stored)
	}

	// Idempotent replay returns the original without refetching.
	replay := jsonRequest(t, r, "POST", "/v1/emails", key, payload, map[string]string{"Idempotency-Key": "url-att-1"})
	if replay.Code != http.StatusOK || sendResponseID(t, replay.Body.Bytes()) != id {
		t.Fatalf("idempotent replay: %d %s", replay.Code, replay.Body)
	}
	if hits("/report.txt") != 1 || hits("/data.bin") != 1 {
		t.Fatalf("origin hits after replay: report=%d data=%d, want 1/1 (replay must not refetch)", hits("/report.txt"), hits("/data.bin"))
	}
}

func TestSendWithURLAttachmentRedirect(t *testing.T) {
	srv, _ := urlAttachmentServer(t)
	d := allowLoopback(t, deps(testdb.New(t)))
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "Redirected", "text": "See attached",
		"attachments": []map[string]any{{"filename": "file.txt", "url": srv.URL + "/redir"}},
	}
	created := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if created.Code != http.StatusAccepted {
		t.Fatalf("send via redirect: %d %s", created.Code, created.Body)
	}
	id := sendResponseID(t, created.Body.Bytes())
	var content []byte
	if err := d.DB.QueryRow(context.Background(), `SELECT content FROM email_attachments WHERE email_id = $1`, id).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if string(content) != "redirected body" {
		t.Fatalf("redirected attachment bytes: %q", content)
	}
}

func TestSendRejectsBadURLAttachments(t *testing.T) {
	srv, hits := urlAttachmentServer(t)
	d := allowLoopback(t, deps(testdb.New(t)))
	key := projectAndKey(t, d)
	r := New(d)
	base := func(atts []map[string]any) map[string]any {
		return map[string]any{"from": "sender@example.com", "to": []string{"customer@example.com"},
			"subject": "x", "text": "hi", "attachments": atts}
	}
	cases := []struct {
		name       string
		payload    map[string]any
		wantStatus int
		wantCode   string
	}{
		{"both content and url", base([]map[string]any{{"filename": "ok.txt", "content": "aGk=", "url": srv.URL + "/report.txt"}}), http.StatusBadRequest, "invalid_attachment"},
		{"neither content nor url", base([]map[string]any{{"filename": "ok.txt"}}), http.StatusBadRequest, "invalid_attachment"},
		{"non-http scheme", base([]map[string]any{{"filename": "ok.txt", "url": "ftp://example.com/f.txt"}}), http.StatusBadRequest, "invalid_attachment_url"},
		{"credentials in url", base([]map[string]any{{"filename": "ok.txt", "url": "http://user:pass@127.0.0.1/f.txt"}}), http.StatusBadRequest, "invalid_attachment_url"},
		{"origin 404", base([]map[string]any{{"filename": "ok.txt", "url": srv.URL + "/missing"}}), http.StatusBadGateway, "attachment_fetch_failed"},
		{"redirect to metadata address", base([]map[string]any{{"filename": "ok.txt", "url": srv.URL + "/redir-private"}}), http.StatusBadGateway, "attachment_fetch_failed"},
		{"redirect with userinfo", base([]map[string]any{{"filename": "ok.txt", "url": srv.URL + "/redir-userinfo"}}), http.StatusBadGateway, "attachment_fetch_failed"},
		{"over per-attachment cap", base([]map[string]any{{"filename": "big.bin", "url": srv.URL + "/big"}}), http.StatusBadRequest, "attachment_too_large"},
	}
	for _, tc := range cases {
		rec := jsonRequest(t, r, "POST", "/v1/emails", key, tc.payload, nil)
		if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantCode) {
			t.Fatalf("%s: want %d %s, got %d %s", tc.name, tc.wantStatus, tc.wantCode, rec.Code, rec.Body)
		}
	}
	var emails int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM emails`).Scan(&emails); err != nil {
		t.Fatal(err)
	}
	if emails != 0 {
		t.Fatalf("rejected URL-attachment sends stored %d emails, want 0", emails)
	}
	if hits("/report.txt") != 0 {
		t.Fatalf("both-fields case fetched the URL %d times, want 0", hits("/report.txt"))
	}
}

func TestSendWithURLAttachmentBlockedByDefaultGuard(t *testing.T) {
	srv, hits := urlAttachmentServer(t)
	d := deps(testdb.New(t)) // default guard: loopback is blocked
	key := projectAndKey(t, d)
	r := New(d)
	payload := map[string]any{
		"from": "sender@example.com", "to": []string{"customer@example.com"},
		"subject": "x", "text": "hi",
		"attachments": []map[string]any{{"filename": "ok.txt", "url": srv.URL + "/report.txt"}},
	}
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, payload, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_attachment_url") {
		t.Fatalf("loopback attachment URL under default guard: %d %s", rec.Code, rec.Body)
	}
	if hits("/report.txt") != 0 {
		t.Fatal("blocked URL was fetched anyway")
	}
}
