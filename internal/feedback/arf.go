package feedback

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
)

// ARFReport is one parsed RFC 5965 feedback report.
type ARFReport struct {
	FeedbackType      string // abuse | fraud | opt-out | not-spam | misc | other | ...
	OriginalMailFrom  string
	OriginalRcptTo    string
	OriginalMessageID string
	ArrivalDate       string
	SourceIP          string
	UserAgent         string
	ReportedDomain    string
	AuthResults       string
}

// ParseARF reports whether raw is an ARF feedback report
// (multipart/report; report-type=feedback-report with a
// message/feedback-report part) and, if so, its fields. Anything else
// — ordinary mail, malformed MIME — returns ok=false. It never panics.
func ParseARF(raw []byte) (rep ARFReport, ok bool) {
	defer func() {
		if recover() != nil {
			rep, ok = ARFReport{}, false
		}
	}()
	hdr, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ARFReport{}, false
	}
	mediaType, params, err := mime.ParseMediaType(hdr.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/report" || !strings.EqualFold(params["report-type"], "feedback-report") {
		return ARFReport{}, false
	}
	mr := multipart.NewReader(hdr.Body, params["boundary"])
	var report ARFReport
	sawReport := false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ARFReport{}, false
		}
		ct, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		ct = strings.ToLower(ct)
		switch {
		case ct == "message/feedback-report":
			data, err := io.ReadAll(io.LimitReader(part, 1<<20))
			if err == nil {
				report = parseFeedbackFields(data)
				sawReport = true
			}
		case strings.HasPrefix(ct, "message/rfc822") || ct == "text/rfc822-headers":
			data, err := io.ReadAll(io.LimitReader(part, 4<<20))
			if err == nil {
				if id := messageIDFromHeaders(data); id != "" && report.OriginalMessageID == "" {
					report.OriginalMessageID = id
				}
			}
		}
		_ = part.Close()
	}
	if !sawReport {
		return ARFReport{}, false
	}
	// ReportedDomain: derive from the original recipient when absent.
	if report.ReportedDomain == "" && report.OriginalRcptTo != "" {
		if at := strings.LastIndex(report.OriginalRcptTo, "@"); at >= 0 && at+1 < len(report.OriginalRcptTo) {
			report.ReportedDomain = strings.TrimSpace(report.OriginalRcptTo[at+1:])
		}
	}
	return report, true
}

// arfAddress extracts the bare addr-spec from an ARF address field:
// "<a@b>", "Name <a@b>", "rfc822;a@b" and bare "a@b" all normalize.
func arfAddress(v string) string {
	v = recipientAddress(v)
	if addr, err := mail.ParseAddress(v); err == nil {
		return strings.ToLower(addr.Address)
	}
	v = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(v, "<"), ">"))
	return strings.ToLower(v)
}

// parseFeedbackFields reads the header-like field block of a
// message/feedback-report part (RFC 5965 §3.5), tolerating folding.
func parseFeedbackFields(body []byte) ARFReport {
	fields := map[string]string{}
	var lastKey string
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			break // field block ends; any body text after is prose
		}
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			if lastKey != "" {
				fields[lastKey] += " " + strings.TrimSpace(line)
			}
			continue
		}
		if i := strings.Index(line, ":"); i > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:i]))
			fields[key] = strings.TrimSpace(line[i+1:])
			lastKey = key
		}
	}
	return ARFReport{
		FeedbackType:      strings.ToLower(fields["feedback-type"]),
		OriginalMailFrom:  arfAddress(fields["original-mail-from"]),
		OriginalRcptTo:    arfAddress(fields["original-rcpt-to"]),
		OriginalMessageID: fields["original-message-id"],
		ArrivalDate:       fields["arrival-date"],
		SourceIP:          fields["source-ip"],
		UserAgent:         fields["user-agent"],
		ReportedDomain:    fields["reported-domain"],
		AuthResults:       fields["authentication-results"],
	}
}
