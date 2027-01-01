package inbound

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"

	"github.com/Dvorinka/herald/internal/mailproto/authres"
)

// Part is one node of a message's MIME tree, derived from the stored raw
// bytes at read time. Paths follow the usual numbering: the root is "",
// its children are "1", "2", and a nested alternative's children are
// "1.1", "1.2". Leaf SizeBytes counts transfer-decoded bytes; a
// multipart's size is the sum of its leaves.
type Part struct {
	Path               string
	ContentType        string
	Charset            *string
	Filename           *string
	ContentID          *string
	ContentDisposition *string
	SizeBytes          int
	Depth              int
	Error              *string
	// Body holds the transfer-decoded leaf bytes when PartBody collected
	// this part; listings leave it nil.
	Body []byte
}

const (
	maxPartDepth = 20
	maxMIMEParts = 1000
)

// walkBudget bounds the total bytes copied while walking a MIME tree.
// Nested multipart recursion re-reads every child out of its parent, so
// without a budget a small deeply nested message could multiply memory by
// the nesting depth.
type walkBudget struct {
	limit int64
	used  int64
	parts int
}

func newWalkBudget(rootBytes int) *walkBudget {
	limit := int64(rootBytes) * 4
	if limit < 8<<20 {
		limit = 8 << 20
	}
	if limit > 256<<20 {
		limit = 256 << 20
	}
	return &walkBudget{limit: limit}
}

func (b *walkBudget) remaining() int64 {
	if b.used >= b.limit {
		return 0
	}
	return b.limit - b.used
}

func (b *walkBudget) spend(n int) bool {
	if n < 0 || int64(n) > b.remaining() {
		return false
	}
	b.used += int64(n)
	return true
}

// Parts walks the MIME tree of a stored message. A message whose headers
// cannot be read at all yields no parts; the parse error that describes it
// already rides on the message itself.
func Parts(raw []byte) []Part {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil
	}
	var out []Part
	budget := newWalkBudget(len(body))
	budget.spend(len(body))
	walkPart(textproto.MIMEHeader(msg.Header), body, "", 0, "", &out, budget)
	return out
}

// maxBodyBytes bounds one parsed body carried on the detail read; a part
// larger than this is omitted (the raw message stays downloadable).
const maxBodyBytes = 2 << 20

// Bodies returns the first text/plain and first text/html leaf bodies,
// transfer-decoded. Empty when the message has no such part (or it is over
// maxBodyBytes). A part over the cap is skipped, never truncated.
func Bodies(raw []byte) (text, html string) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", ""
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return "", ""
	}
	var out []Part
	budget := newWalkBudget(len(body))
	budget.spend(len(body))
	walkPart(textproto.MIMEHeader(msg.Header), body, "", 0, "*", &out, budget)
	for _, p := range out {
		if p.Body == nil || len(p.Body) > maxBodyBytes {
			continue
		}
		switch p.ContentType {
		case "text/plain":
			if text == "" {
				text = string(p.Body)
			}
		case "text/html":
			if html == "" {
				html = string(p.Body)
			}
		}
	}
	return text, html
}

// AuthResults reads the SPF/DKIM/DMARC verdicts from the message's
// Authentication-Results header(s), first verdict per method wins. Methods
// absent from the header, or with a verdict outside the AuthResult enum
// (neutral, policy, temperror, …), read "none".
func AuthResults(raw []byte) (spf, dkim, dmarc string) {
	spf, dkim, dmarc = "none", "none", "none"
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return
	}
	return AuthResultsFromHeaders(msg.Header["Authentication-Results"])
}

// AuthResultsFromHeaders reads the SPF/DKIM/DMARC verdicts from
// Authentication-Results header values already parsed out of the stored
// message, so list rows can carry the same verdicts without loading raw MIME.
func AuthResultsFromHeaders(values []string) (spf, dkim, dmarc string) {
	spf, dkim, dmarc = "none", "none", "none"
	seen := map[string]bool{}
	for _, v := range values {
		parsed, err := authres.Parse(v)
		if err != nil {
			continue
		}
		for _, res := range parsed.Results {
			k := strings.ToLower(res.Method)
			if seen[k] || (k != "spf" && k != "dkim" && k != "dmarc") {
				continue
			}
			seen[k] = true
			val := strings.ToLower(res.Result)
			if val != "pass" && val != "fail" && val != "softfail" {
				val = "none"
			}
			switch k {
			case "spf":
				spf = val
			case "dkim":
				dkim = val
			case "dmarc":
				dmarc = val
			}
		}
	}
	return
}

