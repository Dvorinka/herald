package feedback

import "testing"

const abuseARF = "From: abuse@hotmail.com\r\nTo: abuse@sender.example.com\r\nSubject: FW: complaint\r\nMIME-Version: 1.0\r\nContent-Type: multipart/report; report-type=feedback-report; boundary=\"boundary1\"\r\n\r\nThis is a multi-part message in MIME format.\r\n\r\n--boundary1\r\nContent-Type: text/plain; charset=\"UTF-8\"\r\n\r\nThis is an abuse report. Please see the attached message.\r\n\r\n--boundary1\r\nContent-Type: message/feedback-report\r\n\r\nFeedback-Type: abuse\r\nUser-Agent: Example-ISP/1.0\r\nVersion: 1.0\r\nOriginal-Mail-From: <sender@example.com>\r\nOriginal-Rcpt-To: <victim@isp.example>\r\nArrival-Date: Thu, 17 Dec 2015 19:09:07 -0800\r\nSource-IP: 203.0.113.7\r\nAuthentication-Results: mail.example.com; spf=pass\r\nReported-Domain: example.com\r\nOriginal-Message-ID: <orig-1@example.com>\r\n\r\n--boundary1\r\nContent-Type: message/rfc822\r\n\r\nFrom: sender@example.com\r\nTo: victim@isp.example\r\nSubject: spammy\r\nMessage-ID: <orig-1@example.com>\r\n\r\nbuy things\r\n\r\n--boundary1--\r\n"

func TestParseARFAbuseReport(t *testing.T) {
	rep, ok := ParseARF([]byte(abuseARF))
	if !ok {
		t.Fatal("valid ARF not detected")
	}
	if rep.FeedbackType != "abuse" || rep.OriginalMailFrom != "sender@example.com" || rep.OriginalRcptTo != "victim@isp.example" {
		t.Fatalf("rep=%+v", rep)
	}
	if rep.OriginalMessageID != "<orig-1@example.com>" || rep.SourceIP != "203.0.113.7" || rep.ReportedDomain != "example.com" {
		t.Fatalf("rep=%+v", rep)
	}
	if rep.UserAgent != "Example-ISP/1.0" || rep.ArrivalDate == "" {
		t.Fatalf("rep=%+v", rep)
	}
}

func TestParseARFOptOutReport(t *testing.T) {
	raw := "MIME-Version: 1.0\r\nContent-Type: multipart/report; report-type=feedback-report; boundary=\"b2\"\r\n\r\n--b2\r\nContent-Type: message/feedback-report\r\n\r\nFeedback-Type: opt-out\r\nOriginal-Mail-From: <news@example.com>\r\nOriginal-Rcpt-To: <unsub@isp.example>\r\nOriginal-Message-ID: <n1@example.com>\r\n\r\n--b2--\r\n"
	rep, ok := ParseARF([]byte(raw))
	if !ok || rep.FeedbackType != "opt-out" {
		t.Fatalf("ok=%v rep=%+v", ok, rep)
	}
	if rep.ReportedDomain != "isp.example" {
		t.Fatalf("reported domain derived=%q", rep.ReportedDomain)
	}
}

func TestParseARFNonARF(t *testing.T) {
	plain := "From: a@example.com\r\nTo: b@example.com\r\nSubject: hi\r\n\r\nhello\r\n"
	if _, ok := ParseARF([]byte(plain)); ok {
		t.Fatal("ordinary mail detected as ARF")
	}
	dsn := "Content-Type: multipart/report; report-type=delivery-status; boundary=\"x\"\r\n\r\n--x\r\nContent-Type: message/delivery-status\r\n\r\nReporting-MTA: dns; mx.example.com\r\n\r\n--x--\r\n"
	if _, ok := ParseARF([]byte(dsn)); ok {
		t.Fatal("DSN detected as ARF")
	}
}

func TestParseARFMalformedNeverPanics(t *testing.T) {
	for _, raw := range []string{
		"",
		"not a message at all {{{",
		"Content-Type: multipart/report; report-type=feedback-report; boundary=\"x\"\r\n\r\n--x\r\n garbage \r\n",
		"Content-Type: multipart/report\r\n\r\nno boundary here",
	} {
		if _, ok := ParseARF([]byte(raw)); ok {
			t.Fatalf("malformed %q detected as ARF", raw)
		}
	}
}
