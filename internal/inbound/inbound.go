// Package inbound owns the one accept path every inbound transport calls:
// commit raw bytes before acknowledging the source. SMTP, provider webhooks
// and IMAP must call Accept rather than writing tables themselves.
package inbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/messageid"
	"github.com/Dvorinka/herald/internal/store"
)

func Parse(raw []byte) store.InboundParsed {
	out := store.InboundParsed{To: []string{}, Cc: []string{}}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		x := err.Error()
		out.ParseError = &x
		return out
	}
	h := msg.Header
	get := func(k string) *string {
		v := strings.TrimSpace(h.Get(k))
		if v == "" {
			return nil
		}
		return &v
	}
	out.From = get("From")
	out.Subject = get("Subject")
	out.MessageID = get("Message-ID")
	out.InReplyTo = get("In-Reply-To")
	out.ReferenceIDs = messageid.Extract(h["References"]...)
	if v := h.Get("Date"); v != "" {
		if t, err := mail.ParseDate(v); err == nil {
			tt := t.UTC()
			out.HeaderDate = &tt
		}
	}
	var parseErrs []error
	if out.To, err = addressList(h, "To"); err != nil {
		parseErrs = append(parseErrs, err)
	}
	if out.Cc, err = addressList(h, "Cc"); err != nil {
		parseErrs = append(parseErrs, err)
	}
	if len(parseErrs) > 0 {
		x := errors.Join(parseErrs...).Error()
		out.ParseError = &x
	}
	for name, values := range h {
		for _, value := range values {
			out.Headers = append(out.Headers, map[string]string{"name": name, "value": value})
		}
	}
	return out
}

func addressList(h mail.Header, name string) ([]string, error) {
	value := strings.TrimSpace(h.Get(name))
	if value == "" {
		return []string{}, nil
	}
	addresses, err := mail.ParseAddressList(value)
	if err != nil {
		return []string{}, fmt.Errorf("%s header: %w", name, err)
	}
	out := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address.Address != "" {
			out = append(out, address.Address)
		}
	}
	return out, nil
}

// transportHeaders are added or rewritten while a message crosses a transport.
// They are evidence about the copy's path, not part of the author's message.
// Unknown headers stay in the fingerprint: failure to dedupe is safer than
// collapsing distinct content. A transport that adds or rewrites an unlisted
// header therefore stores the copy as distinct mail rather than collapsing it.
var transportHeaders = map[string]bool{
	"received":                   true,
	"received-spf":               true,
	"authentication-results":     true,
	"arc-seal":                   true,
	"arc-message-signature":      true,
	"arc-authentication-results": true,
	"return-path":                true,
	"delivered-to":               true,
	"x-original-to":              true,
}

// DedupeHash fingerprints the author's end-to-end content: every header except
// transport trace headers, in order, plus the exact body bytes. It deliberately
// does not try to canonicalise MIME parts. A transport rewrite this misses may
// double-fire; a rewrite it accepts still has identical end-to-end content.
func DedupeHash(raw []byte) []byte {
	head, body := splitHeadBody(raw)
	type field struct {
		name  string
		value []byte
	}
	var fields []field
	for _, line := range bytes.Split(head, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(fields) > 0 {
				f := &fields[len(fields)-1]
				f.value = append(f.value, ' ')
				f.value = append(f.value, strings.TrimSpace(string(line))...)
			}
			continue
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(line[:colon])))
		fields = append(fields, field{name: name, value: []byte(strings.TrimSpace(string(line[colon+1:])))})
	}
	if len(fields) == 0 {
		return nil
	}
	h := sha256.New()
	for i := range fields {
		if transportHeaders[fields[i].name] {
			continue
		}
		h.Write([]byte(strings.TrimSpace(fields[i].name)))
		h.Write([]byte{0})
		h.Write([]byte(strings.TrimSpace(string(fields[i].value))))
		h.Write([]byte{0})
	}
	h.Write([]byte{0xff})
	h.Write(body)
	sum := h.Sum(nil)
	return sum
}

func splitHeadBody(raw []byte) ([]byte, []byte) {
	crlf := bytes.Index(raw, []byte("\r\n\r\n"))
	lf := bytes.Index(raw, []byte("\n\n"))
	if crlf >= 0 && (lf < 0 || crlf < lf) {
		return raw[:crlf], raw[crlf+4:]
	}
	if lf >= 0 {
		return raw[:lf], raw[lf+2:]
	}
	return raw, nil
}

