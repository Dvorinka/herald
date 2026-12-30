package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/outbox"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/testdb"
	"github.com/Dvorinka/herald/internal/webhook"
)

type prodSMTPSink struct {
	host string
	port int
	raw  chan string
}

func startProdSMTPSink(t *testing.T) *prodSMTPSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	sink := &prodSMTPSink{host: tcpAddr.IP.String(), port: tcpAddr.Port, raw: make(chan string, 4)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				_, _ = fmt.Fprint(c, "220 sink.test ESMTP\r\n")
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						_, _ = fmt.Fprint(c, "250-sink.test\r\n250 8BITMIME\r\n")
					case strings.HasPrefix(upper, "MAIL FROM:"):
						_, _ = fmt.Fprint(c, "250 2.1.0 OK\r\n")
					case strings.HasPrefix(upper, "RCPT TO:"):
						_, _ = fmt.Fprint(c, "250 2.1.5 OK\r\n")
					case upper == "DATA":
						_, _ = fmt.Fprint(c, "354 End data\r\n")
						var body strings.Builder
						for {
							l, err := br.ReadString('\n')
							if err != nil {
								return
							}
							if l == ".\r\n" || l == ".\n" {
								break
							}
							if strings.HasPrefix(l, "..") {
								l = l[1:]
							}
							body.WriteString(l)
						}
						sink.raw <- body.String()
						_, _ = fmt.Fprint(c, "250 2.0.0 OK\r\n")
					case upper == "QUIT":
						_, _ = fmt.Fprint(c, "221 Bye\r\n")
						return
					default:
						_, _ = fmt.Fprint(c, "250 OK\r\n")
					}
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return sink
}

func verifyStdWebhookSig(t *testing.T, whsec, msgID, ts string, body []byte, header string) bool {
	t.Helper()
	rawKey, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(whsec, "whsec_"))
	if err != nil {
		t.Fatalf("decode webhook secret: %v", err)
	}
	mac := hmac.New(sha256.New, rawKey)
	mac.Write([]byte(msgID + "." + ts + "."))
	mac.Write(body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, entry := range strings.Fields(header) {
		if entry == want {
			return true
		}
	}
	return false
}

