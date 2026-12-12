package feedback

import "testing"

// A typical Postfix-generated DSN for a hard bounce, with two failed
// recipients and one delayed.
const dsnFixture = `From: Mail Delivery System <MAILER-DAEMON@mx.example.net>
To: sender@example.com
Subject: Undelivered Mail Returned to Sender
MIME-Version: 1.0
Content-Type: multipart/report; report-type=delivery-status; boundary="b1"

--b1
Content-Type: text/plain; charset=UTF-8

This is the mail system at host mx.example.net.

aaa@example.com
DNS error: NXDOMAIN

--b1
Content-Type: message/delivery-status

Reporting-MTA: dns; mx.example.net

Final-Recipient: rfc822;aaa@example.com
Action: failed
Status: 5.1.1
Diagnostic-Code: smtp; 550 5.1.1 <aaa@example.com>: Recipient address rejected: User unknown
Remote-MTA: dns; mx2.example.net

Final-Recipient: rfc822;bbb@example.com
Action: delayed
Status: 4.4.1
Diagnostic-Code: smtp; connection timed out

--b1
Content-Type: message/rfc822-headers

From: sender@example.com
To: aaa@example.com
Subject: Hi
Message-ID: <em_01hxyzABCDEF1234567890@herald.example.com>

--b1--
`

// A non-DSN message: ordinary inbound must report ok=false.
const plainFixture = `From: a@example.com
To: b@example.com
Subject: hello
Message-ID: <abc@example.com>
Content-Type: text/plain

hi
`

func TestDSNBouncesParsesRecipients(t *testing.T) {
	bounces, ok := DSNBounces([]byte(dsnFixture))
	if !ok {
		t.Fatal("DSNBounces reported not-ok for a valid DSN")
	}
	if len(bounces) != 2 {
		t.Fatalf("got %d bounces, want 2", len(bounces))
	}
	first := bounces[0]
	if first.Recipient != "aaa@example.com" || first.Action != "failed" || first.Status != "5.1.1" {
		t.Errorf("unexpected first bounce: %+v", first)
	}
	if first.EmailID != "em_01hxyzABCDEF1234567890" {
		t.Errorf("EmailID = %q, want herald id from Message-ID", first.EmailID)
	}
	if bounces[1].Action != "delayed" || bounces[1].Status != "4.4.1" {
		t.Errorf("unexpected second bounce: %+v", bounces[1])
	}
}

func TestDSNBouncesIgnoresOrdinaryMail(t *testing.T) {
	if _, ok := DSNBounces([]byte(plainFixture)); ok {
		t.Error("plain message reported as DSN")
	}
	if _, ok := DSNBounces([]byte("not a message at all")); ok {
		t.Error("garbage reported as DSN")
	}
}

func TestDSNBouncesSkipsDeliveredAction(t *testing.T) {
	// Action: delivered entries are informational and must not become bounces.
	raw := `From: mda@mx
MIME-Version: 1.0
Content-Type: multipart/report; report-type=delivery-status; boundary="x"

--x
Content-Type: message/delivery-status

Final-Recipient: rfc822;c@example.com
Action: delivered
Status: 2.0.0

--x--
`
	if _, ok := DSNBounces([]byte(raw)); ok {
		t.Error("delivered-only report should not produce bounces")
	}
}

func TestParseRecipientBlockFoldsContinuationLines(t *testing.T) {
	fields := parseRecipientBlock([]string{
		"Action: failed",
		"Diagnostic-Code: smtp; 550",
		" 5.1.1 user unknown",
	})
	if fields["diagnostic-code"] != "smtp; 550 5.1.1 user unknown" {
		t.Errorf("continuation not folded: %q", fields["diagnostic-code"])
	}
}
