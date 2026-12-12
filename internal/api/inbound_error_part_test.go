package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

// The inbound detail's error.part is derived at read from the MIME walk:
// the first part carrying a decode error. It was previously hardcoded null
// while the dashboard already consumed it to highlight the failing part.
func TestInboundDetailErrorPart(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	push := func(raw string) string {
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader([]byte(raw)))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "message/rfc822")
		req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
		}
		var accepted struct{ ID string }
		if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
			t.Fatalf("accept response: %v", err)
		}
		return accepted.ID
	}
	detail := func(id string) map[string]any {
		rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("inbound detail: %d %s", rec.Code, rec.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("detail json: %v", err)
		}
		return out
	}

	// Header parse failure (bad To) plus an undecodable base64 part 2.
	id := push("From: Sender <sender@example.com>\r\nTo: <unterminated\r\nSubject: Broken\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
		"--b1\r\nContent-Type: text/html\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!not-base64!!!\r\n--b1--\r\n")
	errObj, _ := detail(id)["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "parse_failed" {
		t.Fatalf("expected parse_failed error, got %v", detail(id)["error"])
	}
	if errObj["part"] != "2" {
		t.Fatalf("error.part = %v, want 2 (first undecodable part)", errObj["part"])
	}

	// Header parse failure with every part decodable: part stays null.
	id = push("From: Sender <sender@example.com>\r\nTo: <unterminated\r\nSubject: Header only\r\n\r\nplain body\r\n")
	errObj, _ = detail(id)["error"].(map[string]any)
	if errObj == nil {
		t.Fatalf("expected parse_failed error for header-only failure")
	}
	if errObj["part"] != nil {
		t.Fatalf("error.part = %v, want null when no part failed", errObj["part"])
	}

	// A healthy message carries no error object at all.
	id = push("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Fine\r\n\r\nplain body\r\n")
	if detail(id)["error"] != nil {
		t.Fatalf("healthy message error = %v, want null", detail(id)["error"])
	}
}
