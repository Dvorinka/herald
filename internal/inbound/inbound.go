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

// Accept persists raw before acknowledging the source. The Message-ID is
// read before the insert because it is one of the dedupe signals; all other
// parse results are still written only after the raw commit. A duplicate
// retry returns the original row without firing another event.
func Accept(ctx context.Context, st *store.Store, projectID, source string, recipients []string, raw []byte) (store.InboundMessage, bool, error) {
	if len(recipients) == 0 {
		return store.InboundMessage{}, false, fmt.Errorf("at least one envelope recipient is required")
	}
	parsed := Parse(raw)
	sha := sha256.Sum256(raw)
	m, dup, err := st.StoreInboundRaw(ctx, projectID, source, recipients, raw, sha[:], parsed.MessageID)
	if err != nil || dup {
		return m, dup, err
	}
	if err := st.CompleteInboundParse(ctx, m.ID, parsed); err != nil {
		return m, false, err
	}
	if parsed.ParseError != nil {
		m.Status = "failed"
		m.ParseError = parsed.ParseError
	} else {
		m.Status = "parsed"
	}
	m.From, m.To, m.Cc, m.Subject, m.MessageID, m.InReplyTo, m.HeaderDate, m.Headers = parsed.From, parsed.To, parsed.Cc, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.HeaderDate, parsed.Headers
	now := time.Now()
	m.ProcessedAt = &now
	return m, false, nil
}
