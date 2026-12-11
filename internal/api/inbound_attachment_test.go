package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestInboundAttachmentDownload(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	payload := []byte("%PDF-fake-bytes-for-the-attachment-part")
	raw := []byte("From: Sender <sender@example.com>\r\n" +
		"Authentication-Results: mx.example.net; spf=pass smtp.mailfrom=example.com; dkim=fail header.d=example.com; dmarc=softfail header.from=example.com\r\n" +
		"To: rcpt@example.com\r\nSubject: With attachment\r\nMessage-ID: <attachment@example.com>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain\r\n\r\nhello body\r\n" +
		"--b1\r\nContent-Type: application/pdf; name=\"inv.pdf\"\r\nContent-Disposition: attachment; filename=\"inv.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString(payload) + "\r\n--b1--\r\n")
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

	// The detail read lists the real MIME tree, including the attachment.
	detailRec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("inbound detail: %d %s", detailRec.Code, detailRec.Body)
	}
	var detail struct {
		Text string `json:"text"`
		HTML string `json:"html"`
		Auth struct {
			SPF   string `json:"spf"`
			DKIM  string `json:"dkim"`
			DMARC string `json:"dmarc"`
		} `json:"auth"`
		Parts []struct {
			Path        string  `json:"path"`
			ContentType string  `json:"content_type"`
			SizeBytes   int64   `json:"size_bytes"`
			Filename    *string `json:"filename"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("inbound detail json: %v", err)
	}
	if detail.Auth.SPF != "pass" || detail.Auth.DKIM != "fail" || detail.Auth.DMARC != "softfail" {
		t.Fatalf("detail auth from Authentication-Results: %+v", detail.Auth)
	}
	var attFound bool
	for _, p := range detail.Parts {
		if p.Path == "2" && p.Filename != nil && *p.Filename == "inv.pdf" {
			attFound = true
			if p.ContentType != "application/pdf" || p.SizeBytes != int64(len(payload)) {
				t.Fatalf("attachment part listing: %+v", p)
			}
		}
	}
	if !attFound {
		t.Fatalf("detail parts missing the attachment: %s", detailRec.Body)
	}
	if !strings.Contains(detail.Text, "hello body") {
		t.Fatalf("detail text body: %q", detail.Text)
	}
	if detail.HTML != "" {
		t.Fatalf("detail html body should be empty: %q", detail.HTML)
	}

	// The attachment downloads transfer-decoded, byte for byte.
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/v1/inbound/"+accepted.ID+"/attachments/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	got := get("2")
	if got.Code != http.StatusOK {
		t.Fatalf("attachment download: %d %s", got.Code, got.Body)
	}
	if !bytes.Equal(got.Body.Bytes(), payload) {
		t.Fatalf("attachment bytes differ: got %q want %q", got.Body.Bytes(), payload)
	}
	if cd := got.Header().Get("Content-Disposition"); cd != `attachment; filename="inv.pdf"` {
		t.Fatalf("content disposition: %q", cd)
	}

	// A part without a filename, and a path that does not exist, are 404.
	if rec := get("1"); rec.Code != http.StatusNotFound {
		t.Fatalf("text part download: %d %s", rec.Code, rec.Body)
	}
	if rec := get("9"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing part download: %d %s", rec.Code, rec.Body)
	}
}
