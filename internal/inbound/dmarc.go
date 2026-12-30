package inbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

// maxDmarcXMLBytes caps one decompressed DMARC attachment. Real rua reports
// are a few hundred KiB; past this the attachment is not worth the CPU and
// the message is stored undigested, like any other mail.
const maxDmarcXMLBytes = 5 << 20 // 5 MiB

// Aggregate-report fan-out caps: one message must not be able to force
// decompression of hundreds of attachments or persist megabytes of rows.
const (
	maxDmarcReportsPerMessage = 10
	maxDmarcReportTotalBytes  = 20 << 20 // 20 MiB decompressed across attachments
	maxDmarcRecordsPerReport  = 5000
)

// dmarcFeedback is the rua aggregate format (RFC 7489 §12.3 / dmarc.org
// reports/1.0). Field tags carry no namespace: encoding/xml then matches
// the local name whether or not the report declares the dmarc.org
// namespace on its root, which every real sender does.
type dmarcFeedback struct {
	Metadata struct {
		OrgName   string `xml:"org_name"`
		Email     string `xml:"email"`
		ReportID  string `xml:"report_id"`
		DateRange struct {
			Begin int64 `xml:"begin_date"`
			End   int64 `xml:"end_date"`
		} `xml:"date_range"`
	} `xml:"report_metadata"`
	PolicyPublished struct {
		Domain string `xml:"domain"`
		Adkim  string `xml:"adkim"`
		Aspf   string `xml:"aspf"`
		P      string `xml:"p"`
		Sp     string `xml:"sp"`
		Pct    string `xml:"pct"`
		Fo     string `xml:"fo"`
	} `xml:"policy_published"`
	Records []struct {
		Row struct {
			SourceIP        string `xml:"source_ip"`
			Count           int64  `xml:"count"`
			PolicyEvaluated struct {
				Disposition string `xml:"disposition"`
				DKIM        string `xml:"dkim"`
				SPF         string `xml:"spf"`
			} `xml:"policy_evaluated"`
		} `xml:"row"`
		Identifiers struct {
			EnvelopeFrom string `xml:"envelope_from"`
			HeaderFrom   string `xml:"header_from"`
		} `xml:"identifiers"`
		AuthResults struct {
			SPF []struct {
				Result string `xml:"result"`
			} `xml:"spf"`
			DKIM []struct {
				Result string `xml:"result"`
			} `xml:"dkim"`
		} `xml:"auth_results"`
	} `xml:"record"`
}

// ParseDmarcReport parses one decompressed DMARC aggregate XML document.
// ok is false for anything that is not a usable report (not DMARC XML, no
// org/domain, no records, unusable period): the caller ignores the
// attachment and the mail carries on undigested.
func ParseDmarcReport(xmlData []byte) (store.DmarcReport, bool) {
	// Real rua reports never carry a DOCTYPE. Refusing one keeps entity
	// expansion out of the parser entirely; the decompressed-size cap in
	// DmarcReportsIn bounds everything else.
	if bytes.Contains(xmlData, []byte("<!DOCTYPE")) || bytes.Contains(xmlData, []byte("<!doctype")) {
		return store.DmarcReport{}, false
	}
	var fb dmarcFeedback
	if err := xml.Unmarshal(xmlData, &fb); err != nil {
		return store.DmarcReport{}, false
	}
	org := strings.TrimSpace(fb.Metadata.OrgName)
	domain := strings.ToLower(strings.TrimSpace(fb.PolicyPublished.Domain))
	if org == "" || domain == "" || len(fb.Records) == 0 || len(fb.Records) > maxDmarcRecordsPerReport {
		return store.DmarcReport{}, false
	}
	begin, end := fb.Metadata.DateRange.Begin, fb.Metadata.DateRange.End
	if begin <= 0 || end <= 0 {
		return store.DmarcReport{}, false
	}
	reportID := strings.TrimSpace(fb.Metadata.ReportID)
	if reportID == "" {
		// Some senders omit report_id; period+org is the stable identity
		// left, and it still dedupes a re-sent copy of the same report.
		reportID = fmt.Sprintf("period:%d-%d", begin, end)
	}
	policy := map[string]string{}
	for k, v := range map[string]string{
		"domain": fb.PolicyPublished.Domain, "adkim": fb.PolicyPublished.Adkim,
		"aspf": fb.PolicyPublished.Aspf, "p": fb.PolicyPublished.P,
		"sp": fb.PolicyPublished.Sp, "pct": fb.PolicyPublished.Pct, "fo": fb.PolicyPublished.Fo,
	} {
		if v != "" {
			policy[k] = v
		}
	}
	policy["domain"] = domain

	rep := store.DmarcReport{
		Domain:      domain,
		OrgName:     org,
		ReportID:    reportID,
		PeriodStart: time.Unix(begin, 0).UTC(),
		PeriodEnd:   time.Unix(end, 0).UTC(),
		Policy:      policy,
	}
	for _, rec := range fb.Records {
		spf := "none"
		if len(rec.AuthResults.SPF) > 0 && strings.TrimSpace(rec.AuthResults.SPF[0].Result) != "" {
			spf = strings.ToLower(strings.TrimSpace(rec.AuthResults.SPF[0].Result))
		}
		// Any aligned DKIM signature aligns the record; otherwise keep the
		// first reported result.
		dkim := "none"
		for i, d := range rec.AuthResults.DKIM {
			v := strings.ToLower(strings.TrimSpace(d.Result))
			if v == "pass" {
				dkim = "pass"
				break
			}
			if i == 0 && v != "" {
				dkim = v
			}
		}
		disposition := strings.ToLower(strings.TrimSpace(rec.Row.PolicyEvaluated.Disposition))
		// policy_evaluated carries no policy of its own; the policy the
		// disposition was evaluated against is policy_published/p.
		rep.Records = append(rep.Records, store.DmarcRecord{
			Count:        rec.Row.Count,
			SourceIP:     strings.TrimSpace(rec.Row.SourceIP),
			EnvelopeFrom: strings.TrimSpace(rec.Identifiers.EnvelopeFrom),
			HeaderFrom:   strings.ToLower(strings.TrimSpace(rec.Identifiers.HeaderFrom)),
			SPF:          spf,
			DKIM:         dkim,
			Disposition:  disposition,
			Policy:       strings.ToLower(strings.TrimSpace(fb.PolicyPublished.P)),
		})
	}
	return rep, true
}

