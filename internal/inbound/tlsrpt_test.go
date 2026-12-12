package inbound

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const tlsrptFixtureJSON = `{
  "organization-name": "Google LLC",
  "date-range": {
    "start-datetime": "2025-01-01T00:00:00Z",
    "end-datetime": "2025-01-02T00:00:00Z"
  },
  "contact-info": "mailto:postmaster@google.com",
  "report-id": "2025-01-01T00:00:00Z_12345",
  "policies": [
    {
      "policy": {
        "policy-type": "tlsrpt",
        "policy-string": ["v=TLSRPTv1; rua=mailto:tlsrpt@mail.example.com"],
        "policy-domain": "Example.COM"
      },
      "failures": [
        {
          "sending-mta-ip": "203.0.113.10",
          "receiving-mta-ip": "198.51.100.20",
          "mx-host": "mx1.mail.example.com",
          "receiving-mx-port": 25,
          "result-type": "starttls-received"
        },
        {
          "sending-mta-ip": "203.0.113.10",
          "receiving-mta-ip": "198.51.100.20",
          "mx-host": "mx1.mail.example.com",
          "result-type": "tlsa-invalid",
          "additional-info-uri": "https://example.com/tlsa"
        }
      ]
    }
  ]
}`

func TestTlsrptReportsInGzippedJSON(t *testing.T) {
	raw := dmarcEmail("tlsrpt-1@example.net", "example.com_report.json.gz", gzipBytes(t, []byte(tlsrptFixtureJSON)))
	reports := TlsrptReportsIn(raw)
	if len(reports) != 1 {
		t.Fatalf("reports=%d, want 1", len(reports))
	}
	r := reports[0]
	if r.OrgName != "Google LLC" || r.PolicyDomain != "example.com" || r.ReportID != "2025-01-01T00:00:00Z_12345" {
		t.Fatalf("meta org=%q domain=%q report_id=%q", r.OrgName, r.PolicyDomain, r.ReportID)
	}
	if r.PeriodStart != time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) || r.PeriodEnd != time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("period %v - %v", r.PeriodStart, r.PeriodEnd)
	}
	if len(r.PolicyString) != 1 || !strings.Contains(r.PolicyString[0], "rua=mailto:tlsrpt@mail.example.com") {
		t.Fatalf("policy-string %+v", r.PolicyString)
	}
	if len(r.Failures) != 2 {
		t.Fatalf("failures=%d, want 2", len(r.Failures))
	}
	first := r.Failures[0]
	if first.SendingMTAIP != "203.0.113.10" || first.ReceivingMTAIP != "198.51.100.20" ||
		first.MXHost != "mx1.mail.example.com" || first.ResultType != "starttls-received" ||
		first.ReceivingMXPort == nil || *first.ReceivingMXPort != 25 || first.AdditionalInfoURI != nil {
		t.Fatalf("first failure %+v", first)
	}
	second := r.Failures[1]
	if second.ResultType != "tlsa-invalid" || second.ReceivingMXPort != nil ||
		second.AdditionalInfoURI == nil || *second.AdditionalInfoURI != "https://example.com/tlsa" {
		t.Fatalf("second failure %+v", second)
	}
	counts := r.FailureCountsByResultType()
	if counts["starttls-received"] != 1 || counts["tlsa-invalid"] != 1 || len(counts) != 2 {
		t.Fatalf("failure counts %v", counts)
	}
}

func TestTlsrptReportsInPlainJSONAndMultiPolicy(t *testing.T) {
	raw := dmarcEmail("tlsrpt-2@example.net", "report.json", []byte(tlsrptFixtureJSON))
	if got := TlsrptReportsIn(raw); len(got) != 1 {
		t.Fatalf("plain json reports=%d, want 1", len(got))
	}

	// One file, two policy entries: one row each, sharing org/report/period,
	// and a non-tlsrpt policy entry is skipped.
	multi := strings.Replace(tlsrptFixtureJSON, `"policy-domain": "Example.COM"`, `"policy-domain": "Example.COM"`, 1)
	multi = strings.Replace(multi, `    }
  ]
}`, `    },
    {
      "policy": {
        "policy-type": "tlsrpt",
        "policy-string": ["v=TLSRPTv1; rua=mailto:tlsrpt@mail.other.example"],
        "policy-domain": "other.example"
      },
      "failures": []
    },
    {
      "policy": {
        "policy-type": "dmarc",
        "policy-domain": "skip.example"
      },
      "failures": []
    }
  ]
}`, 1)
	reps, ok := ParseTlsrptReport([]byte(multi))
	if !ok || len(reps) != 2 || reps[0].PolicyDomain != "example.com" || reps[1].PolicyDomain != "other.example" {
		t.Fatalf("multi reps=%+v ok=%v, want 2 tlsrpt policies", reps, ok)
	}
	if reps[1].ReportID != reps[0].ReportID || len(reps[1].Failures) != 0 {
		t.Fatalf("multi second %+v", reps[1])
	}
}

