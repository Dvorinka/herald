// Package inbound owns the one accept path every inbound transport calls:
// commit raw bytes first, only then parse and acknowledge. SMTP, provider
// webhooks and IMAP must call Accept rather than writing tables themselves.
package inbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

func Parse(raw []byte) store.InboundParsed {
	var out store.InboundParsed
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
	for name, values := range h {
		for _, value := range values {
			out.Headers = append(out.Headers, map[string]string{"name": name, "value": value})
		}
	}
	return out
}

// Accept persists raw before doing any parse work. A duplicate retry returns
// the original row without firing another event.
func Accept(ctx context.Context, st *store.Store, projectID, source string, recipients []string, raw []byte) (store.InboundMessage, bool, error) {
	if len(recipients) == 0 {
		return store.InboundMessage{}, false, fmt.Errorf("at least one envelope recipient is required")
	}
	sha := sha256.Sum256(raw)
	m, dup, err := st.StoreInboundRaw(ctx, projectID, source, recipients, raw, sha[:])
	if err != nil || dup {
		return m, dup, err
	}
	parsed := Parse(raw)
	if err := st.CompleteInboundParse(ctx, m.ID, parsed); err != nil {
		return m, false, err
	}
	if parsed.ParseError != nil {
		m.Status = "failed"
		m.ParseError = parsed.ParseError
	} else {
		m.Status = "parsed"
	}
	m.From, m.Subject, m.MessageID, m.InReplyTo, m.HeaderDate, m.Headers = parsed.From, parsed.Subject, parsed.MessageID, parsed.InReplyTo, parsed.HeaderDate, parsed.Headers
	now := time.Now()
	m.ProcessedAt = &now
	return m, false, nil
}
