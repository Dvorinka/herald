package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func pushInboundRaw(t *testing.T, r http.Handler, key string, raw []byte, rcpt string) string {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/inbound", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", rcpt)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("accept inbound: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("accept response %q (%v)", rec.Body, err)
	}
	return out.ID
}

func TestResendReceivingEmailsAndAttachments(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	png := []byte("fake-png-bytes")
	pdf := []byte("%PDF-fake-invoice")
	raw := []byte("From: Sender <sender@example.com>\r\n" +
		"To: rcpt@example.com\r\n" +
		"Reply-To: reply@example.com\r\n" +
		"Subject: Hello\r\n" +
		"Message-ID: <hello@example.com>\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Received: from mx.example.com by mx.example.net for <forwarded@example.com>; Mon, 01 Jan 2024 10:00:01 +0000\r\n" +
		"Authentication-Results: mx.example.net; spf=pass smtp.mailfrom=example.com; dkim=fail header.d=example.com; dmarc=softfail header.from=example.com\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"mix\"\r\n\r\n" +
		"--mix\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nplain body\r\n" +
		"--mix\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Hi <img src=\"cid:img001\"></p>\r\n" +
		"--mix\r\nContent-Type: image/png; name=\"avatar.png\"\r\nContent-ID: <img001>\r\nContent-Disposition: inline; filename=\"avatar.png\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString(png) + "\r\n" +
		"--mix\r\nContent-Type: application/pdf; name=\"invoice.pdf\"\r\nContent-Disposition: attachment; filename=\"invoice.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString(pdf) + "\r\n--mix--\r\n")
	firstID := pushInboundRaw(t, r, key, raw, "rcpt@example.com")
	secondRaw := []byte("From: second@example.com\r\nTo: other@example.com\r\nSubject: Second\r\nMessage-ID: <second@example.com>\r\nContent-Type: text/plain\r\n\r\nsecond body\r\n")
	secondID := pushInboundRaw(t, r, key, secondRaw, "other@example.com")

	rec := jsonRequest(t, r, "GET", "/resend/emails/receiving?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list received: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID          string   `json:"id"`
			To          []string `json:"to"`
			From        string   `json:"from"`
			CreatedAt   string   `json:"created_at"`
			Subject     string   `json:"subject"`
			Bcc         []string `json:"bcc"`
			CC          []string `json:"cc"`
			ReplyTo     []string `json:"reply_to"`
			MessageID   *string  `json:"message_id"`
			Attachments []struct {
				ID                 string  `json:"id"`
				Filename           string  `json:"filename"`
				ContentType        string  `json:"content_type"`
				ContentID          *string `json:"content_id"`
				ContentDisposition *string `json:"content_disposition"`
				Size               int     `json:"size"`
			} `json:"attachments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list.Object != "list" || !list.HasMore || len(list.Data) != 1 || list.Data[0].ID != secondID ||
		list.Data[0].Subject != "Second" || len(list.Data[0].To) != 1 || list.Data[0].To[0] != "other@example.com" ||
		list.Data[0].From != "second@example.com" || len(list.Data[0].Attachments) != 0 || len(list.Data[0].Bcc) != 0 || len(list.Data[0].CC) != 0 || len(list.Data[0].ReplyTo) != 0 {
		t.Fatalf("list page 1 %+v raw %s", list, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving?limit=1&after="+secondID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list page 2: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) != 1 || list.Data[0].ID != firstID || list.HasMore {
		t.Fatalf("list page 2 %+v raw %s", list, rec.Body)
	}
	att := list.Data[0].Attachments
	if len(att) != 2 || att[0].Filename != "avatar.png" || att[0].ContentType != "image/png" || att[0].ContentID == nil || *att[0].ContentID != "img001" ||
		att[0].ContentDisposition == nil || *att[0].ContentDisposition != "inline" || att[0].Size != len(png) ||
		att[1].Filename != "invoice.pdf" || att[1].ContentType != "application/pdf" || att[1].ContentID != nil ||
		att[1].ContentDisposition == nil || *att[1].ContentDisposition != "attachment" || att[1].Size != len(pdf) {
		t.Fatalf("attachments %+v", att)
	}
	if list.Data[0].ReplyTo == nil || len(list.Data[0].ReplyTo) != 1 || list.Data[0].ReplyTo[0] != "reply@example.com" || list.Data[0].MessageID == nil || *list.Data[0].MessageID != "<hello@example.com>" {
		t.Fatalf("recipient fields %+v", list.Data[0])
	}

	// Filters: to (single, comma-separated), date bounds, duplicates rejected.
	for query, want := range map[string]string{
		"?to=rcpt@example.com":                   firstID,
		"?to=other@example.com":                  secondID,
		"?to=rcpt@example.com,other@example.com": "",
	} {
		rec = jsonRequest(t, r, "GET", "/resend/emails/receiving"+query, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("filter %s: %d %s", query, rec.Code, rec.Body)
		}
		if want == "" {
			if !strings.Contains(rec.Body.String(), firstID) || !strings.Contains(rec.Body.String(), secondID) {
				t.Fatalf("multi-to filter %s", rec.Body)
			}
		} else if !strings.Contains(rec.Body.String(), want) || strings.Contains(rec.Body.String(), map[string]string{firstID: secondID, secondID: firstID}[want]) {
			t.Fatalf("to filter %s: %s", query, rec.Body)
		}
	}
	today := time.Now().UTC().Format(time.DateOnly)
	if rec = jsonRequest(t, r, "GET", "/resend/emails/receiving?start_date="+today+"&end_date="+today, key, nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), firstID) {
		t.Fatalf("date range today: %d %s", rec.Code, rec.Body)
	}
	if rec = jsonRequest(t, r, "GET", "/resend/emails/receiving?end_date=2020-01-01", key, nil, nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), firstID) {
		t.Fatalf("old date range: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{
		"/resend/emails/receiving?start_date=not-a-date",
		"/resend/emails/receiving?start_date=2025-02-02&end_date=2025-01-01",
		"/resend/emails/receiving?limit=0",
		"/resend/emails/receiving?limit=101",
		"/resend/emails/receiving?after=" + firstID + "&before=" + secondID,
		"/resend/emails/receiving?after=in_missing",
		"/resend/emails/receiving?to=a@example.com&to=b@example.com",
		"/resend/emails/receiving?to=not-an-email",
		"/resend/emails/receiving/" + firstID + "?html_format=bogus",
	} {
		rec = jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid %s: %d %s", path, rec.Code, rec.Body)
		}
	}

	// Detail: cid refs inlined by default, kept with html_format=cid.
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/"+firstID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get received: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		Object         string            `json:"object"`
		ID             string            `json:"id"`
		From           string            `json:"from"`
		To             []string          `json:"to"`
		Subject        string            `json:"subject"`
		HTML           *string           `json:"html"`
		HTMLFormat     string            `json:"html_format"`
		Text           *string           `json:"text"`
		Headers        map[string]string `json:"headers"`
		Bcc            []string          `json:"bcc"`
		CC             []string          `json:"cc"`
		ReplyTo        []string          `json:"reply_to"`
		ReceivedFor    []string          `json:"received_for"`
		Authentication struct {
			SPF   string `json:"spf"`
			DKIM  string `json:"dkim"`
			DMARC string `json:"dmarc"`
		} `json:"authentication"`
		MessageID *string `json:"message_id"`
		Raw       *struct {
			DownloadURL string `json:"download_url"`
		} `json:"raw"`
		Attachments []struct {
			ID                 string  `json:"id"`
			Filename           string  `json:"filename"`
			ContentDisposition *string `json:"content_disposition"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.Object != "email" || detail.ID != firstID || detail.HTMLFormat != "data_uri" ||
		detail.HTML == nil || !strings.Contains(*detail.HTML, "data:image/png;base64,") || strings.Contains(*detail.HTML, "cid:img001") ||
		detail.Text == nil || !strings.Contains(*detail.Text, "plain body") || detail.From != "Sender <sender@example.com>" ||
		detail.Headers["subject"] != "Hello" || detail.Headers["message-id"] != "<hello@example.com>" ||
		len(detail.ReceivedFor) != 1 || detail.ReceivedFor[0] != "forwarded@example.com" ||
		detail.Authentication.SPF != "pass" || detail.Authentication.DKIM != "fail" || detail.Authentication.DMARC != "gray" ||
		detail.Raw != nil || detail.MessageID == nil || *detail.MessageID != "<hello@example.com>" || len(detail.Attachments) != 2 {
		t.Fatalf("received detail %+v raw %s", detail, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/"+firstID+"?html_format=cid", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get received cid: %d %s", rec.Code, rec.Body)
	}
	detail.HTML = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.HTMLFormat != "cid" || detail.HTML == nil || !strings.Contains(*detail.HTML, "cid:img001") {
		t.Fatalf("cid detail %+v raw %s", detail, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/in_missing", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing received: %d %s", rec.Code, rec.Body)
	}

	// Attachments list/detail and download URL point at the real native endpoint.
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/"+firstID+"/attachments?limit=1", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list attachments: %d %s", rec.Code, rec.Body)
	}
	var attachments struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID                 string  `json:"id"`
			Filename           string  `json:"filename"`
			Size               int     `json:"size"`
			ContentType        string  `json:"content_type"`
			ContentID          *string `json:"content_id"`
			ContentDisposition *string `json:"content_disposition"`
			DownloadURL        string  `json:"download_url"`
			ExpiresAt          *string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attachments); err != nil || attachments.Object != "list" || !attachments.HasMore || len(attachments.Data) != 1 ||
		attachments.Data[0].ID == "" || attachments.Data[0].Filename != "avatar.png" || attachments.Data[0].Size != len(png) ||
		attachments.Data[0].ContentType != "image/png" || attachments.Data[0].ContentID == nil || *attachments.Data[0].ContentID != "img001" ||
		attachments.Data[0].ContentDisposition == nil || *attachments.Data[0].ContentDisposition != "inline" ||
		attachments.Data[0].ExpiresAt != nil || !strings.Contains(attachments.Data[0].DownloadURL, "/v1/inbound/"+firstID+"/attachments/") {
		t.Fatalf("attachments list %+v raw %s", attachments, rec.Body)
	}
	firstAttachmentID := attachments.Data[0].ID
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/"+firstID+"/attachments?limit=1&after="+firstAttachmentID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("attachments page 2: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attachments); err != nil || attachments.HasMore || len(attachments.Data) != 1 || attachments.Data[0].Filename != "invoice.pdf" || attachments.Data[0].Size != len(pdf) {
		t.Fatalf("attachments page 2 %+v raw %s", attachments, rec.Body)
	}
	pdfAttachmentID := attachments.Data[0].ID
	// Fetch the attachment bytes through the returned URL path with the API key.
	parsedURL, err := url.Parse(attachments.Data[0].DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", parsedURL.RequestURI(), nil)
	req.Header.Set("Authorization", "Bearer "+key)
	dl := httptest.NewRecorder()
	r.ServeHTTP(dl, req)
	if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), pdf) {
		t.Fatalf("attachment download %d %q", dl.Code, dl.Body.Bytes())
	}
	rec = jsonRequest(t, r, "GET", "/resend/emails/receiving/"+firstID+"/attachments/"+pdfAttachmentID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get attachment: %d %s", rec.Code, rec.Body)
	}
	var attDetail struct {
		Object      string  `json:"object"`
		ID          string  `json:"id"`
		Filename    string  `json:"filename"`
		DownloadURL string  `json:"download_url"`
		ExpiresAt   *string `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attDetail); err != nil || attDetail.Object != "attachment" || attDetail.ID != pdfAttachmentID ||
		attDetail.Filename != "invoice.pdf" || attDetail.ExpiresAt != nil || !strings.Contains(attDetail.DownloadURL, "/v1/inbound/"+firstID+"/attachments/") {
		t.Fatalf("attachment detail %+v raw %s", attDetail, rec.Body)
	}
	for _, path := range []string{
		"/resend/emails/receiving/" + firstID + "/attachments/nope",
		"/resend/emails/receiving/in_missing/attachments",
		"/resend/emails/receiving/in_missing/attachments/1",
	} {
		rec = jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing %s: %d %s", path, rec.Code, rec.Body)
		}
	}

}