func TestTlsrptReportsInIgnoresNonTlsrpt(t *testing.T) {
	noOrg := strings.Replace(tlsrptFixtureJSON, `"organization-name": "Google LLC",`, ``, 1)
	badDates := strings.Replace(tlsrptFixtureJSON, `"start-datetime": "2025-01-01T00:00:00Z"`, `"start-datetime": "yesterday"`, 1)
	noReportID := strings.Replace(tlsrptFixtureJSON, `"report-id": "2025-01-01T00:00:00Z_12345",`, ``, 1)
	cases := map[string][]byte{
		"other json":    dmarcEmail("x1@example.net", "feed.json", []byte(`{"hello":"world"}`)),
		"malformed":     dmarcEmail("x2@example.net", "broken.json.gz", gzipBytes(t, []byte(`{"organization-name":`))),
		"not gzipped":   dmarcEmail("x3@example.net", "lying.json.gz", []byte("not a gzip stream")),
		"wrong suffix":  dmarcEmail("x4@example.net", "report.zip", gzipBytes(t, []byte(tlsrptFixtureJSON))),
		"tlsrpt as txt": dmarcEmail("x5@example.net", "report.txt", []byte(tlsrptFixtureJSON)),
		"dmarc xml":     dmarcEmail("x6@example.net", "report.json.gz", gzipBytes(t, []byte(dmarcFixtureXML))),
		"no org":        dmarcEmail("x7@example.net", "report.json", []byte(noOrg)),
		"bad dates":     dmarcEmail("x8@example.net", "report.json", []byte(badDates)),
	}
	for name, raw := range cases {
		if got := TlsrptReportsIn(raw); len(got) != 0 {
			t.Fatalf("%s: reports=%d, want 0", name, len(got))
		}
	}
	// A report without report-id still parses, with the period-synthesized id.
	reps, ok := ParseTlsrptReport([]byte(noReportID))
	if !ok || len(reps) != 1 || reps[0].ReportID != "period:1735689600-1735776000" {
		t.Fatalf("no report-id reps=%+v ok=%v", reps, ok)
	}
	plain := []byte("From: a@example.com\r\nTo: tlsrpt@mail.example.com\r\nSubject: hi\r\nMessage-ID: <plain-tls@example.com>\r\n\r\nhello\r\n")
	if got := TlsrptReportsIn(plain); len(got) != 0 {
		t.Fatalf("plain mail reports=%d, want 0", len(got))
	}
}

func TestTlsrptReportsInOversizeDecompressedSkipped(t *testing.T) {
	// A valid report padded past the 5 MiB decompressed cap with trailing
	// whitespace: ParseTlsrptReport accepts it, extraction must not open it.
	padded := tlsrptFixtureJSON + strings.Repeat(" ", maxTlsrptJSONBytes)
	if _, ok := ParseTlsrptReport([]byte(padded)); !ok {
		t.Fatal("padded fixture should parse directly")
	}
	raw := dmarcEmail("big-tls@example.net", "big.json.gz", gzipBytes(t, []byte(padded)))
	if got := TlsrptReportsIn(raw); len(got) != 0 {
		t.Fatalf("oversize reports=%d, want 0", len(got))
	}
}

func TestAcceptPushedIngestsTlsrptReportOnce(t *testing.T) {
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
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM tlsrpt_reports WHERE project_id = $1`, project.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	attachment := gzipBytes(t, []byte(tlsrptFixtureJSON))
	raw := dmarcEmail("tlsrpt-ingest-1@example.net", "example.com_report.json.gz", attachment)
	m, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"tlsrpt@mail.example.com"}, raw, "", "")
	if err != nil || dup || m.Status != "parsed" {
		t.Fatalf("accept m=%+v dup=%v err=%v", m, dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("tlsrpt rows=%d, want 1", got)
	}
	var inboundID *string
	var domain, org, reportID string
	var failures int
	if err := pool.QueryRow(ctx, `SELECT inbound_id, policy_domain, org_name, report_id, jsonb_array_length(failures) FROM tlsrpt_reports WHERE project_id = $1`, project.ID).Scan(&inboundID, &domain, &org, &reportID, &failures); err != nil {
		t.Fatal(err)
	}
	if inboundID == nil || *inboundID != m.ID || domain != "example.com" || org != "Google LLC" ||
		reportID != "2025-01-01T00:00:00Z_12345" || failures != 2 {
		t.Fatalf("row inbound=%v domain=%q org=%q report_id=%q failures=%d", inboundID, domain, org, reportID, failures)
	}

	// Byte-identical retry: duplicate mail, no second report row.
	if _, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"tlsrpt@mail.example.com"}, raw, "", ""); err != nil || !dup {
		t.Fatalf("retry dup=%v err=%v", dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after retry tlsrpt rows=%d, want 1", got)
	}

	// The same report re-sent in a fresh envelope (new Message-ID) is new
	// mail but the same report: row count stays 1 via the unique key.
	resent := dmarcEmail("tlsrpt-ingest-2@example.net", "resent.json.gz", attachment)
	if _, dup, err := AcceptPushed(ctx, st, project.ID, "push", []string{"tlsrpt@mail.example.com"}, resent, "", ""); err != nil || dup {
		t.Fatalf("resent dup=%v err=%v", dup, err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after resent tlsrpt rows=%d, want 1", got)
	}

	// Junk attachments never fail or block ingest, and ordinary mail is
	// stored exactly as before.
	junk := dmarcEmail("junk-tls@example.net", "broken.json.gz", []byte("not gzip, not json"))
	jm, _, err := AcceptPushed(ctx, st, project.ID, "push", []string{"tlsrpt@mail.example.com"}, junk, "", "")
	if err != nil || jm.Status != "parsed" {
		t.Fatalf("junk accept m=%+v err=%v", jm, err)
	}
	plain := []byte("From: a@example.com\r\nTo: tlsrpt@mail.example.com\r\nMessage-ID: <plain-tls-2@example.com>\r\n\r\nhello\r\n")
	if _, _, err := AcceptPushed(ctx, st, project.ID, "push", []string{"tlsrpt@mail.example.com"}, plain, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after junk/plain tlsrpt rows=%d, want 1", got)
	}
}