// Accept persists raw before acknowledging the source. The Message-ID and
// content fingerprint are read before the insert because they are the dedupe
// signals; all other parse results are still written only after the raw
// commit. A byte-identical retry returns the existing row. A shifted copy is
// stored as a duplicate row when its end-to-end content matches, so its bytes
// survive without a second logical inbound.received event.
func Accept(ctx context.Context, st *store.Store, projectID, source string, recipients []string, raw []byte) (store.InboundMessage, bool, error) {
	return AcceptPushed(ctx, st, projectID, source, recipients, raw, "", "")
}

// AcceptPushed is Accept with the pusher fact recorded: the API key id
// behind the push ("" for a dashboard session or a keyless transport) and
// the peer IP the push arrived from ("" when the transport has no peer).
// Transports that call plain Accept keep working and simply store no
// pusher fact until they plumb one.
func AcceptPushed(ctx context.Context, st *store.Store, projectID, source string, recipients []string, raw []byte, pusherAPIKeyID, pusherIP string) (store.InboundMessage, bool, error) {
	if len(recipients) == 0 {
		return store.InboundMessage{}, false, fmt.Errorf("at least one envelope recipient is required")
	}
	parsed := Parse(raw)
	// Match routing rules before the raw commit so the inbound.stored
	// fan-out is narrowed from the start; CompleteInboundParse
	// re-evaluates inside its transaction and stays authoritative for
	// the inbound.received outcome.
	route, err := st.MatchInboundRoute(ctx, projectID, recipients, parsed)
	if err != nil {
		return store.InboundMessage{}, false, err
	}
	sha := sha256.Sum256(raw)
	// Exact-duplicate probe first: a byte-identical retry returns the
	// existing row without paying for the shifted-copy dedupe fingerprint
	// (header canonicalisation over the whole message). The fingerprint
	// is computed only on a probe miss, just before the store call that
	// needs it; the store re-probes exactly as well, so a racing copy
	// that lands in between still dedupes there.
	m, dup, err := st.FindInboundBySHA(ctx, projectID, sha[:])
	if err != nil {
		return m, dup, err
	}
	if !dup {
		m, dup, err = st.StoreInboundRawRouted(ctx, projectID, source, recipients, raw, sha[:], DedupeHash(raw), parsed.MessageID, pusherAPIKeyID, pusherIP, route)
		if err != nil {
			return m, dup, err
		}
	}
	applyParsed := func() {
		m.From, m.To, m.Cc, m.Subject, m.MessageID, m.InReplyTo, m.ReferenceIDs, m.HeaderDate, m.Headers = parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.ReferenceIDs, parsed.HeaderDate, parsed.Headers
		m.ParseError = parsed.ParseError
		now := time.Now()
		m.ProcessedAt = &now
	}
	if dup {
		if m.ProcessedAt == nil {
			if m.Status == "duplicate" {
				if err := st.CompleteDuplicateParse(ctx, m.ID, parsed); err != nil {
					return m, true, err
				}
			} else {
				if err := st.CompleteInboundParse(ctx, m.ID, parsed); err != nil {
					return m, true, err
				}
				m.Status = routedStatus(parsed, route)
				if route != nil {
					m.RouteRuleID = &route.ID
				}
			}
			applyParsed()
		}
		return m, true, nil
	}
	if err := st.CompleteInboundParse(ctx, m.ID, parsed); err != nil {
		return m, false, err
	}
	m.Status = routedStatus(parsed, route)
	if route != nil {
		m.RouteRuleID = &route.ID
	}
	applyParsed()
	// DMARC aggregate reports (gzipped XML attachments, the rua mailbox)
	// and TLS-RPT reports (JSON(.gz) attachments, the tlsrpt mailbox)
	// ride this same path. Digesting is best-effort and happens only on
	// this non-duplicate path: an exact retry has already been digested
	// (and the report stores dedupe regardless), and a digest failure
	// must never fail an ingest the source was already acked for.
	// ReportAttachmentBodies gates and walks the MIME tree once: ordinary
	// mail never buffers a single leaf body for this.
	ingestReports(ctx, st, projectID, m.ID, raw)
	// Forwarding happens after the parse commit and only on the
	// non-duplicate path above: a byte-identical retry or a shifted
	// duplicate returns earlier and never forwards twice. Best-effort
	// by contract — the raw message is already stored and acknowledged
	// on success, so a queue failure logs and records
	// inbound.route_failed instead of failing ingest.
	if route != nil && route.Action == "forward" {
		queueForward(ctx, st, projectID, m, route, parsed, raw)
	}
	return m, false, nil
}

