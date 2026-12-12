package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestInboundDetailVerdicts(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	push := func(raw []byte) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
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
	detail := func(id string) struct {
		Verdicts struct {
			Spam  string `json:"spam"`
			Virus string `json:"virus"`
		} `json:"verdicts"`
	} {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("inbound detail: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			Verdicts struct {
				Spam  string `json:"spam"`
				Virus string `json:"virus"`
			} `json:"verdicts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("detail json: %v", err)
		}
		return out
	}

	sesID := push([]byte("From: Sender <sender@example.com>\r\n" +
		"X-SES-Spam-Verdict: FAIL\r\nX-SES-Virus-Verdict: PASS\r\n" +
		"To: rcpt@example.com\r\nSubject: ses verdicts\r\nMessage-ID: <ses-verdicts@example.com>\r\n\r\nbody\r\n"))
	if got := detail(sesID).Verdicts; got.Spam != "fail" || got.Virus != "pass" {
		t.Fatalf("SES verdicts on detail: %+v, want spam=fail virus=pass", got)
	}

	plainID := push([]byte("From: Sender <sender@example.com>\r\n" +
		"X-Spam-Status: Yes, score=9.1 required=5.0\r\n" +
		"To: rcpt@example.com\r\nSubject: spam status\r\nMessage-ID: <spam-status@example.com>\r\n\r\nbody\r\n"))
	if got := detail(plainID).Verdicts; got.Spam != "fail" || got.Virus != "none" {
		t.Fatalf("X-Spam-Status verdicts on detail: %+v, want spam=fail virus=none", got)
	}

	bareID := push([]byte("From: Sender <sender@example.com>\r\n" +
		"To: rcpt@example.com\r\nSubject: no verdicts\r\nMessage-ID: <no-verdicts@example.com>\r\n\r\nbody\r\n"))
	if got := detail(bareID).Verdicts; got.Spam != "none" || got.Virus != "none" {
		t.Fatalf("absent verdicts on detail: %+v, want none/none", got)
	}
}
