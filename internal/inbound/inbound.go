// Package inbound owns the one accept path every inbound transport calls:
// commit raw bytes before acknowledging the source. SMTP, provider webhooks
// and IMAP must call Accept rather than writing tables themselves.
package inbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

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
	type field struct{ name, value string }
	var fields []field
	for _, line := range bytes.Split(head, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(fields) > 0 {
				fields[len(fields)-1].value += " " + strings.TrimSpace(string(line))
			}
			continue
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(line[:colon])))
		fields = append(fields, field{name: name, value: strings.TrimSpace(string(line[colon+1:]))})
	}
	if len(fields) == 0 {
		return nil
	}
	h := sha256.New()
	for _, f := range fields {
		if transportHeaders[f.name] {
			continue
		}
		h.Write([]byte(strings.TrimSpace(f.name)))
		h.Write([]byte{0})
		h.Write([]byte(strings.TrimSpace(f.value)))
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
	m, dup, err := st.StoreInboundRawRouted(ctx, projectID, source, recipients, raw, sha[:], DedupeHash(raw), parsed.MessageID, pusherAPIKeyID, pusherIP, route)
	if err != nil {
		return m, dup, err
	}
	applyParsed := func() {
		m.From, m.To, m.Cc, m.Subject, m.MessageID, m.InReplyTo, m.HeaderDate, m.Headers = parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.HeaderDate, parsed.Headers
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
	// DMARC aggregate reports ride inbound mail as gzipped XML attachments
	// (the rua mailbox). Digesting them is best-effort and happens only on
	// this non-duplicate path: an exact retry has already been digested (and
	// the report store dedupes on org+report_id regardless), and a digest
	// failure must never fail an ingest the source was already acked for.
	ingestDmarcReports(ctx, st, projectID, m.ID, raw)
	// TLS-RPT reports ride the same path as JSON(.gz) attachments (the
	// domain's tlsrpt mailbox); same best-effort, non-duplicate rules.
	ingestTlsrptReports(ctx, st, projectID, m.ID, raw)
	return m, false, nil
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