// Verdicts reads the source's spam/virus verdicts from the message headers:
// SES stamps X-SES-Spam-Verdict / X-SES-Virus-Verdict (PASS/FAIL); other
// scanners set X-Spam-Status ("Yes, score=…" / "No, score=…"). First header
// wins per kind; absent or unrecognized values read "none". Herald does not
// scan mail itself — these are the delivering source's verdicts, surfaced
// at read time like AuthResults.
func Verdicts(raw []byte) (spam, virus string) {
	spam, virus = "none", "none"
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return
	}
	verdict := func(v string) string {
		switch strings.ToUpper(strings.TrimSpace(v)) {
		case "PASS":
			return "pass"
		case "FAIL":
			return "fail"
		}
		return "none"
	}
	if v := msg.Header.Get("X-SES-Spam-Verdict"); v != "" {
		spam = verdict(v)
	} else if v := msg.Header.Get("X-Spam-Status"); v != "" {
		switch {
		case strings.HasPrefix(strings.ToLower(v), "yes"):
			spam = "fail"
		case strings.HasPrefix(strings.ToLower(v), "no"):
			spam = "pass"
		}
	}
	if v := msg.Header.Get("X-SES-Virus-Verdict"); v != "" {
		virus = verdict(v)
	}
	return
}

// PartBody returns the part at path with its transfer-decoded bytes in
// Body. ok is false when no part carries that path or the part has no
// filename — only attachments are downloadable.
func PartBody(raw []byte, path string) (Part, bool) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Part{}, false
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return Part{}, false
	}
	var out []Part
	budget := newWalkBudget(len(body))
	budget.spend(len(body))
	walkPart(textproto.MIMEHeader(msg.Header), body, "", 0, path, &out, budget)
	for _, p := range out {
		if p.Path == path && p.Filename != nil {
			return p, true
		}
	}
	return Part{}, false
}

// isReportCandidate reports whether one MIME leaf could carry a DMARC or
// TLS-RPT report: by content type, or by an attachment filename ending in
// a report extension. (.zip is included so a zipped report is at least
// opened by the caller's parsers, which will reject it — the gate must
// never skip it unseen.)
func isReportCandidate(mediaType, filename string) bool {
	switch mediaType {
	case "application/gzip", "application/zip", "application/tlsrpt+gzip",
		"application/tlsrpt+json", "application/xml", "text/xml":
		return true
	}
	if filename == "" {
		return false
	}
	name := strings.ToLower(filename)
	for _, suffix := range []string{".xml", ".gz", ".zip", ".json"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// ReportAttachmentBodies walks the MIME tree once, streaming headers only:
// ordinary mail (plain text/HTML, multipart alternatives with no report
// part) is discarded leaf by leaf without buffering or decoding bodies,
// and reports eligible=false. When a leaf could carry a DMARC/TLS-RPT
// report (see isReportCandidate, or any named attachment on a message
// whose subject names dmarc/tlsrpt), its transfer-decoded bytes are
// collected for the caller to feed to both report parsers.
func ReportAttachmentBodies(raw []byte) (bodies [][]byte, eligible bool) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	const (
		maxReportCandidates = 20
		maxReportCandidate  = 6 << 20
		maxReportTotal      = 32 << 20
	)
	subject := strings.ToLower(msg.Header.Get("Subject"))
	hint := strings.Contains(subject, "dmarc") || strings.Contains(subject, "tlsrpt") || strings.Contains(subject, "tls-rpt")
	partsSeen := 0
	total := 0
	var walk func(header textproto.MIMEHeader, body io.Reader, depth int)
	walk = func(header textproto.MIMEHeader, body io.Reader, depth int) {
		if partsSeen >= maxMIMEParts || len(bodies) >= maxReportCandidates || total >= maxReportTotal {
			_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
			return
		}
		partsSeen++
		mediaType, params, _ := contentTypeOf(header)
		filename := filenameOf(header, params)
		if strings.HasPrefix(mediaType, "multipart/") {
			boundary := params["boundary"]
			if boundary == "" || depth >= maxPartDepth {
				_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
				return
			}
			mr := multipart.NewReader(body, boundary)
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				walk(p.Header, p, depth+1)
			}
			return
		}
		if isReportCandidate(mediaType, filename) || (hint && filename != "") {
			eligible = true
			data, _ := io.ReadAll(io.LimitReader(body, maxReportCandidate+1))
			if len(data) > maxReportCandidate || total+len(data) > maxReportTotal {
				return
			}
			decoded, _ := decodeBody(header, data)
			if len(decoded) > maxReportCandidate || total+len(decoded) > maxReportTotal {
				return
			}
			total += len(decoded)
			bodies = append(bodies, decoded)
			return
		}
		_, _ = io.Copy(io.Discard, body)
	}
	walk(textproto.MIMEHeader(msg.Header), msg.Body, 0)
	return bodies, eligible
}