// TestProductionMailIntegration exercises the full native app mail contract:
//   - Outbound POST /v1/emails with an emails:send-only key (custom message_id,
//     base64 binary attachment, cc/bcc, reply_to, tags, Idempotency-Key),
//     verified through the outbox worker against a local SMTP sink.
//   - Inbound push via managed push source (non-UTF-8 raw MIME + binary
//     attachment) and via POST /v1/inbound with an inbound:write key.
//   - Signed inbound.received webhook delivery (Standard Webhooks HMAC,
//     including dual-signing across secret rotation).
//   - Authenticated GET /v1/inbound/{id}, /raw (byte-identical) and
//     /attachments/{part} using an inbound:read-only key.
func TestProductionMailIntegration(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	d.SecretKey = testSecretKey()
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = guard

	type hookCapture struct {
		id, ts, sig string
		body        []byte
	}
	hooks := make(chan hookCapture, 8)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hooks <- hookCapture{
			id:   r.Header.Get("webhook-id"),
			ts:   r.Header.Get("webhook-timestamp"),
			sig:  r.Header.Get("webhook-signature"),
			body: b,
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	proj, _, adminKey, err := d.Store.CreateProject(ctx, "invico-prod", "Invico Prod", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mail.invico.org", "in.invico.org"} {
		sealed, pub, err := generateDKIMWith(d.SecretKeyring, d.SecretKey)
		if err != nil {
			t.Fatal(err)
		}
		dom, err := d.Store.CreateDomain(ctx, proj.ID, name, nil, nil, nil, sealed, &pub)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
			t.Fatal(err)
		}
	}
	_, sendKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "app-outbound", []apikey.Scope{apikey.EmailsSend}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, inboundReadKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "app-inbound-read", []apikey.Scope{apikey.InboundRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, inboundWriteKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "app-inbound-write", []apikey.Scope{apikey.InboundWrite}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Narrow scope boundaries: emails:send cannot read emails or inbound.
	if rec := jsonRequest(t, r, "GET", "/v1/emails", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("emails:send GET /v1/emails = %d, want 403", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("emails:send GET /v1/inbound = %d, want 403", rec.Code)
	}
	// inbound:read cannot send emails or push inbound.
	if rec := jsonRequest(t, r, "POST", "/v1/emails", inboundReadKey, map[string]any{}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("inbound:read POST /v1/emails = %d, want 403", rec.Code)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound", inboundReadKey, map[string]any{}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("inbound:read POST /v1/inbound = %d, want 403", rec.Code)
	}

	// Subscribe webhook to email.sent and inbound.received (no inline raw; consumers fetch /raw).
	whRec := jsonRequest(t, r, "POST", "/v1/webhook-endpoints", adminKey, map[string]any{
		"url":    hookSrv.URL,
		"events": []string{"email.sent", "inbound.received"},
	}, nil)
	if whRec.Code != http.StatusCreated {
		t.Fatalf("create webhook: %d %s", whRec.Code, whRec.Body)
	}
	var whResp struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(whRec.Body.Bytes(), &whResp); err != nil {
		t.Fatal(err)
	}

	// 1. Outbound POST /v1/emails with custom message_id, binary PDF attachment, cc/bcc, reply_to, tags.
	pdfBytes := []byte{0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x34, 0x00, 0xff, 0x80, 0x0a}
	customMsgID := "<inv-order-42@mail.invico.org>"
	sendPayload := map[string]any{
		"from":       "Invico <noreply@mail.invico.org>",
		"to":         []string{"buyer@example.net"},
		"cc":         []string{"finance@example.net"},
		"bcc":        []string{"audit@example.net"},
		"subject":    "Order INV-42",
		"html":       "<p>Order attached.</p>",
		"text":       "Order attached.",
		"reply_to":   "Replies <orders@in.invico.org>",
		"message_id": customMsgID,
		"headers":    map[string]string{"X-Order-Ref": "INV-42"},
		"tags":       map[string]string{"kind": "order", "ref": "INV-42"},
		"attachments": []map[string]any{{
			"filename":     "order-42.pdf",
			"content_type": "application/pdf",
			"content":      base64.StdEncoding.EncodeToString(pdfBytes),
		}},
	}
	idemHeaders := map[string]string{"Idempotency-Key": "order-42-send-1"}
	firstSend := jsonRequest(t, r, "POST", "/v1/emails", sendKey, sendPayload, idemHeaders)
	if firstSend.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/emails: %d %s", firstSend.Code, firstSend.Body)
	}
	var sent struct {
		ID        string `json:"id"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(firstSend.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.MessageID != customMsgID {
		t.Fatalf("send response message_id = %q, want %q", sent.MessageID, customMsgID)
	}
	retrySend := jsonRequest(t, r, "POST", "/v1/emails", sendKey, sendPayload, idemHeaders)
	if retrySend.Code != http.StatusOK || sendResponseID(t, retrySend.Body.Bytes()) != sent.ID {
		t.Fatalf("idempotent retry: %d %s", retrySend.Code, retrySend.Body)
	}
	mismatch := map[string]any{}
	for k, v := range sendPayload {
		mismatch[k] = v
	}
	mismatch["subject"] = "Order INV-42 changed"
	if conflict := jsonRequest(t, r, "POST", "/v1/emails", sendKey, mismatch, idemHeaders); conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "idempotency_conflict") {
		t.Fatalf("idempotency mismatch: %d %s", conflict.Code, conflict.Body)
	}
	dupMsgID := map[string]any{}
	for k, v := range sendPayload {
		dupMsgID[k] = v
	}
	if dupRec := jsonRequest(t, r, "POST", "/v1/emails", sendKey, dupMsgID, map[string]string{"Idempotency-Key": "order-42-send-2"}); dupRec.Code != http.StatusConflict || !strings.Contains(dupRec.Body.String(), "message_id_exists") {
		t.Fatalf("duplicate message_id: %d %s", dupRec.Code, dupRec.Body)
	}

	// Drain outbox to SMTP sink and verify wire headers + attachment + no BCC leak.
	sink := startProdSMTPSink(t)
	smtpProv, err := provider.NewSMTP("smtp", provider.SMTPConfig{Host: sink.host, Port: sink.port, Security: "none"})
	if err != nil {
		t.Fatal(err)
	}
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	if ok, err := outbox.NewWorker(d.Store, smtpProv, discardLog, d.SecretKey, "", "").ProcessOnce(ctx); err != nil || !ok {
		t.Fatalf("outbox ProcessOnce ok=%v err=%v", ok, err)
	}
	select {
	case wire := <-sink.raw:
		for _, want := range []string{
			"Message-ID: " + customMsgID + "\r\n",
			"Cc: finance@example.net\r\n",
			"Reply-To: Replies <orders@in.invico.org>\r\n",
			"X-Order-Ref: INV-42\r\n",
			"order-42.pdf",
		} {
			if !strings.Contains(wire, want) {
				t.Fatalf("wire message missing %q:\n%s", want, wire)
			}
		}
		if strings.Contains(strings.ToLower(wire), "\nbcc:") || strings.Contains(wire, "audit@example.net") {
			t.Fatalf("wire message leaked BCC:\n%s", wire)
		}
		if !strings.Contains(wire, base64.StdEncoding.EncodeToString(pdfBytes)) {
			t.Fatalf("wire message missing base64 attachment bytes")
		}
	case <-time.After(3 * time.Second):
		em, _ := d.Store.GetEmail(ctx, proj.ID, sent.ID)
		evs, _, _ := d.Store.ListEvents(ctx, proj.ID, sent.ID, "", "", 20)
		t.Fatalf("SMTP sink received no outbound message (email status=%q events=%+v)", em.Status, evs)
	}

	// Dispatch email.sent webhook and verify signature + message_id correlation.
	disp := webhook.NewDispatcher(d.Store, discardLog, d.SecretKey, guard)
	if ok, err := disp.ProcessOnce(ctx); err != nil || !ok {
		t.Fatalf("webhook ProcessOnce (email.sent) ok=%v err=%v", ok, err)
	}
	emailHook := <-hooks
	if !verifyStdWebhookSig(t, whResp.Secret, emailHook.id, emailHook.ts, emailHook.body, emailHook.sig) {
		t.Fatalf("email.sent webhook signature verification failed")
	}
	var hookBody struct {
		Type string `json:"type"`
		Data struct {
			SubjectID string         `json:"subject_id"`
			Fields    map[string]any `json:"fields"`
		} `json:"data"`
	}
	if err := json.Unmarshal(emailHook.body, &hookBody); err != nil {
		t.Fatal(err)
	}
	if hookBody.Type != "email.sent" || hookBody.Data.SubjectID != sent.ID || hookBody.Data.Fields["message_id"] != customMsgID {
		t.Fatalf("email.sent webhook payload unexpected: %s", emailHook.body)
	}

	// 2. Managed inbound push source with non-UTF-8 raw MIME + binary attachment.
	srcRec := jsonRequest(t, r, "POST", "/v1/inbound-sources", adminKey, map[string]any{
		"name": "invico-mx-push", "type": "push",
	}, nil)
	if srcRec.Code != http.StatusCreated {
		t.Fatalf("create push source: %d %s", srcRec.Code, srcRec.Body)
	}
	var src struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(srcRec.Body.Bytes(), &src); err != nil {
		t.Fatal(err)
	}
	rawInbound := append([]byte(
		"From: Supplier <supplier@vendor.example>\r\n"+
			"To: orders@in.invico.org\r\n"+
			"Subject: Faktura 42\r\n"+
			"Message-ID: <reply-42@vendor.example>\r\n"+
			"In-Reply-To: "+customMsgID+"\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: multipart/mixed; boundary=\"INB\"\r\n"+
			"\r\n"+
			"--INB\r\n"+
			"Content-Type: text/plain; charset=iso-8859-2\r\n"+
			"\r\n"+
			"Faktura \xe8\xf8\xbe v priloze.\r\n"+
			"--INB\r\n"+
			"Content-Type: application/pdf; name=\"faktura.pdf\"\r\n"+
			"Content-Disposition: attachment; filename=\"faktura.pdf\"\r\n"+
			"Content-Transfer-Encoding: base64\r\n"+
			"\r\n"+
			base64.StdEncoding.EncodeToString(pdfBytes)+"\r\n"+
			"--INB--\r\n",
	), []byte{}...)

	pushReq := httptest.NewRequest("POST", "/v1/inbound-sources/"+src.ID+"/push", bytes.NewReader(rawInbound))
	pushReq.Header.Set("Authorization", "Bearer "+src.Token)
	pushReq.Header.Set("Content-Type", "message/rfc822")
	pushReq.Header.Set("X-Herald-Rcpt-To", "orders@in.invico.org")
	pushRec := httptest.NewRecorder()
	r.ServeHTTP(pushRec, pushReq)
	if pushRec.Code != http.StatusAccepted {
		t.Fatalf("push inbound source: %d %s", pushRec.Code, pushRec.Body)
	}
	var pushOut struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(pushRec.Body.Bytes(), &pushOut); err != nil || pushOut.ID == "" {
		t.Fatalf("push out: %s", pushRec.Body)
	}

	// Also verify POST /v1/inbound with an inbound:write key (JSON base64 shape).
	rawSecond := []byte("From: a@vendor.example\r\nTo: orders@in.invico.org\r\nSubject: Second\r\nMessage-ID: <second@vendor.example>\r\n\r\nhi\r\n")
	writeRec := jsonRequest(t, r, "POST", "/v1/inbound", inboundWriteKey, map[string]any{
		"raw":        base64.StdEncoding.EncodeToString(rawSecond),
		"recipients": []string{"orders@in.invico.org"},
	}, nil)
	if writeRec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/inbound with inbound:write: %d %s", writeRec.Code, writeRec.Body)
	}

	// Rotate webhook secret and verify dual-signing on inbound.received deliveries.
	rotRec := jsonRequest(t, r, "POST", "/v1/webhook-endpoints/"+whResp.ID+"/rotate-secret", adminKey, nil, nil)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate webhook secret: %d %s", rotRec.Code, rotRec.Body)
	}
	var rotResp struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rotRec.Body.Bytes(), &rotResp); err != nil {
		t.Fatal(err)
	}
	if ok, err := disp.ProcessOnce(ctx); err != nil || !ok {
		t.Fatalf("webhook ProcessOnce (inbound.received) ok=%v err=%v", ok, err)
	}
	var inboundHook hookCapture
	for i := 0; i < 2; i++ {
		c := <-hooks
		if !verifyStdWebhookSig(t, rotResp.Secret, c.id, c.ts, c.body, c.sig) {
			t.Fatalf("new rotated secret failed to verify inbound webhook")
		}
		if !verifyStdWebhookSig(t, whResp.Secret, c.id, c.ts, c.body, c.sig) {
			t.Fatalf("old secret failed to verify during rotation grace")
		}
		if strings.Contains(string(c.body), pushOut.ID) {
			inboundHook = c
		}
	}
	if inboundHook.id == "" {
		t.Fatalf("did not receive inbound.received webhook for %s", pushOut.ID)
	}

	// 3. Consume inbound detail, lossless raw MIME, and attachment with inbound:read key.
	detailRec := jsonRequest(t, r, "GET", "/v1/inbound/"+pushOut.ID, inboundReadKey, nil, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/inbound/%s: %d %s", pushOut.ID, detailRec.Code, detailRec.Body)
	}
	var detail struct {
		ID             string `json:"id"`
		MessageID      string `json:"message_id"`
		InReplyTo      string `json:"in_reply_to"`
		RepliedEmailID string `json:"replied_email_id"`
		SHA256         string `json:"sha256"`
		RawPresent     bool   `json:"raw_present"`
		Parts          []struct {
			Path     string  `json:"path"`
			Filename *string `json:"filename"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawInbound)
	if detail.MessageID != "<reply-42@vendor.example>" || detail.InReplyTo != customMsgID || detail.RepliedEmailID != sent.ID || !detail.RawPresent || detail.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("inbound detail mismatch: %+v", detail)
	}

	rawReq := httptest.NewRequest("GET", "/v1/inbound/"+pushOut.ID+"/raw", nil)
	rawReq.Header.Set("Authorization", "Bearer "+inboundReadKey)
	rawRec := httptest.NewRecorder()
	r.ServeHTTP(rawRec, rawReq)
	if rawRec.Code != http.StatusOK || !strings.HasPrefix(rawRec.Header().Get("Content-Type"), "message/rfc822") {
		t.Fatalf("GET /raw: %d %q", rawRec.Code, rawRec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rawRec.Body.Bytes(), rawInbound) {
		t.Fatalf("GET /raw mutated non-UTF-8 raw MIME: got len=%d want len=%d", rawRec.Body.Len(), len(rawInbound))
	}

	attPart := ""
	for _, p := range detail.Parts {
		if p.Filename != nil && *p.Filename == "faktura.pdf" {
			attPart = p.Path
		}
	}
	if attPart == "" {
		t.Fatalf("attachment part missing in detail.Parts: %+v", detail.Parts)
	}
	attReq := httptest.NewRequest("GET", "/v1/inbound/"+pushOut.ID+"/attachments/"+attPart, nil)
	attReq.Header.Set("Authorization", "Bearer "+inboundReadKey)
	attRec := httptest.NewRecorder()
	r.ServeHTTP(attRec, attReq)
	if attRec.Code != http.StatusOK || !bytes.Equal(attRec.Body.Bytes(), pdfBytes) {
		t.Fatalf("GET /attachments/%s: %d len=%d (want %d)", attPart, attRec.Code, attRec.Body.Len(), len(pdfBytes))
	}
}
