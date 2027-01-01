package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestGetInboundReturnsMimeParts(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Parts\r\nMessage-ID: <parts@example.com>\r\n" +
		"Content-Type: multipart/mixed; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: multipart/alternative; boundary=\"b2\"\r\n\r\n" +
		"--b2\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhello\r\n" +
		"--b2\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!not-base64!!!\r\n" +
		"--b2--\r\n" +
		"--b1\r\nContent-Type: application/pdf; name=\"INV.pdf\"\r\nContent-Disposition: attachment; filename=\"INV.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\n" +
		"--b1--\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("accept response %q", rec.Body)
	}

	detailRec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("inbound detail: %d %s", detailRec.Code, detailRec.Body)
	}
	var detail struct {
		Source string `json:"source"`
		Parts  []struct {
			Path        string  `json:"path"`
			ContentType string  `json:"content_type"`
			Charset     *string `json:"charset"`
			Filename    *string `json:"filename"`
			Depth       int     `json:"depth"`
			Error       *string `json:"error"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("inbound detail json: %v", err)
	}
	if detail.Source != "push" {
		t.Fatalf("detail source %q, want push", detail.Source)
	}
	want := []struct {
		path, ct, charset, filename string
		depth                       int
		broken                      bool
	}{
		{"", "multipart/mixed", "", "", 0, false},
		{"1", "multipart/alternative", "", "", 1, false},
		{"1.1", "text/plain", "utf-8", "", 2, false},
		{"1.2", "text/html", "utf-8", "", 2, true},
		{"2", "application/pdf", "", "INV.pdf", 1, false},
	}
	if len(detail.Parts) != len(want) {
		t.Fatalf("detail parts %+v, want %d parts", detail.Parts, len(want))
	}
	for i, w := range want {
		p := detail.Parts[i]
		cs, fn := "", ""
		if p.Charset != nil {
			cs = *p.Charset
		}
		if p.Filename != nil {
			fn = *p.Filename
		}
		if p.Path != w.path || p.ContentType != w.ct || cs != w.charset || fn != w.filename || p.Depth != w.depth || (p.Error != nil) != w.broken {
			t.Fatalf("part %d %+v (charset=%q filename=%q), want %+v", i, p, cs, fn, w)
		}
	}
}

func TestInboundListSummaryCarriesAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Auth summary\r\n" +
		"Authentication-Results: mx.example.net; spf=pass smtp.mailfrom=example.com; dkim=fail header.d=example.com; dmarc=softfail header.from=example.com\r\n\r\nbody\r\n")
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound accept: %d %s", rec.Code, rec.Body)
	}
	listRec := jsonRequest(t, r, "GET", "/v1/inbound", key, nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("inbound list: %d %s", listRec.Code, listRec.Body)
	}
	var list struct {
		Data []struct {
			Auth struct {
				SPF   string `json:"spf"`
				DKIM  string `json:"dkim"`
				DMARC string `json:"dmarc"`
			} `json:"auth"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].Auth.SPF != "pass" || list.Data[0].Auth.DKIM != "fail" || list.Data[0].Auth.DMARC != "softfail" {
		t.Fatalf("inbound list auth %+v", list.Data)
	}
}
