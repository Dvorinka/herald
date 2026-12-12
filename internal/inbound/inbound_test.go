package inbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestExactRetryCompletesUnprocessedStoredMessage(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nMessage-ID: <retry@example.com>\r\n\r\nbody\r\n")
	parsed := Parse(raw)
	sha := sha256.Sum256(raw)
	stored, duplicate, err := st.StoreInboundRaw(ctx, project.ID, "push", []string{"recipient@example.com"}, raw, sha[:], DedupeHash(raw), parsed.MessageID, "", "")
	if err != nil || duplicate || stored.Status != "received" {
		t.Fatalf("stored message=%+v duplicate=%v err=%v", stored, duplicate, err)
	}

	processed, duplicate, err := Accept(ctx, st, project.ID, "push", []string{"recipient@example.com"}, raw)
	if err != nil || !duplicate || processed.Status != "parsed" || processed.ProcessedAt == nil {
		t.Fatalf("retried message=%+v duplicate=%v err=%v", processed, duplicate, err)
	}
	var storedEvents, receivedEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'inbound.stored'`, stored.ID).Scan(&storedEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'inbound.received'`, stored.ID).Scan(&receivedEvents); err != nil {
		t.Fatal(err)
	}
	if storedEvents != 1 || receivedEvents != 1 {
		t.Fatalf("retry events stored=%d received=%d, want exactly 1/1", storedEvents, receivedEvents)
	}
}

func TestParseMinimalHeaders(t *testing.T) {
	raw := []byte("From: Sender <sender@example.com>\r\nTo: First <first@example.com>, second@example.com\r\nCc: Copy <copy@example.com>\r\nSubject: Hello\r\nDate: Tue, 09 Dec 2026 10:00:00 +0000\r\nMessage-ID: <m1@example.com>\r\nIn-Reply-To: <root@example.com>\r\n\r\nbody\r\n")
	p := Parse(raw)
	if p.ParseError != nil || p.From == nil || *p.From != "Sender <sender@example.com>" || p.Subject == nil || *p.Subject != "Hello" {
		t.Fatalf("parsed %+v", p)
	}
	if p.MessageID == nil || *p.MessageID != "<m1@example.com>" || p.InReplyTo == nil || *p.InReplyTo != "<root@example.com>" || p.HeaderDate == nil {
		t.Fatalf("missing fields %+v", p)
	}
	if len(p.To) != 2 || p.To[0] != "first@example.com" || p.To[1] != "second@example.com" {
		t.Fatalf("to %+v", p.To)
	}
	if len(p.Cc) != 1 || p.Cc[0] != "copy@example.com" {
		t.Fatalf("cc %+v", p.Cc)
	}
}

func TestParseBadMessageIsStoredFailure(t *testing.T) {
	p := Parse([]byte("bad\x00header"))
	if p.ParseError == nil {
		t.Fatal("expected parse error")
	}
}

func TestParseBadAddressListIsStoredFailure(t *testing.T) {
	p := Parse([]byte("From: sender@example.com\r\nTo: not an address\r\nMessage-ID: <bad-to@example.com>\r\n\r\nbody\r\n"))
	if p.ParseError == nil {
		t.Fatal("expected address parse error")
	}
	if p.MessageID == nil || *p.MessageID != "<bad-to@example.com>" {
		t.Fatalf("message id missing for dedupe: %+v", p)
	}
}

func TestDedupeHashIgnoresTransportTraceOnly(t *testing.T) {
	raw := []byte("From: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Same\r\nMessage-ID: <same@example.com>\r\nX-Custom: keep-me\r\n\r\nbody\r\n")
	shifted := []byte("Return-Path: <sender@example.com>\r\nReceived: from mx.example.net by herald.local\r\n\twith esmtp id abc123\r\nAuthentication-Results: mx.example.net; spf=pass\r\nFrom: Sender <sender@example.com>\r\nTo: rcpt@example.com\r\nSubject: Same\r\nMessage-ID: <same@example.com>\r\nX-Custom: keep-me\r\n\r\nbody\r\n")
	if !bytes.Equal(DedupeHash(raw), DedupeHash(shifted)) {
		t.Fatal("transport trace headers changed the end-to-end fingerprint")
	}
}

func TestDedupeHashChangesWithEndToEndContent(t *testing.T) {
	raw := []byte("From: sender@example.com\r\nTo: rcpt@example.com\r\nSubject: Same\r\nMessage-ID: <same@example.com>\r\nX-Custom: keep-me\r\n\r\nbody\r\n")
	for name, mutate := range map[string]func([]byte) []byte{
		"subject": func(in []byte) []byte {
			return bytes.Replace(in, []byte("Subject: Same"), []byte("Subject: Different"), 1)
		},
		"body": func(in []byte) []byte { return bytes.Replace(in, []byte("body"), []byte("different body"), 1) },
		"custom": func(in []byte) []byte {
			return bytes.Replace(in, []byte("X-Custom: keep-me"), []byte("X-Custom: changed"), 1)
		},
	} {
		if bytes.Equal(DedupeHash(raw), DedupeHash(mutate(raw))) {
			t.Fatalf("%s change did not change the end-to-end fingerprint", name)
		}
	}
}

func TestDedupeHashUnfoldsHeaders(t *testing.T) {
	plain := []byte("Subject: one two\r\nMessage-ID: <same@example.com>\r\n\r\nbody\r\n")
	folded := []byte("Subject: one\r\n two\r\nMessage-ID: <same@example.com>\r\n\r\nbody\r\n")
	if !bytes.Equal(DedupeHash(plain), DedupeHash(folded)) {
		t.Fatal("header folding changed the end-to-end fingerprint")
	}
}

func TestDedupeHashNormalizesContinuationWhitespace(t *testing.T) {
	plain := []byte("Subject: one two\r\nMessage-ID: <same@example.com>\r\n\r\nbody\r\n")
	folded := []byte("Subject: one\r\n\t   two\r\nMessage-ID: <same@example.com>\r\n\r\nbody\r\n")
	if !bytes.Equal(DedupeHash(plain), DedupeHash(folded)) {
		t.Fatal("continuation whitespace changed the end-to-end fingerprint")
	}
}

func TestBodiesDecodesParts(t *testing.T) {
	raw := []byte("From: a@example.com\r\nTo: b@example.com\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\n--b\r\nContent-Type: text/html\r\n\r\n<p>hi</p>\r\n--b--\r\n")
	text, html := Bodies(raw)
	if text != "hello" || html != "<p>hi</p>" {
		t.Fatalf("bodies: %q %q", text, html)
	}
}
