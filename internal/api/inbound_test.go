package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

type unreadBodyReader struct {
	t    *testing.T
	read bool
}

func (r *unreadBodyReader) Read([]byte) (int, error) {
	r.read = true
	r.t.Errorf("inbound body was read despite oversized declared Content-Length")
	return 0, errors.New("body must not be read")
}

var _ io.Reader = (*unreadBodyReader)(nil)

func TestInboundRejectsOversizedContentLengthWithoutReadingBody(t *testing.T) {
	d := deps(testdb.New(t))
	d.InboundMaxBytes = 32
	key := projectAndKey(t, d)
	r := New(d)

	body := &unreadBodyReader{t: t}
	req := httptest.NewRequest("POST", "/v1/inbound", body)
	req.Body = io.NopCloser(body)
	req.ContentLength = 4096
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("Content-Length", "4096")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if body.read {
		t.Fatal("body was read despite oversized declared Content-Length")
	}
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "message_too_large") {
		t.Fatalf("oversized Content-Length: %d %s, want 413 message_too_large", rec.Code, rec.Body)
	}
}