// DmarcReportsIn extracts every DMARC aggregate report carried by a raw
// message: attachments whose filename ends in .xml or .gz (case-insensitive)
// and whose content, gunzipped when it looks gzipped, parses as DMARC
// feedback XML. Detection is deliberately cheap — only named .xml/.gz parts
// are even opened, decompressed size is capped, and anything unparseable is
// skipped, never an error.
func DmarcReportsIn(raw []byte) []store.DmarcReport {
	var out []store.DmarcReport
	totalBytes := 0
	for _, part := range Parts(raw) {
		if len(out) >= maxDmarcReportsPerMessage || totalBytes >= maxDmarcReportTotalBytes {
			break
		}
		if part.Filename == nil {
			continue
		}
		name := strings.ToLower(*part.Filename)
		if !strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".gz") {
			continue
		}
		body, ok := PartBody(raw, part.Path)
		if !ok {
			continue
		}
		data, err := maybeGunzipLimit(body.Body, maxDmarcXMLBytes)
		if err != nil || len(data) == 0 || len(data) > maxDmarcXMLBytes {
			continue
		}
		totalBytes += len(data)
		if totalBytes > maxDmarcReportTotalBytes {
			break
		}
		if rep, ok := ParseDmarcReport(data); ok {
			out = append(out, rep)
		}
	}
	return out
}

func maybeGunzipLimit(b []byte, limit int) ([]byte, error) {
	if len(b) < 2 || b[0] != 0x1f || b[1] != 0x8b {
		return b, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	// One byte past the cap proves the stream is oversize without ever
	// holding more than the cap plus one byte in memory.
	return io.ReadAll(io.LimitReader(zr, int64(limit)+1))
}

// ingestDmarcReports is the AcceptPushed hook: best-effort, after the
// message is stored and parsed. A DMARC parse or store failure is logged
// and swallowed — the inbound message itself is already committed and its
// routing/webhook outcome must not change because an attachment was junk.
func ingestDmarcReports(ctx context.Context, st *store.Store, projectID, inboundID string, raw []byte) {
	for _, rep := range DmarcReportsIn(raw) {
		rep.ProjectID = projectID
		rep.InboundID = &inboundID
		inserted, err := st.InsertDmarcReport(ctx, rep)
		if err != nil {
			slog.Default().WarnContext(ctx, "store dmarc report",
				"error", err, "project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "report_id", rep.ReportID)
			continue
		}
		if inserted {
			slog.Default().DebugContext(ctx, "ingested dmarc report",
				"project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "domain", rep.Domain, "report_id", rep.ReportID, "records", len(rep.Records))
		}
	}
}
