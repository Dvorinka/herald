package inbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const dmarcFixtureXML = `<?xml version="1.0" encoding="UTF-8"?>
<feedback xmlns="http://dmarc.org/reports/1.0">
  <report_metadata>
    <org_name>Google LLC</org_name>
    <email>noreply-dmarc-support@google.com</email>
    <extra_contact_info>https://support.google.com/a/answer/2466580</extra_contact_info>
    <report_id>1234567890123456789</report_id>
    <date_range>
      <begin_date>1735689600</begin_date>
      <end_date>1735776000</end_date>
    </date_range>
  </report_metadata>
  <policy_published>
    <domain>Example.COM</domain>
    <adkim>r</adkim>
    <aspf>r</aspf>
    <p>quarantine</p>
    <sp>quarantine</sp>
    <pct>100</pct>
  </policy_published>
  <record>
    <row>
      <source_ip>203.0.113.10</source_ip>
      <count>42</count>
      <policy_evaluated>
        <disposition>none</disposition>
        <dkim>pass</dkim>
        <spf>pass</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <envelope_from>example.com</envelope_from>
      <header_from>example.com</header_from>
    </identifiers>
    <auth_results>
      <spf>
        <domain>example.com</domain>
        <scope>mfrom</scope>
        <result>pass</result>
      </spf>
      <dkim>
        <domain>example.com</domain>
        <selector>20240101</selector>
        <result>pass</result>
      </dkim>
    </auth_results>
  </record>
  <record>
    <row>
      <source_ip>198.51.100.99</source_ip>
      <count>3</count>
      <policy_evaluated>
        <disposition>quarantine</disposition>
        <dkim>fail</dkim>
        <spf>fail</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>example.com</header_from>
    </identifiers>
    <auth_results>
      <spf>
        <domain>example.com</domain>
        <scope>mfrom</scope>
        <result>fail</result>
      </spf>
      <dkim>
        <domain>attacker.example</domain>
        <selector>bad</selector>
        <result>fail</result>
      </dkim>
      <dkim>
        <domain>example.com</domain>
        <selector>20240101</selector>
        <result>pass</result>
      </dkim>
    </auth_results>
  </record>
</feedback>
`

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// dmarcEmail builds a raw message carrying one base64 attachment.
func dmarcEmail(messageID, filename string, attachment []byte) []byte {
	var b strings.Builder
	b.WriteString("From: DMARC Reports <dmarc-reports@example.net>\r\n")
	b.WriteString("To: rua@mail.example.com\r\n")
	b.WriteString("Subject: DMARC report\r\n")
	b.WriteString("Message-ID: <" + messageID + ">\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=dmarc-boundary\r\n\r\n")
	b.WriteString("--dmarc-boundary\r\nContent-Type: text/plain\r\n\r\nSee attached.\r\n")
	b.WriteString("--dmarc-boundary\r\n")
	b.WriteString("Content-Type: application/octet-stream; name=\"" + filename + "\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"" + filename + "\"\r\n\r\n")
	b.WriteString(base64.StdEncoding.EncodeToString(attachment) + "\r\n")
	b.WriteString("--dmarc-boundary--\r\n")
	return []byte(b.String())
}

func TestDmarcReportsInGzippedXML(t *testing.T) {
	raw := dmarcEmail("rua-1@example.net", "example.com!example.net!1735689600!1735776000.xml.gz", gzipBytes(t, []byte(dmarcFixtureXML)))
	reports := DmarcReportsIn(raw)
	if len(reports) != 1 {
		t.Fatalf("reports=%d, want 1", len(reports))
	}
	r := reports[0]
	if r.OrgName != "Google LLC" || r.Domain != "example.com" || r.ReportID != "1234567890123456789" {
		t.Fatalf("meta org=%q domain=%q report_id=%q", r.OrgName, r.Domain, r.ReportID)
	}
	if r.PeriodStart != time.Unix(1735689600, 0).UTC() || r.PeriodEnd != time.Unix(1735776000, 0).UTC() {
		t.Fatalf("period %v - %v", r.PeriodStart, r.PeriodEnd)
	}
	if r.Policy["p"] != "quarantine" || r.Policy["domain"] != "example.com" {
		t.Fatalf("policy %+v", r.Policy)
	}
	if len(r.Records) != 2 {
		t.Fatalf("records=%d, want 2", len(r.Records))
	}
	first := r.Records[0]
	if first.Count != 42 || first.SourceIP != "203.0.113.10" || first.SPF != "pass" || first.DKIM != "pass" ||
		first.Disposition != "none" || first.Policy != "quarantine" || first.EnvelopeFrom != "example.com" || first.HeaderFrom != "example.com" {
		t.Fatalf("first record %+v", first)
	}
	// The second record has one passing DKIM signature among two: any pass aligns.
	second := r.Records[1]
	if second.Count != 3 || second.SPF != "fail" || second.DKIM != "pass" || second.Disposition != "quarantine" || second.EnvelopeFrom != "" {
		t.Fatalf("second record %+v", second)
	}
}

func TestDmarcReportsInPlainXML(t *testing.T) {
	raw := dmarcEmail("rua-2@example.net", "report.xml", []byte(dmarcFixtureXML))
	if got := DmarcReportsIn(raw); len(got) != 1 {
		t.Fatalf("plain xml reports=%d, want 1", len(got))
	}
}

