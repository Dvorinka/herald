package inbound

import (
	"strings"
	"testing"
)

func TestPartsPlainMessage(t *testing.T) {
	parts := Parts([]byte("From: a@example.com\r\nSubject: hi\r\n\r\nbody"))
	if len(parts) != 1 || parts[0].Path != "" || parts[0].ContentType != "text/plain" || parts[0].SizeBytes != 4 || parts[0].Error != nil {
		t.Fatalf("plain parts %+v", parts)
	}
}

func TestReportAttachmentBodiesNamedMultipartContainer(t *testing.T) {
	raw := []byte("From: reports@example.com\r\n" +
		"Subject: DMARC Aggregate Report\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=outer-b\r\n" +
		"\r\n" +
		"--outer-b\r\n" +
		"Content-Type: multipart/mixed; boundary=inner-b; name=\"bundle\"\r\n" +
		"Content-Disposition: attachment; filename=\"bundle\"\r\n" +
		"\r\n" +
		"--inner-b\r\n" +
		"Content-Type: application/xml; name=\"report.xml\"\r\n" +
		"Content-Disposition: attachment; filename=\"report.xml\"\r\n" +
		"\r\n" +
		"<feedback>named-container-report-body</feedback>\r\n" +
		"--inner-b--\r\n" +
		"--outer-b--\r\n")
	bodies, eligible := ReportAttachmentBodies(raw)
	if !eligible {
		t.Fatal("eligible = false, want true")
	}
	if len(bodies) != 1 {
		t.Fatalf("bodies = %d, want exactly the wrapped report leaf", len(bodies))
	}
	if !strings.Contains(string(bodies[0]), "named-container-report-body") {
		t.Fatalf("body = %q, want the wrapped report leaf", bodies[0])
	}
	if strings.Contains(string(bodies[0]), "boundary") {
		t.Fatalf("body = %q, want leaf body, not the named multipart container", bodies[0])
	}
}

func TestPartsMissingBoundary(t *testing.T) {
	parts := Parts([]byte("From: a@example.com\r\nContent-Type: multipart/mixed\r\n\r\nbody"))
	if len(parts) != 1 || parts[0].Error == nil || *parts[0].Error != "Missing boundary" {
		t.Fatalf("missing-boundary parts %+v", parts)
	}
}

func TestAuthResultsFromHeaders(t *testing.T) {
	values := []string{"mx.example.net; spf=pass smtp.mailfrom=example.com; dkim=fail header.d=example.com; dmarc=softfail header.from=example.com"}
	spf, dkim, dmarc := AuthResultsFromHeaders(values)
	if spf != "pass" || dkim != "fail" || dmarc != "softfail" {
		t.Fatalf("AuthResultsFromHeaders = (%q, %q, %q)", spf, dkim, dmarc)
	}
	if spf, dkim, dmarc := AuthResultsFromHeaders(nil); spf != "none" || dkim != "none" || dmarc != "none" {
		t.Fatalf("AuthResultsFromHeaders(nil) = (%q, %q, %q)", spf, dkim, dmarc)
	}
}