// ingestReports digests any DMARC/TLS-RPT reports the message carries.
// One gated MIME walk collects candidate bodies; each is offered to both
// parsers (each parser validates its own format, so a DMARC XML body
// simply fails JSON parsing and vice versa). Best-effort per report.
func ingestReports(ctx context.Context, st *store.Store, projectID, inboundID string, raw []byte) {
	bodies, eligible := ReportAttachmentBodies(raw)
	if !eligible {
		return
	}
	dmarcStored, tlsrptStored, totalDecoded := 0, 0, 0
	budget := maxDmarcReportTotalBytes
	if maxTlsrptReportTotalBytes > budget {
		budget = maxTlsrptReportTotalBytes
	}
	storeDmarc := func(data []byte) {
		if dmarcStored >= maxDmarcReportsPerMessage {
			return
		}
		rep, ok := ParseDmarcReport(data)
		if !ok {
			return
		}
		rep.ProjectID = projectID
		rep.InboundID = &inboundID
		inserted, err := st.InsertDmarcReport(ctx, rep)
		if err != nil {
			slog.Default().WarnContext(ctx, "store dmarc report",
				"error", err, "project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "report_id", rep.ReportID)
			return
		}
		dmarcStored++
		if inserted {
			slog.Default().DebugContext(ctx, "ingested dmarc report",
				"project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "domain", rep.Domain, "report_id", rep.ReportID, "records", len(rep.Records))
		}
	}
	storeTlsrpt := func(data []byte) {
		if tlsrptStored >= maxTlsrptReportsPerMessage {
			return
		}
		reps, ok := ParseTlsrptReport(data)
		if !ok {
			return
		}
		for _, rep := range reps {
			if tlsrptStored >= maxTlsrptReportsPerMessage {
				return
			}
			rep.ProjectID = projectID
			rep.InboundID = &inboundID
			inserted, err := st.InsertTlsrptReport(ctx, rep)
			if err != nil {
				slog.Default().WarnContext(ctx, "store tlsrpt report",
					"error", err, "project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "report_id", rep.ReportID, "policy_domain", rep.PolicyDomain)
				continue
			}
			tlsrptStored++
			if inserted {
				slog.Default().DebugContext(ctx, "ingested tlsrpt report",
					"project_id", projectID, "inbound_id", inboundID, "org_name", rep.OrgName, "policy_domain", rep.PolicyDomain, "report_id", rep.ReportID, "failures", len(rep.Failures))
			}
		}
	}
	for _, body := range bodies {
		if totalDecoded >= budget {
			break
		}
		if dmarcStored < maxDmarcReportsPerMessage || tlsrptStored < maxTlsrptReportsPerMessage {
			if data, err := maybeGunzipLimit(body, maxDmarcXMLBytes); err == nil && len(data) > 0 && len(data) <= maxDmarcXMLBytes && totalDecoded+len(data) <= budget {
				totalDecoded += len(data)
				storeDmarc(data)
			}
			if totalDecoded >= budget {
				break
			}
		}
		if tlsrptStored < maxTlsrptReportsPerMessage {
			if data, err := maybeGunzipLimit(body, maxTlsrptJSONBytes); err == nil && len(data) > 0 && len(data) <= maxTlsrptJSONBytes && totalDecoded+len(data) <= budget {
				totalDecoded += len(data)
				storeTlsrpt(data)
			}
		}
	}
}

// queueForward queues the stored raw message as an ordinary outbound
// email to the rule's forward_to. The copy keeps the original bytes
// (original DKIM signature intact) plus one prepended trace header;
// the envelope recipient is forward_to and the envelope sender is
// rewritten by the outbox worker like every single-recipient send
// (see internal/outbox). It never returns an error to ingest: the
// caller has already committed the raw message.
func queueForward(ctx context.Context, st *store.Store, projectID string, m store.InboundMessage, route *store.InboundRoute, parsed store.InboundParsed, raw []byte) {
	fail := func(err error) {
		slog.Default().ErrorContext(ctx, "queue forwarded copy", "inbound_id", m.ID, "route_rule_id", route.ID, "error", err)
		if rerr := st.RecordRouteFailed(ctx, projectID, m.ID, route.ID, err.Error()); rerr != nil {
			slog.Default().ErrorContext(ctx, "record route failure", "inbound_id", m.ID, "error", rerr)
		}
	}
	if parsed.From == nil || strings.TrimSpace(*parsed.From) == "" {
		fail(fmt.Errorf("message has no From header to forward"))
		return
	}
	if forwardingLoop(raw) {
		fail(fmt.Errorf("forward skipped to prevent a mail loop (auto-submitted, bulk, or already forwarded message)"))
		return
	}
	forwardTo := route.ActionConfig.ForwardTo
	subject := ""
	if parsed.Subject != nil {
		subject = *parsed.Subject
	}
	// Mirror the API send path: a suppressed target drops at queue
	// time (the row lands suppressed with the reason on its events);
	// the worker re-checks before every handoff regardless.
	hits, err := st.SuppressedAddresses(ctx, projectID, []string{forwardTo})
	if err != nil {
		fail(fmt.Errorf("check forward suppression: %w", err))
		return
	}
	to := []string{forwardTo}
	if len(hits) > 0 {
		to = []string{}
	}
	var textPtr, replyTo *string
	if text := plainTextBody(raw); text != "" {
		textPtr = &text
	}
	for _, h := range parsed.Headers {
		if strings.EqualFold(h["name"], "Reply-To") && strings.TrimSpace(h["value"]) != "" {
			v := strings.TrimSpace(h["value"])
			replyTo = &v
			break
		}
	}
	forwarded := append([]byte("X-Herald-Forwarded-From: "+m.ID+"\r\n"), raw...)
	e, _, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: *parsed.From, Subject: subject, Text: textPtr,
		ReplyTo: replyTo, Headers: map[string]string{"X-Herald-Forwarded-From": m.ID},
		To: to, Dropped: hits, RawMIME: forwarded,
	})
	if err != nil {
		fail(fmt.Errorf("queue forwarded copy: %w", err))
		return
	}
	if err := st.RecordRouteForwarded(ctx, projectID, m.ID, route.ID, forwardTo, e.ID); err != nil {
		slog.Default().ErrorContext(ctx, "record route forward", "inbound_id", m.ID, "email_id", e.ID, "error", err)
	}
}

// forwardingLoop reports whether raw looks like an auto-reply, bulk/list
// mail, bounce/DSN or an earlier herald forward. Forwarding those creates
// loops between two auto-responders or bounces back the forward itself.
func forwardingLoop(raw []byte) bool {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	h := msg.Header
	if strings.TrimSpace(h.Get("X-Herald-Forwarded-From")) != "" {
		return true
	}
	if strings.TrimSpace(h.Get("X-Autoreply")) != "" || strings.TrimSpace(h.Get("X-Autorespond")) != "" || strings.TrimSpace(h.Get("X-Autoresponder")) != "" {
		return true
	}
	if v := strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted"))); v != "" && v != "no" {
		return true
	}
	if v := strings.ToLower(strings.TrimSpace(h.Get("Precedence"))); v == "bulk" || v == "list" || v == "junk" {
		return true
	}
	if ct := strings.ToLower(strings.TrimSpace(h.Get("Content-Type"))); strings.HasPrefix(ct, "multipart/report") {
		return true
	}
	if v := strings.TrimSpace(h.Get("Return-Path")); v == "<>" || v == "" && h.Get("Return-Path") != "" {
		return true
	}
	return false
}

// plainTextBody extracts a single-part text/plain body for the
// forwarded row's preview fields. Anything else (multipart, HTML-only)
// leaves the preview empty; the raw bytes still forward untouched.
func plainTextBody(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	if ct := msg.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || mt != "text/plain" {
			return ""
		}
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(msg.Header.Get("Content-Transfer-Encoding"))) {
	case "base64":
		decoded := make([]byte, base64.StdEncoding.DecodedLen(len(body)))
		n, err := base64.StdEncoding.Decode(decoded, body)
		if err != nil {
			return ""
		}
		body = decoded[:n]
	case "quoted-printable":
		decoded, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body)))
		if err != nil {
			return ""
		}
		body = decoded
	}
	return string(body)
}

func routedStatus(parsed store.InboundParsed, route *store.InboundRoute) string {
	if parsed.ParseError != nil {
		return "failed"
	}
	if route != nil && route.Action == "drop" {
		return "dropped"
	}
	return "parsed"
}