func TestDmarcReportsInIgnoresNonDmarc(t *testing.T) {
	cases := map[string][]byte{
		"other xml":    dmarcEmail("x1@example.net", "feed.xml", []byte(`<feed xmlns="http://www.w3.org/2005/Atom"><title>x</title></feed>`)),
		"malformed":    dmarcEmail("x2@example.net", "broken.xml.gz", gzipBytes(t, []byte(`<feedback><report_metadata>`))),
		"not gzipped":  dmarcEmail("x3@example.net", "lying.xml.gz", []byte("not a gzip stream")),
		"wrong suffix": dmarcEmail("x4@example.net", "report.zip", gzipBytes(t, []byte(dmarcFixtureXML))),
		"dmarc as txt": dmarcEmail("x5@example.net", "report.txt", []byte(dmarcFixtureXML)),
		"doctype bomb": dmarcEmail("x6@example.net", "bomb.xml", []byte(`<!DOCTYPE feedback [<!ENTITY x "xxxxxxxxxx">]>`+dmarcFixtureXML)),
	}
	for name, raw := range cases {
		if got := DmarcReportsIn(raw); len(got) != 0 {
			t.Fatalf("%s: reports=%d, want 0", name, len(got))
		}
	}
	// Ordinary mail without attachments digests nothing.
	plain := []byte("From: a@example.com\r\nTo: rua@mail.example.com\r\nSubject: hi\r\nMessage-ID: <plain@example.com>\r\n\r\nhello\r\n")
	if got := DmarcReportsIn(plain); len(got) != 0 {
		t.Fatalf("plain mail reports=%d, want 0", len(got))
	}
}

func TestDmarcReportsInOversizeDecompressedSkipped(t *testing.T) {
	// A valid report padded past the 5 MiB decompressed cap with an XML
	// comment: ParseDmarcReport accepts it, extraction must not open it.
	padded := strings.Replace(dmarcFixtureXML, "<feedback", "<!--"+strings.Repeat("x", maxDmarcXMLBytes)+"--><feedback", 1)
	if _, ok := ParseDmarcReport([]byte(padded)); !ok {
		t.Fatal("padded fixture should parse directly")
	}
	raw := dmarcEmail("big@example.net", "big.xml.gz", gzipBytes(t, []byte(padded)))
	if got := DmarcReportsIn(raw); len(got) != 0 {
		t.Fatalf("oversize reports=%d, want 0", len(got))
	}
}

func TestAcceptPushedIngestsDmarcReportOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM dmarc_reports WHERE project_id = $1`, project.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	attachment := gzipBytes(t, []byte(dmarcFixtureXML))
	raw := dmarcEmail("rua-ingest-1@example.net", "example.com!example.net!1735689600!1735776000.xml.gz", attachment)
	m, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"rua@mail.example.com"}, raw, "", "")
	if err != nil || dup || m.Status != "parsed" {
		t.Fatalf("accept m=%+v dup=%v err=%v", m, dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("dmarc rows=%d, want 1", got)
	}
	var inboundID, domain, org string
	var records int
	if err := pool.QueryRow(ctx, `SELECT inbound_id, domain, org_name, jsonb_array_length(records) FROM dmarc_reports WHERE project_id = $1`, project.ID).Scan(&inboundID, &domain, &org, &records); err != nil {
		t.Fatal(err)
	}
	if inboundID != m.ID || domain != "example.com" || org != "Google LLC" || records != 2 {
		t.Fatalf("row inbound=%q domain=%q org=%q records=%d", inboundID, domain, org, records)
	}

	// Byte-identical retry: duplicate mail, no second report row.
	if _, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"rua@mail.example.com"}, raw, "", ""); err != nil || !dup {
		t.Fatalf("retry dup=%v err=%v", dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after retry dmarc rows=%d, want 1", got)
	}

	// The same report re-sent in a fresh envelope (new Message-ID) is new
	// mail but the same report: row count stays 1 via the unique key.
	resent := dmarcEmail("rua-ingest-2@example.net", "resent.xml.gz", attachment)
	if _, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"rua@mail.example.com"}, resent, "", ""); err != nil || dup {
		t.Fatalf("resent dup=%v err=%v", dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after resent dmarc rows=%d, want 1", got)
	}

	// Junk attachments never fail or block ingest, and ordinary mail is
	// stored exactly as before.
	junk := dmarcEmail("junk@example.net", "broken.xml.gz", []byte("not gzip, not xml"))
	jm, _, err := AcceptPushed(ctx, st, project.ID, "push", []string{"rua@mail.example.com"}, junk, "", "")
	if err != nil || jm.Status != "parsed" {
		t.Fatalf("junk accept m=%+v err=%v", jm, err)
	}
	plain := []byte("From: a@example.com\r\nTo: rua@mail.example.com\r\nMessage-ID: <plain-2@example.com>\r\n\r\nhello\r\n")
	if _, _, err := AcceptPushed(ctx, st, project.ID, "push", []string{"rua@mail.example.com"}, plain, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after junk/plain dmarc rows=%d, want 1", got)
	}
}