func walkPart(header textproto.MIMEHeader, body []byte, path string, depth int, collect string, out *[]Part, budget *walkBudget) {
	mediaType, params, ctErr := contentTypeOf(header)
	part := Part{Path: path, ContentType: mediaType, SizeBytes: len(body), Depth: depth}
	if budget != nil && budget.parts >= maxMIMEParts {
		msg := "Message has too many parts"
		part.Error = &msg
		*out = append(*out, part)
		return
	}
	if budget != nil {
		budget.parts++
	}
	if cs := params["charset"]; cs != "" {
		part.Charset = &cs
	}
	if fn := filenameOf(header, params); fn != "" {
		part.Filename = &fn
	}
	if cid := strings.TrimSpace(strings.Trim(header.Get("Content-ID"), "<>")); cid != "" {
		part.ContentID = &cid
	}
	if cd := strings.TrimSpace(header.Get("Content-Disposition")); cd != "" {
		disp := strings.ToLower(strings.TrimSpace(strings.Split(cd, ";")[0]))
		if disp != "" {
			part.ContentDisposition = &disp
		}
	}
	setErr := func(msg string) {
		part.Error = &msg
	}
	if ctErr != "" {
		setErr(ctErr)
	}
	*out = append(*out, part)
	self := len(*out) - 1

	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			setErr("Missing boundary")
			(*out)[self] = part
			return
		}
		if depth >= maxPartDepth {
			setErr("Nested too deep")
			(*out)[self] = part
			return
		}
		mr := multipart.NewReader(bytes.NewReader(body), boundary)
		for i := 1; ; i++ {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			var b []byte
			if budget != nil {
				remaining := budget.remaining()
				b, _ = io.ReadAll(io.LimitReader(p, remaining+1))
				if int64(len(b)) > remaining || !budget.spend(len(b)) {
					msg := "Message is too complex"
					(*out)[self].Error = &msg
					break
				}
			} else {
				b, _ = io.ReadAll(p)
			}
			child := itoa(i)
			if path != "" {
				child = path + "." + child
			}
			walkPart(p.Header, b, child, depth+1, collect, out, budget)
		}
		var total int
		for i := self + 1; i < len(*out); i++ {
			if (*out)[i].Depth <= depth {
				break
			}
			if !strings.HasPrefix((*out)[i].ContentType, "multipart/") {
				total += (*out)[i].SizeBytes
			}
		}
		(*out)[self].SizeBytes = total
		return
	}

	decoded, decErr := decodeBody(header, body)
	part.SizeBytes = len(decoded)
	if collect != "" && path == collect {
		part.Body = decoded
	}
	if collect == "*" && part.Filename == nil && (mediaType == "text/plain" || mediaType == "text/html") {
		part.Body = decoded
	}
	if decErr != "" {
		setErr(decErr)
	}
	(*out)[self] = part
}

// decodeBody transfer-decodes a leaf body. The returned string is the
// part error when decoding failed, "" otherwise; bytes decoded up to the
// failure still count toward the size.
func decodeBody(header textproto.MIMEHeader, body []byte) ([]byte, string) {
	switch strings.ToLower(strings.TrimSpace(header.Get("Content-Transfer-Encoding"))) {
	case "base64":
		data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(body)))
		if err != nil {
			return data, "Invalid base64"
		}
		return data, ""
	case "quoted-printable":
		data, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body)))
		if err != nil {
			return data, "Invalid quoted-printable"
		}
		return data, ""
	default:
		return body, ""
	}
}

func contentTypeOf(header textproto.MIMEHeader) (string, map[string]string, string) {
	ct := strings.TrimSpace(header.Get("Content-Type"))
	if ct == "" {
		return "text/plain", nil, ""
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0])), nil, "Malformed Content-Type"
	}
	return mt, params, ""
}

func filenameOf(header textproto.MIMEHeader, ctParams map[string]string) string {
	if _, params, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil {
		if fn := params["filename"]; fn != "" {
			return fn
		}
	}
	return ctParams["name"]
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
