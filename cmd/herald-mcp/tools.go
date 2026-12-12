package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Tool definitions. Every argument mirrors a parameter or field in
// api/openapi.yaml (verified against main); nothing is invented. Schemas
// advertise exactly the arguments each handler forwards.

type toolDef struct {
	name        string
	description string
	schema      map[string]any
	readOnly    bool
	call        func(s *server, ctx context.Context, args json.RawMessage) (any, *rpcError)
}

var toolRegistry []toolDef

func toolByName(name string) (toolDef, bool) {
	for _, t := range toolRegistry {
		if t.name == name {
			return t, true
		}
	}
	return toolDef{}, false
}

// toolList renders the registry for tools/list. annotations.readOnlyHint is
// advisory: the real enforcement is the API key's scopes server-side.
func toolList() []any {
	out := make([]any, 0, len(toolRegistry))
	for _, t := range toolRegistry {
		out = append(out, map[string]any{
			"name":        t.name,
			"description": t.description,
			"inputSchema": t.schema,
			"annotations": map[string]any{"readOnlyHint": t.readOnly},
		})
	}
	return out
}

func init() {
	statusEnum := []string{"scheduled", "queued", "sending", "sent", "delayed", "delivered", "bounced", "complained", "failed", "suppressed", "canceled", "test", "in_flight"}
	inboundStatusEnum := []string{"received", "parsed", "duplicate", "routed", "failed", "dropped"}
	suppressionTypeEnum := []string{"bounce", "complaint", "manual"}

	toolRegistry = []toolDef{
		{
			name:        "list_emails",
			description: "List sent and scheduled emails, newest first (GET /v1/emails). Filters combine with AND.",
			schema: objectSchema(map[string]any{
				"status": enumProp(statusEnum, "Exact email status, or in_flight for scheduled + queued + sending."),
				"q":      stringProp("Substring match on recipient, sender, subject, tag value, id or provider message id."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_emails", err)
				}
				if err := checkLimit("list_emails", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/emails", q, nil, nil), nil
			},
		},
		{
			name:        "get_email",
			description: "Get one email with its content and headers (GET /v1/emails/{id}).",
			schema: objectSchema(map[string]any{
				"id": stringProp("The email id (em_...)."),
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a idArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_email", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("get_email needs a non-empty id")
				}
				return s.callAPI(ctx, http.MethodGet, "/v1/emails/"+url.PathEscape(a.ID), nil, nil, nil), nil
			},
		},
		{
			name:        "list_inbound",
			description: "List received messages with parsed metadata, newest first (GET /v1/inbound).",
			schema: objectSchema(map[string]any{
				"status": enumProp(inboundStatusEnum, "Exact inbound status."),
				"q":      stringProp("Substring match on sender, any To or Cc address, envelope recipient, subject, id or Message-ID."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_inbound", err)
				}
				if err := checkLimit("list_inbound", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/inbound", q, nil, nil), nil
			},
		},
		{
			name:        "get_inbound",
			description: "Get one received message, parsed, with its MIME tree and headers (GET /v1/inbound/{id}).",
			schema: objectSchema(map[string]any{
				"id": stringProp("The inbound message id (in_...)."),
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a idArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_inbound", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("get_inbound needs a non-empty id")
				}
				return s.callAPI(ctx, http.MethodGet, "/v1/inbound/"+url.PathEscape(a.ID), nil, nil, nil), nil
			},
		},
		{
			name:        "list_events",
			description: "List events, optionally for one subject (GET /v1/events).",
			schema: objectSchema(map[string]any{
				"type":       stringProp("Only events of this type; a prefix.* value matches every type under the prefix (e.g. email.*)."),
				"subject_id": stringProp("Only events for this subject id (an email, inbound message or delivery)."),
				"limit":      limitProp(),
				"cursor":     cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a eventsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_events", err)
				}
				if err := checkLimit("list_events", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "type", a.Type)
				setStr(q, "subject_id", a.SubjectID)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/events", q, nil, nil), nil
			},
		},
		{
			name:        "list_domains",
			description: "List domains with their verification state (GET /v1/domains).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				return s.callAPI(ctx, http.MethodGet, "/v1/domains", nil, nil, nil), nil
			},
		},
		{
			name:        "list_suppressions",
			description: "List suppression entries, newest first (GET /v1/suppressions).",
			schema: objectSchema(map[string]any{
				"type":   enumProp(suppressionTypeEnum, "Exact suppression type."),
				"q":      stringProp("Substring match on the suppressed address, domain or reason."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a suppressionsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_suppressions", err)
				}
				if err := checkLimit("list_suppressions", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "type", a.Type)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/suppressions", q, nil, nil), nil
			},
		},
		{
			name:        "send_email",
			description: "Queue an email (POST /v1/emails). At least one of html or text must be non-empty. A fresh Idempotency-Key is generated per call.",
			schema: objectSchema(map[string]any{
				"from":    stringProp("Sender mailbox, e.g. \"Acme Billing <billing@mail.acme.test>\" or a bare address."),
				"to":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 50, "description": "Recipient mailboxes, 1 to 50."},
				"subject": map[string]any{"type": "string", "maxLength": 998, "description": "Subject line."},
				"html":    stringProp("HTML body. At least one of html or text is required."),
				"text":    stringProp("Plain-text body. At least one of html or text is required."),
			}, []string{"from", "to", "subject"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a sendArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "send_email", err)
				}
				if strings.TrimSpace(a.From) == "" {
					return nil, invalidParams("send_email needs a non-empty from")
				}
				if len(a.To) == 0 {
					return nil, invalidParams("send_email needs at least one recipient in to")
				}
				for _, to := range a.To {
					if strings.TrimSpace(to) == "" {
						return nil, invalidParams("send_email to contains an empty recipient")
					}
				}
				if a.Subject == "" {
					return nil, invalidParams("send_email needs a subject")
				}
				if a.HTML == "" && a.Text == "" {
					return nil, invalidParams("send_email needs at least one of html or text")
				}
				payload := map[string]any{"from": a.From, "to": a.To, "subject": a.Subject}
				if a.HTML != "" {
					payload["html"] = a.HTML
				}
				if a.Text != "" {
					payload["text"] = a.Text
				}
				body, _ := json.Marshal(payload)
				extra := map[string]string{"Idempotency-Key": newIdempotencyKey()}
				return s.callAPI(ctx, http.MethodPost, "/v1/emails", nil, body, extra), nil
			},
		},
	}
}

type listArgs struct {
	Status string `json:"status"`
	Q      string `json:"q"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

type idArgs struct {
	ID string `json:"id"`
}

type eventsArgs struct {
	Type      string `json:"type"`
	SubjectID string `json:"subject_id"`
	Limit     *int   `json:"limit"`
	Cursor    string `json:"cursor"`
}

type suppressionsArgs struct {
	Type   string `json:"type"`
	Q      string `json:"q"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

type sendArgs struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html"`
	Text    string   `json:"text"`
}

func setStr(q url.Values, name, value string) {
	if value != "" {
		q.Set(name, value)
	}
}

func setLimit(q url.Values, limit *int) {
	if limit != nil {
		q.Set("limit", fmt.Sprint(*limit))
	}
}

// checkLimit enforces the API's limit range (1..200, api/openapi.yaml
// #/components/parameters/Limit) locally, so a bad page size is a clear
// client error instead of a 400 round trip.
func checkLimit(tool string, limit *int) *rpcError {
	if limit != nil && (*limit < 1 || *limit > 200) {
		return invalidParams("%s limit must be between 1 and 200", tool)
	}
	return nil
}

func objectSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(values []string, desc string) map[string]any {
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = v
	}
	return map[string]any{"type": "string", "enum": enum, "description": desc}
}

func limitProp() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Page size (server default 50, max 200)."}
}

func cursorProp() map[string]any {
	return map[string]any{"type": "string", "description": "The next_cursor from a previous page."}
}
