package inbound

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

// maxTlsrptJSONBytes caps one decompressed TLS-RPT attachment. Real reports
// are tens of KiB; past this the attachment is not worth the CPU and the
// message is stored undigested, like any other mail.
const maxTlsrptJSONBytes = 5 << 20 // 5 MiB

// Fan-out caps mirroring the DMARC ingestion limits.
const (
	maxTlsrptReportsPerMessage = 20
	maxTlsrptReportTotalBytes  = 20 << 20 // 20 MiB decompressed across attachments
	maxTlsrptPolicies          = 100
	maxTlsrptFailuresPerReport = 5000
)

// tlsrptFile is the RFC 8460 report JSON. Only the fields herald stores are
// decoded; unknown members are ignored.
type tlsrptFile struct {
	OrganizationName string `json:"organization-name"`
	ReportID         string `json:"report-id"`
	DateRange        struct {
		Start string `json:"start-datetime"`
		End   string `json:"end-datetime"`
	} `json:"date-range"`
	Policies []struct {
		Policy struct {
			PolicyType   string   `json:"policy-type"`
			PolicyString []string `json:"policy-string"`
			PolicyDomain string   `json:"policy-domain"`
		} `json:"policy"`
		Failures []struct {
			SendingMTAIP      string  `json:"sending-mta-ip"`
			ReceivingMTAIP    string  `json:"receiving-mta-ip"`
			MXHost            string  `json:"mx-host"`
			ReceivingMXPort   *int    `json:"receiving-mx-port"`
			ResultType        string  `json:"result-type"`
			AdditionalInfoURI *string `json:"additional-info-uri"`
		} `json:"failures"`
	} `json:"policies"`
}

// ParseTlsrptReport parses one decompressed TLS-RPT JSON document into one
// report per tlsrpt policy entry it carries. ok is false for anything that
// is not a usable report (not JSON, no org/dates, no tlsrpt policy with a
// domain): the caller ignores the attachment and the mail carries on
// undigested.
func ParseTlsrptReport(data []byte) ([]store.TlsrptReport, bool) {
	var f tlsrptFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, false
	}
	org := strings.TrimSpace(f.OrganizationName)
	if org == "" || len(f.Policies) == 0 || len(f.Policies) > maxTlsrptPolicies {
		return nil, false
	}
	start, errStart := time.Parse(time.RFC3339, strings.TrimSpace(f.DateRange.Start))
	end, errEnd := time.Parse(time.RFC3339, strings.TrimSpace(f.DateRange.End))
	if errStart != nil || errEnd != nil {
		return nil, false
	}
	start, end = start.UTC(), end.UTC()
	reportID := strings.TrimSpace(f.ReportID)
	if reportID == "" {
		// RFC 8460 makes report-id optional; period+org is the stable
		// identity left, and it still dedupes a re-sent copy (the DMARC
		// ingest synthesizes the same way).
		reportID = fmt.Sprintf("period:%d-%d", start.Unix(), end.Unix())
	}
	var out []store.TlsrptReport
	failureBudget := maxTlsrptFailuresPerReport
	for _, p := range f.Policies {
		if p.Policy.PolicyType != "" && !strings.EqualFold(strings.TrimSpace(p.Policy.PolicyType), "tlsrpt") {
			continue
		}
		domain := strings.ToLower(strings.TrimSpace(p.Policy.PolicyDomain))
		if domain == "" {
			continue
		}
		rep := store.TlsrptReport{
			PolicyDomain: domain,
			OrgName:      org,
			ReportID:     reportID,
			PeriodStart:  start,
			PeriodEnd:    end,
			PolicyString: p.Policy.PolicyString,
			Failures:     []store.TlsrptFailure{},
		}
		if rep.PolicyString == nil {
			rep.PolicyString = []string{}
		}
		for _, fail := range p.Failures {
			if failureBudget <= 0 {
				break
			}
			failureBudget--
			rep.Failures = append(rep.Failures, store.TlsrptFailure{
				SendingMTAIP:      strings.TrimSpace(fail.SendingMTAIP),
				ReceivingMTAIP:    strings.TrimSpace(fail.ReceivingMTAIP),
				MXHost:            strings.TrimSpace(fail.MXHost),
				ReceivingMXPort:   fail.ReceivingMXPort,
				ResultType:        strings.TrimSpace(fail.ResultType),
				AdditionalInfoURI: fail.AdditionalInfoURI,
			})
		}
		out = append(out, rep)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// TlsrptReportsIn extracts every TLS-RPT report carried by a raw message:
// attachments whose filename ends in .json or .gz (case-insensitive) and
// whose content, gunzipped when it looks gzipped, parses as a TLS-RPT
// document. Detection is deliberately cheap — only named .json/.gz parts
// are even opened, decompressed size is capped, and anything unparseable is
// skipped, never an error.
func TlsrptReportsIn(raw []byte) []store.TlsrptReport {
	var out []store.TlsrptReport
	totalBytes := 0
	for _, part := range Parts(raw) {
		if len(out) >= maxTlsrptReportsPerMessage || totalBytes >= maxTlsrptReportTotalBytes {
			break
		}
		if part.Filename == nil {
			continue
		}
		name := strings.ToLower(*part.Filename)
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".gz") {
			continue
		}
		body, ok := PartBody(raw, part.Path)
		if !ok {
			continue
		}
		data, err := maybeGunzipLimit(body.Body, maxTlsrptJSONBytes)
		if err != nil || len(data) == 0 || len(data) > maxTlsrptJSONBytes {
			continue
		}
		totalBytes += len(data)
		if totalBytes > maxTlsrptReportTotalBytes {
			break
		}
		if reps, ok := ParseTlsrptReport(data); ok {
			for _, rep := range reps {
				if len(out) >= maxTlsrptReportsPerMessage {
					break
				}
				out = append(out, rep)
			}
		}
	}
	return out
}

// ingestTlsrptReports is the AcceptPushed hook: best-effort, after the
// message is stored and parsed. A TLS-RPT parse or store failure is logged
// and swallowed — the inbound message itself is already committed and its
// routing/webhook outcome must not change because an attachment was junk.
func ingestTlsrptReports(ctx context.Context, st *store.Store, projectID, inboundID string, raw []byte) {
	for _, rep := range TlsrptReportsIn(raw) {
		rep.ProjectID = projectID
		rep.InboundID = &inboundID
		inserted, err := st.InsertTlsrptReport(ctx, rep)
		if err != nil {
			slog.Default().WarnContext(ctx, "store tlsrpt report",
				"error", err, "project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "report_id", rep.ReportID, "policy_domain", rep.PolicyDomain)
			continue
		}
		if inserted {
			slog.Default().DebugContext(ctx, "ingested tlsrpt report",
				"project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "policy_domain", rep.PolicyDomain, "report_id", rep.ReportID, "failures", len(rep.Failures))
		}
	}
}
