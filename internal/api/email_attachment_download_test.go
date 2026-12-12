package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestEmailAttachmentDownload(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	payload := []byte("%PDF-fake-outbound-bytes")
	body := sendPayload("With outbound attachment")
	body["attachments"] = []map[string]any{{
		"filename": "inv.pdf", "content_type": "application/pdf",
		"content": base64.StdEncoding.EncodeToString(payload),
	}}
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, body, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response: %v (%s)", err, rec.Body)
	}

	// The detail read lists each attachment with its download index.
	detailRec := jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID, key, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("email detail: %d %s", detailRec.Code, detailRec.Body)
	}
	var detail struct {
		Attachments []struct {
			Index       int    `json:"index"`
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("detail json: %v", err)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Index != 0 || detail.Attachments[0].Filename != "inv.pdf" {
		t.Fatalf("detail attachments: %+v", detail.Attachments)
	}

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/v1/emails/"+sent.ID+"/attachments/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	got := get("0")
	if got.Code != http.StatusOK {
		t.Fatalf("attachment download: %d %s", got.Code, got.Body)
	}
	if !bytes.Equal(got.Body.Bytes(), payload) {
		t.Fatalf("attachment bytes differ: got %q want %q", got.Body.Bytes(), payload)
	}
	if cd := got.Header().Get("Content-Disposition"); cd != `attachment; filename="inv.pdf"` {
		t.Fatalf("content disposition: %q", cd)
	}
	if ct := got.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("content type: %q", ct)
	}
	// Out of range and malformed indexes are 404, and no key is 401.
	if rec := get("9"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing index download: %d %s", rec.Code, rec.Body)
	}
	if rec := get("x"); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed index download: %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest("GET", "/v1/emails/"+sent.ID+"/attachments/0", nil)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("no-key download: %d %s", rec2.Code, rec2.Body)
	}
}
